package mcp

// M5-4 接口测试（验收核心，见 docs/m5-plan.md §5 M5-4 行）：initialize 握手 / tools/list
// 工具数与 schema / tools/call 读用例与写用例（编号生成 + get_case 回查）/ scope 拒绝
// （缺 cases:write → result.isError）/ PAT 鉴权（无凭证、坏 token、session 一律 401）/
// 协议错误（未知 method -32601、坏 JSON -32700、未知工具 -32602）/ 审计落库
// （mcp.tools.call + Path 记工具名；401 也留痕）。数据经 service 直调预置（与
// api 包测试同模式，但 fixture 自建——mcp 包不依赖 api 包的 _test 辅助）。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const testAdminPassword = "pass-123456"

// fixture MCP 测试夹具：与 cmd/server 同构的中间件链（Audit + Auth + mcp handler）
// + 预置数据（pm 建项目、tst 为 tester 建模块与 1 条用例）。pat 为 tst 的全开 PAT。
type fixture struct {
	engine  *gin.Engine
	db      *gorm.DB
	auth    *service.AuthService
	projects *service.ProjectService
	cases   *service.CaseService
	plans   *service.PlanService
	defects *service.DefectService
	drafts  *service.DefectDraftService
	knowledge *service.KnowledgeService
	envs    *service.EnvService

	pmIdent  *service.Identity // 项目经理（web 身份，造数据用）
	tstIdent *service.Identity // 测试工程师（web 身份，造数据用）
	pat      string            // tst 的全开 PAT（scope 空 = 默认全开）
	project  *store.Project
	module   *store.Module
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}
	if err := store.EnsureKnowledgeFTS(db); err != nil {
		t.Fatalf("初始化 FTS 失败: %v", err)
	}
	if err := service.EnsureAdmin(db, "admin", testAdminPassword); err != nil {
		t.Fatalf("创建管理员失败: %v", err)
	}

	f := &fixture{
		engine: nil, db: db,
		auth:      service.New(db),
		projects:  service.NewProjectService(db),
		cases:     service.NewCaseService(db),
		plans:     service.NewPlanService(db, service.NewNotifyService(db, nil)),
		defects:   service.NewDefectService(db, nil, nil, nil),
		drafts:    service.NewDefectDraftService(db),
		knowledge: service.NewKnowledgeService(db),
		envs:      service.NewEnvService(db, config.SecurityConfig{}),
	}

	// 预置用户与项目（service 直调：admin 建 pm/tst，项目管理 admin 专属——项目由 admin 建，
	// 身份权限制 MR-12：业务数据写默认全开，无需加成员）
	var adminUser store.User
	if err := db.Where("username = ?", "admin").First(&adminUser).Error; err != nil {
		t.Fatalf("查管理员失败: %v", err)
	}
	adminIdent := &service.Identity{UserID: adminUser.ID, Username: "admin", Source: service.SourceWeb, IsAdmin: true}
	pm, err := service.NewUserService(db).CreateUser(adminIdent, "pm", "pass-123456", "项目经理", nil)
	if err != nil {
		t.Fatalf("建 pm 失败: %v", err)
	}
	tst, err := service.NewUserService(db).CreateUser(adminIdent, "tst", "pass-123456", "测试工程师", nil)
	if err != nil {
		t.Fatalf("建 tst 失败: %v", err)
	}
	f.pmIdent = &service.Identity{UserID: pm.ID, Username: pm.Username, Source: service.SourceWeb}
	f.tstIdent = &service.Identity{UserID: tst.ID, Username: tst.Username, Source: service.SourceWeb}

	project, err := f.projects.CreateProject(adminIdent, "MCP项目", "MCP 接口测试项目", "")
	if err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	f.project = project
	module, err := service.NewModuleService(db).CreateModule(f.pmIdent, f.project.ID, "登录模块", nil)
	if err != nil {
		t.Fatalf("建模块失败: %v", err)
	}
	f.module = module

	// 预置 1 条用例（list_cases 断言基数；编号 P01-TC-001）
	if _, err := f.cases.CreateCase(f.tstIdent, f.project.ID, service.CaseInput{
		ModuleID: module.ID, Title: "登录成功用例", Priority: "P1",
		Steps: []store.CaseStep{{Step: "输入正确账号密码", Expected: "进入首页"}},
	}); err != nil {
		t.Fatalf("预置用例失败: %v", err)
	}

	// tst 的全开 PAT（scope 空 = 默认全开）
	_, f.pat, err = f.auth.CreatePAT(tst.ID, "mcp 全开令牌", nil)
	if err != nil {
		t.Fatalf("建 PAT 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	f.engine = gin.New()
	f.engine.Use(middleware.Audit(db))
	mcpServer := New(f.projects, service.NewModuleService(db), f.cases, f.plans,
		f.defects, f.knowledge, f.envs, service.NewDashboardService(db))
	f.engine.POST("/api/v1/mcp", middleware.Auth(f.auth), mcpServer.GinHandler())
	return f
}

// rpcResp JSON-RPC 响应解析结构。
type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// callResultResp tools/call 的 result 解析结构。
type callResultResp struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

// rpc 发一次 JSON-RPC POST（headers 附加 Authorization/Cookie）。
func rpc(t *testing.T, f *fixture, headers map[string]string, body string) (*httptest.ResponseRecorder, rpcResp) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, req)
	var resp rpcResp
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("解析 JSON-RPC 响应失败: %v, 响应 %s", err, w.Body.String())
		}
	}
	return w, resp
}

