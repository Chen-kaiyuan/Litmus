package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/harness"
	"github.com/Chen-kaiyuan/Litmus/internal/mcp"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type caseDesignerFigmaStub struct {
	calls atomic.Int64
}

func (s *caseDesignerFigmaStub) Ping(context.Context) error { return nil }

func (s *caseDesignerFigmaStub) FetchSnapshot(context.Context, figma.DesignRef) (*figma.Snapshot, error) {
	s.calls.Add(1)
	return &figma.Snapshot{Content: "登录页 Figma 设计", Screenshot: []byte("\x89PNG\r\n\x1a\n"), ScreenshotMIME: "image/png"}, nil
}

type caseDesignerDynamicMock struct {
	mu    sync.Mutex
	inner *modelgateway.Mock
}

func newCaseDesignerDynamicMock(scripts []modelgateway.Script) *caseDesignerDynamicMock {
	return &caseDesignerDynamicMock{inner: modelgateway.NewMock(scripts)}
}

func (m *caseDesignerDynamicMock) SetScripts(scripts []modelgateway.Script) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inner = modelgateway.NewMock(scripts)
}

func (m *caseDesignerDynamicMock) Stream(ctx context.Context, req modelgateway.Request, emit func(modelgateway.StreamEvent) error) error {
	m.mu.Lock()
	inner := m.inner
	m.mu.Unlock()
	return inner.Stream(ctx, req, emit)
}

func (m *caseDesignerDynamicMock) Requests() []modelgateway.Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inner.Requests()
}

type caseDesignerMockResolver struct {
	factory *modelgateway.Factory
	gateway *caseDesignerDynamicMock
}

func (r caseDesignerMockResolver) ResolvePinned(snapshot modelgateway.RuntimeSnapshot) (modelgateway.ResolvedRuntime, error) {
	resolved, err := r.factory.ResolvePinned(snapshot)
	if err != nil {
		return modelgateway.ResolvedRuntime{}, err
	}
	resolved.Gateway = r.gateway
	return resolved, nil
}

type caseDesignerAPIFixture struct {
	srv        *Server
	engine     *gin.Engine
	db         *gorm.DB
	admin      *http.Cookie
	project    ProjectInfo
	module     store.Module
	model      store.AIModel
	factory    *modelgateway.Factory
	holders    *service.IntegrationHolders
	settings   *service.SettingsService
	gateway    *caseDesignerDynamicMock
	runner     *harness.Runner
	designer   *service.CaseDesignerService
	figma      *caseDesignerFigmaStub
	events     *service.AgentEventService
	actions    *service.PendingActionService
	runs       *service.AgentRunService
	files      *service.SessionFileService
	identities *service.IdentityResolver
}

