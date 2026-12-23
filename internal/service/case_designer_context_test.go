package service

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type caseDesignerContextStub struct {
	snapshot        json.RawMessage
	files           []SessionFileInput
	calls           int
	searchCalls     int
	searchProjectID int64
	search          string
}

func (s *caseDesignerContextStub) Snapshot(context.Context, *Identity, CreateAgentSessionInput) (json.RawMessage, []SessionFileInput, error) {
	s.calls++
	return s.snapshot, s.files, nil
}

func (s *caseDesignerContextStub) SearchKnowledge(_ context.Context, _ *Identity, projectID int64, _ string, _ string) (json.RawMessage, error) {
	s.searchCalls++
	s.searchProjectID = projectID
	return json.RawMessage(`{"items":[{"type":"case","title":"` + s.search + `"}]}`), nil
}

func newCaseDesignerContextFixture(t *testing.T) (*identityResolverFixture, *AgentSessionView, *AgentRunService, *store.AgentRun) {
	t.Helper()
	identities := newIdentityResolverFixture(t)
	actor, err := NewIdentityResolver(identities.db).Resolve(context.Background(), identities.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	project := store.Project{ID: store.NewID(), Name: "设计项目", Code: "DSN", CreatedBy: actor.UserID}
	if err := identities.db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	if err := identities.db.Model(&store.Project{}).Where("id = ?", project.ID).Update("case_designer_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	model := store.AIModel{ID: store.NewID(), APIFormat: "openai_chat", ModelID: "designer-v1", DisplayName: "设计模型", BaseURL: "https://models.example/v1", Enabled: true, VisionEnabled: true}
	if err := identities.db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	agent, err := NewAgentService(identities.db).CreateAgent(actor, AgentInput{
		ProjectID: project.ID, Name: "Case Designer", Version: validAgentVersionInput(model.ID),
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := NewAgentSessionService(identities.db).Create(actor, CreateAgentSessionInput{
		AgentID: agent.ID, ClientRequestID: "context-session-0001", PRDSource: "text", PRDContent: "原始 PRD", DesignRef: "https://www.figma.com/design/abc123/Design?node-id=1-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	runs := NewAgentRunService(identities.db)
	run, err := runs.Create(actor, CreateAgentRunInput{SessionID: session.ID, Input: "生成用例", ClientRequestID: "context-run-000001"})
	if err != nil {
		t.Fatal(err)
	}
	run, err = runs.ClaimWithCredential(session.ID, "context-test", time.Now(), time.Minute, "credential-one")
	if err != nil {
		t.Fatal(err)
	}
	return identities, session, runs, run
}

func TestCaseDesignerKnowledgeSearchConfinedToSessionProject(t *testing.T) {
	fixture, session, _, _ := newCaseDesignerContextFixture(t)
	provider := &caseDesignerContextStub{search: "当前项目结果"}
	designer := NewCaseDesignerService(fixture.db, NewCaseService(fixture.db), NewPendingActionService(fixture.db), NewAgentEventService(fixture.db), NewSessionFileService(fixture.db, t.TempDir()), NewIdentityResolver(fixture.db), provider)
	actor, err := NewIdentityResolver(fixture.db).Resolve(context.Background(), fixture.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	other := store.Project{ID: store.NewID(), Name: "其他项目", Code: "OTHER", CreatedBy: actor.UserID}
	if err := fixture.db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	provider.searchProjectID = 0
	if _, err := designer.SearchKnowledge(context.Background(), actor, session.ID, other.ID, "登录", ""); err != nil {
		t.Fatalf("跨项目参数应被覆盖为 Session 项目: %v", err)
	}
	if provider.searchProjectID != session.ProjectID {
		t.Fatalf("底层检索项目=%d, want Session 项目 %d", provider.searchProjectID, session.ProjectID)
	}
	if _, err := designer.SearchKnowledge(context.Background(), actor, session.ID, session.ProjectID, "登录", "case"); err != nil {
		t.Fatalf("当前项目检索失败: %v", err)
	}
}

func TestCaseDesignerStartupCleanupRemovesOnlyOrphanFiles(t *testing.T) {
	fixture, session, _, run := newCaseDesignerContextFixture(t)
	root := t.TempDir()
	provider := &caseDesignerContextStub{snapshot: json.RawMessage(`{"prd":{"content":"PRD"},"figma":{"content":"design"}}`), files: []SessionFileInput{{FileName: "context.png", Size: 8, Content: bytes.NewReader([]byte("\x89PNG\r\n\x1a\n"))}}}
	files := NewSessionFileService(fixture.db, root)
	designer := NewCaseDesignerService(fixture.db, NewCaseService(fixture.db), NewPendingActionService(fixture.db), NewAgentEventService(fixture.db), files, NewIdentityResolver(fixture.db), provider)
	if err := designer.EnsureContextSnapshot(context.Background(), session.ID, run.FencingToken); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(root, "context", "orphan.png")
	if err := os.MkdirAll(filepath.Dir(orphan), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphan, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := designer.CleanupOrphanedFiles(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("启动清理未删除孤儿文件: %v", err)
	}
	var persisted store.AgentSessionFile
	if err := fixture.db.Where("session_id = ?", session.ID).First(&persisted).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, persisted.StoragePath)); err != nil {
		t.Fatalf("启动清理误删有元数据文件: %v", err)
	}
}

func TestCaseDesignerContextReuseRestoresOriginalRequesterBeforeReturn(t *testing.T) {
	fixture, session, runs, run := newCaseDesignerContextFixture(t)
	provider := &caseDesignerContextStub{snapshot: json.RawMessage(`{"prd":{"content":"只读取一次"},"figma":{"content":"设计快照"}}`)}
	designer := NewCaseDesignerService(fixture.db, NewCaseService(fixture.db), NewPendingActionService(fixture.db), NewAgentEventService(fixture.db), NewSessionFileService(fixture.db, t.TempDir()), NewIdentityResolver(fixture.db), provider)
	if err := designer.EnsureContextSnapshot(context.Background(), session.ID, run.FencingToken); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := fixture.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Updates(map[string]any{"status": "succeeded", "completed_at": &now, "lease_expires_at": nil}).Error; err != nil {
		t.Fatal(err)
	}
	actor, err := NewIdentityResolver(fixture.db).Resolve(context.Background(), fixture.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	second, err := runs.Create(actor, CreateAgentRunInput{SessionID: session.ID, Input: "复用快照", ClientRequestID: "context-revoked-run"})
	if err != nil {
		t.Fatal(err)
	}
	second, err = runs.ClaimWithCredential(session.ID, "context-revoked-test", time.Now(), time.Minute, "credential-revoked")
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&store.PersonalAccessToken{}).Where("id = ?", fixture.pat.ID).Update("revoked_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	if err := designer.EnsureContextSnapshot(context.Background(), session.ID, second.FencingToken); err == nil {
		t.Fatal("原请求者 PAT 撤销后仍能复用上下文快照")
	}
	if provider.calls != 1 {
		t.Fatalf("身份恢复失败后外部读取次数=%d, want 1", provider.calls)
	}
}

func TestCaseDesignerContextSnapshotIsPersistedOnceAcrossRuns(t *testing.T) {
	fixture, session, runs, run := newCaseDesignerContextFixture(t)
	provider := &caseDesignerContextStub{
		snapshot: json.RawMessage(`{"prd":{"source":"text","ref":"","content":"PRD snapshot"},"figma":{"ref":"figma-ref","content":"design","screenshot_mime":"image/png","screenshot_sha256":"abc"}}`),
		files:    []SessionFileInput{{FileName: "context-figma.png", Size: 8, Content: bytes.NewReader([]byte("\x89PNG\r\n\x1a\n"))}},
	}
	events := NewAgentEventService(fixture.db)
	designer := NewCaseDesignerService(fixture.db, NewCaseService(fixture.db), NewPendingActionService(fixture.db), events, NewSessionFileService(fixture.db, t.TempDir(), events), NewIdentityResolver(fixture.db), provider)
	sub := events.Subscribe(session.ID, 4)
	defer events.Unsubscribe(sub)
	if err := designer.EnsureContextSnapshot(context.Background(), session.ID, run.FencingToken); err != nil {
		t.Fatalf("首次固化上下文: %v", err)
	}
	var contextFile store.AgentSessionFile
	if err := fixture.db.Where("session_id = ?", session.ID).First(&contextFile).Error; err != nil {
		t.Fatal(err)
	}
	sessionFileTestReceiveCommitted(t, sub, contextFile.ID)
	var stored store.AgentSession
	if err := fixture.db.First(&stored, session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.ContextSHA256 == "" || !strings.Contains(stored.ContextSnapshotJSON, "PRD snapshot") {
		t.Fatalf("上下文未持久化: %+v", stored)
	}
	for _, secret := range []string{"api_key", "access_token", "token", "cookie"} {
		if strings.Contains(strings.ToLower(stored.ContextSnapshotJSON), secret) {
			t.Fatalf("上下文包含敏感配置 %q", secret)
		}
	}
	now := time.Now()
	if err := fixture.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Updates(map[string]any{"status": "succeeded", "completed_at": &now, "lease_expires_at": nil}).Error; err != nil {
		t.Fatal(err)
	}
	actor, err := NewIdentityResolver(fixture.db).Resolve(context.Background(), fixture.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	second, err := runs.Create(actor, CreateAgentRunInput{SessionID: session.ID, Input: "继续生成", ClientRequestID: "context-run-000002"})
	if err != nil {
		t.Fatal(err)
	}
	second, err = runs.ClaimWithCredential(session.ID, "context-test", time.Now(), time.Minute, "credential-two")
	if err != nil {
		t.Fatal(err)
	}
	if err := designer.EnsureContextSnapshot(context.Background(), session.ID, second.FencingToken); err != nil {
		t.Fatalf("第二个 Run 复用上下文: %v", err)
	}
	if provider.calls != 1 {
		t.Fatalf("外部上下文读取次数=%d, want 1", provider.calls)
	}
	var files int64
	if err := fixture.db.Model(&store.AgentSessionFile{}).Where("session_id = ?", session.ID).Count(&files).Error; err != nil {
		t.Fatal(err)
	}
	if files != 1 {
		t.Fatalf("上下文截图数=%d, want 1", files)
	}
}