// rpcOK 携 PAT 发请求并断言协议层无错误（返回 result）。
func rpcOK(t *testing.T, f *fixture, id, method, params string) json.RawMessage {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":%q,"params":%s}`, id, method, params)
	_, resp := rpc(t, f, map[string]string{"Authorization": "Bearer " + f.pat}, body)
	if resp.Error != nil {
		t.Fatalf("method %s 协议层报错: code=%d message=%s", method, resp.Error.Code, resp.Error.Message)
	}
	return resp.Result
}

// callTool 携 PAT 调工具（params 只含 name/arguments），返回解析后的 callResult。
func callTool(t *testing.T, f *fixture, token, name, arguments string) callResultResp {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, arguments)
	_, resp := rpc(t, f, map[string]string{"Authorization": "Bearer " + token}, body)
	if resp.Error != nil {
		t.Fatalf("工具 %s 协议层报错: code=%d message=%s", name, resp.Error.Code, resp.Error.Message)
	}
	var result callResultResp
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("解析工具 %s result 失败: %v, result %s", name, err, resp.Result)
	}
	if len(result.Content) == 0 || result.Content[0].Type != "text" {
		t.Fatalf("工具 %s result.content 异常: %+v", name, result.Content)
	}
	return result
}

// parseJSON 解析工具 text 内容为 map。
func parseJSON(t *testing.T, r callResultResp) map[string]any {
	t.Helper()
	if r.IsError {
		t.Fatalf("工具业务失败: %s", r.Content[0].Text)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(r.Content[0].Text), &m); err != nil {
		t.Fatalf("解析工具 text JSON 失败: %v, text %s", err, r.Content[0].Text)
	}
	return m
}