func newCaseDesignerAPIFixture(t *testing.T, scripts []modelgateway.Script) *caseDesignerAPIFixture {
	t.Helper()
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)
	project := createProjectAs(t, engine, admin, "Case Designer 垂直项目")
	enabled := doJSON(t, engine, http.MethodPatch, fmt.Sprintf("/api/v1/projects/%d", project.Id), `{"case_designer_enabled":true}`, cookieHeader(admin))
	if enabled.Code != http.StatusOK {
		t.Fatalf("启用项目 Case Designer 状态=%d body=%s", enabled.Code, enabled.Body.String())
	}
	identity := &service.Identity{UserID: int64(adminUserID(t, db)), IsAdmin: true, Source: service.SourceWeb}
	module, err := service.NewModuleService(db).CreateModule(identity, int64(project.Id), "登录模块", nil)
	if err != nil {
		t.Fatal(err)
	}
	factory := modelgateway.NewFactory()
	holders := service.NewIntegrationHolders()
	holders.ModelGateway = factory
	figmaStub := &caseDesignerFigmaStub{}
	holders.Figma.Set(figmaStub)
	settings := service.NewSettingsService(db, config.SecurityConfig{EncryptionKey: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))}, config.Default(), holders)
	modelView, err := settings.CreateAIModel(identity, service.AIModelInput{
		APIFormat: "openai-chat", ModelID: "designer-v1", DisplayName: "设计模型", BaseURL: "https://models.example/v1",
		APIKey: "key-one", Enabled: true, VisionEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var model store.AIModel
	if err := db.First(&model, modelView.ID).Error; err != nil {
		t.Fatal(err)
	}
	credentialSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(model.APIKeyCiphertext)))
	if err := factory.Replace(map[int64]modelgateway.Config{model.ID: {
		APIFormat: "openai-chat", Model: "designer-v1", BaseURL: "https://models.example/v1", APIKey: "key-one", CredentialSHA256: credentialSHA,
	}}); err != nil {
		t.Fatal(err)
	}
	gateway := newCaseDesignerDynamicMock(scripts)
	projects := service.NewProjectService(db)
	modules := service.NewModuleService(db)
	cases := service.NewCaseService(db)
	knowledge := service.NewKnowledgeService(db)
	catalog := mcp.New(projects, modules, cases, service.NewPlanService(db, nil), service.NewDefectService(db, service.NewHolder(service.AIRuntime{}), nil, nil), knowledge, service.NewEnvService(db, config.SecurityConfig{}), service.NewDashboardService(db), mcp.AgentToolConfig{DB: db, Feishu: holders.FeishuFetch, Figma: holders.Figma})
	identities := service.NewIdentityResolver(db)
	events := service.NewAgentEventService(db)
	files := service.NewSessionFileService(db, t.TempDir(), events)
	actions := service.NewPendingActionService(db)
	provider := service.NewCaseDesignerContextProvider(db, holders.FeishuFetch, holders.Figma, knowledge)
	designer := service.NewCaseDesignerService(db, cases, actions, events, files, identities, provider)
	tools, err := harness.NewToolRegistryWithOptions(catalog.Definitions(), harness.ToolRegistryOptions{Identities: identities, Context: designer})
	if err != nil {
		t.Fatal(err)
	}
	runs := service.NewAgentRunService(db)
	runner, err := harness.NewRunner(harness.RunnerConfig{DB: db, Gateways: caseDesignerMockResolver{factory: factory, gateway: gateway}, Identities: identities, Tools: tools, Actions: actions, Cases: designer, Events: events, Runs: runs})
	if err != nil {
		t.Fatal(err)
	}
	auth := service.New(db)
	agentEngine := gin.New()
	srv := &Server{
		Auth: auth, Users: service.NewUserService(db), Projects: projects, Modules: modules, Cases: cases,
		Agents: service.NewAgentService(db), Sessions: service.NewAgentSessionService(db), Runs: runs, Instructions: service.NewAgentInstructionService(db),
		Actions: actions, Files: files, CaseDesigner: designer, AgentEvents: events,
	}
	RegisterHandlersWithOptions(agentEngine, srv, GinServerOptions{Middlewares: []MiddlewareFunc{MiddlewareFunc(middleware.Auth(auth))}})
	return &caseDesignerAPIFixture{srv: srv, engine: agentEngine, db: db, admin: admin, project: project, module: *module, model: model, factory: factory, holders: holders, settings: settings, gateway: gateway, runner: runner, designer: designer, figma: figmaStub, events: events, actions: actions, runs: runs, files: files, identities: identities}
}

func (f *caseDesignerAPIFixture) createAgent(t *testing.T) AgentInfo {
	t.Helper()
	body := fmt.Sprintf(`{"name":"Case Designer","description":"后端垂直切片","version":{"model_id":"%d","system_prompt":"先提交计划，再逐条建用例","tool_policies":{"list_modules":"allow","list_cases":"allow","get_case":"allow","search_knowledge":"allow","read_prd":"allow","figma_context":"allow","propose_plan":"ask","create_case":"ask"},"max_steps":12,"max_input_tokens":16000,"max_output_tokens":2048}}`, f.model.ID)
	w := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/agents", f.project.Id), body, cookieHeader(f.admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 Agent 状态=%d body=%s", w.Code, w.Body.String())
	}
	var agent AgentInfo
	if err := json.Unmarshal(w.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	return agent
}

func (f *caseDesignerAPIFixture) createSession(t *testing.T, agentID Id) AgentSessionInfo {
	t.Helper()
	design := "https://www.figma.com/design/abc123/Login?node-id=1-2"
	body := fmt.Sprintf(`{"agent_id":"%d","client_request_id":"http-session-001","prd_source":"text","prd_content":"用户输入用户名和密码登录","design_ref":%q}`, agentID, design)
	w := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/agent-sessions", f.project.Id), body, cookieHeader(f.admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 Session 状态=%d body=%s", w.Code, w.Body.String())
	}
	var session AgentSessionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	return session
}

