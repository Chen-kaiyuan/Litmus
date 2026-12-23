package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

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

func TestCaseDesignerContextRetryReplaysFileContent(t *testing.T) {
	fixture, session, _, run := newCaseDesignerContextFixture(t)
	root := t.TempDir()
	content := []byte("\x89PNG\r\n\x1a\n")
	provider := &caseDesignerContextStub{
		snapshot: json.RawMessage(`{"prd":{"content":"PRD"},"figma":{"content":"design"}}`),
		files:    []SessionFileInput{{FileName: "context.png", Size: int64(len(content)), Content: bytes.NewReader(content)}},
	}
	designer := NewCaseDesignerService(fixture.db, NewCaseService(fixture.db), NewPendingActionService(fixture.db), NewAgentEventService(fixture.db), NewSessionFileService(fixture.db, root), NewIdentityResolver(fixture.db), provider)
	attempts := 0
	name := fmt.Sprintf("test:context-retry-%d", store.NewID())
	if err := fixture.db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "agent_session_files" {
			attempts++
			if attempts == 1 {
				tx.Error = agentSessionSQLStateError{state: "40001"}
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fixture.db.Callback().Create().Remove(name) })

	if err := designer.EnsureContextSnapshot(context.Background(), session.ID, run.FencingToken); err != nil {
		t.Fatalf("事务重试后应重新提供完整文件内容: %v", err)
	}
	if attempts != 2 || provider.calls != 1 {
		t.Fatalf("上下文重试次数异常: attempts=%d provider=%d", attempts, provider.calls)
	}
	var stored store.AgentSessionFile
	if err := fixture.db.Where("session_id = ? AND kind = ?", session.ID, "context").First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, stored.StoragePath))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("重试落盘内容=%v, want %v", got, content)
	}
}

func TestCaseDesignerContextRejectsNilFileContent(t *testing.T) {
	fixture, session, _, run := newCaseDesignerContextFixture(t)
	provider := &caseDesignerContextStub{
		snapshot: json.RawMessage(`{"prd":{"content":"PRD"},"figma":{"content":"design"}}`),
		files:    []SessionFileInput{{FileName: "context.txt", Size: 0}},
	}
	designer := NewCaseDesignerService(fixture.db, NewCaseService(fixture.db), NewPendingActionService(fixture.db), NewAgentEventService(fixture.db), NewSessionFileService(fixture.db, t.TempDir()), NewIdentityResolver(fixture.db), provider)
	if err := designer.EnsureContextSnapshot(context.Background(), session.ID, run.FencingToken); err == nil {
		t.Fatal("nil 文件内容不得被转换为空文件后提交")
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

func TestCaseDesignerSSRFValidationRejectsPrivateAndNonHTTP(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "192.168.1.10", "fc00::1", "fdff::1", "169.254.169.254", "fe80::1", "0.0.0.0", "::", "224.0.0.1", "100.64.0.1", "100.127.255.254", "255.255.255.255"} {
		if isSafeSSRFIP(net.ParseIP(ip)) {
			t.Fatalf("危险 IP 未被拒绝: %s", ip)
		}
	}
	for _, ip := range []string{"93.184.216.34", "8.8.8.8", "2606:2800:220:1:248:1893:25c8:1946"} {
		if !isSafeSSRFIP(net.ParseIP(ip)) {
			t.Fatalf("公网 IP 被误拒绝: %s", ip)
		}
	}
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		switch host {
		case "localhost":
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		case "public.example":
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		default:
			return []net.IP{net.ParseIP(host)}, nil
		}
	}
	ctx := context.Background()
	for _, raw := range []string{
		"http://127.0.0.1/", "http://localhost/", "http://169.254.169.254/latest/meta-data",
		"http://[::1]/", "file:///etc/passwd", "https://10.0.0.1/internal",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateSSRFURLWithLookup(ctx, u, lookup); err == nil {
			t.Fatalf("SSRF 地址未拒绝: %s", raw)
		}
	}
	u, _ := url.Parse("http://public.example/prd")
	if err := validateSSRFURLWithLookup(ctx, u, lookup); err != nil {
		t.Fatalf("合法公网地址误拒: %v", err)
	}
}

