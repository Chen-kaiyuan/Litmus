package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// fetchUserFromList 以管理员拉 GET /api/v1/users 列表并取指定用户条目（job_role 列表透出验收用）。
func fetchUserFromList(t *testing.T, engine *gin.Engine, admin *http.Cookie, id store.ID) UserInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/users", "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("用户列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var users []UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &users); err != nil {
		t.Fatalf("解析用户列表失败: %v", err)
	}
	for _, u := range users {
		if u.Id == id {
			return u
		}
	}
	t.Fatalf("用户列表中未找到 id=%s", id.String())
	return UserInfo{}
}

// meOf 取当前登录用户 /auth/me 响应（job_role 会话透出验收用）。
func meOf(t *testing.T, engine *gin.Engine, who *http.Cookie) UserInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("/auth/me 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var me UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil {
		t.Fatalf("解析 /auth/me 失败: %v", err)
	}
	return me
}

// TestUserJobRoleThreeStates 用户身份 job_role 三态语义与权限验收（迁移 000013 / PATCH /users 扩展）：
// 传值生效（PATCH 响应、GET /users 列表、/auth/me 三处透出）→ 省略字段不动（只改 display_name，
// 三态隔离）→ 非管理员 PATCH 403（不落库）→ 显式 null 清空（列表与 /auth/me 均归 null）→
// 空串 400（校验错误文案）。
func TestUserJobRoleThreeStates(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)

	uID := createUserAs(t, engine, admin, "jr1", "身份用户")
	jr1 := login(t, engine, "jr1", userPassword)

	patchAs := func(who *http.Cookie, body string) *httptest.ResponseRecorder {
		t.Helper()
		return doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+uID.String(), body, cookieHeader(who))
	}

	// 传值生效：设置身份「研发」→ 200，PATCH 响应、GET /users 列表、/auth/me 均透出
	w := patchAs(admin, `{"job_role":"研发"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("设置 job_role 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patched UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &patched); err != nil {
		t.Fatalf("解析 PATCH 用户响应失败: %v", err)
	}
	if patched.JobRole == nil || *patched.JobRole != "研发" {
		t.Fatalf("PATCH 响应 job_role = %v, 期望 研发", patched.JobRole)
	}
	if u := fetchUserFromList(t, engine, admin, uID); u.JobRole == nil || *u.JobRole != "研发" {
		t.Fatalf("GET /users 列表 job_role = %v, 期望 研发", u.JobRole)
	}
	if me := meOf(t, engine, jr1); me.JobRole == nil || *me.JobRole != "研发" {
		t.Fatalf("/auth/me job_role = %v, 期望 研发", me.JobRole)
	}

	// 省略字段不动（三态隔离）：只改 display_name → 200，job_role 保持「研发」
	w = patchAs(admin, `{"display_name":"研发组长"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("只改 display_name 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if u := fetchUserFromList(t, engine, admin, uID); u.DisplayName != "研发组长" || u.JobRole == nil || *u.JobRole != "研发" {
		t.Fatalf("只改 display_name 后列表 (display_name, job_role) = (%q, %v), 期望 (研发组长, 研发)", u.DisplayName, u.JobRole)
	}
	if me := meOf(t, engine, jr1); me.DisplayName != "研发组长" || me.JobRole == nil || *me.JobRole != "研发" {
		t.Fatalf("只改 display_name 后 /auth/me (display_name, job_role) = (%q, %v), 期望 (研发组长, 研发)", me.DisplayName, me.JobRole)
	}

	// 非管理员 PATCH → 403（身份仅全局管理员可维护，篡改不落库）
	w = patchAs(jr1, `{"job_role":"越权身份"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("非管理员 PATCH 用户状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if u := fetchUserFromList(t, engine, admin, uID); u.JobRole == nil || *u.JobRole != "研发" {
		t.Fatalf("403 后列表 job_role = %v, 期望仍为 研发", u.JobRole)
	}

	// 显式 null 清空：GET /users 列表与 /auth/me 均变为 null
	w = patchAs(admin, `{"job_role":null}`)
	if w.Code != http.StatusOK {
		t.Fatalf("清空 job_role 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if u := fetchUserFromList(t, engine, admin, uID); u.JobRole != nil {
		t.Fatalf("清空后 GET /users 列表 job_role = %v, 期望 nil", u.JobRole)
	}
	if me := meOf(t, engine, jr1); me.JobRole != nil {
		t.Fatalf("清空后 /auth/me job_role = %v, 期望 nil", me.JobRole)
	}

	// 空串 → 400（校验错误文案）
	w = patchAs(admin, `{"job_role":""}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空串 job_role 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	var e Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("解析 400 错误体失败: %v, 响应 %s", err, w.Body.String())
	}
	if !strings.Contains(e.Message, "job_role") || !strings.Contains(e.Message, "空串") {
		t.Fatalf("空串 job_role 校验文案异常: %q", e.Message)
	}
}

// listUsersAs 以管理员拉用户列表（删除验收：断言列表是否含指定用户）。
func listUsersAs(t *testing.T, engine *gin.Engine, admin *http.Cookie) []UserInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/users", "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("用户列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var users []UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &users); err != nil {
		t.Fatalf("解析用户列表失败: %v", err)
	}
	return users
}