// TestMCPInitialize initialize 握手：result 含 serverInfo（name/version）与 protocolVersion。
func TestMCPInitialize(t *testing.T) {
	f := newFixture(t)
	result := rpcOK(t, f, "1", "initialize", `{}`)
	var init initializeResult
	if err := json.Unmarshal(result, &init); err != nil {
		t.Fatalf("解析 initialize result 失败: %v, result %s", err, result)
	}
	if init.ServerInfo.Name != serverName || init.ServerInfo.Version == "" {
		t.Fatalf("serverInfo 异常: %+v", init.ServerInfo)
	}
	if init.ProtocolVersion == "" {
		t.Fatalf("protocolVersion 为空: %s", result)
	}
	// id 原样回传
	w, _ := rpc(t, f, map[string]string{"Authorization": "Bearer " + f.pat},
		`{"jsonrpc":"2.0","id":"abc-123","method":"initialize","params":{}}`)
	var resp rpcResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if string(resp.ID) != `"abc-123"` {
		t.Fatalf("id 未原样回传: %s", resp.ID)
	}
}

// TestMCPToolsList tools/list：工具数 ≥15、含 create_case 且 inputSchema 为 object + required。
func TestMCPToolsList(t *testing.T) {
	f := newFixture(t)
	result := rpcOK(t, f, "2", "tools/list", `{}`)
	var listed struct {
		Tools []toolDesc `json:"tools"`
	}
	if err := json.Unmarshal(result, &listed); err != nil {
		t.Fatalf("解析 tools/list 失败: %v, result %s", err, result)
	}
	if len(listed.Tools) < 15 {
		t.Fatalf("工具数量 = %d, 期望 ≥15", len(listed.Tools))
	}
	names := map[string]toolDesc{}
	for _, tl := range listed.Tools {
		names[tl.Name] = tl
	}
	for _, want := range []string{
		"list_projects", "get_project", "list_modules", "list_cases", "get_case", "create_case",
		"list_plans", "get_plan", "list_defects", "get_defect", "create_defect", "convert_defect_draft",
		"search_knowledge", "list_envs", "get_dashboard",
	} {
		if _, ok := names[want]; !ok {
			t.Fatalf("tools/list 缺少工具 %q（共 %d 个）", want, len(listed.Tools))
		}
	}
	create := names["create_case"]
	if create.Description == "" {
		t.Fatal("create_case 缺少 description")
	}
	if create.InputSchema["type"] != "object" {
		t.Fatalf("create_case inputSchema.type = %v, 期望 object", create.InputSchema["type"])
	}
	props, _ := create.InputSchema["properties"].(map[string]any)
	if len(props) == 0 {
		t.Fatal("create_case inputSchema 无 properties")
	}
	req, _ := create.InputSchema["required"].([]any)
	reqSet := map[string]bool{}
	for _, r := range req {
		if s, ok := r.(string); ok {
			reqSet[s] = true
		}
	}
	for _, want := range []string{"project_id", "module_id", "title", "priority", "steps"} {
		if !reqSet[want] {
			t.Fatalf("create_case required 缺少 %q: %v", want, req)
		}
	}
}