func TestCaseDesignerSSRFRedirectPolicy(t *testing.T) {
	provider := NewCaseDesignerContextProvider(nil, nil, nil, nil)
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		if host == "private.internal" {
			return []net.IP{net.ParseIP("192.168.1.1")}, nil
		}
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	provider.urlLookup = lookup
	first, _ := http.NewRequest(http.MethodGet, "http://public.example/a", nil)
	via1 := []*http.Request{first}
	redirect3 := via1[:1]
	_ = redirect3
	// 第 4 次跳转（via 长度为 4）必须拒绝。
	via4 := make([]*http.Request, 4)
	for i := range via4 {
		via4[i] = first
	}
	toPublic, _ := http.NewRequest(http.MethodGet, "http://public.example/b", nil)
	if err := provider.checkRedirect(toPublic, via4); err == nil {
		t.Fatal("超过 3 次重定向未拒绝")
	}
	if err := provider.checkRedirect(toPublic, via1); err != nil {
		t.Fatalf("首次重定向被误拒: %v", err)
	}
	toPrivate, _ := http.NewRequest(http.MethodGet, "http://private.internal/b", nil)
	if err := provider.checkRedirect(toPrivate, via1); err == nil {
		t.Fatal("重定向到私网未拒绝")
	}
	toFile, _ := http.NewRequest(http.MethodGet, "file:///etc/passwd", nil)
	if err := provider.checkRedirect(toFile, via1); err == nil {
		t.Fatal("重定向到 file 协议未拒绝")
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCaseDesignerURLSnapshotInjectionTimeoutAndLimits(t *testing.T) {
	ctx := context.Background()
	actor := &Identity{UserID: 1, IsAdmin: true, Source: SourceWeb}

	t.Run("loopback httptest server", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("来自 HTTP 的 PRD 正文"))
		}))
		defer server.Close()
		provider := NewCaseDesignerContextProvider(nil, nil, nil, nil)
		provider.httpClient = server.Client()
		provider.urlSafetyCheck = func(context.Context, *url.URL) error { return nil }
		raw, _, err := provider.Snapshot(ctx, actor, CreateAgentSessionInput{PRDSource: "url", PRDRef: server.URL})
		if err != nil {
			t.Fatalf("URL PRD 读取失败: %v", err)
		}
		if !strings.Contains(string(raw), "来自 HTTP 的 PRD 正文") {
			t.Fatalf("快照未包含 URL 正文: %s", raw)
		}
	})

	t.Run("slow response timeout", func(t *testing.T) {
		provider := NewCaseDesignerContextProvider(nil, nil, nil, nil)
		provider.urlSafetyCheck = func(context.Context, *url.URL) error { return nil }
		provider.httpClient = &http.Client{
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}),
			Timeout: 50 * time.Millisecond,
		}
		start := time.Now()
		_, _, err := provider.Snapshot(ctx, actor, CreateAgentSessionInput{PRDSource: "url", PRDRef: "http://slow.example/prd"})
		if err == nil || time.Since(start) > 2*time.Second {
			t.Fatalf("慢源未及时超时: err=%v elapsed=%v", err, time.Since(start))
		}
	})

	t.Run("oversize body rejected", func(t *testing.T) {
		provider := NewCaseDesignerContextProvider(nil, nil, nil, nil)
		provider.urlSafetyCheck = func(context.Context, *url.URL) error { return nil }
		oversize := strings.Repeat("x", maxPRDContent+10)
		provider.httpClient = &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(oversize)), Header: make(http.Header)}, nil
		})}
		_, _, err := provider.Snapshot(ctx, actor, CreateAgentSessionInput{PRDSource: "url", PRDRef: "http://big.example/prd"})
		if err == nil {
			t.Fatal("超过 maxPRDContent 的正文未被拒绝")
		}
	})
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
