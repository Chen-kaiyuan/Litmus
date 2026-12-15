package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const userPassword = "pass-123456"

// cookieHeader 组装会话 cookie 请求头。
func cookieHeader(c *http.Cookie) map[string]string {
	return map[string]string{"Cookie": c.Name + "=" + c.Value}
}

// createUserAs 以管理员身份创建用户并断言 201。
func createUserAs(t *testing.T, engine *gin.Engine, admin *http.Cookie, username, displayName string) store.ID {
	t.Helper()
	w := doJSON(t, engine, http.MethodPost, "/api/v1/users",
		`{"username":"`+username+`","password":"`+userPassword+`","display_name":"`+displayName+`"}`,
		cookieHeader(admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建用户 %s 状态码 = %d, 期望 201, 响应 %s", username, w.Code, w.Body.String())
	}
	var u UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil {
		t.Fatalf("解析创建用户响应失败: %v", err)
	}
	return u.Id
}

// createProjectAs 以管理员身份创建项目并断言 201（项目管理 admin 专属，MR-12 项目成员制退役）。
func createProjectAs(t *testing.T, engine *gin.Engine, who *http.Cookie, name string) ProjectInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects",
		`{"name":"`+name+`","description":"矩阵测试项目"}`, cookieHeader(who))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建项目 %s 状态码 = %d, 期望 201, 响应 %s", name, w.Code, w.Body.String())
	}
	var p ProjectInfo
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("解析创建项目响应失败: %v", err)
	}
	return p
}

// createProjectBody 创建项目返回原始响应体（ID 字符串断言用）。
func createProjectBody(t *testing.T, engine *gin.Engine, who *http.Cookie, name string) string {
	t.Helper()
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects",
		`{"name":"`+name+`"}`, cookieHeader(who))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建项目 %s 状态码 = %d, 期望 201, 响应 %s", name, w.Code, w.Body.String())
	}
	return w.Body.String()
}

// createPatAs 以指定用户创建 PAT（scopes 传 nil 表示默认全开），返回明文 token。
func createPatAs(t *testing.T, engine *gin.Engine, who *http.Cookie, scopes []string) string {
	t.Helper()
	body := `{"name":"矩阵测试令牌"}`
	if scopes != nil {
		b, _ := json.Marshal(scopes)
		body = `{"name":"矩阵测试令牌","scopes":` + string(b) + `}`
	}
	w := doJSON(t, engine, http.MethodPost, "/api/v1/pat", body, cookieHeader(who))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 PAT 状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var created PatCreated
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("解析创建 PAT 响应失败: %v", err)
	}
	return created.Token
}

// assertIDString 断言 JSON 对象响应中指定字段以带引号字符串出现（ID 字符串化验收）。
func assertIDString(t *testing.T, body, field string) {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("解析响应 JSON 失败: %v, 响应 %s", err, body)
	}
	raw, ok := m[field]
	if !ok || len(raw) == 0 || raw[0] != '"' {
		t.Fatalf("响应字段 %s 应为带引号字符串, 实际 %s", field, string(raw))
	}
}