// TestMCPToolsCallListCases PAT 调 list_cases 返回预置用例；get_case 含版本链摘要；keyword 过滤生效。
func TestMCPToolsCallListCases(t *testing.T) {
	f := newFixture(t)

	// list_cases：预置 1 用例（P01-TC-001）
	args := fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID)
	listed := parseJSON(t, callTool(t, f, f.pat, "list_cases", args))
	if total, _ := listed["total"].(float64); total != 1 {
		t.Fatalf("list_cases total = %v, 期望 1, 响应 %s", listed["total"], mustJSON(t, listed))
	}
	items, _ := listed["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list_cases items 长度 = %d, 期望 1", len(items))
	}
	first, _ := items[0].(map[string]any)
	if first["case_no"] != "P01-TC-001" || first["title"] != "登录成功用例" {
		t.Fatalf("预置用例字段异常: %s", mustJSON(t, first))
	}
	// ID 字符串化验收（雪花 ID 防 JS 精度丢失的项目铁律）
	if _, ok := first["id"].(string); !ok {
		t.Fatalf("list_cases id 未字符串化: %v", first["id"])
	}
	steps, _ := first["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("预置用例 steps 长度 = %d, 期望 1", len(steps))
	}

	// keyword 过滤：命中 / 不命中
	hit := parseJSON(t, callTool(t, f, f.pat, "list_cases",
		fmt.Sprintf(`{"project_id":"%d","keyword":"登录"}`, f.project.ID)))
	if total, _ := hit["total"].(float64); total != 1 {
		t.Fatalf("keyword 命中 total = %v, 期望 1", hit["total"])
	}
	miss := parseJSON(t, callTool(t, f, f.pat, "list_cases",
		fmt.Sprintf(`{"project_id":"%d","keyword":"不存在关键词"}`, f.project.ID)))
	if total, _ := miss["total"].(float64); total != 0 {
		t.Fatalf("keyword 不命中 total = %v, 期望 0", miss["total"])
	}

	// get_case：详情 + 版本链摘要（创建即 v1）
	caseID := first["id"].(string)
	detail := parseJSON(t, callTool(t, f, f.pat, "get_case", fmt.Sprintf(`{"case_id":"%s"}`, caseID)))
	if detail["case_no"] != "P01-TC-001" {
		t.Fatalf("get_case case_no = %v", detail["case_no"])
	}
	versions, _ := detail["versions"].([]any)
	if len(versions) != 1 {
		t.Fatalf("get_case versions 长度 = %d, 期望 1（创建即 v1）", len(versions))
	}
	v1, _ := versions[0].(map[string]any)
	if v1["version"].(float64) != 1 {
		t.Fatalf("versions[0].version = %v, 期望 1", v1["version"])
	}

	// 全员可读语义（项目成员制退役）：任意登录用户的 PAT 均可 list_cases
	_, outPat, err := f.auth.CreatePAT(createOutsideUser(t, f).ID, "局外人令牌", nil)
	if err != nil {
		t.Fatalf("建局外人 PAT 失败: %v", err)
	}
	outListed := parseJSON(t, callTool(t, f, outPat, "list_cases", args))
	if total, _ := outListed["total"].(float64); total != 1 {
		t.Fatalf("局外人 list_cases total = %v, 期望 1（read 全员可见）", outListed["total"])
	}
}

// createOutsideUser 建一个不在项目内的用户（非成员 404 语义验收用）。
func createOutsideUser(t *testing.T, f *fixture) *store.User {
	t.Helper()
	var adminUser store.User
	if err := f.db.Where("username = ?", "admin").First(&adminUser).Error; err != nil {
		t.Fatalf("查管理员失败: %v", err)
	}
	adminIdent := &service.Identity{UserID: adminUser.ID, Username: "admin", Source: service.SourceWeb, IsAdmin: true}
	out, err := service.NewUserService(f.db).CreateUser(adminIdent, "out", "pass-123456", "局外人", nil)
	if err != nil {
		t.Fatalf("建局外人失败: %v", err)
	}
	return out
}

