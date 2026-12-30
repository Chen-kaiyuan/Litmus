package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// MR-4 接口级测试：模块树（建/移动子树 path 重算/非空删除 409/同级重名 409）、用例编号
// （自动 001→002、手动编辑、撞号 409）、列表过滤（keyword/priority/module_id/分页）、
// 业务数据权限矩阵（模块与用例一致：read=任意成员；write/delete=project_manager+tester，
// developer/viewer 只读）、项目短码（自动生成/撞码 409/非法 400）。

// createModuleAs 以指定用户创建模块并断言 201（parentID 为 nil 表示根模块）。
func createModuleAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, name string, parentID *store.ID) ModuleInfo {
	t.Helper()
	body := `{"name":"` + name + `"}`
	if parentID != nil {
		body = `{"name":"` + name + `","parent_id":"` + parentID.String() + `"}`
	}
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID.String()+"/modules", body, cookieHeader(who))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建模块 %s 状态码 = %d, 期望 201, 响应 %s", name, w.Code, w.Body.String())
	}
	var m ModuleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("解析创建模块响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return m
}

// moduleListAs 拉取模块平铺列表并断言 200。
func moduleListAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID) []ModuleInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+projectID.String()+"/modules", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("模块列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var modules []ModuleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &modules); err != nil {
		t.Fatalf("解析模块列表失败: %v", err)
	}
	return modules
}

// moduleByID 从平铺列表中取指定模块（path 重算断言用）。
func moduleByID(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID, moduleID store.ID) ModuleInfo {
	t.Helper()
	for _, m := range moduleListAs(t, engine, who, projectID) {
		if m.Id == moduleID {
			return m
		}
	}
	t.Fatalf("模块列表中未找到 id=%s", moduleID.String())
	return ModuleInfo{}
}

// createCaseRaw 以指定用户创建用例（自定义 body）返回原始响应。
func createCaseRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID.String()+"/cases", body, cookieHeader(who))
}

// createCaseAs 以指定用户创建最简合法用例并断言 201。
func createCaseAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID, moduleID store.ID, title string) CaseInfo {
	t.Helper()
	body := fmt.Sprintf(`{"module_id":"%s","title":"%s","priority":"P1","steps":[{"step":"步骤一","expected":"预期一"}]}`,
		moduleID.String(), title)
	w := createCaseRaw(t, engine, who, projectID, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建用例 %s 状态码 = %d, 期望 201, 响应 %s", title, w.Code, w.Body.String())
	}
	var c CaseInfo
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
		t.Fatalf("解析创建用例响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return c
}

// m4Fixture 用户夹具（每个用例独立服务实例，用户名可重复）。
// 身份权限制（MR-12 项目成员制退役）：项目由管理员创建；pm/tst/dev/vw/out 均为普通用户
// （job_role 未配置 = 默认全开），业务数据读写不再按成员区分。
func m4Fixture(t *testing.T) (engine *gin.Engine, pm, tster, dev, viewer, outsider *http.Cookie, project ProjectInfo) {
	t.Helper()
	engine, _ = newTestServer(t)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "pm", "项目经理")
	createUserAs(t, engine, admin, "tst", "测试工程师")
	createUserAs(t, engine, admin, "dev", "开发")
	createUserAs(t, engine, admin, "vw", "只读")
	createUserAs(t, engine, admin, "out", "局外人")

	pm = login(t, engine, "pm", userPassword)
	tster = login(t, engine, "tst", userPassword)
	dev = login(t, engine, "dev", userPassword)
	viewer = login(t, engine, "vw", userPassword)
	outsider = login(t, engine, "out", userPassword)

	project = createProjectAs(t, engine, admin, "用例库项目")
	return
}