// TestProjectAccessMatrix 接口级权限验收（身份权限制，MR-12 项目成员制退役）：
// 项目业务数据读=所有登录用户可见全部项目；项目建/改/删=全局管理员专属；
// 成员管理接口整体删除（路由 404）；PAT scope 第一道校验不变；未收紧 scope 默认全开。
// 业务资源（用例/缺陷等）的身份门收窄见 identity_perm_test.go。
func TestProjectAccessMatrix(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)

	createUserAs(t, engine, admin, "u1", "普通用户一")
	createUserAs(t, engine, admin, "u2", "普通用户二")
	u1 := login(t, engine, "u1", userPassword)
	u2 := login(t, engine, "u2", userPassword)

	// ID 字符串化：创建用户响应中 id 为带引号字符串
	w := doJSON(t, engine, http.MethodPost, "/api/v1/users",
		`{"username":"u3","password":"`+userPassword+`"}`, cookieHeader(admin))
	assertIDString(t, w.Body.String(), "id")

	// 非管理员创建项目 → 403（项目管理 admin 专属）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects",
		`{"name":"拒绝项目"}`, cookieHeader(u1))
	if w.Code != http.StatusForbidden {
		t.Fatalf("非管理员创建项目状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}

	proj := createProjectAs(t, engine, admin, "电商平台")
	assertIDString(t, createProjectBody(t, engine, admin, "断言用"), "id")

	// 普通用户（无"成员"概念）GET 项目 200，响应不再含 my_role
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+proj.Id.String(), "", cookieHeader(u1))
	if w.Code != http.StatusOK {
		t.Fatalf("普通用户 GET 项目状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"my_role"`) {
		t.Fatalf("项目详情响应不应再含 my_role 字段: %s", w.Body.String())
	}
	var got ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	assertIDString(t, w.Body.String(), "id")
	assertIDString(t, w.Body.String(), "created_by")

	// 列表可见性：另一普通用户 GET /projects 也能看到该项目（全员可见全部项目）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects", "", cookieHeader(u2))
	if w.Code != http.StatusOK {
		t.Fatalf("普通用户项目列表状态码 = %d, 期望 200", w.Code)
	}
	var list []ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	found := false
	for _, p := range list {
		if p.Id == proj.Id {
			found = true
		}
	}
	if !found {
		t.Fatalf("普通用户项目列表应含项目 %s", proj.Id.String())
	}

	// 普通用户 PATCH/DELETE 项目 → 403（项目管理 admin 专属）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+proj.Id.String(),
		`{"name":"改名"}`, cookieHeader(u1))
	if w.Code != http.StatusForbidden {
		t.Fatalf("普通用户 PATCH 项目状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/projects/"+proj.Id.String(), "", cookieHeader(u1))
	if w.Code != http.StatusForbidden {
		t.Fatalf("普通用户 DELETE 项目状态码 = %d, 期望 403", w.Code)
	}

	// 成员管理接口已整体删除：GET/POST members → 404（路由不存在）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+proj.Id.String()+"/members", "", cookieHeader(admin))
	if w.Code != http.StatusNotFound {
		t.Fatalf("成员列表接口已删除, 状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+proj.Id.String()+"/members",
		`{"user_id":"1","role":"tester"}`, cookieHeader(admin))
	if w.Code != http.StatusNotFound {
		t.Fatalf("添加成员接口已删除, 状态码 = %d, 期望 404", w.Code)
	}

	// 管理员 PATCH 项目 200
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+proj.Id.String(),
		`{"name":"电商平台v2"}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("管理员 PATCH 项目状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var updated ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &updated)
	if updated.Name != "电商平台v2" {
		t.Fatalf("项目名未更新: %s", updated.Name)
	}

	// PAT 缺 projects scope → 403（scope 第一道校验不变）
	scopedPat := createPatAs(t, engine, admin, []string{"cases:read"})
	patHeader := map[string]string{"Authorization": "Bearer " + scopedPat}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+proj.Id.String(), "", patHeader)
	if w.Code != http.StatusForbidden {
		t.Fatalf("缺 scope PAT GET 项目状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	// 写操作同样 403
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+proj.Id.String(),
		`{"name":"x"}`, patHeader)
	if w.Code != http.StatusForbidden {
		t.Fatalf("缺 scope PAT PATCH 项目状态码 = %d, 期望 403", w.Code)
	}

	// 未收紧 scope 的 PAT（默认全开）→ 200（沿用 MR-2 语义）
	fullPat := createPatAs(t, engine, admin, nil)
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+proj.Id.String(),
		"", map[string]string{"Authorization": "Bearer " + fullPat})
	if w.Code != http.StatusOK {
		t.Fatalf("默认全开 PAT GET 项目状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
}

// TestUserManagementAdminOnly 用户管理写操作仅全局管理员可用；重名 409；
// 改显示名/重置密码生效；用户列表非管理员返回 UserBrief 全量（显示名解析/指派人选择需要）。
func TestUserManagementAdminOnly(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)

	// 非管理员创建用户 → 403（先由管理员造一个普通用户）
	_ = createUserAs(t, engine, admin, "u1", "普通用户")
	u1 := login(t, engine, "u1", userPassword)
	w := doJSON(t, engine, http.MethodPost, "/api/v1/users",
		`{"username":"u2","password":"`+userPassword+`"}`, cookieHeader(u1))
	if w.Code != http.StatusForbidden {
		t.Fatalf("普通用户创建用户状态码 = %d, 期望 403", w.Code)
	}
	// 非管理员用户列表 → 200（UserBrief 全量，身份权限制：项目成员制退役后
	// 显示名解析与缺陷指派人选择需要全量用户简表）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/users", "", cookieHeader(u1))
	if w.Code != http.StatusOK {
		t.Fatalf("普通用户列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var briefs []UserBrief
	_ = json.Unmarshal(w.Body.Bytes(), &briefs)
	if len(briefs) != 2 { // admin + u1
		t.Fatalf("普通用户可见用户数 = %d, 期望 2", len(briefs))
	}

	// 重名 → 409
	w = doJSON(t, engine, http.MethodPost, "/api/v1/users",
		`{"username":"u1","password":"`+userPassword+`"}`, cookieHeader(admin))
	if w.Code != http.StatusConflict {
		t.Fatalf("重名创建用户状态码 = %d, 期望 409", w.Code)
	}

	// 管理员列表包含全部用户
	w = doJSON(t, engine, http.MethodGet, "/api/v1/users", "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("管理员用户列表状态码 = %d, 期望 200", w.Code)
	}
	var users []UserInfo
	_ = json.Unmarshal(w.Body.Bytes(), &users)
	if len(users) != 2 { // admin + u1
		t.Fatalf("用户数 = %d, 期望 2", len(users))
	}

	// 改显示名 + 重置密码
	var u1Info UserInfo
	for _, u := range users {
		if u.Username == "u1" {
			u1Info = u
		}
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+u1Info.Id.String(),
		`{"display_name":"新名字","password":"new-pass-654321"}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("更新用户状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	// 新密码可登录、显示名已更新
	login(t, engine, "u1", "new-pass-654321")
	var me UserInfo
	req := doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(login(t, engine, "u1", "new-pass-654321")))
	_ = json.Unmarshal(req.Body.Bytes(), &me)
	if me.DisplayName != "新名字" {
		t.Fatalf("显示名 = %q, 期望 新名字", me.DisplayName)
	}

	// job_role 三态：传值生效（/auth/me 透出）→ null 清空 → 空串 400
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+u1Info.Id.String(),
		`{"job_role":"测试"}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("设置 job_role 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	req = doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(login(t, engine, "u1", "new-pass-654321")))
	_ = json.Unmarshal(req.Body.Bytes(), &me)
	if me.JobRole == nil || *me.JobRole != "测试" {
		t.Fatalf("job_role = %v, 期望 测试", me.JobRole)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+u1Info.Id.String(),
		`{"job_role":null}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("清空 job_role 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	req = doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(login(t, engine, "u1", "new-pass-654321")))
	_ = json.Unmarshal(req.Body.Bytes(), &me)
	if me.JobRole != nil {
		t.Fatalf("清空后 job_role = %v, 期望 nil", me.JobRole)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+u1Info.Id.String(),
		`{"job_role":""}`, cookieHeader(admin))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空串 job_role 状态码 = %d, 期望 400", w.Code)
	}

	// 空 PATCH → 400；不存在用户 → 404；ID 格式非法 → 400
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+u1Info.Id.String(), `{}`, cookieHeader(admin))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空 PATCH 状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/users/999", `{"display_name":"x"}`, cookieHeader(admin))
	if w.Code != http.StatusNotFound {
		t.Fatalf("更新不存在用户状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/users/not-a-number", `{"display_name":"x"}`, cookieHeader(admin))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法用户 ID 状态码 = %d, 期望 400", w.Code)
	}
}

// TestProjectLifecycle 项目生命周期（身份权限制）：全员可见全部项目、非管理员管理操作
// 403、管理员改名生效、删除级联、不存在 404、非法 ID 400。
func TestProjectLifecycle(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)

	createUserAs(t, engine, admin, "mb2", "成员二")
	member := login(t, engine, "mb2", userPassword)

	proj := createProjectAs(t, engine, admin, "项目甲")
	projB := createProjectAs(t, engine, admin, "项目乙")

	// 列表：所有登录用户可见全部项目
	w := doJSON(t, engine, http.MethodGet, "/api/v1/projects", "", cookieHeader(member))
	if w.Code != http.StatusOK {
		t.Fatalf("普通用户项目列表状态码 = %d, 期望 200", w.Code)
	}
	var list []ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 2 {
		t.Fatalf("普通用户项目列表应含全部 2 个项目, 实际 %d", len(list))
	}

	// 非管理员 PATCH/DELETE → 403（项目管理 admin 专属）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+proj.Id.String(),
		`{"name":"越权改名"}`, cookieHeader(member))
	if w.Code != http.StatusForbidden {
		t.Fatalf("非管理员 PATCH 项目状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/projects/"+proj.Id.String(), "", cookieHeader(member))
	if w.Code != http.StatusForbidden {
		t.Fatalf("非管理员 DELETE 项目状态码 = %d, 期望 403", w.Code)
	}

	// 管理员 PATCH → 200
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+proj.Id.String(),
		`{"name":"项目甲v2"}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("管理员 PATCH 项目状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var updated ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &updated)
	if updated.Name != "项目甲v2" {
		t.Fatalf("项目名未更新: %s", updated.Name)
	}

	// 管理员删除项目 → 204，删除后 GET → 404
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/projects/"+projB.Id.String(), "", cookieHeader(admin))
	if w.Code != http.StatusNoContent {
		t.Fatalf("删除项目状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	var leftover int64
	db.Model(&store.Project{}).Where("id = ?", int64(projB.Id)).Count(&leftover)
	if leftover != 0 {
		t.Fatalf("删除项目后 projects 表应无残留, 剩余 %d", leftover)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+projB.Id.String(), "", cookieHeader(admin))
	if w.Code != http.StatusNotFound {
		t.Fatalf("删除后 GET 项目状态码 = %d, 期望 404", w.Code)
	}

	// 不存在的项目 ID → 404；非法格式 → 400
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/999", "", cookieHeader(admin))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在项目 GET 状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/abc", "", cookieHeader(admin))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法项目 ID 状态码 = %d, 期望 400", w.Code)
	}
}

// TestProjectAudit 项目操作有审计记录（routeActions 语义化动作）。
func TestProjectAudit(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)

	proj := createProjectAs(t, engine, admin, "审计项目")
	var count int64
	db.Model(&store.AuditLog{}).Where("action = ?", "project.create").Count(&count)
	if count != 1 {
		t.Fatalf("project.create 审计记录数 = %d, 期望 1", count)
	}
	doJSON(t, engine, http.MethodGet, "/api/v1/projects", "", cookieHeader(admin))
	db.Model(&store.AuditLog{}).Where("action = ?", "project.list").Count(&count)
	if count != 1 {
		t.Fatalf("project.list 审计记录数 = %d, 期望 1", count)
	}
	_ = proj
}

// TestDeleteProjectCascade 项目删除显式级联验收（修复：带计划/缺陷的项目撞无 ON DELETE
// 外键 500）：API 造全链数据（模块/用例×2 版本/计划+执行结果/缺陷+评论+case link/挂载附件）
// + db 直插 AI 会话/计划行/草稿、缺陷草稿、AI 分析、知识库目录与文档、环境关联 →
// DELETE 204 → 逐表断言计数归零（含 FTS 表）；附件行保留且 plan_item_id 被 SET NULL 摘挂、
// 环境本体保留（跨项目共享）；普通用户删 403（项目管理 admin 专属）、不存在 404。
func TestDeleteProjectCascade(t *testing.T) {
	engine, db, _, tster, _, _, outsider, project := plansFixture(t)
	admin := loginAdmin(t, engine)
	pmID := int64(userIDByName(t, engine, "pm"))

	// API 造全链数据：模块 → 用例（+第二版本）→ 计划 + 执行结果 → 缺陷 + 评论 + case link
	mod := createModuleAs(t, engine, tster, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "账号锁定")
	w := patchCaseRaw(t, engine, tster, c1.Id, `{"title":"账号锁定（更新）","expected_version":1}`)
	if w.Code != http.StatusOK {
		t.Fatalf("保存第二版本状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	plan := createPlanAs(t, engine, tster, project.Id, "冒烟计划", c1.Id)
	itemID := store.ID(plan.Items[0].Id)
	_ = submitAndCheck(t, engine, tster, store.ID(plan.Id), itemID,
		`{"steps":[{"no":1,"result":"failed","actual":"未提示锁定"}]}`)
	defect := createDefectAs(t, engine, tster, project.Id, "登录页验证码不刷新")
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+store.ID(defect.Id).String()+"/comments",
		`{"content":"复现确认"}`, cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("建缺陷评论状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+store.ID(defect.Id).String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"discovered"}`, c1.Id), cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("建缺陷用例关联状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	// 附件挂计划项（验证 ON DELETE SET NULL：删后附件行保留且被摘挂）
	att := uploadFileAs(t, engine, tster, "run.log", []byte("console output"), &itemID)

	// db 直插：AI 会话 + 计划行 + 用例草稿、缺陷草稿、缺陷 AI 分析、知识库目录 + 文档、环境 + 关联
	pid := int64(project.Id)
	session := store.AIGenerationSession{ProjectID: pid, CreatedBy: pmID, PRDSource: "direct",
		PRDContent: "PRD 全文", Status: "plan_review", ProviderType: "mock", Model: "mock"}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("直插 AI 会话失败: %v", err)
	}
	aiItem := store.AIPlanItem{SessionID: session.ID, ModuleName: "登录", Scope: "全链路", Priority: "P1"}
	if err := db.Create(&aiItem).Error; err != nil {
		t.Fatalf("直插 AI 计划行失败: %v", err)
	}
	if err := db.Create(&store.AICaseDraft{SessionID: session.ID, PlanItemID: aiItem.ID,
		Title: "草稿用例", Priority: "P1"}).Error; err != nil {
		t.Fatalf("直插 AI 用例草稿失败: %v", err)
	}
	if err := db.Create(&store.DefectDraft{ProjectID: pid, SourceItemID: int64(itemID),
		Title: "草稿缺陷", ReproSteps: "复现步骤", Status: "open", CreatedBy: pmID}).Error; err != nil {
		t.Fatalf("直插缺陷草稿失败: %v", err)
	}
	if err := db.Create(&store.DefectAIAnalysis{DefectID: int64(defect.Id), ContentMD: "AI 分析",
		ProviderType: "mock", Model: "mock", CreatedBy: pmID}).Error; err != nil {
		t.Fatalf("直插缺陷 AI 分析失败: %v", err)
	}
	if err := db.Create(&store.KnowledgeNode{ProjectID: pid, Name: "设计文档", Path: "设计文档",
		CreatedBy: pmID}).Error; err != nil {
		t.Fatalf("直插知识库目录失败: %v", err)
	}
	if err := db.Create(&store.KnowledgeDoc{ProjectID: pid, Title: "登录设计",
		ContentMd: "登录模块设计", CreatedBy: pmID}).Error; err != nil {
		t.Fatalf("直插知识库文档失败: %v", err)
	}
	env := store.Env{Name: "级联测试环境", Status: "enabled", CreatedBy: pmID}
	if err := db.Create(&env).Error; err != nil {
		t.Fatalf("直插环境失败: %v", err)
	}
	if err := db.Create(&store.EnvProject{EnvID: env.ID, ProjectID: pid}).Error; err != nil {
		t.Fatalf("直插环境关联失败: %v", err)
	}

	// 权限前置断言：普通用户删 403（项目管理 admin 专属）、不存在 404（在删除主体前完成，项目仍在）
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/projects/"+project.Id.String(), "", cookieHeader(tster)); w.Code != http.StatusForbidden {
		t.Fatalf("普通用户删项目状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/projects/"+project.Id.String(), "", cookieHeader(outsider)); w.Code != http.StatusForbidden {
		t.Fatalf("普通用户（局外人）删项目状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/projects/999", "", cookieHeader(admin)); w.Code != http.StatusNotFound {
		t.Fatalf("删不存在项目状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}

	// admin 删除 → 204
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/projects/"+project.Id.String(), "", cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("删项目状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}

	// 逐表断言计数归零（18 步级联覆盖的业务表）
	for _, tc := range []struct {
		label string
		model any
		where string
	}{
		{"缺陷评论", &store.DefectComment{}, "defect_id = ?"},
		{"缺陷用例关联", &store.DefectCaseLink{}, "defect_id = ?"},
		{"缺陷 AI 分析", &store.DefectAIAnalysis{}, "defect_id = ?"},
		{"缺陷", &store.Defect{}, "project_id = ?"},
		{"计划步骤结果", &store.TestPlanStepResult{}, "plan_item_id = ?"},
		{"计划项", &store.TestPlanItem{}, "plan_id = ?"},
		{"测试计划", &store.TestPlan{}, "project_id = ?"},
		{"AI 用例草稿", &store.AICaseDraft{}, "session_id = ?"},
		{"AI 计划行", &store.AIPlanItem{}, "session_id = ?"},
		{"AI 会话", &store.AIGenerationSession{}, "project_id = ?"},
		{"缺陷草稿", &store.DefectDraft{}, "project_id = ?"},
		{"知识库文档", &store.KnowledgeDoc{}, "project_id = ?"},
		{"知识库目录", &store.KnowledgeNode{}, "project_id = ?"},
		{"用例版本", &store.TestCaseVersion{}, "case_id = ?"},
		{"用例", &store.TestCase{}, "project_id = ?"},
		{"模块", &store.Module{}, "project_id = ?"},
		{"环境关联", &store.EnvProject{}, "project_id = ?"},
		{"项目", &store.Project{}, "id = ?"},
	} {
		var n int64
		arg := any(pid)
		if tc.label == "缺陷评论" || tc.label == "缺陷用例关联" || tc.label == "缺陷 AI 分析" {
			arg = int64(defect.Id)
		} else if tc.label == "计划步骤结果" || tc.label == "计划项" {
			arg = int64(plan.Id)
		} else if tc.label == "用例版本" {
			arg = int64(c1.Id)
		} else if tc.label == "AI 用例草稿" || tc.label == "AI 计划行" {
			arg = session.ID
		}
		db.Model(tc.model).Where(tc.where, arg).Count(&n)
		if n != 0 {
			t.Fatalf("删除项目后%s应清零, 剩余 %d", tc.label, n)
		}
	}
	// FTS 表随触发器自动清零
	var fts int64
	db.Raw("SELECT count(*) FROM knowledge_docs_fts").Scan(&fts)
	if fts != 0 {
		t.Fatalf("删除项目后 FTS 表应清零, 剩余 %d", fts)
	}

	// 附件行保留且 plan_item_id 被 SET NULL 摘挂；环境本体保留（跨项目共享）
	var atts []store.Attachment
	db.Where("id = ?", int64(att.Id)).Find(&atts)
	if len(atts) != 1 || atts[0].PlanItemID != nil {
		t.Fatalf("删除项目后附件应保留且被摘挂: %d 行, plan_item_id=%v", len(atts), atts[0].PlanItemID)
	}
	var envCount int64
	db.Model(&store.Env{}).Where("id = ?", env.ID).Count(&envCount)
	if envCount != 1 {
		t.Fatalf("环境本体应保留（跨项目共享）, 剩余 %d", envCount)
	}
}