// TestDeleteUser 删除用户全链路验收：无引用用户删除成功（204、列表不含、其会话一并注销
// /auth/me 401）→ 未登录 401 / 非 admin 403（不落库）→ 删自己 409（文案含「当前登录」）→
// 不存在 404 → 被引用 409 带明细（项目成员身份 + 创建的项目，用户保留）→ 管理员防线
// （db 直造第二 admin 后删初始 admin 成功；仅剩一个 admin 时 409 最后一个管理员）。
func TestDeleteUser(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)
	adminID := adminUserID(t, db)

	deleteAs := func(who *http.Cookie, id store.ID) *httptest.ResponseRecorder {
		t.Helper()
		return doJSON(t, engine, http.MethodDelete, "/api/v1/users/"+id.String(), "", cookieHeader(who))
	}

	// 删自己（初始管理员）→ 409，文案含「当前登录」
	w := deleteAs(admin, store.ID(adminID))
	if w.Code != http.StatusConflict {
		t.Fatalf("删自己状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	var e Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("解析删自己 409 错误体失败: %v", err)
	}
	if !strings.Contains(e.Message, "当前登录") {
		t.Fatalf("删自己 409 文案异常: %q", e.Message)
	}

	// 未登录 401
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/users/"+store.ID(adminID).String(), "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录删用户状态码 = %d, 期望 401", w.Code)
	}

	// 非 admin 403（不落库：用户仍在列表）
	bystanderID := createUserAs(t, engine, admin, "by", "旁观用户")
	bystander := login(t, engine, "by", userPassword)
	if w := deleteAs(bystander, bystanderID); w.Code != http.StatusForbidden {
		t.Fatalf("非管理员删用户状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	found := false
	for _, u := range listUsersAs(t, engine, admin) {
		if u.Id == bystanderID {
			found = true
		}
	}
	if !found {
		t.Fatalf("403 后用户 %s 应仍在列表", bystanderID.String())
	}

	// 不存在用户 → 404
	if w := deleteAs(admin, store.ID(999)); w.Code != http.StatusNotFound {
		t.Fatalf("删不存在用户状态码 = %d, 期望 404", w.Code)
	}

	// 无引用用户删除成功：204、列表不含、其会话一并注销（/auth/me 401、sessions 清零）
	orphanID := createUserAs(t, engine, admin, "orphan", "无引用用户")
	orphan := login(t, engine, "orphan", userPassword)
	if w := deleteAs(admin, orphanID); w.Code != http.StatusNoContent {
		t.Fatalf("删无引用用户状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	for _, u := range listUsersAs(t, engine, admin) {
		if u.Id == orphanID {
			t.Fatalf("删除后用户列表不应再含 %s", orphanID.String())
		}
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(orphan)); w.Code != http.StatusUnauthorized {
		t.Fatalf("被删用户 /auth/me 状态码 = %d, 期望 401", w.Code)
	}
	var sessions int64
	db.Model(&store.Session{}).Where("user_id = ?", int64(orphanID)).Count(&sessions)
	if sessions != 0 {
		t.Fatalf("删除用户后应清空其会话, 剩余 %d", sessions)
	}

	// 被引用 → 409 带明细（创建的项目），用户仍在列表
	victimID := createUserAs(t, engine, admin, "victim", "被引用用户")
	projID := createProjectAs(t, engine, admin, "被引用项目").Id // 项目管理 admin 专属，归属转给 victim 模拟引用
	if err := db.Model(&store.Project{}).Where("id = ?", int64(projID)).Update("created_by", int64(victimID)).Error; err != nil {
		t.Fatalf("转移项目归属失败: %v", err)
	}
	w = deleteAs(admin, victimID)
	if w.Code != http.StatusConflict {
		t.Fatalf("删被引用用户状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("解析被引用 409 错误体失败: %v", err)
	}
	if !strings.Contains(e.Message, "项目 ×1") || !strings.Contains(e.Message, "请先转移数据归属") {
		t.Fatalf("被引用 409 文案应含引用明细: %q", e.Message)
	}
	found = false
	for _, u := range listUsersAs(t, engine, admin) {
		if u.Id == victimID {
			found = true
		}
	}
	if !found {
		t.Fatalf("被引用 409 后用户 %s 应仍在列表", victimID.String())
	}

	// 管理员防线：db 直造第二 admin → 删初始 admin 成功（其会话一并注销）
	secondID := createUserAs(t, engine, admin, "adm2", "第二管理员")
	if err := db.Model(&store.User{}).Where("id = ?", int64(secondID)).Update("is_admin", true).Error; err != nil {
		t.Fatalf("直改第二管理员失败: %v", err)
	}
	admin2 := login(t, engine, "adm2", userPassword)
	if w := deleteAs(admin2, store.ID(adminID)); w.Code != http.StatusNoContent {
		t.Fatalf("删初始管理员状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(admin)); w.Code != http.StatusUnauthorized {
		t.Fatalf("被删管理员 /auth/me 状态码 = %d, 期望 401", w.Code)
	}

	// 仅剩一个 admin（adm2）时删除 → 409 最后一个管理员。
	// 会话身份实时读库，HTTP 层无法构造「actor 是 admin 且库内仅剩目标一个 admin」的窗口，
	// 故直调 service 以手工 Identity 验证该兜底防线。
	err := service.NewUserService(db).DeleteUser(
		&service.Identity{UserID: adminID, IsAdmin: true, Source: service.SourceWeb}, int64(secondID))
	if !errors.Is(err, service.ErrConflict) || !strings.Contains(err.Error(), "最后一个管理员") {
		t.Fatalf("仅剩一个管理员时应 409 最后一个管理员, 实际 %v", err)
	}
}

// TestSearchUsers 用户前缀搜索验收（GET /api/v1/users?query=）：admin 与非 admin 带 query
// 均 200 且命中（username 前缀 zhang / display_name 前缀 张）→ 空结果返回 []（非 null）→
// 非 admin 无 query 返回 200 全量 UserBrief（新语义：全量列表供显示名映射/指派人候选）→
// 未登录 401 → query 空串/超长 400 → 响应仅精简字段
// （id/username/display_name/job_role，无 is_admin 等）且 LIMIT 20 按 username 排序。
func TestSearchUsers(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)

	zhangID := createUserAs(t, engine, admin, "zhangsan", "张三")
	createUserAs(t, engine, admin, "lisi", "李四")
	zhang := login(t, engine, "zhangsan", userPassword) // 非 admin 搜索者

	searchAs := func(who *http.Cookie, q string) *httptest.ResponseRecorder {
		t.Helper()
		return doJSON(t, engine, http.MethodGet, "/api/v1/users?query="+url.QueryEscape(q), "", cookieHeader(who))
	}

	// admin 带 query → 200 命中 username 前缀（zhang → zhangsan，不含 lisi）
	w := searchAs(admin, "zhang")
	if w.Code != http.StatusOK {
		t.Fatalf("admin 搜索状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var hits []UserBrief
	if err := json.Unmarshal(w.Body.Bytes(), &hits); err != nil {
		t.Fatalf("解析搜索响应失败: %v", err)
	}
	if len(hits) != 1 || hits[0].Id != zhangID || hits[0].Username != "zhangsan" || hits[0].DisplayName != "张三" {
		t.Fatalf("query=zhang 命中异常: %+v, 期望仅 zhangsan", hits)
	}

	// 非 admin 带 query → 同样 200（核心需求：任何登录用户可搜索），命中 display_name 前缀（张）
	w = searchAs(zhang, "张")
	if w.Code != http.StatusOK {
		t.Fatalf("非 admin 搜索状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	hits = nil
	if err := json.Unmarshal(w.Body.Bytes(), &hits); err != nil {
		t.Fatalf("解析搜索响应失败: %v", err)
	}
	if len(hits) != 1 || hits[0].Id != zhangID {
		t.Fatalf("query=张 命中异常: %+v, 期望仅 zhangsan（显示名前缀）", hits)
	}

	// 响应为精简字段集合：仅 id/username/display_name/job_role（无 is_admin 等全量字段）
	var rawHits []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rawHits); err != nil {
		t.Fatalf("解析搜索原始响应失败: %v", err)
	}
	if len(rawHits) != 1 {
		t.Fatalf("query=张 原始命中数 = %d, 期望 1", len(rawHits))
	}
	got := map[string]bool{}
	for k := range rawHits[0] {
		got[k] = true
	}
	want := map[string]bool{"id": true, "username": true, "display_name": true, "job_role": true}
	if len(got) != len(want) {
		t.Fatalf("搜索响应字段集合异常: %v, 期望 %v", got, want)
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("搜索响应缺少字段 %q, 实际字段 %v", k, got)
		}
	}

	// 空结果 → 200 且为 []（非 null）
	w = searchAs(admin, "nobody-prefix")
	if w.Code != http.StatusOK {
		t.Fatalf("空结果搜索状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if body := strings.TrimSpace(w.Body.String()); body != "[]" {
		t.Fatalf("空结果响应体 = %q, 期望 []", body)
	}

	// 非 admin 无 query → 200 全量精简列表（新语义：全量列表替代原项目成员列表，
	// 供显示名映射/指派人候选选择；仅 admin 返回 UserInfo 全量字段）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/users", "", cookieHeader(zhang))
	if w.Code != http.StatusOK {
		t.Fatalf("非 admin 无 query 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var briefs []UserBrief
	if err := json.Unmarshal(w.Body.Bytes(), &briefs); err != nil {
		t.Fatalf("解析非 admin 全量列表失败: %v", err)
	}
	if len(briefs) != 3 { // admin/zhangsan/lisi
		t.Fatalf("非 admin 全量列表条数 = %d, 期望 3", len(briefs))
	}
	var rawBriefs []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rawBriefs); err != nil {
		t.Fatalf("解析非 admin 全量原始响应失败: %v", err)
	}
	for _, rb := range rawBriefs {
		if _, has := rb["is_admin"]; has {
			t.Fatalf("非 admin 全量列表不应含 is_admin 等全量字段: %v", rb)
		}
	}

	// 未登录（带 query）→ 401
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/users?query=zhang", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录搜索状态码 = %d, 期望 401, 响应 %s", w.Code, w.Body.String())
	}

	// query 空串 / 纯空格 / 超 64 字符 → 400
	for _, q := range []string{"", "   ", strings.Repeat("a", 65)} {
		if w := searchAs(admin, q); w.Code != http.StatusBadRequest {
			t.Fatalf("query=%q 状态码 = %d, 期望 400, 响应 %s", q, w.Code, w.Body.String())
		}
	}
}
