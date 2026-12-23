package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/mcp"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type fakeIdentityResolver struct {
	mu         sync.Mutex
	identities []*service.Identity
	errs       []error
	refs       []service.PrincipalRef
}

func (r *fakeIdentityResolver) Resolve(_ context.Context, ref service.PrincipalRef) (*service.Identity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refs = append(r.refs, ref)
	index := len(r.refs) - 1
	var actor *service.Identity
	if len(r.identities) > 0 {
		if index < len(r.identities) {
			actor = r.identities[index]
		} else {
			actor = r.identities[len(r.identities)-1]
		}
	}
	var err error
	if len(r.errs) > 0 {
		if index < len(r.errs) {
			err = r.errs[index]
		} else {
			err = r.errs[len(r.errs)-1]
		}
	}
	return actor, err
}

func (r *fakeIdentityResolver) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.refs)
}

func testPrincipal() service.PrincipalRef {
	return service.PrincipalRef{UserID: 1, Source: service.SourceAPI, PATID: 11}
}

func testActor() *service.Identity {
	return &service.Identity{
		UserID: 1, Source: service.SourceAPI, PATID: 11,
		Scopes: []string{"*"}, JobRolePermissions: []string{"*"},
	}
}

func testDefinition(name, resource, action string) mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: name, Description: "测试工具 " + name, Resource: resource, Action: action,
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"project_id": map[string]any{"type": "string"}},
		},
		Run: func(_ context.Context, actor *service.Identity, args mcp.ToolArgs) (any, error) {
			if actor == nil {
				return nil, service.ErrForbidden
			}
			return map[string]any{"tool": name, "args": map[string]any(args)}, nil
		},
	}
}

func testMCPDefinitions() []mcp.ToolDefinition {
	return []mcp.ToolDefinition{
		testDefinition("read_prd", service.ResCases, service.ScopeRead),
		testDefinition("figma_context", service.ResCases, service.ScopeRead),
		testDefinition("search_knowledge", service.ResKnowledge, service.ScopeRead),
		testDefinition("list_modules", service.ResCases, service.ScopeRead),
		testDefinition("list_cases", service.ResCases, service.ScopeRead),
		testDefinition("get_case", service.ResCases, service.ScopeRead),
		testDefinition("propose_plan", service.ResCases, service.ScopeWrite),
		testDefinition("create_case", service.ResCases, service.ScopeWrite),
		// MCP 中存在的其他工具不得因传入完整目录而暴露给 Agent。
		testDefinition("list_envs", service.ResEnvs, service.ScopeRead),
		testDefinition("create_defect", service.ResDefects, service.ScopeWrite),
	}
}

func newTestRegistry(t *testing.T, resolver IdentityResolver) *ToolRegistry {
	t.Helper()
	registry, err := NewToolRegistry(testMCPDefinitions())
	if err != nil {
		t.Fatalf("NewToolRegistry() error = %v", err)
	}
	registry.identities = resolver
	return registry
}

func executeTestTool(registry *ToolRegistry, name string, dryRun bool, args string) (modelgateway.ToolResult, error) {
	return registry.Execute(context.Background(), CallContext{
		Principal: testPrincipal(), SessionID: 21, RunID: 31, DryRun: dryRun,
	}, modelgateway.ToolCall{ID: "call-1", Name: name, Arguments: json.RawMessage(args)})
}

func TestToolRegistryDefaultsAndWhitelist(t *testing.T) {
	registry := newTestRegistry(t, &fakeIdentityResolver{identities: []*service.Identity{testActor()}})
	wantNames := []string{
		"create_case", "figma_context", "get_case", "list_cases",
		"list_modules", "propose_plan", "read_prd", "search_knowledge",
	}
	specs := registry.Specs()
	gotNames := make([]string, 0, len(specs))
	for _, spec := range specs {
		gotNames = append(gotNames, spec.Name)
		if spec.Description == "" || !json.Valid(spec.InputSchema) {
			t.Fatalf("工具 Spec 非法: %+v", spec)
		}
	}
	sort.Strings(gotNames)
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("Agent 工具白名单 = %v, want %v", gotNames, wantNames)
	}
	for _, name := range []string{"list_cases", "read_prd", "figma_context", "search_knowledge", "list_modules", "get_case"} {
		if got := registry.Policy(name); got != service.PolicyAllow {
			t.Errorf("Policy(%q) = %q, want allow", name, got)
		}
	}
	for _, name := range []string{"propose_plan", "create_case"} {
		if got := registry.Policy(name); got != service.PolicyAsk {
			t.Errorf("Policy(%q) = %q, want ask", name, got)
		}
	}
	for _, name := range []string{"create_env_var", "create_defect", "list_envs", "unknown"} {
		if got := registry.Policy(name); got != service.PolicyDeny {
			t.Errorf("Policy(%q) = %q, want deny", name, got)
		}
	}
}

func TestToolRegistryDryRunSimulatesCreateCase(t *testing.T) {
	resolver := &fakeIdentityResolver{identities: []*service.Identity{testActor()}}
	registry := newTestRegistry(t, resolver)
	result, err := executeTestTool(registry, "create_case", true, `{"project_id":"41","title":"dry run"}`)
	if err != nil {
		t.Fatalf("dry-run create_case error = %v", err)
	}
	if !result.Simulated || result.IsError || result.ToolCallID != "call-1" || result.Content == "" {
		t.Fatalf("dry-run result = %+v", result)
	}
	if resolver.calls() != 1 {
		t.Fatalf("Resolve 调用次数 = %d, want 1", resolver.calls())
	}
}

