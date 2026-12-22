package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type sessionFileTestFixture struct {
	db       *gorm.DB
	root     string
	svc      *SessionFileService
	events   *AgentEventService
	actor    *Identity
	agentSvc *AgentService
	session  *store.AgentSession
	run      *store.AgentRun
}

func newSessionFileTestFixture(t *testing.T, dryRun bool) *sessionFileTestFixture {
	t.Helper()
	sessions, agentSvc, agent := newAgentSessionFixture(t)
	view := createAgentSessionForTest(t, sessions, agent.ID, nil, "session-file-fixture")
	var session store.AgentSession
	if err := sessions.db.First(&session, view.ID).Error; err != nil {
		t.Fatal(err)
	}
	events := NewAgentEventService(sessions.db)
	actor := agentRunActor()
	runs := NewAgentRunService(sessions.db, events)
	run, err := runs.Create(actor, CreateAgentRunInput{
		SessionID: session.ID, Input: "生成测试产物", DryRun: dryRun, ClientRequestID: "session-file-run-0001",
	})
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "session-files")
	return &sessionFileTestFixture{
		db: sessions.db, root: root, svc: NewSessionFileService(sessions.db, root, events), events: events,
		actor: actor, agentSvc: agentSvc, session: &session, run: run,
	}
}

func (f *sessionFileTestFixture) input(name string, content []byte) SessionFileInput {
	return SessionFileInput{FileName: name, Size: int64(len(content)), Content: bytes.NewReader(content)}
}

type sessionFileTestState struct {
	metadata int64
	events   int64
	pending  int64
	cases    int64
	lastSeq  int64
	disk     int
}