// TestMCPToolsCallCreateCase 写链路：create_case 成功（编号自动生成）且 get_case 可查。
func TestMCPToolsCallCreateCase(t *testing.T) {
	f := newFixture(t)
	created := parseJSON(t, callTool(t, f, f.pat, "create_case", fmt.Sprintf(`{
		"project_id":"%d","module_id":"%d","title":"MCP 建的用例","priority":"P2",
		"steps":[{"step":"打开设置页","expected":"设置页展示"}],
		"precondition":"已登录","tags":["mcp"],"requirement":"REQ-1"
	}`, f.project.ID, f.module.ID)))
	if created["case_no"] != "P01-TC-002" {
		t.Fatalf("create_case 编号 = %v, 期望 P01-TC-002（预置 001 后顺延）", created["case_no"])
	}
	if created["version"].(float64) != 1 {
		t.Fatalf("create_case version = %v, 期望 1", created["version"])
	}
	steps, _ := created["steps"].([]any)
	step1, _ := steps[0].(map[string]any)
	if step1["no"].(float64) != 1 || step1["step"] != "打开设置页" {
		t.Fatalf("create_case steps 序列化异常: %s", mustJSON(t, steps))
	}
	// get_case 回查
	caseID := created["id"].(string)
	detail := parseJSON(t, callTool(t, f, f.pat, "get_case", fmt.Sprintf(`{"case_id":"%s"}`, caseID)))
	if detail["title"] != "MCP 建的用例" || detail["precondition"] != "已登录" {
		t.Fatalf("get_case 回查字段异常: %s", mustJSON(t, detail))
	}
	// 列表基数 2
	listed := parseJSON(t, callTool(t, f, f.pat, "list_cases", fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID)))
	if total, _ := listed["total"].(float64); total != 2 {
		t.Fatalf("建用例后 list_cases total = %v, 期望 2", listed["total"])
	}
	// 非法参数（优先级越界）→ result.isError + 400 类文案
	bad := callTool(t, f, f.pat, "create_case", fmt.Sprintf(`{
		"project_id":"%d","module_id":"%d","title":"坏优先级","priority":"P9",
		"steps":[{"step":"x","expected":"y"}]
	}`, f.project.ID, f.module.ID))
	if !bad.IsError || !strings.Contains(bad.Content[0].Text, "优先级") {
		t.Fatalf("非法优先级应 result.isError 且含校验文案, got isError=%v text=%q", bad.IsError, bad.Content[0].Text)
	}
	// 缺必填参数 → result.isError（业务参数错误语义）
	missing := callTool(t, f, f.pat, "create_case", fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID))
	if !missing.IsError || !strings.Contains(missing.Content[0].Text, "module_id") {
		t.Fatalf("缺 module_id 应 result.isError, got isError=%v text=%q", missing.IsError, missing.Content[0].Text)
	}
}

// TestMCPScopeDenied 缺 cases:write 的 PAT 调 create_case → result.isError（scope 拒绝文案）。
func TestMCPScopeDenied(t *testing.T) {
	f := newFixture(t)
	_, readOnly, err := f.auth.CreatePAT(f.tstIdent.UserID, "只读令牌", []string{"cases:read"})
	if err != nil {
		t.Fatalf("建只读 PAT 失败: %v", err)
	}
	denied := callTool(t, f, readOnly, "create_case", fmt.Sprintf(`{
		"project_id":"%d","module_id":"%d","title":"越权建用例","priority":"P1",
		"steps":[{"step":"x","expected":"y"}]
	}`, f.project.ID, f.module.ID))
	if !denied.IsError {
		t.Fatalf("缺 cases:write 应 result.isError, result %s", denied.Content[0].Text)
	}
	if !strings.Contains(denied.Content[0].Text, "权限不足") ||
		!strings.Contains(denied.Content[0].Text, "cases:write") {
		t.Fatalf("scope 拒绝文案异常: %q", denied.Content[0].Text)
	}
	// 同一 PAT 读工具正常（cases:read 允许 list_cases）
	ok := parseJSON(t, callTool(t, f, readOnly, "list_cases", fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID)))
	if total, _ := ok["total"].(float64); total != 1 {
		t.Fatalf("只读 PAT list_cases total = %v, 期望 1", ok["total"])
	}
}