func TestToolRegistryRejectsInvalidPrincipalAndNilActor(t *testing.T) {
	invalid := []service.PrincipalRef{
		{},
		{UserID: 1, Source: service.SourceAPI},
		{UserID: 1, Source: service.SourceWeb},
		{UserID: 0, Source: service.SourceAPI, PATID: 11},
		{UserID: 1, Source: "unknown", PATID: 11},
	}
	for _, ref := range invalid {
		resolver := &fakeIdentityResolver{identities: []*service.Identity{testActor()}}
		registry := newTestRegistry(t, resolver)
		result, err := registry.Execute(context.Background(), CallContext{Principal: ref}, modelgateway.ToolCall{
			ID: "call-invalid", Name: "list_cases", Arguments: json.RawMessage(`{}`),
		})
		if !errors.Is(err, service.ErrUnauthenticated) || !result.IsError {
			t.Errorf("Principal %+v: result=%+v err=%v, want ErrUnauthenticated", ref, result, err)
		}
		if resolver.calls() != 0 {
			t.Errorf("非法 Principal %+v 不应调用 Resolve", ref)
		}
	}

	resolver := &fakeIdentityResolver{identities: []*service.Identity{nil}}
	registry := newTestRegistry(t, resolver)
	result, err := executeTestTool(registry, "list_cases", false, `{}`)
	if !errors.Is(err, service.ErrUnauthenticated) || !result.IsError {
		t.Fatalf("nil Actor result=%+v err=%v, want ErrUnauthenticated", result, err)
	}
}

func TestToolRegistryResolvesCurrentIdentityForEveryExecution(t *testing.T) {
	first := testActor()
	first.Scopes = []string{service.ResCases + ":" + service.ScopeRead}
	second := testActor()
	second.Scopes = []string{service.ResCases + ":" + service.ScopeWrite}
	resolver := &fakeIdentityResolver{identities: []*service.Identity{first, second}}
	registry := newTestRegistry(t, resolver)

	if result, err := executeTestTool(registry, "list_cases", false, `{}`); err != nil || result.IsError {
		t.Fatalf("首次读取应成功: result=%+v err=%v", result, err)
	}
	result, err := executeTestTool(registry, "list_cases", false, `{}`)
	if !errors.Is(err, service.ErrForbidden) || !result.IsError {
		t.Fatalf("收窄后的旧 scopes 不得复用: result=%+v err=%v", result, err)
	}
	if resolver.calls() != 2 {
		t.Fatalf("Resolve 调用次数 = %d, want 2", resolver.calls())
	}
}

func TestToolRegistryRequiresResourceScopeAndCurrentIdentityPermission(t *testing.T) {
	t.Run("knowledge read scope missing", func(t *testing.T) {
		actor := testActor()
		actor.Scopes = []string{service.ResCases + ":" + service.ScopeRead}
		registry := newTestRegistry(t, &fakeIdentityResolver{identities: []*service.Identity{actor}})
		result, err := executeTestTool(registry, "search_knowledge", false, `{}`)
		if !errors.Is(err, service.ErrForbidden) || !result.IsError {
			t.Fatalf("result=%+v err=%v, want ErrForbidden", result, err)
		}
	})

	t.Run("identity permission narrowed", func(t *testing.T) {
		actor := testActor()
		actor.JobRolePermissions = []string{service.ResCases + ":" + service.ScopeWrite}
		registry := newTestRegistry(t, &fakeIdentityResolver{identities: []*service.Identity{actor}})
		result, err := executeTestTool(registry, "list_cases", false, `{}`)
		if !errors.Is(err, service.ErrIdentityForbidden) || !result.IsError {
			t.Fatalf("result=%+v err=%v, want ErrIdentityForbidden", result, err)
		}
	})
}

func TestToolRegistryPolicyDenyAndAsk(t *testing.T) {
	registry := newTestRegistry(t, &fakeIdentityResolver{identities: []*service.Identity{testActor()}})
	registry.policies["list_cases"] = service.PolicyDeny
	result, err := executeTestTool(registry, "list_cases", false, `{}`)
	if !errors.Is(err, service.ErrForbidden) || !result.IsError {
		t.Fatalf("deny result=%+v err=%v", result, err)
	}

	registry.policies["list_cases"] = service.PolicyAsk
	result, err = executeTestTool(registry, "list_cases", false, `{}`)
	if err == nil || !result.IsError {
		t.Fatalf("只读工具设为 ask 后不应直接执行: result=%+v err=%v", result, err)
	}

	registry.policies["list_cases"] = service.PolicyAllow
	result, err = executeTestTool(registry, "create_case", false, `{"project_id":"41"}`)
	if err == nil || !result.IsError || result.Simulated {
		t.Fatalf("ask 非 dry-run 不应直接执行: result=%+v err=%v", result, err)
	}
}