func (f *caseDesignerAPIFixture) createRun(t *testing.T, sessionID Id, input string, dryRun bool, revision *Id) RunInfo {
	t.Helper()
	body := fmt.Sprintf(`{"client_request_id":%q,"input":%q,"dry_run":%t}`, fmt.Sprintf("http-run-%d", time.Now().UnixNano()), input, dryRun)
	if revision != nil {
		body = fmt.Sprintf(`{"client_request_id":%q,"input":%q,"dry_run":%t,"revision_of_action_id":"%d"}`, fmt.Sprintf("http-run-%d", time.Now().UnixNano()), input, dryRun, *revision)
	}
	w := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/agent-sessions/%d/runs", sessionID), body, cookieHeader(f.admin))
	if w.Code != http.StatusAccepted && w.Code != http.StatusCreated {
		t.Fatalf("创建 Run 状态=%d body=%s", w.Code, w.Body.String())
	}
	var run RunInfo
	if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *caseDesignerAPIFixture) dispatch(t *testing.T, runID Id) store.AgentRun {
	t.Helper()
	if err := f.runner.Run(context.Background(), int64(runID)); err != nil {
		t.Fatalf("dispatch Run: %v", err)
	}
	var run store.AgentRun
	if err := f.db.First(&run, int64(runID)).Error; err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *caseDesignerAPIFixture) restartedRunner(t *testing.T) *harness.Runner {
	t.Helper()
	projects := service.NewProjectService(f.db)
	catalog := mcp.New(projects, service.NewModuleService(f.db), service.NewCaseService(f.db), service.NewPlanService(f.db, nil), service.NewDefectService(f.db, service.NewHolder(service.AIRuntime{}), nil, nil), service.NewKnowledgeService(f.db), service.NewEnvService(f.db, config.SecurityConfig{}), service.NewDashboardService(f.db), mcp.AgentToolConfig{DB: f.db, Feishu: f.holders.FeishuFetch, Figma: f.holders.Figma})
	tools, err := harness.NewToolRegistryWithOptions(catalog.Definitions(), harness.ToolRegistryOptions{Identities: f.identities, Context: f.designer})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := harness.NewRunner(harness.RunnerConfig{DB: f.db, Gateways: caseDesignerMockResolver{factory: f.factory, gateway: f.gateway}, Identities: f.identities, Tools: tools, Actions: f.actions, Cases: f.designer, Events: f.events, Runs: f.runs})
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func TestCaseDesignerAgentPolicyMatrixHTTP(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	sharedAgent := f.createAgent(t)
	for _, tc := range []struct {
		name string
		pol  string
		want int
	}{
		{name: "read-only ask", pol: `{"read_prd":"ask"}`, want: http.StatusBadRequest},
		{name: "write allow", pol: `{"create_case":"allow"}`, want: http.StatusBadRequest},
		{name: "propose_plan allow", pol: `{"propose_plan":"allow"}`, want: http.StatusBadRequest},
		{name: "extra whitelist key", pol: `{"list_projects":"allow"}`, want: http.StatusBadRequest},
		{name: "extra unknown key", pol: `{"update_case":"ask"}`, want: http.StatusBadRequest},
		{name: "read-only deny", pol: `{"read_prd":"deny"}`, want: http.StatusCreated},
		{name: "write deny", pol: `{"propose_plan":"deny","create_case":"deny"}`, want: http.StatusCreated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"name":%q,"version":{"model_id":"%d","system_prompt":"设计用例","tool_policies":%s,"max_steps":8,"max_input_tokens":8000,"max_output_tokens":1024}}`, "策略测试-"+tc.name, f.model.ID, tc.pol)
			w := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/agents", f.project.Id), body, cookieHeader(f.admin))
			if w.Code != tc.want {
				t.Fatalf("CreateAgent 状态=%d, want %d body=%s", w.Code, tc.want, w.Body.String())
			}
			verBody := fmt.Sprintf(`{"model_id":"%d","system_prompt":"设计用例","tool_policies":%s,"max_steps":8,"max_input_tokens":8000,"max_output_tokens":1024}`, f.model.ID, tc.pol)
			vw := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/agents/%d/versions", sharedAgent.Id), verBody, cookieHeader(f.admin))
			if vw.Code != tc.want {
				t.Fatalf("PublishAgentVersion 状态=%d, want %d body=%s", vw.Code, tc.want, vw.Body.String())
			}
		})
	}
}

func TestCaseDesignerAgentHTTPCreatesImmutableVersion(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	agent := f.createAgent(t)
	if agent.LatestVersion != 1 || agent.LatestVersionId == 0 {
		t.Fatalf("Agent 响应异常: %+v", agent)
	}
	w := doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/agents/%d/versions", agent.Id), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("读取版本状态=%d body=%s", w.Code, w.Body.String())
	}
	if string(w.Body.Bytes()) == "agent_api_not_active" {
		t.Fatal("Task 2 的 501 过渡响应仍存在")
	}
}