// TestMCPAuthOnlyPAT 无 PAT / 坏 PAT / session cookie 三种情况一律 HTTP 401。
func TestMCPAuthOnlyPAT(t *testing.T) {
	f := newFixture(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`

	// 无凭证 → 401
	w, _ := rpc(t, f, nil, body)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("无 PAT 状态码 = %d, 期望 401, 响应 %s", w.Code, w.Body.String())
	}
	// 坏 token（不存在）→ 401（Auth 中间件 Bearer 校验失败）
	w, _ = rpc(t, f, map[string]string{"Authorization": "Bearer litmus_invalidtoken"}, body)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("坏 PAT 状态码 = %d, 期望 401", w.Code)
	}
	// session cookie（合法登录态）→ 401：MCP 端点不走 session
	_, sessionToken, err := f.auth.Login("tst", "pass-123456")
	if err != nil {
		t.Fatalf("登录失败: %v", err)
	}
	w, _ = rpc(t, f, map[string]string{"Cookie": middleware.SessionCookie + "=" + sessionToken}, body)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("session 状态码 = %d, 期望 401（MCP 仅 PAT）, 响应 %s", w.Code, w.Body.String())
	}
}

// TestMCPProtocolErrors 未知 method → -32601；坏 JSON → -32700；未知工具 → -32602。
func TestMCPProtocolErrors(t *testing.T) {
	f := newFixture(t)
	authHeader := map[string]string{"Authorization": "Bearer " + f.pat}

	// 未知 method
	_, resp := rpc(t, f, authHeader, `{"jsonrpc":"2.0","id":7,"method":"resources/list","params":{}}`)
	if resp.Error == nil || resp.Error.Code != -32601 {
		t.Fatalf("未知 method 错误码异常: %+v", resp.Error)
	}
	// 坏 JSON
	w, resp2 := rpc(t, f, authHeader, `{not-json`)
	if w.Code != http.StatusOK || resp2.Error == nil || resp2.Error.Code != -32700 {
		t.Fatalf("坏 JSON 错误码异常: code=%d error=%+v", w.Code, resp2.Error)
	}
	if string(resp2.ID) != "null" {
		t.Fatalf("解析失败响应 id 应为 null: %s", resp2.ID)
	}
	// 未知工具
	_, resp3 := rpc(t, f, authHeader,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`)
	if resp3.Error == nil || resp3.Error.Code != -32602 {
		t.Fatalf("未知工具错误码异常: %+v", resp3.Error)
	}
	// tools/call params 结构非法（name 缺失）
	_, resp4 := rpc(t, f, authHeader, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"arguments":{}}}`)
	if resp4.Error == nil || resp4.Error.Code != -32602 {
		t.Fatalf("缺 name 错误码异常: %+v", resp4.Error)
	}
}

// TestMCPAudit 审计落库：tools/call 记 mcp.tools.call + Path 记工具名；401 也留痕。
func TestMCPAudit(t *testing.T) {
	f := newFixture(t)
	parseJSON(t, callTool(t, f, f.pat, "list_cases", fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID)))

	var n int64
	f.db.Model(&store.AuditLog{}).
		Where("action = ? AND path = ?", "mcp.tools.call", "/api/v1/mcp/list_cases").Count(&n)
	if n != 1 {
		t.Fatalf("审计 mcp.tools.call list_cases 条数 = %d, 期望 1", n)
	}
	// source=api + 用户落痕
	var entry store.AuditLog
	if err := f.db.Where("action = ?", "mcp.tools.call").First(&entry).Error; err != nil {
		t.Fatalf("查审计失败: %v", err)
	}
	if entry.Source != service.SourceAPI || entry.UserID == nil || *entry.UserID != f.tstIdent.UserID {
		t.Fatalf("审计 source/user 异常: source=%q userID=%v", entry.Source, entry.UserID)
	}
	// 401 也审计（无 PAT 的请求，匿名落痕 action=mcp.request）
	rpc(t, f, nil, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	f.db.Model(&store.AuditLog{}).
		Where("action = ? AND status_code = ?", "mcp.request", http.StatusUnauthorized).Count(&n)
	if n != 1 {
		t.Fatalf("审计 401 mcp.request 条数 = %d, 期望 1", n)
	}
}

// TestMCPDefectTools 缺陷工具链：create_defect 建缺陷（open）→ get_defect 详情含关联/评论位。
func TestMCPDefectTools(t *testing.T) {
	f := newFixture(t)
	created := parseJSON(t, callTool(t, f, f.pat, "create_defect", fmt.Sprintf(`{
		"project_id":"%d","title":"MCP 建的缺陷","severity":"S1","priority":"P1",
		"description":"复现：打开页面崩溃","impact_ends":["Web"]
	}`, f.project.ID)))
	if created["status"] != "open" || created["severity"] != "S1" {
		t.Fatalf("create_defect 字段异常: %s", mustJSON(t, created))
	}
	ends, _ := created["impact_ends"].([]any)
	if len(ends) != 1 || ends[0] != "Web" {
		t.Fatalf("create_defect impact_ends 异常: %s", mustJSON(t, ends))
	}
	detail := parseJSON(t, callTool(t, f, f.pat, "get_defect", fmt.Sprintf(`{"defect_id":"%s"}`, created["id"])))
	if detail["title"] != "MCP 建的缺陷" {
		t.Fatalf("get_defect title = %v", detail["title"])
	}
	for _, key := range []string{"case_links", "comments"} {
		if v, ok := detail[key].([]any); !ok {
			t.Fatalf("get_defect 缺少 %s 数组: %s", key, mustJSON(t, detail))
		} else if len(v) != 0 {
			t.Fatalf("get_defect %s 应为空数组", key)
		}
	}
	if _, ok := detail["latest_analysis"]; !ok {
		t.Fatal("get_defect 缺少 latest_analysis 字段")
	}
	// list_defects 过滤
	listed := parseJSON(t, callTool(t, f, f.pat, "list_defects",
		fmt.Sprintf(`{"project_id":"%d","status":"open"}`, f.project.ID)))
	if total, _ := listed["total"].(float64); total != 1 {
		t.Fatalf("list_defects total = %v, 期望 1", listed["total"])
	}
}

// TestMCPConvertDefectDraft 草稿转正式：失败计划项 → 草稿 → convert_defect_draft → 正式缺陷
//（discovered 链接自动建立）。
func TestMCPConvertDefectDraft(t *testing.T) {
	f := newFixture(t)
	// 造一个失败执行的计划项 + 草稿（service 直调）
	listed := parseJSON(t, callTool(t, f, f.pat, "list_cases", fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID)))
	items, _ := listed["items"].([]any)
	first, _ := items[0].(map[string]any)
	caseID := first["id"].(string)
	planDetail, err := f.plans.CreatePlan(f.tstIdent, f.project.ID, service.PlanInput{
		Name: "MCP 计划", CaseIDs: []int64{parseI64Strict(t, caseID)},
	})
	if err != nil {
		t.Fatalf("建计划失败: %v", err)
	}
	if _, err := f.plans.SubmitItemResult(f.tstIdent, planDetail.Plan.ID, planDetail.Items[0].Item.ID,
		service.SubmitResultInput{Steps: []service.StepResultInput{{No: 1, Result: "failed"}}}); err != nil {
		t.Fatalf("提交失败结果失败: %v", err)
	}
	draft, err := f.drafts.CreateFromItem(f.tstIdent, planDetail.Plan.ID, planDetail.Items[0].Item.ID,
		service.DefectDraftInput{})
	if err != nil {
		t.Fatalf("建草稿失败: %v", err)
	}

	converted := parseJSON(t, callTool(t, f, f.pat, "convert_defect_draft",
		fmt.Sprintf(`{"draft_id":"%d"}`, draft.ID)))
	if converted["status"] != "open" {
		t.Fatalf("convert_defect_draft status = %v", converted["status"])
	}
	// discovered 链接自动建立（来源计划项的用例）
	links, _ := converted["case_links"].([]any)
	if len(links) != 1 {
		t.Fatalf("转正式 discovered 链接数 = %d, 期望 1", len(links))
	}
	link, _ := links[0].(map[string]any)
	if link["link_type"] != "discovered" || link["case_no"] != "P01-TC-001" {
		t.Fatalf("discovered 链接异常: %s", mustJSON(t, link))
	}
	// 重复转正式 → result.isError（409）
	dup := callTool(t, f, f.pat, "convert_defect_draft", fmt.Sprintf(`{"draft_id":"%d"}`, draft.ID))
	if !dup.IsError {
		t.Fatalf("重复转正式应 result.isError: %s", dup.Content[0].Text)
	}
}

// TestMCPKnowledgeSearchDashboardEnvs search_knowledge 三源检索 / get_dashboard 三 section /
// list_envs 脱敏（不返回任何变量值）。
func TestMCPKnowledgeSearchDashboardEnvs(t *testing.T) {
	f := newFixture(t)
	// 知识文档 + 关联环境（service 直调预置）
	if _, err := f.knowledge.CreateKnowledgeDoc(f.tstIdent, f.project.ID, service.DocInput{
		Title: "登录接口规范", ContentMd: "POST /api/login 返回 token，有效期 7 天",
	}); err != nil {
		t.Fatalf("建知识文档失败: %v", err)
	}
	env, err := f.envs.CreateEnv(f.pmIdent, service.EnvInput{Name: "MCP 测试环境", Description: "预置"})
	if err != nil {
		t.Fatalf("建环境失败: %v", err)
	}
	if _, err := f.envs.LinkEnvProject(f.pmIdent, env.Env.ID, f.project.ID); err != nil {
		t.Fatalf("关联环境失败: %v", err)
	}

	// search_knowledge：q 命中文档源
	hits := parseJSON(t, callTool(t, f, f.pat, "search_knowledge",
		fmt.Sprintf(`{"project_id":"%d","q":"登录"}`, f.project.ID)))
	items, _ := hits["items"].([]any)
	foundDoc := false
	for _, it := range items {
		h, _ := it.(map[string]any)
		if h["type"] == "doc" && h["title"] == "登录接口规范" {
			foundDoc = true
		}
	}
	if !foundDoc {
		t.Fatalf("search_knowledge 未命中文档: %s", mustJSON(t, items))
	}
	// 空 q → result.isError（service 校验 400）
	bad := callTool(t, f, f.pat, "search_knowledge", fmt.Sprintf(`{"project_id":"%d","q":""}`, f.project.ID))
	if !bad.IsError {
		t.Fatalf("空 q 应 result.isError: %s", bad.Content[0].Text)
	}

	// get_dashboard：三 section
	dash := parseJSON(t, callTool(t, f, f.pat, "get_dashboard", fmt.Sprintf(`{"project_id":"%d"}`, f.project.ID)))
	for _, key := range []string{"module_case_counts", "plan_trends", "defect_distribution"} {
		if _, ok := dash[key]; !ok {
			t.Fatalf("get_dashboard 缺少 section %q: %s", key, mustJSON(t, dash))
		}
	}

	// list_envs：可见（关联项目成员）且脱敏——条目不含任何变量值字段
	envs := parseJSON(t, callTool(t, f, f.pat, "list_envs", `{}`))
	envItems, _ := envs["items"].([]any)
	if len(envItems) != 1 {
		t.Fatalf("list_envs 条数 = %d, 期望 1", len(envItems))
	}
	e, _ := envItems[0].(map[string]any)
	if e["name"] != "MCP 测试环境" {
		t.Fatalf("list_envs name = %v", e["name"])
	}
	if raw := mustJSON(t, e); strings.Contains(raw, "****") || strings.Contains(raw, "value") {
		t.Fatalf("list_envs 泄露变量值: %s", raw)
	}
}

// parseI64Strict 十进制字符串转 int64（测试便捷）。
func parseI64Strict(t *testing.T, s string) int64 {
	t.Helper()
	n, err := parseI64(s)
	if err != nil {
		t.Fatalf("解析 ID %q 失败: %v", s, err)
	}
	return n
}

// mustJSON 序列化失败即 Fatal（测试便捷）。
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	return string(b)
}