// TestModuleTree 模块树全链路：两级/三级创建、path 组装、移动子树整棵重算、改名级联重算、
// 同级重名 409、非空模块删除 409（子模块/直挂用例两态）、空模块删除 204、移动防环 400。
func TestModuleTree(t *testing.T) {
	engine, pm, tster, dev, viewer, outsider, project := m4Fixture(t)

	// pm 建两级模块树：登录 → 找回密码 → 短信验证
	loginMod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	if loginMod.Path != "登录" || loginMod.ParentId != nil {
		t.Fatalf("根模块 path/parent 异常: %+v", loginMod)
	}

	forgot := createModuleAs(t, engine, pm, project.Id, "找回密码", &loginMod.Id)
	if forgot.Path != "登录.找回密码" || forgot.ParentId == nil || *forgot.ParentId != loginMod.Id {
		t.Fatalf("子模块 path/parent 异常: %+v", forgot)
	}
	sms := createModuleAs(t, engine, pm, project.Id, "短信验证", &forgot.Id)
	if sms.Path != "登录.找回密码.短信验证" {
		t.Fatalf("三级模块 path 异常: %+v", sms)
	}

	// 模块写=project_manager+tester（与用例矩阵一致）：tester 建模块 201 → 改名 200 → 删空模块 204
	tstMod := createModuleAs(t, engine, tster, project.Id, "tester 建的模块", nil)
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/modules/"+tstMod.Id.String(),
		`{"name":"tester 改名模块"}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("tester 改模块状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var renamed ModuleInfo
	_ = json.Unmarshal(w.Body.Bytes(), &renamed)
	if renamed.Path != "tester 改名模块" {
		t.Fatalf("tester 改名后 path = %q, 期望 tester 改名模块", renamed.Path)
	}
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/modules/"+tstMod.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNoContent {
		t.Fatalf("tester 删空模块状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	// 项目成员制退役：模块写=身份门 modules:write（默认身份未配置=不限）→ dev/viewer 也可建
	permUsers := []*http.Cookie{dev, viewer}
	for i, who := range permUsers {
		w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/modules",
			fmt.Sprintf(`{"name":"普通用户模块%d"}`, i), cookieHeader(who))
		if w.Code != http.StatusCreated {
			t.Fatalf("普通用户建模块状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
		}
	}

	// 读=所有登录用户：viewer 200（登录/找回密码/短信验证 + dev/viewer 各建 1 = 5）；局外人 200
	if mods := moduleListAs(t, engine, viewer, project.Id); len(mods) != 5 {
		t.Fatalf("viewer 模块列表长度 = %d, 期望 5", len(mods))
	}
	if mods := moduleListAs(t, engine, outsider, project.Id); len(mods) != 5 {
		t.Fatalf("局外人模块列表长度 = %d, 期望 5（read 全员可见）", len(mods))
	}

	// 同级重名 → 409（根下重名 + 非根下重名）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/modules",
		`{"name":"登录"}`, cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("根下重名状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/modules",
		fmt.Sprintf(`{"name":"找回密码","parent_id":"%s"}`, loginMod.Id), cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("子级重名状态码 = %d, 期望 409", w.Code)
	}
	// 同名不同父 → 201（仅同父判重）
	pay := createModuleAs(t, engine, pm, project.Id, "短信验证", nil)
	if pay.Path != "短信验证" {
		t.Fatalf("同名不同父模块 path 异常: %+v", pay)
	}

	// 移动子树：找回密码 → 挂到 pay 下，整棵子树 path 重算
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/modules/"+forgot.Id.String(),
		fmt.Sprintf(`{"parent_id":"%s"}`, pay.Id), cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("移动模块状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if m := moduleByID(t, engine, pm, project.Id, forgot.Id); m.Path != "短信验证.找回密码" {
		t.Fatalf("移动后 path = %q, 期望 短信验证.找回密码", m.Path)
	}
	if m := moduleByID(t, engine, pm, project.Id, sms.Id); m.Path != "短信验证.找回密码.短信验证" {
		t.Fatalf("移动后子树 path = %q, 期望 短信验证.找回密码.短信验证", m.Path)
	}

	// 移动防环：移到自身 400；移到自己的后代 400
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/modules/"+forgot.Id.String(),
		fmt.Sprintf(`{"parent_id":"%s"}`, forgot.Id), cookieHeader(pm))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("移动到自身状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/modules/"+pay.Id.String(),
		fmt.Sprintf(`{"parent_id":"%s"}`, sms.Id), cookieHeader(pm))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("移动到后代状态码 = %d, 期望 400", w.Code)
	}

	// 父模块不存在 → 404；非法模块 ID → 400；空 PATCH → 400
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/modules",
		`{"name":"x","parent_id":"999"}`, cookieHeader(pm))
	if w.Code != http.StatusNotFound {
		t.Fatalf("父模块不存在状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/modules/not-a-number", `{"name":"x"}`, cookieHeader(pm))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法模块 ID 状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/modules/"+forgot.Id.String(), `{}`, cookieHeader(pm))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空 PATCH 模块状态码 = %d, 期望 400", w.Code)
	}

	// 非空模块（有子模块）删除 → 409
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/modules/"+pay.Id.String(), "", cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("删非空模块状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 非空模块（直挂用例）删除 → 409（tester 可写用例）
	_ = createCaseAs(t, engine, tster, project.Id, loginMod.Id, "挂在登录模块的用例")
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/modules/"+loginMod.Id.String(), "", cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("删直挂用例模块状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 删空模块 → 204，列表不再包含
	temp := createModuleAs(t, engine, pm, project.Id, "临时模块", nil)
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/modules/"+temp.Id.String(), "", cookieHeader(pm))
	if w.Code != http.StatusNoContent {
		t.Fatalf("删空模块状态码 = %d, 期望 204", w.Code)
	}
	for _, m := range moduleListAs(t, engine, pm, project.Id) {
		if m.Id == temp.Id {
			t.Fatal("删除后的模块仍出现在列表中")
		}
	}
	// 不存在模块删除 → 404
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/modules/999", "", cookieHeader(pm))
	if w.Code != http.StatusNotFound {
		t.Fatalf("删不存在模块状态码 = %d, 期望 404", w.Code)
	}

	// 移回根级：parent_id 显式传 null → 200，parent 置空、自身与子树 path 重算
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/modules/"+forgot.Id.String(), `{"parent_id":null}`, cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("移回根级状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var rooted ModuleInfo
	_ = json.Unmarshal(w.Body.Bytes(), &rooted)
	if rooted.ParentId != nil || rooted.Path != "找回密码" {
		t.Fatalf("移回根级后 parent/path 异常: %+v", rooted)
	}
	if m := moduleByID(t, engine, pm, project.Id, sms.Id); m.Path != "找回密码.短信验证" {
		t.Fatalf("移回根级后子树 path = %q, 期望 找回密码.短信验证", m.Path)
	}

	// parent_id 缺省（只改名）不触发移动：仍在根级
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/modules/"+forgot.Id.String(), `{"name":"找回密码改名"}`, cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("只改名状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if m := moduleByID(t, engine, pm, project.Id, forgot.Id); m.ParentId != nil || m.Path != "找回密码改名" {
		t.Fatalf("只改名后 parent/path 异常: %+v", m)
	}

	// 移回根级后与根级模块重名 → 409（根级判重）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/modules/"+forgot.Id.String(), `{"name":"登录"}`, cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("移回根级后根下重名状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 模块响应 ID 一律带引号字符串（JS 精度保护）
	assertIDString(t, mustBody(t, engine, pm, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/modules",
		`{"name":"断言用"}`), "id")
}

// mustBody 发请求并返回响应体字符串（ID 字符串断言用）。
func mustBody(t *testing.T, engine *gin.Engine, who *http.Cookie, method, path, body string) string {
	t.Helper()
	w := doJSON(t, engine, method, path, body, cookieHeader(who))
	return w.Body.String()
}

// TestCaseNumbering 编号链路（本 MR 验收核心）：自动 001→002、手动改号成功、
// 撞号 409、改号后新编号按最大序号续发、跨项目编号独立。
func TestCaseNumbering(t *testing.T) {
	engine, pm, tster, _, _, _, project := m4Fixture(t)
	admin := loginAdmin(t, engine)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)

	case1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例一")
	if case1.CaseNo != "P01-TC-001" {
		t.Fatalf("首条编号 = %q, 期望 P01-TC-001", case1.CaseNo)
	}
	case2 := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例二")
	if case2.CaseNo != "P01-TC-002" {
		t.Fatalf("第二条编号 = %q, 期望 P01-TC-002", case2.CaseNo)
	}

	// 手动改号成功（编号为可编辑业务字段；expected_version 走乐观锁）
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+case2.Id.String(),
		`{"case_no":"P01-TC-100","expected_version":1}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("改编号状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var updated CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &updated)
	if updated.CaseNo != "P01-TC-100" {
		t.Fatalf("改后编号 = %q, 期望 P01-TC-100", updated.CaseNo)
	}
	if updated.Version != 2 {
		t.Fatalf("改编号后版本号 = %d, 期望 2", updated.Version)
	}

	// 撞号 → 409（验收核心）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+case1.Id.String(),
		`{"case_no":"P01-TC-100","expected_version":1}`, cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("编号撞号状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 新建编号按现有最大序号（含手工改过的 100）续发 → 101
	case3 := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例三")
	if case3.CaseNo != "P01-TC-101" {
		t.Fatalf("改号后续发编号 = %q, 期望 P01-TC-101", case3.CaseNo)
	}

	// 跨项目编号独立：admin 建第二个项目（短码 P02），首条编号从 001 起
	projB := createProjectAs(t, engine, admin, "项目乙")
	modB := createModuleAs(t, engine, pm, projB.Id, "模块乙", nil)
	caseB := createCaseAs(t, engine, tster, projB.Id, modB.Id, "项目乙用例")
	if caseB.CaseNo != "P02-TC-001" {
		t.Fatalf("跨项目首条编号 = %q, 期望 P02-TC-001", caseB.CaseNo)
	}

	// ID 一律字符串化
	w = createCaseRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"module_id":"%s","title":"ID 断言","priority":"P0","steps":[{"step":"s","expected":"e"}]}`, mod.Id))
	assertIDString(t, w.Body.String(), "id")
	assertIDString(t, w.Body.String(), "module_id")
	assertIDString(t, w.Body.String(), "project_id")
	assertIDString(t, w.Body.String(), "created_by")
}

// userIDByName 从管理员用户列表查用户 ID。
func userIDByName(t *testing.T, engine *gin.Engine, username string) store.ID {
	t.Helper()
	admin := loginAdmin(t, engine)
	w := doJSON(t, engine, http.MethodGet, "/api/v1/users", "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("用户列表状态码 = %d, 期望 200", w.Code)
	}
	var users []UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &users); err != nil {
		t.Fatalf("解析用户列表失败: %v", err)
	}
	for _, u := range users {
		if u.Username == username {
			return u.Id
		}
	}
	t.Fatalf("用户列表中未找到 %s", username)
	return 0
}

// TestCaseCRUDAndValidation 用例字段与校验：全字段往返、步骤服务端重编 no、
// 全字段 PATCH（含 module 移动）、steps/priority/title 校验 400、删除 204/404。
func TestCaseCRUDAndValidation(t *testing.T) {
	engine, pm, tster, _, _, _, project := m4Fixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	pay := createModuleAs(t, engine, pm, project.Id, "支付", nil)

	// 全字段创建
	body := fmt.Sprintf(`{"module_id":"%s","title":"全字段用例","precondition":"已注册账号","priority":"P0",`+
		`"tags":["登录","安全"],"requirement":"REQ-101","steps":[{"no":99,"step":"输错密码","expected":"提示错误"},`+
		`{"step":"连续输错三次","expected":"账号锁定"}]}`, mod.Id)
	w := createCaseRaw(t, engine, tster, project.Id, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建全字段用例状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var c CaseInfo
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
		t.Fatalf("解析创建用例响应失败: %v", err)
	}
	if c.Precondition != "已注册账号" || c.Priority != "P0" || c.Requirement != "REQ-101" {
		t.Fatalf("用例字段往返异常: %+v", c)
	}
	if len(c.Tags) != 2 || c.Tags[0] != "登录" {
		t.Fatalf("标签往返异常: %v", c.Tags)
	}
	// 步骤 no 由服务端按数组顺序重编（客户端传 99 不生效）
	if len(c.Steps) != 2 || c.Steps[0].No != 1 || c.Steps[1].No != 2 {
		t.Fatalf("步骤序号未重编: %+v", c.Steps)
	}
	if c.Steps[1].Step != "连续输错三次" || c.Steps[1].Expected != "账号锁定" {
		t.Fatalf("步骤内容往返异常: %+v", c.Steps)
	}

	// GET 详情
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+c.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("用例详情状态码 = %d, 期望 200", w.Code)
	}
	var got CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.CaseNo != c.CaseNo || got.Title != "全字段用例" {
		t.Fatalf("详情字段异常: %+v", got)
	}

	// 全字段 PATCH：标题/前置/优先级/标签/需求/步骤/模块移动（expected_version=1 走乐观锁）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+c.Id.String(),
		fmt.Sprintf(`{"module_id":"%s","title":"改后标题","precondition":"无","priority":"P2",`+
			`"tags":["回归"],"requirement":"REQ-202","steps":[{"step":"新步骤","expected":"新预期"}],"expected_version":1}`, pay.Id),
		cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("全字段 PATCH 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patched CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.ModuleId != pay.Id || patched.Title != "改后标题" || patched.Priority != "P2" ||
		len(patched.Tags) != 1 || patched.Tags[0] != "回归" || patched.Requirement != "REQ-202" ||
		len(patched.Steps) != 1 || patched.Steps[0].No != 1 {
		t.Fatalf("PATCH 后字段异常: %+v", patched)
	}

	// 校验 400：空 title / 空 steps / 步骤缺 step / 步骤缺 expected / 非法 priority
	for name, b := range map[string]string{
		"空 title":    fmt.Sprintf(`{"module_id":"%s","title":"","priority":"P1","steps":[{"step":"s","expected":"e"}]}`, mod.Id),
		"空 steps":    fmt.Sprintf(`{"module_id":"%s","title":"t","priority":"P1","steps":[]}`, mod.Id),
		"缺 priority": fmt.Sprintf(`{"module_id":"%s","title":"t","steps":[{"step":"s","expected":"e"}]}`, mod.Id),
	} {
		w := createCaseRaw(t, engine, tster, project.Id, b)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("创建用例（%s）状态码 = %d, 期望 400, 响应 %s", name, w.Code, w.Body.String())
		}
	}
	w = createCaseRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"module_id":"%s","title":"t","priority":"P1","steps":[{"expected":"e"}]}`, mod.Id))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("创建用例（步骤缺 step）状态码 = %d, 期望 400", w.Code)
	}
	w = createCaseRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"module_id":"%s","title":"t","priority":"P9","steps":[{"step":"s","expected":"e"}]}`, mod.Id))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("创建用例（非法 priority）状态码 = %d, 期望 400", w.Code)
	}

	// PATCH 非法值同样 400；空 PATCH 400；module_id 不属于本项目 404
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+c.Id.String(), `{"priority":"P9","expected_version":2}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("PATCH 非法 priority 状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+c.Id.String(), `{}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空 PATCH 用例状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+c.Id.String(), `{"expected_version":2}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("无字段 PATCH 状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+c.Id.String(), `{"module_id":"999","expected_version":2}`, cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("PATCH 不存在模块状态码 = %d, 期望 404", w.Code)
	}

	// 删除 → 204；再 GET/DELETE → 404
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/cases/"+c.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNoContent {
		t.Fatalf("删除用例状态码 = %d, 期望 204", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+c.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("删除后 GET 状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/cases/"+c.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("删除后 DELETE 状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/999", "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET 不存在用例状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/not-a-number", "", cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法用例 ID 状态码 = %d, 期望 400", w.Code)
	}
}

// TestCaseListFilters 列表过滤：keyword（标题模糊，含 LIKE 元字符转义）、priority、
// module_id、limit/offset 分页与 total。
func TestCaseListFilters(t *testing.T) {
	engine, pm, tster, _, _, _, project := m4Fixture(t)
	loginMod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	pay := createModuleAs(t, engine, pm, project.Id, "支付", nil)

	// P0 用例（显式优先级；createCaseAs 默认 P1）
	w := createCaseRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"module_id":"%s","title":"账号锁定流程","priority":"P0","steps":[{"step":"s","expected":"e"}]}`, loginMod.Id))
	if w.Code != http.StatusCreated {
		t.Fatalf("建 P0 用例失败: %s", w.Body.String())
	}
	w = createCaseRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"module_id":"%s","title":"密码找回","priority":"P2","steps":[{"step":"s","expected":"e"}]}`, loginMod.Id))
	if w.Code != http.StatusCreated {
		t.Fatalf("建用例失败: %s", w.Body.String())
	}
	// 标题含 LIKE 元字符的用例（验证转义：keyword "支付_" 不应把 "支付" 也带出来）
	w = createCaseRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"module_id":"%s","title":"支付_超时","priority":"P1","steps":[{"step":"s","expected":"e"}]}`, pay.Id))
	if w.Code != http.StatusCreated {
		t.Fatalf("建用例失败: %s", w.Body.String())
	}
	createCaseAs(t, engine, tster, project.Id, pay.Id, "账号注销流程")

	list := func(query string) CaseListResponse {
		t.Helper()
		w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases"+query, "", cookieHeader(tster))
		if w.Code != http.StatusOK {
			t.Fatalf("用例列表 %s 状态码 = %d, 期望 200, 响应 %s", query, w.Code, w.Body.String())
		}
		var page CaseListResponse
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatalf("解析用例列表失败: %v", err)
		}
		return page
	}

	// keyword：账号 → 2 条（锁定/注销）；锁定 → 1 条；元字符 "支付_" → 只命中 "支付_超时"
	if p := list("?keyword=" + "账号"); p.Total != 2 {
		t.Fatalf("keyword=账号 total = %d, 期望 2", p.Total)
	}
	if p := list("?keyword=锁定"); p.Total != 1 || p.Items[0].Title != "账号锁定流程" {
		t.Fatalf("keyword=锁定 异常: %+v", p)
	}
	if p := list("?keyword=" + "支付_"); p.Total != 1 || p.Items[0].Title != "支付_超时" {
		t.Fatalf("keyword=支付_（元字符转义）异常: %+v", p)
	}
	if p := list("?keyword=不存在关键词"); p.Total != 0 || len(p.Items) != 0 {
		t.Fatalf("零命中异常: %+v", p)
	}

	// priority 过滤（含非法枚举 400）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases?priority=P0", "", cookieHeader(tster))
	var p0 CaseListResponse
	_ = json.Unmarshal(w.Body.Bytes(), &p0)
	if p0.Total != 1 || p0.Items[0].Title != "账号锁定流程" {
		t.Fatalf("priority=P0 异常: %+v", p0)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases?priority=P9", "", cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 priority 过滤状态码 = %d, 期望 400", w.Code)
	}

	// module_id 过滤：只含直挂模块，不含其他模块
	if p := list("?module_id=" + loginMod.Id.String()); p.Total != 2 {
		t.Fatalf("module_id=登录 total = %d, 期望 2", p.Total)
	}

	// 分页：limit/offset + total（总数 4）
	if p := list(""); p.Total != 4 || len(p.Items) != 4 {
		t.Fatalf("全量列表异常: total=%d len=%d", p.Total, len(p.Items))
	}
	if p := list("?limit=2&offset=1"); p.Total != 4 || len(p.Items) != 2 || p.Items[0].Title != "密码找回" {
		t.Fatalf("分页异常: total=%d len=%d first=%s", p.Total, len(p.Items), p.Items[0].Title)
	}
	// 组合过滤：支付模块 + P1 → 支付_超时 与 账号注销（均 P1、均挂支付模块）
	if p := list("?module_id=" + pay.Id.String() + "&priority=P1"); p.Total != 2 || p.Items[0].Title != "支付_超时" {
		t.Fatalf("组合过滤异常: %+v", p)
	}
}

// TestCasePermissionMatrix 用例权限矩阵（项目成员制退役后）：read=所有登录用户；
// write/delete=身份门 cases:write/cases:delete（默认身份未配置=全开）→ 普通用户均可写；
// PAT scope 三层校验（scope → 身份门 → 存在性）。
func TestCasePermissionMatrix(t *testing.T) {
	engine, pm, tster, dev, viewer, outsider, project := m4Fixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	caseBody := fmt.Sprintf(`{"module_id":"%s","title":"矩阵用例","priority":"P1","steps":[{"step":"s","expected":"e"}]}`, mod.Id)

	// tester 写 → 201（身份门 cases:write 默认放行）
	w := createCaseRaw(t, engine, tster, project.Id, caseBody)
	if w.Code != http.StatusCreated {
		t.Fatalf("tester 建用例状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var tc CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &tc)

	// developer / viewer 写 → 201（默认身份未配置=不限）
	for _, who := range []*http.Cookie{dev, viewer} {
		w = createCaseRaw(t, engine, who, project.Id, fmt.Sprintf(`{"module_id":"%s","title":"普通用户用例","priority":"P2","steps":[{"step":"s","expected":"e"}]}`, mod.Id))
		if w.Code != http.StatusCreated {
			t.Fatalf("普通用户建用例状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
		}
	}
	// viewer 读 → 200；tester PATCH → 200（v2）；viewer PATCH → 200（v3）；tester DELETE → 204
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+tc.Id.String(), "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer GET 用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases", "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 列表用例状态码 = %d, 期望 200", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+tc.Id.String(), `{"title":"测试改标题","expected_version":1}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("tester PATCH 用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+tc.Id.String(), `{"title":"x","expected_version":2}`, cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer PATCH 用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/cases/"+tc.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNoContent {
		t.Fatalf("tester DELETE 用例状态码 = %d, 期望 204", w.Code)
	}

	// 非成员语义退役：局外人建/列表 → 201/200（read 全员可见、write 默认放行）
	w = createCaseRaw(t, engine, outsider, project.Id, caseBody)
	if w.Code != http.StatusCreated {
		t.Fatalf("局外人建用例状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases", "", cookieHeader(outsider))
	if w.Code != http.StatusOK {
		t.Fatalf("局外人列表用例状态码 = %d, 期望 200（read 全员可见）", w.Code)
	}

	// PAT scope：缺 cases:read → 读 403；缺 cases:write → 写 403（scope 校验先于角色判定）
	readPat := createPatAs(t, engine, pm, []string{"cases:read"})
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/cases",
		caseBody, map[string]string{"Authorization": "Bearer " + readPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cases:read PAT 建用例状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	// 缺 cases:read 的 PAT（只给 projects:read）→ 读用例 403
	projPat := createPatAs(t, engine, pm, []string{"projects:read"})
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases",
		"", map[string]string{"Authorization": "Bearer " + projPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("projects:read PAT 读用例状态码 = %d, 期望 403", w.Code)
	}
	// 只写不读的 PAT → GET 403
	writePat := createPatAs(t, engine, pm, []string{"cases:write"})
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases",
		"", map[string]string{"Authorization": "Bearer " + writePat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cases:write PAT 读用例状态码 = %d, 期望 403", w.Code)
	}
	// 未收紧 scope 的 PAT（默认全开）→ 读写 200/201
	fullPat := createPatAs(t, engine, pm, nil)
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases",
		"", map[string]string{"Authorization": "Bearer " + fullPat})
	if w.Code != http.StatusOK {
		t.Fatalf("默认全开 PAT 读用例状态码 = %d, 期望 200", w.Code)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/cases",
		caseBody, map[string]string{"Authorization": "Bearer " + fullPat})
	if w.Code != http.StatusCreated {
		t.Fatalf("默认全开 PAT 建用例状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
}

// TestProjectCode 项目短码：自动生成 P01→P02、指定短码、自动续号跳过自定义、
// 撞码 409、非法格式 400、PATCH 改码成功/撞码 409。
func TestProjectCode(t *testing.T) {
	engine, _ := newTestServer(t)
	pm := loginAdmin(t, engine)

	// 自动生成：P01 → P02
	p1 := createProjectAs(t, engine, pm, "项目一")
	if p1.Code != "P01" {
		t.Fatalf("首项目 code = %q, 期望 P01", p1.Code)
	}
	p2 := createProjectAs(t, engine, pm, "项目二")
	if p2.Code != "P02" {
		t.Fatalf("第二项目 code = %q, 期望 P02", p2.Code)
	}
	// 指定短码
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects", `{"name":"项目三","code":"EC"}`, cookieHeader(pm))
	if w.Code != http.StatusCreated {
		t.Fatalf("指定 code 建项目状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var p3 ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &p3)
	if p3.Code != "EC" {
		t.Fatalf("指定 code = %q, 期望 EC", p3.Code)
	}
	// 自动续号跳过自定义 EC：P03
	p4 := createProjectAs(t, engine, pm, "项目四")
	if p4.Code != "P03" {
		t.Fatalf("续号 code = %q, 期望 P03", p4.Code)
	}

	// 撞码 → 409
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects", `{"name":"项目五","code":"EC"}`, cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("撞 code 建项目状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	// 非法格式 → 400（数字开头/非法字符/超长；字母+小写已合法）
	for _, code := range []string{"1E", "E-C", "_a", "ABCDEFGHIJKLMNOPQ"} {
		w = doJSON(t, engine, http.MethodPost, "/api/v1/projects",
			`{"name":"x","code":"`+code+`"}`, cookieHeader(pm))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法 code %q 建项目状态码 = %d, 期望 400", code, w.Code)
		}
	}

	// 短码放宽（试用反馈第三批）：小写/混合大小写合法，区分大小写可与 EC 并存
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects", `{"name":"项目六","code":"Litmus"}`, cookieHeader(pm))
	if w.Code != http.StatusCreated {
		t.Fatalf("混合大小写 code 建项目状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var pLitmus ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &pLitmus)
	if pLitmus.Code != "Litmus" {
		t.Fatalf("混合大小写 code = %q, 期望 Litmus 原样保留", pLitmus.Code)
	}
	// 大小写敏感唯一：ec 与 EC 视为不同短码（SQLite/PG 唯一索引均区分大小写，既定语义）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects", `{"name":"项目七","code":"ec"}`, cookieHeader(pm))
	if w.Code != http.StatusCreated {
		t.Fatalf("小写 code 建项目状态码 = %d, 期望 201（与 EC 区分大小写）, 响应 %s", w.Code, w.Body.String())
	}

	// 小写码项目的用例编号前缀原样拼接不转大写（nextCaseNo 现状行为锚定）
	m := createModuleAs(t, engine, pm, pLitmus.Id, "模块", nil)
	c := createCaseAs(t, engine, pm, pLitmus.Id, m.Id, "小写前缀用例")
	if c.CaseNo != "Litmus-TC-001" {
		t.Fatalf("小写码项目用例编号 = %q, 期望 Litmus-TC-001（前缀原样）", c.CaseNo)
	}

	// PATCH 改 code 成功；撞码 409；非法 400
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+p3.Id.String(), `{"code":"SHOP"}`, cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH code 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patched ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.Code != "SHOP" {
		t.Fatalf("改后 code = %q, 期望 SHOP", patched.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+p1.Id.String(), `{"code":"P02"}`, cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("PATCH 撞 code 状态码 = %d, 期望 409", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+p1.Id.String(), `{"code":"1p"}`, cookieHeader(pm))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("PATCH 非法 code 状态码 = %d, 期望 400", w.Code)
	}
}

// TestDeleteCase 删除用例验收：级联删除其全部版本与缺陷↔用例关联；缺陷本体与计划项快照
// 保留（设计行为：计划执行读快照、缺陷独立存在）；developer 删 403（业务数据矩阵）。
func TestDeleteCase(t *testing.T) {
	engine, db, pm, tster, dev, _, _, project := plansFixture(t)

	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "账号锁定")
	// 存两个版本（创建 v1 + 保存 v2）
	w := patchCaseRaw(t, engine, tster, c1.Id, `{"title":"账号锁定（更新）","expected_version":1}`)
	if w.Code != http.StatusOK {
		t.Fatalf("保存第二版本状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	// 缺陷 + discovered 关联（用例删除时关联随被关联方消失）
	defect := createDefectAs(t, engine, tster, project.Id, "登录页验证码不刷新")
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+store.ID(defect.Id).String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"discovered"}`, c1.Id), cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("建缺陷用例关联状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	// 计划引用（CaseID 仅记录引用，无外键——删除后快照保留）
	plan := createPlanAs(t, engine, tster, project.Id, "冒烟计划", c1.Id)

	// developer 删 → 204（身份门 cases:delete 默认放行），级联断言随 tester 删除一并验证
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/cases/"+c1.Id.String(), "", cookieHeader(dev)); w.Code != http.StatusNoContent {
		t.Fatalf("developer 删用例状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+c1.Id.String(), "", cookieHeader(tster)); w.Code != http.StatusNotFound {
		t.Fatalf("developer 删除后 GET 用例状态码 = %d, 期望 404", w.Code)
	}

	// 重建同体量数据（上面 developer 已删），验证 tester 删除路径与级联
	c1r := createCaseAs(t, engine, tster, project.Id, mod.Id, "登录页验证码不刷新-重建")
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+store.ID(defect.Id).String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"discovered"}`, c1r.Id), cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("重建关联状态码 = %d, 期望 201", w.Code)
	}
	// tester 删 → 204
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/cases/"+c1r.Id.String(), "", cookieHeader(tster)); w.Code != http.StatusNoContent {
		t.Fatalf("删除用例状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+c1r.Id.String(), "", cookieHeader(tster)); w.Code != http.StatusNotFound {
		t.Fatalf("删除后 GET 用例状态码 = %d, 期望 404", w.Code)
	}

	// 级联清理：版本与关联归零
	var versions, links int64
	db.Model(&store.TestCaseVersion{}).Where("case_id IN (?)", []int64{int64(c1.Id), int64(c1r.Id)}).Count(&versions)
	db.Model(&store.DefectCaseLink{}).Where("case_id IN (?)", []int64{int64(c1.Id), int64(c1r.Id)}).Count(&links)
	if versions != 0 || links != 0 {
		t.Fatalf("删除后版本与关联应级联清零: versions=%d links=%d", versions, links)
	}

	// 设计行为保留：缺陷本体与计划项快照仍在（执行读快照不受影响）
	var defects, items int64
	db.Model(&store.Defect{}).Where("id = ?", int64(defect.Id)).Count(&defects)
	db.Model(&store.TestPlanItem{}).Where("plan_id = ?", int64(plan.Id)).Count(&items)
	if defects != 1 {
		t.Fatalf("缺陷本体应保留, 剩余 %d", defects)
	}
	if items != 1 {
		t.Fatalf("计划项快照应保留, 剩余 %d", items)
	}
	var snap string
	db.Model(&store.TestPlanItem{}).Where("plan_id = ?", int64(plan.Id)).Pluck("snapshot", &snap)
	if !strings.Contains(snap, "账号锁定") {
		t.Fatalf("计划项快照内容异常: %q", snap)
	}
}

func TestCaseInfoPreservesApprovedAgentProvenance(t *testing.T) {
	source := "agent"
	agentID, sessionID, runID := int64(801), int64(901), int64(902)
	info := caseInfoOf(&store.TestCase{Source: &source, SourceAgentID: &agentID, AgentSessionID: &sessionID, AgentRunID: &runID})
	if info.Source == nil || *info.Source != CaseInfoSourceAgent || info.SourceAgentId == nil || *info.SourceAgentId != "801" || info.AgentSessionId == nil || *info.AgentSessionId != "901" || info.AgentRunId == nil || *info.AgentRunId != "902" {
		t.Fatalf("approved case provenance was lost: %+v", info)
	}
}
