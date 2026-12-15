package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// loadJobRoleFromDB 库直读身份行（每次用全新变量：GORM 对 NULL 列不回写 Scanner 字段，
// 复用旧变量会残留上次扫描值，导致误判清空失败）。
func loadJobRoleFromDB(t *testing.T, db *gorm.DB, id int64) store.JobRole {
	t.Helper()
	var role store.JobRole
	if err := db.First(&role, id).Error; err != nil {
		t.Fatalf("查询身份失败: %v", err)
	}
	return role
}

// listJobRolesAs 以指定身份拉身份字典列表并断言 200。
func listJobRolesAs(t *testing.T, engine *gin.Engine, who *http.Cookie) []JobRoleInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/job-roles", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("身份字典列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var roles []JobRoleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &roles); err != nil {
		t.Fatalf("解析身份字典列表失败: %v", err)
	}
	return roles
}

// jobRoleNames 取列表中的身份名集合。
func jobRoleNames(roles []JobRoleInfo) map[string]bool {
	names := make(map[string]bool, len(roles))
	for _, r := range roles {
		names[r.Name] = true
	}
	return names
}

// findJobRoleID 按名取字典项 ID（不存在时 t.Fatal）。
func findJobRoleID(t *testing.T, engine *gin.Engine, admin *http.Cookie, name string) store.ID {
	t.Helper()
	for _, r := range listJobRolesAs(t, engine, admin) {
		if r.Name == name {
			return r.Id
		}
	}
	t.Fatalf("身份字典中未找到「%s」", name)
	return 0
}

// decodeErrorMessage 解析标准错误体并取 message（用于断言文案）。
func decodeErrorMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var e Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("解析错误体失败: %v, 响应 %s", err, w.Body.String())
	}
	return e.Message
}