func TestToolRegistryReadAskAlwaysRequiresApproval(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		t.Run(fmt.Sprintf("dry_run_%t", dryRun), func(t *testing.T) {
			registry := newTestRegistry(t, &fakeIdentityResolver{identities: []*service.Identity{testActor()}})
			calls := 0
			for _, name := range []string{"read_prd", "figma_context", "list_cases"} {
				definition := registry.definitions[name]
				definition.Run = func(ctx context.Context, id *service.Identity, args mcp.ToolArgs) (any, error) {
					calls++
					return map[string]any{"unexpected": true}, nil
				}
				registry.definitions[name] = definition
				registry.policies[name] = service.PolicyAsk
				result, err := executeTestTool(registry, name, dryRun, `{}`)
				if !errors.Is(err, errToolApprovalRequired) || !result.IsError {
					t.Errorf("%s result=%+v err=%v, want approval rejection", name, result, err)
				}
			}
			if calls != 0 {
				t.Fatalf("ask 拒绝时 Run 被调用 %d 次", calls)
			}
		})
	}
}

func TestToolRegistryRejectsUnknownToolAndInvalidArguments(t *testing.T) {
	registry := newTestRegistry(t, &fakeIdentityResolver{identities: []*service.Identity{testActor()}})
	for _, tc := range []struct {
		name string
		tool string
		args string
	}{
		{name: "unknown tool", tool: "create_env_var", args: `{}`},
		{name: "non object", tool: "list_cases", args: `[]`},
		{name: "trailing data", tool: "list_cases", args: `{} {}`},
		{name: "schema mismatch", tool: "list_cases", args: `{"project_id":41}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := executeTestTool(registry, tc.tool, false, tc.args)
			if err == nil || !result.IsError {
				t.Fatalf("result=%+v err=%v, want rejection", result, err)
			}
		})
	}
}

func TestToolCanonicalArgumentsDigestTracksContent(t *testing.T) {
	canonical, digest, err := CanonicalArguments(json.RawMessage(`{"b":2,"a":1.2300}`))
	if err != nil {
		t.Fatal(err)
	}
	reordered, reorderedDigest, err := CanonicalArguments(json.RawMessage(`{"a":1.2300,"b":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(canonical) != string(reordered) || digest != reorderedDigest {
		t.Fatalf("相同参数摘要不稳定: %s/%s vs %s/%s", canonical, digest, reordered, reorderedDigest)
	}
	_, changedDigest, err := CanonicalArguments(json.RawMessage(`{"a":1.2301,"b":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if changedDigest == digest {
		t.Fatal("参数变化后摘要不得保持不变")
	}
	for _, raw := range []string{`[]`, `null`, `{} {}`, `{"a":`} {
		if _, _, err := CanonicalArguments(json.RawMessage(raw)); !errors.Is(err, service.ErrInvalidArgument) {
			t.Errorf("CanonicalArguments(%q) err=%v, want ErrInvalidArgument", raw, err)
		}
	}
}

func TestToolRegistryRejectsMalformedCatalogEntry(t *testing.T) {
	definitions := testMCPDefinitions()
	for i := range definitions {
		if definitions[i].Name == "list_cases" {
			definitions[i].Run = nil
		}
	}
	if _, err := NewToolRegistry(definitions); err == nil {
		t.Fatal("白名单工具缺少 Run 时注册应失败")
	}

	definitions = testMCPDefinitions()
	for i := range definitions {
		if definitions[i].Name == "list_cases" {
			definitions[i].InputSchema = map[string]any{"type": "not-a-json-schema-type"}
		}
	}
	if _, err := NewToolRegistry(definitions); err == nil {
		t.Fatal("白名单工具 Schema 非法时注册应失败")
	}
}

func TestToolRegistryRejectsUnknownCatalogEntry(t *testing.T) {
	definitions := append(testMCPDefinitions(), testDefinition("unknown_catalog_tool", service.ResCases, service.ScopeRead))
	if _, err := NewToolRegistry(definitions); err == nil {
		t.Fatal("未知 MCP 目录项必须导致注册失败")
	}
}

func TestToolRegistryResolverErrorIsNotIgnored(t *testing.T) {
	resolveErr := fmt.Errorf("%w: PAT 已撤销", service.ErrUnauthenticated)
	registry := newTestRegistry(t, &fakeIdentityResolver{errs: []error{resolveErr}})
	result, err := executeTestTool(registry, "list_cases", false, `{}`)
	if !errors.Is(err, service.ErrUnauthenticated) || !result.IsError {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

type toolIntegrationFixture struct {
	db           *gorm.DB
	registry     *ToolRegistry
	auth         *service.AuthService
	user         *store.User
	pat          *store.PersonalAccessToken
	sessionID    string
	project      *store.Project
	module       *store.Module
	caseRow      *store.TestCase
	other        *store.Project
	otherMod     *store.Module
	agentSession *store.AgentSession
}

func newToolIntegrationFixture(t *testing.T) *toolIntegrationFixture {
	t.Helper()
	db, err := store.Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "tools.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		if sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureKnowledgeFTS(db); err != nil {
		t.Fatal(err)
	}
	if err := service.EnsureAdmin(db, "tool-admin", "pass"); err != nil {
		t.Fatal(err)
	}
	var admin store.User
	if err := db.Where("is_admin = true").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	adminActor := &service.Identity{UserID: admin.ID, IsAdmin: true}
	role := &store.JobRole{Name: "tool-role", Permissions: store.PermList{"*"}}
	if err := db.Create(role).Error; err != nil {
		t.Fatal(err)
	}
	user, err := service.NewUserService(db).CreateUser(adminActor, "tool-user", "password", "Tool User", &role.Name)
	if err != nil {
		t.Fatal(err)
	}
	projects := service.NewProjectService(db)
	project, err := projects.CreateProject(adminActor, "工具项目 A", "", "TOOLA")
	if err != nil {
		t.Fatal(err)
	}
	other, err := projects.CreateProject(adminActor, "工具项目 B", "", "TOOLB")
	if err != nil {
		t.Fatal(err)
	}
	actor := &service.Identity{UserID: user.ID, Source: service.SourceWeb, Scopes: []string{"*"}, JobRolePermissions: []string{"*"}}
	module, err := service.NewModuleService(db).CreateModule(actor, project.ID, "模块 A", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherMod, err := service.NewModuleService(db).CreateModule(actor, other.ID, "模块 B", nil)
	if err != nil {
		t.Fatal(err)
	}
	caseRow, err := service.NewCaseService(db).CreateCase(actor, project.ID, service.CaseInput{
		ModuleID: module.ID, Title: "已有用例", Priority: "P1",
		Steps: []store.CaseStep{{Step: "操作", Expected: "结果"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.NewKnowledgeService(db).CreateKnowledgeDoc(actor, project.ID, service.DocInput{
		Title: "检索文档", ContentMd: "Litmus Harness 唯一检索关键词",
	}); err != nil {
		t.Fatal(err)
	}

	auth := service.New(db)
	pat, _, err := auth.CreatePAT(user.ID, "agent", []string{"cases:read", "cases:write", "knowledge:read", "projects:read"})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := "tool-session"
	if err := db.Create(&store.Session{ID: sessionID, UserID: user.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}

	server := mcp.New(
		projects, service.NewModuleService(db), service.NewCaseService(db),
		service.NewPlanService(db, service.NewNotifyService(db, nil)),
		service.NewDefectService(db, nil, nil, nil), service.NewKnowledgeService(db),
		service.NewEnvService(db, config.SecurityConfig{}), service.NewDashboardService(db), mcp.AgentToolConfig{DB: db},
	)
	registry, err := NewToolRegistry(server.Definitions())
	if err != nil {
		t.Fatal(err)
	}
	registry.identities = service.NewIdentityResolver(db)
	fixture := &toolIntegrationFixture{
		db: db, registry: registry, auth: auth, user: user, pat: pat, sessionID: sessionID,
		project: project, module: module, caseRow: caseRow, other: other, otherMod: otherMod,
	}
	fixture.agentSession = fixture.newAgentSession(t,
		`{"project_id":"`+fmt.Sprint(project.ID)+`","prd_source":"text","prd_content":"PRD"}`, `{}`)
	return fixture
}

func (f *toolIntegrationFixture) principal() service.PrincipalRef {
	return service.PrincipalRef{UserID: f.user.ID, Source: service.SourceAPI, PATID: f.pat.ID}
}

func (f *toolIntegrationFixture) execute(name, args string, dryRun bool) (ToolResult, error) {
	return f.registry.Execute(context.Background(), CallContext{
		Principal: f.principal(), SessionID: f.agentSession.ID, DryRun: dryRun,
	}, modelgateway.ToolCall{
		ID: "integration-call", Name: name, Arguments: json.RawMessage(args),
	})
}

func TestToolRegistryCreateCaseDryRunNeverAttemptsWrites(t *testing.T) {
	f := newToolIntegrationFixture(t)
	for _, statement := range []string{
		`CREATE TRIGGER tool_test_reject_case_insert BEFORE INSERT ON test_cases BEGIN SELECT RAISE(FAIL, 'dry-run attempted test_cases INSERT'); END`,
		`CREATE TRIGGER tool_test_reject_version_insert BEFORE INSERT ON test_case_versions BEGIN SELECT RAISE(FAIL, 'dry-run attempted test_case_versions INSERT'); END`,
	} {
		if err := f.db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	session := f.newAgentSession(t,
		`{"project_id":"`+fmt.Sprint(f.project.ID)+`","prd_source":"text","prd_content":"PRD"}`, `{}`)
	args := fmt.Sprintf(`{"project_id":"%d","module_id":"%d","title":"纯模拟","priority":"P1","steps":[{"step":"操作","expected":"结果"}]}`, f.project.ID, f.module.ID)
	result, err := f.registry.Execute(context.Background(), CallContext{
		Principal: f.principal(), SessionID: session.ID, DryRun: true,
	}, modelgateway.ToolCall{ID: "no-write", Name: "create_case", Arguments: json.RawMessage(args)})
	if err != nil || result.IsError || !result.Simulated {
		t.Fatalf("dry-run 不得进入 INSERT 路径: result=%+v err=%v", result, err)
	}
}

func TestToolRegistryCreateCaseDryRunValidatesAndNumbersSteps(t *testing.T) {
	f := newToolIntegrationFixture(t)
	valid := map[string]any{
		"project_id": fmt.Sprint(f.project.ID), "module_id": fmt.Sprint(f.module.ID),
		"title": "有效标题", "priority": "P1",
		"steps": []map[string]any{{"step": "第一步", "expected": "结果一"}, {"step": "第二步", "expected": "结果二"}},
	}
	invalidCases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "empty title", mutate: func(args map[string]any) { args["title"] = "" }},
		{name: "title over 256", mutate: func(args map[string]any) { args["title"] = strings.Repeat("题", 257) }},
		{name: "invalid priority", mutate: func(args map[string]any) { args["priority"] = "P4" }},
		{name: "empty step", mutate: func(args map[string]any) {
			args["steps"] = []map[string]any{{"step": "", "expected": "结果"}}
		}},
		{name: "empty expected", mutate: func(args map[string]any) {
			args["steps"] = []map[string]any{{"step": "操作", "expected": ""}}
		}},
		{name: "step text over 2048", mutate: func(args map[string]any) {
			args["steps"] = []map[string]any{{"step": strings.Repeat("步", 2049), "expected": "结果"}}
		}},
		{name: "too many steps", mutate: func(args map[string]any) {
			steps := make([]map[string]any, 101)
			for index := range steps {
				steps[index] = map[string]any{"step": "操作", "expected": "结果"}
			}
			args["steps"] = steps
		}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			arguments := make(map[string]any, len(valid))
			for key, value := range valid {
				arguments[key] = value
			}
			tc.mutate(arguments)
			raw, err := json.Marshal(arguments)
			if err != nil {
				t.Fatal(err)
			}
			result, err := f.execute("create_case", string(raw), true)
			if !errors.Is(err, service.ErrInvalidArgument) || !result.IsError || result.Simulated {
				t.Fatalf("result=%+v err=%v, want schema rejection", result, err)
			}
		})
	}

	raw, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.execute("create_case", string(raw), true)
	if err != nil || result.IsError || !result.Simulated {
		t.Fatalf("有效 dry-run result=%+v err=%v", result, err)
	}
	var preview struct {
		Case struct {
			Steps []struct {
				No       int    `json:"no"`
				Step     string `json:"step"`
				Expected string `json:"expected"`
			} `json:"steps"`
		} `json:"case"`
	}
	if err := json.Unmarshal([]byte(result.Content), &preview); err != nil {
		t.Fatal(err)
	}
	if len(preview.Case.Steps) != 2 || preview.Case.Steps[0].No != 1 || preview.Case.Steps[1].No != 2 ||
		preview.Case.Steps[0].Step != "第一步" || preview.Case.Steps[1].Expected != "结果二" {
		t.Fatalf("步骤预览未按数组顺序编号: %+v", preview.Case.Steps)
	}
}

func TestToolRegistryRealServicesDryRunDoesNotWriteAndChecksProject(t *testing.T) {
	f := newToolIntegrationFixture(t)
	var before int64
	if err := f.db.Model(&store.TestCase{}).Where("project_id = ?", f.project.ID).Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	args := fmt.Sprintf(`{"project_id":"%d","module_id":"%d","title":"dry-run 不应落库","priority":"P1","steps":[{"step":"操作","expected":"结果"}]}`, f.project.ID, f.module.ID)
	result, err := f.execute("create_case", args, true)
	if err != nil || !result.Simulated || result.IsError {
		t.Fatalf("dry-run result=%+v err=%v", result, err)
	}
	var after int64
	if err := f.db.Model(&store.TestCase{}).Where("project_id = ?", f.project.ID).Count(&after).Error; err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("dry-run 写入用例: before=%d after=%d", before, after)
	}

	missingProject := fmt.Sprintf(`{"project_id":"%d","module_id":"%d","title":"missing","priority":"P1","steps":[{"step":"操作","expected":"结果"}]}`, store.NewID(), f.module.ID)
	if result, err := f.execute("create_case", missingProject, true); !errors.Is(err, service.ErrNotFound) || !result.IsError {
		t.Fatalf("不存在项目 result=%+v err=%v", result, err)
	}
	crossProject := fmt.Sprintf(`{"project_id":"%d","module_id":"%d","title":"cross","priority":"P1","steps":[{"step":"操作","expected":"结果"}]}`, f.project.ID, f.otherMod.ID)
	if result, err := f.execute("create_case", crossProject, true); !errors.Is(err, service.ErrNotFound) || !result.IsError {
		t.Fatalf("跨项目模块 result=%+v err=%v", result, err)
	}
	if result, err := f.execute("list_cases", fmt.Sprintf(`{"project_id":"%d"}`, store.NewID()), false); !errors.Is(err, service.ErrNotFound) || !result.IsError {
		t.Fatalf("读取不存在项目 result=%+v err=%v", result, err)
	}
}

func TestToolRegistryRealResolverRejectsRevokedExpiredAndDeletedPrincipals(t *testing.T) {
	t.Run("PAT revoked", func(t *testing.T) {
		f := newToolIntegrationFixture(t)
		if err := f.auth.RevokePAT(f.user.ID, f.pat.ID); err != nil {
			t.Fatal(err)
		}
		if result, err := f.execute("list_cases", fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID), false); !errors.Is(err, service.ErrUnauthenticated) || !result.IsError {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})
	t.Run("web session revoked", func(t *testing.T) {
		f := newToolIntegrationFixture(t)
		if err := f.db.Delete(&store.Session{}, "id = ?", f.sessionID).Error; err != nil {
			t.Fatal(err)
		}
		result, err := f.registry.Execute(context.Background(), CallContext{Principal: service.PrincipalRef{
			UserID: f.user.ID, Source: service.SourceWeb, SessionID: f.sessionID,
		}}, modelgateway.ToolCall{ID: "web", Name: "list_cases", Arguments: json.RawMessage(fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID))})
		if !errors.Is(err, service.ErrUnauthenticated) || !result.IsError {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})
	t.Run("web session expired", func(t *testing.T) {
		f := newToolIntegrationFixture(t)
		if err := f.db.Model(&store.Session{}).Where("id = ?", f.sessionID).Update("expires_at", time.Now().Add(-time.Minute)).Error; err != nil {
			t.Fatal(err)
		}
		result, err := f.registry.Execute(context.Background(), CallContext{Principal: service.PrincipalRef{
			UserID: f.user.ID, Source: service.SourceWeb, SessionID: f.sessionID,
		}}, modelgateway.ToolCall{ID: "web", Name: "list_cases", Arguments: json.RawMessage(fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID))})
		if !errors.Is(err, service.ErrUnauthenticated) || !result.IsError {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})
	t.Run("user deleted", func(t *testing.T) {
		f := newToolIntegrationFixture(t)
		var admin store.User
		if err := f.db.Where("is_admin = true").First(&admin).Error; err != nil {
			t.Fatal(err)
		}
		deleted, err := service.NewUserService(f.db).CreateUser(&service.Identity{UserID: admin.ID, IsAdmin: true},
			"deleted-user", "password", "Deleted User", nil)
		if err != nil {
			t.Fatal(err)
		}
		pat, _, err := f.auth.CreatePAT(deleted.ID, "deleted", []string{"cases:read"})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.db.Delete(&store.PersonalAccessToken{}, "id = ?", pat.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Delete(&store.User{}, "id = ?", deleted.ID).Error; err != nil {
			t.Fatal(err)
		}
		result, err := f.registry.Execute(context.Background(), CallContext{Principal: service.PrincipalRef{
			UserID: deleted.ID, Source: service.SourceAPI, PATID: pat.ID,
		}}, modelgateway.ToolCall{ID: "deleted", Name: "list_cases", Arguments: json.RawMessage(fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID))})
		if !errors.Is(err, service.ErrUnauthenticated) || !result.IsError {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	})
}

func TestToolRegistryRealResolverReloadsScopesAndIdentityPermissions(t *testing.T) {
	t.Run("PAT scope narrowed", func(t *testing.T) {
		f := newToolIntegrationFixture(t)
		args := fmt.Sprintf(`{"project_id":"%d","q":"唯一检索关键词","type":"doc"}`, f.project.ID)
		if result, err := f.execute("search_knowledge", args, false); err != nil || result.IsError {
			t.Fatalf("首次知识检索失败: result=%+v err=%v", result, err)
		}
		if err := f.db.Model(&store.PersonalAccessToken{}).Where("id = ?", f.pat.ID).
			Update("scopes", store.ScopeList{"cases:read", "cases:write"}).Error; err != nil {
			t.Fatal(err)
		}
		if result, err := f.execute("search_knowledge", args, false); !errors.Is(err, service.ErrForbidden) || !result.IsError {
			t.Fatalf("旧 knowledge scope 被复用: result=%+v err=%v", result, err)
		}
	})
	t.Run("job role permission narrowed", func(t *testing.T) {
		f := newToolIntegrationFixture(t)
		args := fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID)
		if result, err := f.execute("list_cases", args, false); err != nil || result.IsError {
			t.Fatalf("首次读取失败: result=%+v err=%v", result, err)
		}
		if err := f.db.Model(&store.JobRole{}).Where("name = ?", *f.user.JobRole).
			Update("permissions", store.PermList{"cases:write"}).Error; err != nil {
			t.Fatal(err)
		}
		if result, err := f.execute("list_cases", args, false); !errors.Is(err, service.ErrIdentityForbidden) || !result.IsError {
			t.Fatalf("旧身份权限被复用: result=%+v err=%v", result, err)
		}
	})
}

func (f *toolIntegrationFixture) newAgentSession(t *testing.T, input, snapshot string) *store.AgentSession {
	t.Helper()
	model := &store.AIModel{DisplayName: "测试模型", APIFormat: "openai-compatible", ModelID: "mock", Enabled: true}
	if err := f.db.Create(model).Error; err != nil {
		t.Fatal(err)
	}
	agent := &store.Agent{ProjectID: f.project.ID, Kind: "case_designer", Name: fmt.Sprintf("设计器-%d", model.ID), LatestVersion: 1, CreatedBy: f.user.ID}
	if err := f.db.Create(agent).Error; err != nil {
		t.Fatal(err)
	}
	modelSnapshot, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	version := &store.AgentVersion{
		AgentID: agent.ID, Version: 1, SystemPrompt: "测试", ModelID: model.ID,
		ModelSnapshot: string(modelSnapshot), ToolPolicies: `{}`, MaxSteps: 4,
		MaxInputTokens: 1000, MaxOutputTokens: 1000, ApprovalTimeoutSeconds: 900, CreatedBy: f.user.ID,
	}
	if err := f.db.Create(version).Error; err != nil {
		t.Fatal(err)
	}
	session := &store.AgentSession{
		ProjectID: f.project.ID, AgentID: agent.ID, AgentVersionID: version.ID,
		InputJSON: input, ContextSnapshotJSON: snapshot, Status: "running", CreatedBy: f.user.ID,
		ClientRequestID: fmt.Sprintf("tool-session-%d", model.ID),
	}
	if err := f.db.Create(session).Error; err != nil {
		t.Fatal(err)
	}
	return session
}

func TestToolRegistryRealPRDAndFigmaContextAdapters(t *testing.T) {
	f := newToolIntegrationFixture(t)
	session := f.newAgentSession(t,
		`{"project_id":"`+fmt.Sprint(f.project.ID)+`","prd_source":"text","prd_content":"登录 PRD 正文"}`,
		`{"figma":{"ref":"figma-design","content":"登录按钮设计快照"}}`,
	)
	for _, tc := range []struct {
		tool    string
		content string
	}{
		{tool: "read_prd", content: "登录 PRD 正文"},
		{tool: "figma_context", content: "登录按钮设计快照"},
	} {
		result, err := f.registry.Execute(context.Background(), CallContext{
			Principal: f.principal(), SessionID: session.ID,
		}, modelgateway.ToolCall{ID: "context-" + tc.tool, Name: tc.tool, Arguments: json.RawMessage(`{}`)})
		if err != nil || result.IsError || !strings.Contains(result.Content, tc.content) {
			t.Errorf("%s result=%+v err=%v", tc.tool, result, err)
		}
	}
}

type toolRoundTripFunc func(*http.Request) (*http.Response, error)

func (f toolRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestToolRegistryURLPRDRequiresPersistedSnapshotWithoutNetwork(t *testing.T) {
	f := newToolIntegrationFixture(t)
	var requests atomic.Int32
	previousTransport := http.DefaultTransport
	http.DefaultTransport = toolRoundTripFunc(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, errors.New("测试禁止 URL PRD 网络请求")
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })

	for _, tc := range []struct {
		name     string
		snapshot string
		wantData bool
	}{
		{name: "persisted snapshot", snapshot: `{"prd":{"source":"url","ref":"http://192.0.2.1/prd","content":"已持久化的 URL PRD"}}`, wantData: true},
		{name: "missing snapshot", snapshot: `{}`, wantData: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := f.newAgentSession(t,
				`{"project_id":"`+fmt.Sprint(f.project.ID)+`","prd_source":"url","prd_ref":"http://192.0.2.1/prd"}`, tc.snapshot)
			result, err := f.registry.Execute(context.Background(), CallContext{
				Principal: f.principal(), SessionID: session.ID,
			}, modelgateway.ToolCall{ID: "url-prd", Name: "read_prd", Arguments: json.RawMessage(`{}`)})
			if tc.wantData {
				if err != nil || result.IsError || !strings.Contains(result.Content, "已持久化的 URL PRD") {
					t.Fatalf("result=%+v err=%v", result, err)
				}
			} else {
				if !errors.Is(err, service.ErrInvalidArgument) || !result.IsError ||
					!strings.Contains(result.Content, "URL PRD 缺少持久快照") {
					t.Fatalf("result=%+v err=%v, want explicit missing snapshot error", result, err)
				}
			}
		})
	}
	if requests.Load() != 0 {
		t.Fatalf("URL read_prd 发起了 %d 次网络请求", requests.Load())
	}
}

func TestToolRegistryProposePlanDryRunUsesSessionProject(t *testing.T) {
	f := newToolIntegrationFixture(t)
	session := f.newAgentSession(t,
		`{"project_id":"`+fmt.Sprint(f.project.ID)+`","prd_source":"text","prd_content":"PRD"}`, `{}`)
	arguments := json.RawMessage(fmt.Sprintf(`{"project_id":"%d","modules":[{"name":"登录","cases":[{"title":"成功登录"}]}]}`, f.project.ID))
	result, err := f.registry.Execute(context.Background(), CallContext{
		Principal: f.principal(), SessionID: session.ID, DryRun: true,
	}, modelgateway.ToolCall{ID: "propose", Name: "propose_plan", Arguments: arguments})
	if err != nil || !result.Simulated || result.IsError || !strings.Contains(result.Content, "成功登录") {
		t.Fatalf("propose_plan result=%+v err=%v", result, err)
	}
	crossProject := json.RawMessage(fmt.Sprintf(`{"project_id":"%d","modules":[]}`, f.other.ID))
	if result, err := f.registry.Execute(context.Background(), CallContext{
		Principal: f.principal(), SessionID: session.ID, DryRun: true,
	}, modelgateway.ToolCall{ID: "cross", Name: "propose_plan", Arguments: crossProject}); err == nil || !result.IsError {
		t.Fatalf("跨项目 propose_plan 应拒绝: result=%+v err=%v", result, err)
	}
}

func TestToolRegistryRealServicesAcceptNumericPagination(t *testing.T) {
	f := newToolIntegrationFixture(t)
	args := fmt.Sprintf(`{"project_id":"%d","limit":1,"offset":0}`, f.project.ID)
	result, err := f.execute("list_cases", args, false)
	if err != nil || result.IsError || !strings.Contains(result.Content, "已有用例") {
		t.Fatalf("数字分页参数 result=%+v err=%v", result, err)
	}
}

func TestToolRegistrySessionRequiredForProjectBoundTools(t *testing.T) {
	f := newToolIntegrationFixture(t)
	for _, tc := range []struct {
		name string
		tool string
		args string
	}{
		{
			name: "current project still requires session",
			tool: "list_modules",
			args: fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID),
		},
		{
			name: "other project cannot bypass session binding",
			tool: "list_cases",
			args: fmt.Sprintf(`{"project_id":"%d"}`, f.other.ID),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := f.registry.Execute(context.Background(), CallContext{
				Principal: f.principal(), SessionID: 0,
			}, modelgateway.ToolCall{ID: "missing-session", Name: tc.tool, Arguments: json.RawMessage(tc.args)})
			if !errors.Is(err, service.ErrInvalidArgument) || !result.IsError {
				t.Fatalf("result=%+v err=%v, want ErrInvalidArgument", result, err)
			}
		})
	}
}

type publicContextToolsStub struct{}

func (publicContextToolsStub) ReadPRD(context.Context, *service.Identity, int64) (any, error) {
	return map[string]any{"content": "persisted-prd"}, nil
}
func (publicContextToolsStub) ReadFigmaContext(context.Context, *service.Identity, int64) (any, error) {
	return map[string]any{"content": "persisted-figma"}, nil
}
func (publicContextToolsStub) SearchKnowledge(context.Context, *service.Identity, int64, int64, string, string) (json.RawMessage, error) {
	return json.RawMessage(`{"items":[{"type":"case","title":"knowledge-hit"}]}`), nil
}

func TestToolRegistryPublicOptionsUsePersistedContextTools(t *testing.T) {
	registry, err := NewToolRegistryWithOptions(testMCPDefinitions(), ToolRegistryOptions{
		Identities: &fakeIdentityResolver{identities: []*service.Identity{testActor()}},
		Context:    &publicContextToolsStub{},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, tool, args, want string
	}{
		{name: "prd", tool: "read_prd", args: `{}`, want: "persisted-prd"},
		{name: "figma", tool: "figma_context", args: `{}`, want: "persisted-figma"},
		{name: "knowledge", tool: "search_knowledge", args: `{"project_id":"1","q":"登录"}`, want: "knowledge-hit"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := executeTestTool(registry, test.tool, false, test.args)
			if err != nil || result.IsError || !strings.Contains(result.Content, test.want) {
				t.Fatalf("result=%+v err=%v, want persisted content %q", result, err, test.want)
			}
		})
	}
}

func TestToolRegistrySearchKnowledgePassesTypeAndReturnsStructuredJSON(t *testing.T) {
	stub := &typedKnowledgeStub{}
	registry, err := NewToolRegistryWithOptions(testMCPDefinitions(), ToolRegistryOptions{
		Identities: &fakeIdentityResolver{identities: []*service.Identity{testActor()}}, Context: stub,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := executeTestTool(registry, "search_knowledge", false, `{"project_id":"999","q":"登录","type":"case"}`)
	if err != nil || result.IsError {
		t.Fatalf("search_knowledge err=%v result=%+v", err, result)
	}
	if stub.typ != "case" {
		t.Fatalf("type 未透传: %q", stub.typ)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(result.Content), &parsed); err != nil {
		t.Fatalf("工具结果不是结构化 JSON: %v %s", err, result.Content)
	}
	if _, ok := parsed["results"]; ok {
		t.Fatalf("工具结果发生了二次编码包装: %s", result.Content)
	}
	if _, ok := parsed["items"]; !ok {
		t.Fatalf("工具结果缺少 items: %s", result.Content)
	}
}

type typedKnowledgeStub struct{ typ string }

func (*typedKnowledgeStub) ReadPRD(context.Context, *service.Identity, int64) (any, error) {
	return map[string]any{}, nil
}
func (*typedKnowledgeStub) ReadFigmaContext(context.Context, *service.Identity, int64) (any, error) {
	return map[string]any{}, nil
}
func (s *typedKnowledgeStub) SearchKnowledge(_ context.Context, _ *service.Identity, _, _ int64, _, typ string) (json.RawMessage, error) {
	s.typ = typ
	return json.RawMessage(`{"items":[]}`), nil
}

func TestToolRegistrySessionRejectsCrossProjectData(t *testing.T) {
	f := newToolIntegrationFixture(t)
	session := f.newAgentSession(t,
		`{"project_id":"`+fmt.Sprint(f.project.ID)+`","prd_source":"text","prd_content":"PRD"}`, `{}`)
	otherCase, err := service.NewCaseService(f.db).CreateCase(&service.Identity{
		UserID: f.user.ID, Source: service.SourceWeb, JobRolePermissions: []string{"*"},
	}, f.other.ID, service.CaseInput{
		ModuleID: f.otherMod.ID, Title: "项目 B 用例", Priority: "P1",
		Steps: []store.CaseStep{{Step: "操作", Expected: "结果"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	createArgs := fmt.Sprintf(`{"project_id":"%d","module_id":"%d","title":"越权创建","priority":"P1","steps":[{"step":"操作","expected":"结果"}]}`,
		f.other.ID, f.otherMod.ID)
	for _, tc := range []struct {
		name   string
		tool   string
		args   string
		dryRun bool
	}{
		{name: "list modules", tool: "list_modules", args: fmt.Sprintf(`{"project_id":"%d"}`, f.other.ID)},
		{name: "list cases", tool: "list_cases", args: fmt.Sprintf(`{"project_id":"%d"}`, f.other.ID)},
		{name: "get case", tool: "get_case", args: fmt.Sprintf(`{"case_id":"%d"}`, otherCase.ID)},
		{name: "search knowledge", tool: "search_knowledge", args: fmt.Sprintf(`{"project_id":"%d","q":"关键词"}`, f.other.ID)},
		{name: "dry-run create", tool: "create_case", args: createArgs, dryRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := f.registry.Execute(context.Background(), CallContext{
				Principal: f.principal(), SessionID: session.ID, DryRun: tc.dryRun,
			}, modelgateway.ToolCall{ID: "cross-project", Name: tc.tool, Arguments: json.RawMessage(tc.args)})
			if !errors.Is(err, service.ErrForbidden) || !result.IsError {
				t.Fatalf("result=%+v err=%v, want ErrForbidden", result, err)
			}
		})
	}
}