func sessionFileTestDiskCount(t *testing.T, root string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(root, func(_ string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			count++
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func sessionFileTestReadState(t *testing.T, f *sessionFileTestFixture) sessionFileTestState {
	t.Helper()
	state := sessionFileTestState{disk: sessionFileTestDiskCount(t, f.root)}
	for model, target := range map[any]*int64{
		&store.AgentSessionFile{}: &state.metadata,
		&store.AgentEvent{}:       &state.events,
		&store.PendingAction{}:    &state.pending,
		&store.TestCase{}:         &state.cases,
	} {
		if err := f.db.Model(model).Count(target).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.Model(&store.AgentSession{}).Select("last_seq").Where("id = ?", f.session.ID).Scan(&state.lastSeq).Error; err != nil {
		t.Fatal(err)
	}
	return state
}

func sessionFileTestRequireNoSideEffects(t *testing.T, f *sessionFileTestFixture, before sessionFileTestState) {
	t.Helper()
	after := sessionFileTestReadState(t, f)
	if after != before {
		t.Fatalf("失败操作产生副作用:\nbefore=%+v\nafter=%+v", before, after)
	}
}

func sessionFileTestPath(root, storagePath string) string {
	if filepath.IsAbs(storagePath) {
		return storagePath
	}
	return filepath.Join(root, storagePath)
}

func sessionFileTestRequireEvent(t *testing.T, f *sessionFileTestFixture, file *store.AgentSessionFile) {
	t.Helper()
	var event store.AgentEvent
	if err := f.db.Where("session_id = ? AND type = ?", file.SessionID, "session.file_added").Order("seq DESC").First(&event).Error; err != nil {
		t.Fatal(err)
	}
	var payload struct {
		FileID int64  `json:"file_id"`
		Kind   string `json:"kind"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.FileID != file.ID || payload.Kind != file.Kind || payload.SHA256 != file.SHA256 {
		t.Fatalf("session.file_added 事件与元数据不一致: event=%+v file=%+v", event, file)
	}
	if file.RunID == nil && event.RunID != nil || file.RunID != nil && (event.RunID == nil || *event.RunID != *file.RunID) {
		t.Fatalf("事件 Run 绑定错误: event=%+v file=%+v", event, file)
	}
	if strings.Contains(event.PayloadJSON, file.StoragePath) || strings.Contains(event.PayloadJSON, "storage_path") {
		t.Fatalf("事件泄露存储路径: %s", event.PayloadJSON)
	}
}

func sessionFileTestReceiveCommitted(t *testing.T, sub *AgentEventSubscription, fileID int64) {
	t.Helper()
	select {
	case message := <-sub.Events:
		if message.Event == nil || message.Event.Type != "session.file_added" {
			t.Fatalf("发布事件异常: %+v", message)
		}
		var payload struct {
			FileID int64 `json:"file_id"`
		}
		if err := json.Unmarshal([]byte(message.Event.PayloadJSON), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.FileID != fileID {
			t.Fatalf("发布 file_id=%d, want %d", payload.FileID, fileID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("事务提交后未发布 session.file_added")
	}
}

func TestSessionFileUploadAndOpen(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	content := []byte("hello session\n")
	sub := f.events.Subscribe(f.session.ID, 4)
	defer f.events.Unsubscribe(sub)
	created, err := f.svc.SaveUpload(f.actor, f.session.ID, f.input("notes.txt", content))
	if err != nil {
		t.Fatal(err)
	}
	sessionFileTestReceiveCommitted(t, sub, created.ID)
	if created.Kind != "upload" || created.SessionID != f.session.ID || created.RunID != nil || created.FileName != "notes.txt" ||
		created.Size != int64(len(content)) || created.ContentType != "text/plain" || created.UploadedBy != f.actor.UserID {
		t.Fatalf("上传元数据异常: %+v", created)
	}
	digest := sha256.Sum256(content)
	if created.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("SHA256=%q, want %q", created.SHA256, hex.EncodeToString(digest[:]))
	}
	if filepath.Base(created.StoragePath) == created.FileName || strings.Contains(created.StoragePath, "notes") {
		t.Fatalf("磁盘名使用了原始文件名: %q", created.StoragePath)
	}
	diskPath := sessionFileTestPath(f.root, created.StoragePath)
	info, err := os.Stat(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("文件权限=%#o, want 0600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Dir(diskPath))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("目录权限=%#o, want 0700", dirInfo.Mode().Perm())
	}
	sessionFileTestRequireEvent(t, f, created)

	opened, file, err := f.svc.Open(f.actor, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if opened.ID != created.ID {
		t.Fatalf("Open 元数据 ID=%d, want %d", opened.ID, created.ID)
	}
	got, err := io.ReadAll(file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("下载内容=%q, want %q", got, content)
	}

	duplicate, err := f.svc.SaveUpload(f.actor, f.session.ID, f.input("notes.txt", content))
	if err != nil {
		t.Fatal(err)
	}
	if duplicate.ID == created.ID || duplicate.StoragePath == created.StoragePath {
		t.Fatalf("上传不应按内容合并: first=%+v second=%+v", created, duplicate)
	}
	state := sessionFileTestReadState(t, f)
	if state.metadata != 2 || state.disk != 2 {
		t.Fatalf("重复上传应产生两份元数据和磁盘文件: %+v", state)
	}
}

func TestSessionFileArtifactIsIdempotent(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	content := []byte(`{"ok":true}`)
	in := f.input("result.json", content)
	in.RunID = &f.run.ID
	sub := f.events.Subscribe(f.session.ID, 4)
	defer f.events.Unsubscribe(sub)
	created, err := f.svc.SaveArtifact(f.actor, f.session.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	sessionFileTestReceiveCommitted(t, sub, created.ID)
	if created.Kind != "artifact" || created.RunID == nil || *created.RunID != f.run.ID || created.ContentType != "application/json" {
		t.Fatalf("产物元数据异常: %+v", created)
	}
	sessionFileTestRequireEvent(t, f, created)
	before := sessionFileTestReadState(t, f)

	retry := f.input("renamed.json", content)
	retry.RunID = &f.run.ID
	existing, err := f.svc.SaveArtifact(f.actor, f.session.ID, retry)
	if err != nil {
		t.Fatal(err)
	}
	if existing.ID != created.ID || existing.StoragePath != created.StoragePath || existing.FileName != created.FileName {
		t.Fatalf("相同 (run_id, kind, sha256) 未返回原记录: first=%+v retry=%+v", created, existing)
	}
	sessionFileTestRequireNoSideEffects(t, f, before)
	select {
	case message := <-sub.Events:
		t.Fatalf("幂等重试不应发布新事件: %+v", message)
	default:
	}
}

func TestSessionFileRejectsSizeAndLengthMismatch(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	tests := []struct {
		name string
		in   SessionFileInput
	}{
		{"声明大小为 10MiB+1", SessionFileInput{FileName: "large.txt", Size: MaxAttachmentSize + 1, Content: strings.NewReader("x")}},
		{"实际内容超过声明大小", SessionFileInput{FileName: "large.txt", Size: 3, Content: strings.NewReader("four")}},
		{"实际内容小于声明大小", SessionFileInput{FileName: "small.txt", Size: 4, Content: strings.NewReader("foo")}},
		{"LimitReader 拦截 10MiB+1", SessionFileInput{
			FileName: "large.txt", Size: MaxAttachmentSize,
			Content: io.LimitReader(sessionFileTestZeroReader{}, MaxAttachmentSize+1),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := f.svc.SaveUpload(f.actor, f.session.ID, tt.in); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v, want ErrInvalidArgument", err)
			}
			sessionFileTestRequireNoSideEffects(t, f, before)
		})
	}
}

type sessionFileTestZeroReader struct{}

func (sessionFileTestZeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func TestSessionFileRejectsExtensionAndMIMESpoofing(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	tests := []struct {
		name     string
		fileName string
		content  []byte
	}{
		{"扩展名不在白名单", "payload.exe", []byte("plain text")},
		{"缺少扩展名", "payload", []byte("plain text")},
		{"文本伪装 PNG", "fake.png", []byte("plain text")},
		{"PNG 伪装文本", "fake.txt", png},
		{"非法 JSON", "fake.json", []byte("not-json")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := f.svc.SaveUpload(f.actor, f.session.ID, f.input(tt.fileName, tt.content)); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v, want ErrInvalidArgument", err)
			}
			sessionFileTestRequireNoSideEffects(t, f, before)
		})
	}
}

func TestSessionFileRejectsUnsafeOriginalNamesEverywhere(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	names := []string{"../../escape.txt", "dir/escape.txt", "dir\\escape.txt", "..", "foo..bar.txt", "/tmp/escape.txt", ""}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			content := []byte("safe")
			upload := f.input(name, content)
			if _, err := f.svc.SaveUpload(f.actor, f.session.ID, upload); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("SaveUpload err=%v, want ErrInvalidArgument", err)
			}
			sessionFileTestRequireNoSideEffects(t, f, before)

			artifact := f.input(name, content)
			artifact.RunID = &f.run.ID
			if _, err := f.svc.SaveArtifact(f.actor, f.session.ID, artifact); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("SaveArtifact err=%v, want ErrInvalidArgument", err)
			}
			sessionFileTestRequireNoSideEffects(t, f, before)

			contextFile := f.input(name, content)
			contextFile.RunID = &f.run.ID
			err := f.db.Transaction(func(tx *gorm.DB) error {
				_, err := f.svc.saveContextSnapshot(tx, f.actor, f.session.ID, contextFile)
				return err
			})
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("saveContextSnapshot err=%v, want ErrInvalidArgument", err)
			}
			sessionFileTestRequireNoSideEffects(t, f, before)
		})
	}
}

func TestSessionFileRejectsDryRunArtifact(t *testing.T) {
	f := newSessionFileTestFixture(t, true)
	before := sessionFileTestReadState(t, f)
	for _, inputDryRun := range []bool{true, false} {
		in := f.input("result.txt", []byte("must not persist"))
		in.RunID = &f.run.ID
		in.DryRun = inputDryRun
		if _, err := f.svc.SaveArtifact(f.actor, f.session.ID, in); err == nil {
			t.Fatal("dry-run 产物必须拒绝")
		}
		sessionFileTestRequireNoSideEffects(t, f, before)
	}
}

func TestSessionFileOpenReauthorizesAndContainsStoragePath(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	created, err := f.svc.SaveUpload(f.actor, f.session.ID, f.input("private.txt", []byte("project one")))
	if err != nil {
		t.Fatal(err)
	}

	version := readAgentVersion(t, f.db, f.session.AgentID, 1)
	otherProject := store.Project{ID: store.NewID(), Name: "另一个项目", Code: "OTHER", CreatedBy: f.actor.UserID}
	if err := f.db.Create(&otherProject).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&store.Project{}).Where("id = ?", otherProject.ID).Update("case_designer_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	otherAgent, err := f.agentSvc.CreateAgent(f.actor, AgentInput{
		ProjectID: otherProject.ID, Name: "另一个 Agent", Version: validAgentVersionInput(version.ModelID),
	})
	if err != nil {
		t.Fatal(err)
	}
	otherSession, err := NewAgentSessionService(f.db).Create(f.actor, CreateAgentSessionInput{
		AgentID: otherAgent.ID, ClientRequestID: "other-session-0001", PRDSource: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	otherFile, err := f.svc.SaveUpload(f.actor, otherSession.ID, f.input("other.txt", []byte("project two")))
	if err != nil {
		t.Fatal(err)
	}
	crossProjectActor := &Identity{UserID: 2, Source: SourceAPI, Scopes: []string{"cases:write"}}
	if _, file, err := f.svc.Open(crossProjectActor, otherFile.ID); !errors.Is(err, ErrForbidden) {
		if file != nil {
			_ = file.Close()
		}
		t.Fatalf("跨项目无 cases:read 下载 err=%v, want 403 ErrForbidden", err)
	}

	outside := filepath.Join(filepath.Dir(f.root), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&store.AgentSessionFile{}).Where("id = ?", created.ID).Update("storage_path", "../outside.txt").Error; err != nil {
		t.Fatal(err)
	}
	if _, file, err := f.svc.Open(f.actor, created.ID); err == nil {
		if file != nil {
			_ = file.Close()
		}
		t.Fatal("Open 不应允许 storage_path 逃离 root")
	}
}

func TestSessionFileCleansDiskWhenMetadataCreateFails(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	injected := errors.New("injected session file metadata failure")
	if err := f.db.Callback().Create().Before("gorm:create").Register("test:session_file_metadata_failure", func(db *gorm.DB) {
		if db.Statement.Table == "agent_session_files" {
			db.Error = injected
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveUpload(f.actor, f.session.ID, f.input("cleanup.txt", []byte("written before DB failure"))); !errors.Is(err, injected) {
		t.Fatalf("err=%v, want injected DB failure", err)
	}
	sessionFileTestRequireNoSideEffects(t, f, before)
}

func TestSessionFileExternalTransactionRollbackCleansDisk(t *testing.T) {
	helpers := []struct {
		name string
		save func(*SessionFileService, *gorm.DB, *Identity, int64, SessionFileInput) (*store.AgentSessionFile, error)
	}{
		{"saveArtifact", (*SessionFileService).saveArtifact},
		{"saveContextSnapshot", (*SessionFileService).saveContextSnapshot},
	}
	for _, helper := range helpers {
		t.Run(helper.name, func(t *testing.T) {
			f := newSessionFileTestFixture(t, false)
			before := sessionFileTestReadState(t, f)
			in := f.input("result.txt", []byte("rollback this file"))
			if helper.name == "saveContextSnapshot" {
				in = f.input("context.json", []byte(`{"rollback":true}`))
			}
			in.RunID = &f.run.ID
			err := f.db.Transaction(func(tx *gorm.DB) error {
				if _, err := helper.save(f.svc, tx, f.actor, f.session.ID, in); err != nil {
					return err
				}
				if got := sessionFileTestDiskCount(t, f.root); got != before.disk+1 {
					t.Fatalf("helper 成功时应暂存一个磁盘文件: got=%d want=%d", got, before.disk+1)
				}
				err := tx.Exec("INSERT INTO session_file_missing_table VALUES (1)").Error
				if err == nil {
					t.Fatal("测试 SQL 必须失败以触发真实回滚")
				}
				return err
			})
			if err == nil {
				t.Fatal("外部事务应返回失败 SQL 错误")
			}
			sessionFileTestRequireNoSideEffects(t, f, before)
		})
	}
}

func TestSessionFilePublicMethodsCleanDiskWhenCommitFails(t *testing.T) {
	for _, method := range []string{"SaveUpload", "SaveArtifact"} {
		t.Run(method, func(t *testing.T) {
			f := newSessionFileTestFixture(t, false)
			before := sessionFileTestReadState(t, f)
			ctx, cancel := context.WithCancel(context.Background())
			db := f.db.WithContext(ctx)
			events := NewAgentEventService(db)
			svc := NewSessionFileService(db, f.root, events)
			if err := db.Callback().Create().After("gorm:create").Register("test:session_file_commit_cancel", func(tx *gorm.DB) {
				if tx.Statement.Table == "agent_events" {
					cancel()
				}
			}); err != nil {
				t.Fatal(err)
			}
			sub := events.Subscribe(f.session.ID, 4)
			defer events.Unsubscribe(sub)
			in := f.input("commit-failure.txt", []byte("commit must fail"))
			if method == "SaveArtifact" {
				in.RunID = &f.run.ID
			}
			var err error
			if method == "SaveUpload" {
				_, err = svc.SaveUpload(f.actor, f.session.ID, in)
			} else {
				_, err = svc.SaveArtifact(f.actor, f.session.ID, in)
			}
			if err == nil {
				t.Fatal("取消事务上下文后 Commit 必须失败")
			}
			sessionFileTestRequireNoSideEffects(t, f, before)
			select {
			case message := <-sub.Events:
				t.Fatalf("提交失败不得发布事件: %+v", message)
			default:
			}
		})
	}
}

func TestSessionFileNestedTransactionRollbackCleansOnlyNestedFiles(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	nestedRollback := errors.New("rollback nested context snapshot")
	err := f.db.Transaction(func(tx *gorm.DB) error {
		outer := f.input("outer.txt", []byte("outer file must survive"))
		outer.RunID = &f.run.ID
		if _, err := f.svc.saveArtifact(tx, f.actor, f.session.ID, outer); err != nil {
			return err
		}
		err := tx.Transaction(func(nested *gorm.DB) error {
			for i, content := range []string{`{"nested":1}`, `{"nested":2}`} {
				in := f.input(fmt.Sprintf("nested-%d.json", i), []byte(content))
				in.RunID = &f.run.ID
				if _, err := f.svc.saveContextSnapshot(nested, f.actor, f.session.ID, in); err != nil {
					return err
				}
			}
			return nestedRollback
		})
		if !errors.Is(err, nestedRollback) {
			t.Fatalf("内层事务错误=%v, want %v", err, nestedRollback)
		}
		if got := sessionFileTestDiskCount(t, f.root); got != before.disk+1 {
			t.Fatalf("RollbackTo 后只应保留外层文件: got=%d want=%d", got, before.disk+1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sessionFileTestReadState(t, f)
	if after.disk != before.disk+1 || after.metadata != before.metadata+1 || after.events != before.events+1 || after.lastSeq != before.lastSeq+1 {
		t.Fatalf("嵌套回滚后仅外层文件应提交: before=%+v after=%+v", before, after)
	}
}

func TestSessionFileExplicitSavePointRollbackCleansOnlyScopedFiles(t *testing.T) {
	helpers := []struct {
		name string
		save func(*SessionFileService, *gorm.DB, *Identity, int64, SessionFileInput) (*store.AgentSessionFile, error)
	}{
		{"saveArtifact", (*SessionFileService).saveArtifact},
		{"saveContextSnapshot", (*SessionFileService).saveContextSnapshot},
	}
	for _, helper := range helpers {
		t.Run(helper.name, func(t *testing.T) {
			f := newSessionFileTestFixture(t, false)
			before := sessionFileTestReadState(t, f)
			input := func(name, content string) SessionFileInput {
				if helper.name == "saveContextSnapshot" {
					name += ".json"
					content = `{"content":` + strconv.Quote(content) + `}`
				} else {
					name += ".txt"
				}
				in := f.input(name, []byte(content))
				in.RunID = &f.run.ID
				return in
			}
			err := f.db.Transaction(func(tx *gorm.DB) error {
				if _, err := helper.save(f.svc, tx, f.actor, f.session.ID, input("outer", "outer survives")); err != nil {
					return err
				}
				if err := tx.SavePoint("session_file_explicit").Error; err != nil {
					return err
				}
				for i := range 2 {
					if _, err := helper.save(f.svc, tx, f.actor, f.session.ID, input(fmt.Sprintf("rolled-back-%d", i), fmt.Sprintf("discard %d", i))); err != nil {
						return err
					}
				}
				if err := tx.RollbackTo("session_file_explicit").Error; err != nil {
					return err
				}
				if got := sessionFileTestDiskCount(t, f.root); got != before.disk+1 {
					t.Fatalf("显式 RollbackTo 后只应保留外层文件: got=%d want=%d", got, before.disk+1)
				}
				if err := tx.SavePoint("session_file_committed").Error; err != nil {
					return err
				}
				_, err := helper.save(f.svc, tx, f.actor, f.session.ID, input("committed", "committed savepoint"))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			after := sessionFileTestReadState(t, f)
			if after.disk != before.disk+2 || after.metadata != before.metadata+2 || after.events != before.events+2 || after.lastSeq != before.lastSeq+2 {
				t.Fatalf("回滚文件应清除且外层/成功 SavePoint 文件应保留: before=%+v after=%+v", before, after)
			}
		})
	}
}

func TestSessionFileSavePointUnquotedIdentifierIsCaseInsensitive(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	var outerID int64
	err := f.db.Transaction(func(tx *gorm.DB) error {
		outer := f.input("outer-case.txt", []byte("outer survives case-insensitive rollback"))
		outer.RunID = &f.run.ID
		created, err := f.svc.saveArtifact(tx, f.actor, f.session.ID, outer)
		if err != nil {
			return err
		}
		outerID = created.ID
		if err := tx.SavePoint("MixedCase").Error; err != nil {
			return err
		}
		inner := f.input("inner-case.json", []byte(`{"inner":true}`))
		inner.RunID = &f.run.ID
		if _, err := f.svc.saveContextSnapshot(tx, f.actor, f.session.ID, inner); err != nil {
			return err
		}
		// SQLite/Postgres 的未加引号标识符不按 Go 字符串大小写敏感匹配。
		if err := tx.RollbackTo("mixedcase").Error; err != nil {
			return err
		}
		if got := sessionFileTestDiskCount(t, f.root); got != before.disk+1 {
			t.Fatalf("大小写 RollbackTo 后只能保留 outer: got=%d want=%d", got, before.disk+1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sessionFileTestReadState(t, f)
	if after.disk != before.disk+1 || after.metadata != before.metadata+1 || after.events != before.events+1 || after.lastSeq != before.lastSeq+1 {
		t.Fatalf("大小写回滚后 outer 应完整提交: before=%+v after=%+v", before, after)
	}
	opened, file, err := f.svc.Open(f.actor, outerID)
	if err != nil {
		t.Fatalf("outer 提交后必须可 Open: %v", err)
	}
	if opened.FileName != "outer-case.txt" {
		t.Fatalf("Open 文件=%q, want outer-case.txt", opened.FileName)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func newSessionFilePreparedStmtFixture(t *testing.T) *sessionFileTestFixture {
	t.Helper()
	f := newSessionFileTestFixture(t, false)
	db := f.db.Session(&gorm.Session{PrepareStmt: true})
	f.db = db
	f.events = NewAgentEventService(db)
	f.svc = NewSessionFileService(db, f.root, f.events)
	return f
}

func TestSessionFilePreparedStmtMixedCaseRollback(t *testing.T) {
	f := newSessionFilePreparedStmtFixture(t)
	before := sessionFileTestReadState(t, f)
	var outerID int64
	err := f.db.Transaction(func(tx *gorm.DB) error {
		if _, ok := tx.Statement.ConnPool.(*gorm.PreparedStmtTX); !ok {
			t.Fatalf("测试必须走 PreparedStmtTX，实际 %T", tx.Statement.ConnPool)
		}
		outer := f.input("prepared-outer.txt", []byte("outer survives prepared rollback"))
		outer.RunID = &f.run.ID
		created, err := f.svc.saveArtifact(tx, f.actor, f.session.ID, outer)
		if err != nil {
			return err
		}
		outerID = created.ID
		if err := tx.SavePoint("MixedCase").Error; err != nil {
			return err
		}
		inner := f.input("prepared-inner.json", []byte(`{"prepared":true}`))
		inner.RunID = &f.run.ID
		if _, err := f.svc.saveContextSnapshot(tx, f.actor, f.session.ID, inner); err != nil {
			return err
		}
		return tx.RollbackTo("mixedcase").Error
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sessionFileTestReadState(t, f)
	if after.disk != before.disk+1 || after.metadata != before.metadata+1 || after.events != before.events+1 || after.lastSeq != before.lastSeq+1 {
		t.Fatalf("PreparedStmt MixedCase 回滚应只提交 outer: before=%+v after=%+v", before, after)
	}
	_, file, err := f.svc.Open(f.actor, outerID)
	if err != nil {
		t.Fatalf("PreparedStmt outer 应可 Open: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionFilePreparedStmtExplicitRollback(t *testing.T) {
	f := newSessionFilePreparedStmtFixture(t)
	before := sessionFileTestReadState(t, f)
	var outerID int64
	err := f.db.Transaction(func(tx *gorm.DB) error {
		outer := f.input("prepared-explicit-outer.txt", []byte("outer survives explicit rollback"))
		outer.RunID = &f.run.ID
		created, err := f.svc.saveArtifact(tx, f.actor, f.session.ID, outer)
		if err != nil {
			return err
		}
		outerID = created.ID
		if err := tx.SavePoint("explicit_prepared").Error; err != nil {
			return err
		}
		inner := f.input("prepared-explicit-inner.json", []byte(`{"discard":true}`))
		inner.RunID = &f.run.ID
		if _, err := f.svc.saveContextSnapshot(tx, f.actor, f.session.ID, inner); err != nil {
			return err
		}
		return tx.RollbackTo("explicit_prepared").Error
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sessionFileTestReadState(t, f)
	if after.disk != before.disk+1 || after.metadata != before.metadata+1 || after.events != before.events+1 || after.lastSeq != before.lastSeq+1 {
		t.Fatalf("PreparedStmt 显式回滚应保持 DB/磁盘一致: before=%+v after=%+v", before, after)
	}
	_, file, err := f.svc.Open(f.actor, outerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionFilePreparedStmtReleaseSavePoint(t *testing.T) {
	f := newSessionFilePreparedStmtFixture(t)
	before := sessionFileTestReadState(t, f)
	var outerID int64
	err := f.db.Transaction(func(tx *gorm.DB) error {
		artifact := func(name, content string) (*store.AgentSessionFile, error) {
			in := f.input(name, []byte(content))
			in.RunID = &f.run.ID
			return f.svc.saveArtifact(tx, f.actor, f.session.ID, in)
		}
		outer, err := artifact("prepared-release-outer.txt", "outer survives")
		if err != nil {
			return err
		}
		outerID = outer.ID
		if err := tx.SavePoint("prepared_duplicate").Error; err != nil {
			return err
		}
		if _, err := artifact("prepared-release-a.txt", "A discarded"); err != nil {
			return err
		}
		if err := tx.SavePoint("prepared_duplicate").Error; err != nil {
			return err
		}
		if _, err := artifact("prepared-release-b.txt", "B discarded"); err != nil {
			return err
		}
		if err := tx.Exec("release PREPARED_DUPLICATE").Error; err != nil {
			return err
		}
		if _, err := artifact("prepared-release-c.txt", "C discarded"); err != nil {
			return err
		}
		return tx.RollbackTo("prepared_duplicate").Error
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sessionFileTestReadState(t, f)
	if after.disk != before.disk+1 || after.metadata != before.metadata+1 || after.events != before.events+1 || after.lastSeq != before.lastSeq+1 {
		t.Fatalf("PreparedStmt RELEASE 序列应只保留 outer: before=%+v after=%+v", before, after)
	}
	_, file, err := f.svc.Open(f.actor, outerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionFileUnknownSavePointFailureKeepsOuterFile(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	var outerID int64
	err := f.db.Transaction(func(tx *gorm.DB) error {
		in := f.input("unknown-savepoint.txt", []byte("unknown rollback must not delete this"))
		in.RunID = &f.run.ID
		created, err := f.svc.saveArtifact(tx, f.actor, f.session.ID, in)
		if err != nil {
			return err
		}
		outerID = created.ID
		if err := tx.Exec("ROLLBACK TO SAVEPOINT never_created").Error; err == nil {
			t.Fatal("数据库必须拒绝未知 SavePoint")
		}
		if got := sessionFileTestDiskCount(t, f.root); got != before.disk+1 {
			t.Fatalf("未知 SavePoint SQL 失败不得清理文件: got=%d want=%d", got, before.disk+1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sessionFileTestReadState(t, f)
	if after.disk != before.disk+1 || after.metadata != before.metadata+1 || after.events != before.events+1 {
		t.Fatalf("未知 SavePoint 失败后 outer 应正常提交: before=%+v after=%+v", before, after)
	}
	_, file, err := f.svc.Open(f.actor, outerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionFileReleaseSavePointRefreshesDuplicateBoundary(t *testing.T) {
	for _, statements := range []struct {
		name     string
		release  string
		rollback string
	}{
		{"带 SAVEPOINT 关键字", "RELEASE SAVEPOINT duplicate", ""},
		{"省略 SAVEPOINT 且大小写混合", "release DUPLICATE", "rollback to duplicate"},
	} {
		t.Run(statements.name, func(t *testing.T) {
			f := newSessionFileTestFixture(t, false)
			before := sessionFileTestReadState(t, f)
			var outerID, survivorID int64
			err := f.db.Transaction(func(tx *gorm.DB) error {
				artifact := func(name, content string) (*store.AgentSessionFile, error) {
					in := f.input(name, []byte(content))
					in.RunID = &f.run.ID
					return f.svc.saveArtifact(tx, f.actor, f.session.ID, in)
				}
				outer, err := artifact("release-outer.txt", "outer survives")
				if err != nil {
					return err
				}
				outerID = outer.ID
				if err := tx.SavePoint("duplicate").Error; err != nil {
					return err
				}
				if _, err := artifact("release-a.txt", "A must roll back"); err != nil {
					return err
				}
				if err := tx.SavePoint("duplicate").Error; err != nil {
					return err
				}
				if _, err := artifact("release-b.txt", "B must roll back"); err != nil {
					return err
				}
				// RELEASE 最近同名 SavePoint 不回滚数据，但之后回滚会命中较早的 duplicate。
				if err := tx.Exec(statements.release).Error; err != nil {
					return err
				}
				if _, err := artifact("release-c.txt", "C must roll back"); err != nil {
					return err
				}
				if statements.rollback == "" {
					if err := tx.RollbackTo("duplicate").Error; err != nil {
						return err
					}
				} else if err := tx.Exec(statements.rollback).Error; err != nil {
					return err
				}
				if got := sessionFileTestDiskCount(t, f.root); got != before.disk+1 {
					t.Fatalf("RELEASE 后回滚到较早同名 SavePoint，A/B/C 都应清理: got=%d want=%d", got, before.disk+1)
				}
				survivor, err := artifact("release-survivor.txt", "saved after rollback")
				if err == nil {
					survivorID = survivor.ID
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			after := sessionFileTestReadState(t, f)
			if after.disk != before.disk+2 || after.metadata != before.metadata+2 || after.events != before.events+2 || after.lastSeq != before.lastSeq+2 {
				t.Fatalf("RELEASE/回滚后只应提交 outer 和 survivor: before=%+v after=%+v", before, after)
			}
			for _, id := range []int64{outerID, survivorID} {
				_, file, err := f.svc.Open(f.actor, id)
				if err != nil {
					t.Fatalf("提交文件 %d 必须可 Open: %v", id, err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"release-a.txt", "release-b.txt", "release-c.txt"} {
				var count int64
				if err := f.db.Model(&store.AgentSessionFile{}).Where("file_name = ?", name).Count(&count).Error; err != nil {
					t.Fatal(err)
				}
				if count != 0 {
					t.Fatalf("回滚文件 %s 不应有元数据", name)
				}
			}
		})
	}
}

func TestSessionFileSavePointSQLSyntax(t *testing.T) {
	tests := []struct {
		name     string
		query    string
		dialect  string
		wantName string
		wantKind sessionFileSavePointOperationKind
	}{
		{"SQLite 未加引号 ASCII 折叠", "SAVEPOINT MixedCase;", "sqlite", "mixedcase", sessionFileSavePointCreate},
		{"SQLite 双引号仍按 ASCII 折叠", `SAVEPOINT "MixedCase"`, "sqlite", "mixedcase", sessionFileSavePointCreate},
		{"SQLite 双引号转义", `SAVEPOINT "a""b"`, "sqlite", `a"b`, sessionFileSavePointCreate},
		{"Postgres 未加引号折叠", "savepoint MixedCase", "postgres", "mixedcase", sessionFileSavePointCreate},
		{"Postgres 双引号保留大小写", `SAVEPOINT "MixedCase"`, "postgres", "MixedCase", sessionFileSavePointCreate},
		{"Postgres 回滚省略 SAVEPOINT", "ROLLBACK TO mixedcase", "postgres", "mixedcase", sessionFileSavePointRollback},
		{"SQLite 回滚带 TRANSACTION", "rollback transaction to savepoint MixedCase", "sqlite", "mixedcase", sessionFileSavePointRollback},
		{"Postgres 回滚带 WORK", "ROLLBACK WORK TO SAVEPOINT mixedcase", "postgres", "mixedcase", sessionFileSavePointRollback},
		{"RELEASE 省略 SAVEPOINT", "release duplicate", "sqlite", "duplicate", sessionFileSavePointRelease},
		{"RELEASE 大小写混合和分号", "ReLeAsE SaVePoInT DUPLICATE;", "sqlite", "duplicate", sessionFileSavePointRelease},
		{"Postgres RELEASE quoted 保留大小写", `RELEASE SAVEPOINT "Duplicate"`, "postgres", "Duplicate", sessionFileSavePointRelease},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name, kind, ok := parseSessionFileSavePointOperation(tt.query, tt.dialect)
			if !ok || name != tt.wantName || kind != tt.wantKind {
				t.Fatalf("parse(%q, %q)=(%q, %v, %v), want (%q, %v, true)", tt.query, tt.dialect, name, kind, ok, tt.wantName, tt.wantKind)
			}
		})
	}
	for _, query := range []string{"ROLLBACK", "RELEASE SAVEPOINT", "SAVEPOINT", "SAVEPOINT one; SAVEPOINT two", `SAVEPOINT "unterminated`} {
		if name, kind, ok := parseSessionFileSavePointOperation(query, "sqlite"); ok {
			t.Fatalf("非法或非 SavePoint SQL %q 被识别为 name=%q kind=%v", query, name, kind)
		}
	}
}

func TestSessionFileSavePointBeforeFirstFileRollback(t *testing.T) {
	helpers := []struct {
		name string
		save func(*SessionFileService, *gorm.DB, *Identity, int64, SessionFileInput) (*store.AgentSessionFile, error)
	}{
		{"saveArtifact", (*SessionFileService).saveArtifact},
		{"saveContextSnapshot", (*SessionFileService).saveContextSnapshot},
	}
	for _, helper := range helpers {
		t.Run(helper.name, func(t *testing.T) {
			f := newSessionFileTestFixture(t, false)
			before := sessionFileTestReadState(t, f)
			err := f.db.Transaction(func(tx *gorm.DB) error {
				if err := tx.SavePoint("before_first_file").Error; err != nil {
					return err
				}
				in := f.input("first.txt", []byte("rolled back"))
				if helper.name == "saveContextSnapshot" {
					in = f.input("first.json", []byte(`{"rolledBack":true}`))
				}
				in.RunID = &f.run.ID
				if _, err := helper.save(f.svc, tx, f.actor, f.session.ID, in); err != nil {
					return err
				}
				return tx.RollbackTo("before_first_file").Error
			})
			if err != nil {
				t.Fatal(err)
			}
			sessionFileTestRequireNoSideEffects(t, f, before)
		})
	}
}

func TestSessionFileSameNameSavePointRollbackBoundaries(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	err := f.db.Transaction(func(tx *gorm.DB) error {
		artifact := func(name, content string) error {
			in := f.input(name, []byte(content))
			in.RunID = &f.run.ID
			_, err := f.svc.saveArtifact(tx, f.actor, f.session.ID, in)
			return err
		}
		if err := artifact("outer.txt", "outer"); err != nil {
			return err
		}
		if err := tx.SavePoint("same_name").Error; err != nil {
			return err
		}
		if err := artifact("first.txt", "first"); err != nil {
			return err
		}
		if err := tx.SavePoint("same_name").Error; err != nil {
			return err
		}
		if err := artifact("second.txt", "second"); err != nil {
			return err
		}
		if err := tx.RollbackTo("same_name").Error; err != nil {
			return err
		}
		if got := sessionFileTestDiskCount(t, f.root); got != before.disk+2 {
			t.Fatalf("同名 RollbackTo 应只清理最内层文件: got=%d want=%d", got, before.disk+2)
		}
		in := f.input("after-rollback.json", []byte(`{"rollback":true}`))
		in.RunID = &f.run.ID
		if _, err := f.svc.saveContextSnapshot(tx, f.actor, f.session.ID, in); err != nil {
			return err
		}
		// ROLLBACK TO 保留目标 SavePoint，再次回滚仍使用同一边界。
		return tx.RollbackTo("same_name").Error
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sessionFileTestReadState(t, f)
	if after.disk != before.disk+2 || after.metadata != before.metadata+2 || after.events != before.events+2 || after.lastSeq != before.lastSeq+2 {
		t.Fatalf("同名 SavePoint 边界外的文件应提交: before=%+v after=%+v", before, after)
	}
}

func TestSessionFileSavePointCleanupFailurePreventsCommit(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	var blockedPath string
	err := f.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.SavePoint("cleanup_failure").Error; err != nil {
			return err
		}
		in := f.input("blocked.txt", []byte("cleanup must fail"))
		in.RunID = &f.run.ID
		created, err := f.svc.saveArtifact(tx, f.actor, f.session.ID, in)
		if err != nil {
			return err
		}
		diskPath := sessionFileTestPath(f.root, created.StoragePath)
		blockedPath = diskPath
		if err := os.Remove(diskPath); err != nil {
			return err
		}
		if err := os.Mkdir(diskPath, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(diskPath, "blocker"), []byte("prevent removal"), 0o600); err != nil {
			return err
		}
		if err := tx.RollbackTo("cleanup_failure").Error; err != nil {
			return err
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "回收") {
		t.Fatalf("回收失败后事务必须失败并返回清理错误: %v", err)
	}
	after := sessionFileTestReadState(t, f)
	if after.metadata != before.metadata || after.events != before.events || after.lastSeq != before.lastSeq {
		t.Fatalf("清理失败不得留下已提交 DB 副作用: before=%+v after=%+v", before, after)
	}
	if after.disk != before.disk+1 {
		t.Fatalf("测试应保留不可删除的 blocker 以证明失败路径: before=%+v after=%+v", before, after)
	}
	if blockedPath == "" {
		t.Fatal("测试未记录故障文件路径")
	}
	if err := os.RemoveAll(blockedPath); err != nil {
		t.Fatal(err)
	}
	if got := sessionFileTestDiskCount(t, f.root); got != before.disk {
		t.Fatalf("测试清理后磁盘计数=%d, want %d", got, before.disk)
	}
}

func TestSessionFileExternalTransactionCommitKeepsMultipleFiles(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	before := sessionFileTestReadState(t, f)
	err := f.db.Transaction(func(tx *gorm.DB) error {
		for i, content := range []string{"first", "second"} {
			in := f.input(fmt.Sprintf("result-%d.txt", i), []byte(content))
			in.RunID = &f.run.ID
			if _, err := f.svc.saveArtifact(tx, f.actor, f.session.ID, in); err != nil {
				return err
			}
		}
		in := f.input("context.json", []byte(`{"committed":true}`))
		in.RunID = &f.run.ID
		return tx.Transaction(func(nested *gorm.DB) error {
			_, err := f.svc.saveContextSnapshot(nested, f.actor, f.session.ID, in)
			return err
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sessionFileTestReadState(t, f)
	if after.disk != before.disk+3 || after.metadata != before.metadata+3 || after.events != before.events+3 || after.lastSeq != before.lastSeq+3 {
		t.Fatalf("成功提交必须保留全部文件与事务数据: before=%+v after=%+v", before, after)
	}
}

func TestSessionFileContextSnapshotUsesCallerTransaction(t *testing.T) {
	f := newSessionFileTestFixture(t, false)
	content := []byte(`{"prd":{"content":"snapshot"}}`)
	in := f.input("context.json", content)
	in.RunID = &f.run.ID
	sub := f.events.Subscribe(f.session.ID, 4)
	defer f.events.Unsubscribe(sub)
	var created *store.AgentSessionFile
	err := f.db.Transaction(func(tx *gorm.DB) error {
		var err error
		created, err = f.svc.saveContextSnapshot(tx, f.actor, f.session.ID, in)
		if err != nil {
			return err
		}
		select {
		case message := <-sub.Events:
			t.Fatalf("调用方事务提交前发布了事件: %+v", message)
		default:
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Kind != "context" || created.RunID == nil || *created.RunID != f.run.ID || created.ContentType != "application/json" {
		t.Fatalf("上下文文件元数据异常: %+v", created)
	}
	sessionFileTestRequireEvent(t, f, created)
	select {
	case message := <-sub.Events:
		t.Fatalf("内部方法不应自行发布调用方事件: %+v", message)
	default:
	}
	opened, file, err := f.svc.Open(f.actor, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if opened.ID != created.ID || !bytes.Equal(got, content) {
		t.Fatalf("上下文文件读取异常: metadata=%+v content=%q", opened, got)
	}
}