// TestJobRoleCrud 身份字典 CRUD 全链路验收：GET 种子（默认六项）→ POST 新增 201 / 撞名 409 →
// PATCH 改名 200 且引用用户 job_role 同步 / 撞名 409 → DELETE 无引用 204（列表不含）/
// 被引用 409（文案带使用人数）。
func TestJobRoleCrud(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)

	// 种子：默认七项（产品/研发/测试/设计/运维/其他 + 访客）均存在
	roles := listJobRolesAs(t, engine, admin)
	if len(roles) < 7 {
		t.Fatalf("种子身份数 = %d, 期望 ≥7", len(roles))
	}
	names := jobRoleNames(roles)
	for _, want := range []string{"产品", "研发", "测试", "设计", "运维", "其他", "访客"} {
		if !names[want] {
			t.Fatalf("种子应含「%s」, 实际 %v", want, names)
		}
	}
	// 访客种子自带九资源只读权限（Lark 建号默认身份）
	for _, r := range roles {
		if r.Name != "访客" {
			continue
		}
		if r.Permissions == nil || len(*r.Permissions) != 9 {
			t.Fatalf("「访客」种子权限 = %v, 期望九资源只读", r.Permissions)
		}
		for _, want := range []string{"projects:read", "cases:read", "codes:read"} {
			if !slices.Contains(*r.Permissions, want) {
				t.Fatalf("「访客」种子权限缺 %q: %v", want, *r.Permissions)
			}
		}
		break
	}

	// 新增 → 201（user_count=0，created_by null）
	w := doJSON(t, engine, http.MethodPost, "/api/v1/job-roles", `{"name":"架构师"}`, cookieHeader(admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("新增身份状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var created JobRoleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("解析新增身份响应失败: %v", err)
	}
	if created.Name != "架构师" || created.UserCount != 0 || created.CreatedBy != nil {
		t.Fatalf("新增身份字段异常: %+v", created)
	}
	architectID := created.Id

	// 重名 → 409（文案含「已存在」）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/job-roles", `{"name":"架构师"}`, cookieHeader(admin))
	if w.Code != http.StatusConflict {
		t.Fatalf("重名新增状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); !strings.Contains(msg, "已存在") || !strings.Contains(msg, "架构师") {
		t.Fatalf("重名 409 文案异常: %q", msg)
	}

	// 改名：先给用户设旧身份「架构师」，改成「首席架构师」后 users.job_role 同步
	uID := createUserAs(t, engine, admin, "jrc1", "字典用户")
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+uID.String(), `{"job_role":"架构师"}`, cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("设置用户身份状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+architectID.String(), `{"name":"首席架构师"}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("改名状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var renamed JobRoleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &renamed); err != nil {
		t.Fatalf("解析改名响应失败: %v", err)
	}
	if renamed.Name != "首席架构师" {
		t.Fatalf("改名响应 name = %q, 期望 首席架构师", renamed.Name)
	}
	var u store.User
	if err := db.First(&u, "id = ?", int64(uID)).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if u.JobRole == nil || *u.JobRole != "首席架构师" {
		t.Fatalf("字典改名后用户 job_role = %v, 期望同步为 首席架构师", u.JobRole)
	}

	// 撞名 → 409（改成种子已有的「产品」）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+architectID.String(), `{"name":"产品"}`, cookieHeader(admin))
	if w.Code != http.StatusConflict {
		t.Fatalf("撞名改名状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 删除无引用 → 204（新建一个身份再删）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/job-roles", `{"name":"临时身份"}`, cookieHeader(admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("新建临时身份状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var tmp JobRoleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &tmp); err != nil {
		t.Fatalf("解析临时身份响应失败: %v", err)
	}
	if w = doJSON(t, engine, http.MethodDelete, "/api/v1/job-roles/"+tmp.Id.String(), "", cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("删除临时身份状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if names := jobRoleNames(listJobRolesAs(t, engine, admin)); names["临时身份"] {
		t.Fatal("删除后字典不应再含「临时身份」")
	}

	// 被引用删除 → 409 文案含使用人数（首席架构师仍被 1 名用户使用）
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/job-roles/"+architectID.String(), "", cookieHeader(admin))
	if w.Code != http.StatusConflict {
		t.Fatalf("被引用删除状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); !strings.Contains(msg, "1 名用户") || !strings.Contains(msg, "首席架构师") {
		t.Fatalf("被引用删除 409 文案应含使用人数: %q", msg)
	}
	// 字典项保留
	if names := jobRoleNames(listJobRolesAs(t, engine, admin)); !names["首席架构师"] {
		t.Fatal("被引用 409 后字典应仍含「首席架构师」")
	}
}

// TestJobRolePermissions 身份权限配置（PATCH /job-roles）：
// 传数组生效（响应与列表透出、DB 落 JSON 数组）→ 显式传 null 清空（回未配置，落 NULL）→
// 空数组归一 null（同清空）→ 非法项 400（不落库）→ name 省略仅改权限（身份名不变）→
// 两字段同传（改名 + 权限，引用用户 job_role 同步）→ 两字段均缺 / name 空串 400。
func TestJobRolePermissions(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)
	devID := findJobRoleID(t, engine, admin, "研发")

	// 引用用户（两字段同传时验证 job_role 同步）
	uID := createUserAs(t, engine, admin, "jrp1", "权限配置用户")
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+uID.String(), `{"job_role":"研发"}`, cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("设置用户身份状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 配置权限（name 省略）→ 200：身份名不变，permissions 透出
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(),
		`{"permissions":["cases:read","defects:write"]}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("配置权限状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var updated JobRoleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatalf("解析配置权限响应失败: %v", err)
	}
	if updated.Name != "研发" {
		t.Fatalf("name 省略时身份名不应变化, 实际 %q", updated.Name)
	}
	if updated.Permissions == nil || len(*updated.Permissions) != 2 ||
		(*updated.Permissions)[0] != "cases:read" || (*updated.Permissions)[1] != "defects:write" {
		t.Fatalf("配置权限响应 permissions = %v, 期望 [cases:read defects:write]", updated.Permissions)
	}

	// 列表透出
	listed := false
	for _, r := range listJobRolesAs(t, engine, admin) {
		if r.Id == devID {
			listed = true
			if r.Permissions == nil || len(*r.Permissions) != 2 {
				t.Fatalf("列表透出 permissions = %v, 期望 2 项", r.Permissions)
			}
		}
	}
	if !listed {
		t.Fatal("列表中未找到「研发」")
	}

	// DB 落库：JSON 数组
	role := loadJobRoleFromDB(t, db, int64(devID))
	if len(role.Permissions) != 2 || role.Permissions[1] != "defects:write" {
		t.Fatalf("DB permissions = %v, 期望 [cases:read defects:write]", role.Permissions)
	}

	// 显式传 null 清空 → 200 且透出 null；DB 列回 NULL（未配置）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(), `{"permissions":null}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("传 null 清空状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var cleared JobRoleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("解析清空响应失败: %v", err)
	}
	if cleared.Permissions != nil {
		t.Fatalf("清空后透出 permissions = %v, 期望 null", *cleared.Permissions)
	}
	if role = loadJobRoleFromDB(t, db, int64(devID)); role.Permissions != nil {
		t.Fatalf("清空后 DB permissions = %v, 期望 NULL", role.Permissions)
	}

	// 空数组归一 null：先配置再传空数组 → 透出 null、落 NULL
	if w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(),
		`{"permissions":["plans:read"]}`, cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("再配置权限状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(), `{"permissions":[]}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("空数组状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var emptied JobRoleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &emptied); err != nil {
		t.Fatalf("解析空数组响应失败: %v", err)
	}
	if emptied.Permissions != nil {
		t.Fatalf("空数组归一后透出 permissions = %v, 期望 null", emptied.Permissions)
	}
	if role = loadJobRoleFromDB(t, db, int64(devID)); role.Permissions != nil {
		t.Fatalf("空数组归一后 DB permissions = %v, 期望 NULL", role.Permissions)
	}

	// 非法权限项 → 400（文案含非法项；不落库）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(),
		`{"permissions":["cases:manage"]}`, cookieHeader(admin))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法权限项状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); !strings.Contains(msg, "cases:manage") || !strings.Contains(msg, "非法") {
		t.Fatalf("非法权限项 400 文案异常: %q", msg)
	}
	if role = loadJobRoleFromDB(t, db, int64(devID)); role.Permissions != nil {
		t.Fatalf("非法项被拒绝后 DB permissions 应保持 NULL, 实际 %v", role.Permissions)
	}

	// 两字段同传：改名 + 权限一步到位；引用用户 job_role 同步
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(),
		`{"name":"研发工程师","permissions":["cases:read","cases:write","*"]}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("两字段同传状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var both JobRoleInfo
	if err := json.Unmarshal(w.Body.Bytes(), &both); err != nil {
		t.Fatalf("解析两字段同传响应失败: %v", err)
	}
	if both.Name != "研发工程师" || both.Permissions == nil || len(*both.Permissions) != 3 {
		t.Fatalf("两字段同传响应异常: %+v", both)
	}
	var u store.User
	if err := db.First(&u, int64(uID)).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if u.JobRole == nil || *u.JobRole != "研发工程师" {
		t.Fatalf("两字段同传后用户 job_role = %v, 期望同步为 研发工程师", u.JobRole)
	}

	// 两字段均缺 / name 空串 → 400
	if w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(), `{}`, cookieHeader(admin)); w.Code != http.StatusBadRequest {
		t.Fatalf("两字段均缺状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); !strings.Contains(msg, "至少提供") {
		t.Fatalf("两字段均缺 400 文案异常: %q", msg)
	}
	if w = doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(), `{"name":""}`, cookieHeader(admin)); w.Code != http.StatusBadRequest {
		t.Fatalf("name 空串状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
}

// TestJobRoleAdminOnly 非全局管理员对四个字典端点一律 403（不落库）。
func TestJobRoleAdminOnly(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "plain", "普通用户")
	plain := login(t, engine, "plain", userPassword)

	target := findJobRoleID(t, engine, admin, "研发")
	cases := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/job-roles", ""},
		{http.MethodPost, "/api/v1/job-roles", `{"name":"越权身份"}`},
		{http.MethodPatch, "/api/v1/job-roles/" + target.String(), `{"name":"越权身份"}`},
		{http.MethodDelete, "/api/v1/job-roles/" + target.String(), ""},
	}
	for _, tc := range cases {
		w := doJSON(t, engine, tc.method, tc.path, tc.body, cookieHeader(plain))
		if w.Code != http.StatusForbidden {
			t.Fatalf("非管理员 %s %s 状态码 = %d, 期望 403, 响应 %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	// 403 不落库：越权身份未写入字典
	var count int64
	if err := db.Model(&store.JobRole{}).Where("name = ?", "越权身份").Count(&count).Error; err != nil {
		t.Fatalf("查询越权身份失败: %v", err)
	}
	if count != 0 {
		t.Fatalf("403 后字典不应含越权身份, 实际 %d 行", count)
	}
}

// TestJobRoleStrictValidation 用户身份严格校验（字典外值拒绝）：
// PATCH /users 传字典外值 400（用户 job_role 不变）→ 字典内值 200 →
// POST /users 带非法 job_role 400 未创建 → 合法 201 透出 → 省略 job_role 为 null。
func TestJobRoleStrictValidation(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)

	uID := createUserAs(t, engine, admin, "sv1", "严格校验用户")

	// 字典外值 → 400 且用户 job_role 不变（仍为 NULL）
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+uID.String(), `{"job_role":"自由职业者"}`, cookieHeader(admin))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("字典外值 PATCH 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); !strings.Contains(msg, "自由职业者") || !strings.Contains(msg, "不在身份字典中") {
		t.Fatalf("字典外值 400 文案异常: %q", msg)
	}
	var u store.User
	if err := db.First(&u, "username = ?", "sv1").Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if u.JobRole != nil {
		t.Fatalf("字典外值被拒绝后 job_role 应保持 NULL, 实际 %q", *u.JobRole)
	}

	// 字典内值 → 200
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+uID.String(), `{"job_role":"研发"}`, cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("字典内值 PATCH 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// POST /users 带非法 job_role → 400 未创建
	w = doJSON(t, engine, http.MethodPost, "/api/v1/users",
		`{"username":"badjr","password":"`+userPassword+`","job_role":"不存在的身份"}`, cookieHeader(admin))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 job_role 创建用户状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	var badCount int64
	if err := db.Model(&store.User{}).Where("username = ?", "badjr").Count(&badCount).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if badCount != 0 {
		t.Fatalf("非法 job_role 创建被拒绝后用户不应落库, 实际 %d 行", badCount)
	}

	// 合法 → 201 且响应透出
	w = doJSON(t, engine, http.MethodPost, "/api/v1/users",
		`{"username":"okjr","password":"`+userPassword+`","job_role":"测试"}`, cookieHeader(admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("合法 job_role 创建用户状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var created UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("解析创建用户响应失败: %v", err)
	}
	if created.JobRole == nil || *created.JobRole != "测试" {
		t.Fatalf("创建响应 job_role = %v, 期望 测试", created.JobRole)
	}

	// 省略 job_role → 201 且 job_role 为 null
	w = doJSON(t, engine, http.MethodPost, "/api/v1/users",
		`{"username":"nojr","password":"`+userPassword+`"}`, cookieHeader(admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("省略 job_role 创建用户状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var omitted UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &omitted); err != nil {
		t.Fatalf("解析创建用户响应失败: %v", err)
	}
	if omitted.JobRole != nil {
		t.Fatalf("省略 job_role 创建响应 job_role = %v, 期望 nil", omitted.JobRole)
	}
}

// TestEnsureJobRolesSeed 种子幂等与存量值收编：预置 job_role='神秘身份' 的用户后
// 种子运行并入（默认七项 + 存量值），再跑一遍数量不变。
func TestEnsureJobRolesSeed(t *testing.T) {
	_, db := newTestServer(t)

	// 预置存量自由文本（模拟严格模式上线前已落库的 job_role）
	if err := db.Exec("UPDATE users SET job_role = '神秘身份' WHERE username = 'admin'").Error; err != nil {
		t.Fatalf("预置存量身份失败: %v", err)
	}
	if err := service.EnsureJobRoles(db); err != nil {
		t.Fatalf("种子运行失败: %v", err)
	}
	var count int64
	if err := db.Model(&store.JobRole{}).Count(&count).Error; err != nil {
		t.Fatalf("查询字典数量失败: %v", err)
	}
	if count != 8 { // 默认七项 + 神秘身份
		t.Fatalf("存量收编后字典数量 = %d, 期望 8", count)
	}

	// 幂等：再跑一遍数量不变
	if err := service.EnsureJobRoles(db); err != nil {
		t.Fatalf("种子第二遍失败: %v", err)
	}
	if err := db.Model(&store.JobRole{}).Count(&count).Error; err != nil {
		t.Fatalf("查询字典数量失败: %v", err)
	}
	if count != 8 {
		t.Fatalf("种子第二遍后字典数量 = %d, 期望仍为 8", count)
	}
	var mystery int64
	if err := db.Model(&store.JobRole{}).Where("name = ?", "神秘身份").Count(&mystery).Error; err != nil {
		t.Fatalf("查询神秘身份失败: %v", err)
	}
	if mystery != 1 {
		t.Fatalf("神秘身份行数 = %d, 期望 1（不重复插入）", mystery)
	}
}
