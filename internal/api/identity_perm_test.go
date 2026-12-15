package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 身份绑权限（身份权限制）接口级测试：权限 = PAT scope ∧ 身份门（项目成员制已退役，
// MR-12）。覆盖：受限身份（研发=cases:read+defects:write）——读用例 200 / 建用例 403（文案
// 区分「身份权限不足」）/ 建缺陷 201 / 写知识库 403；未配置身份与无身份用户默认全开；
// admin 挂受限身份全放行；无 projects:read 身份 GET /projects 403；项目管理（建项目）
// admin 专属（普通用户恒 403）；无 envs:read 的受限身份 GET /envs 403；无 envs:write 的
// 用户建环境 403；/auth/me 透出 identity_permissions（配置=数组 / 未配置=null / 无身份=null）。

// meAs 拉取 /auth/me 并断言 200（identity_permissions 透出断言用）。
func meAs(t *testing.T, engine *gin.Engine, who *http.Cookie) UserInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("/auth/me 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var me UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil {
		t.Fatalf("解析 /auth/me 响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return me
}

// setJobRoleAs 管理员给用户设置身份并断言 200。
func setJobRoleAs(t *testing.T, engine *gin.Engine, admin *http.Cookie, userID store.ID, role string) {
	t.Helper()
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+userID.String(),
		`{"job_role":"`+role+`"}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("设置用户身份 %s 状态码 = %d, 期望 200, 响应 %s", role, w.Code, w.Body.String())
	}
}

// TestIdentityPermissionNarrowing 受限身份对业务资源的身份门收窄 + 透出。
func TestIdentityPermissionNarrowing(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)

	// 「研发」配置为 cases:read + defects:write（不含 cases:write / knowledge:write）
	devID := findJobRoleID(t, engine, admin, "研发")
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(),
		`{"permissions":["cases:read","defects:write"]}`, cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("配置「研发」权限状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// admin 建项目 + 模块 + 用例；三名普通用户：受限身份（研发）/ 未配置身份（测试）/ 无身份
	restrictedID := createUserAs(t, engine, admin, "irestr", "受限测试")
	plainID := createUserAs(t, engine, admin, "iplain", "普通测试")
	createUserAs(t, engine, admin, "inorole", "无身份测试")
	setJobRoleAs(t, engine, admin, restrictedID, "研发")
	setJobRoleAs(t, engine, admin, plainID, "测试")

	restricted := login(t, engine, "irestr", userPassword)
	plain := login(t, engine, "iplain", userPassword)
	noRole := login(t, engine, "inorole", userPassword)

	project := createProjectAs(t, engine, admin, "身份权限项目")
	mod := createModuleAs(t, engine, admin, project.Id, "登录模块", nil)
	_ = createCaseAs(t, engine, admin, project.Id, mod.Id, "既有用例")

	// 受限身份：GET 用例 200（cases:read 命中；项目成员制退役，全员可见）
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases",
		"", cookieHeader(restricted)); w.Code != http.StatusOK {
		t.Fatalf("受限身份读用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 受限身份：POST 用例 403（cases:write 未命中），文案区分「身份权限不足」
	body := fmt.Sprintf(`{"module_id":"%s","title":"越权用例","priority":"P1","steps":[{"step":"步骤","expected":"预期"}]}`, mod.Id)
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/cases", body, cookieHeader(restricted))
	if w.Code != http.StatusForbidden {
		t.Fatalf("受限身份建用例状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); msg != "身份权限不足" {
		t.Fatalf("受限身份建用例 403 文案 = %q, 期望「身份权限不足」", msg)
	}

	// 受限身份：建缺陷 201（defects:write 命中）
	_ = createDefectAs(t, engine, restricted, project.Id, "身份权限缺陷")

	// 受限身份：写知识库 403（knowledge:write 未命中）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/docs",
		`{"title":"越权文档","content_md":"正文"}`, cookieHeader(restricted))
	if w.Code != http.StatusForbidden {
		t.Fatalf("受限身份写知识库状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); msg != "身份权限不足" {
		t.Fatalf("受限身份写知识库 403 文案 = %q, 期望「身份权限不足」", msg)
	}

	// 未配置身份（测试）：默认全开——读 200、写 201
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases",
		"", cookieHeader(plain)); w.Code != http.StatusOK {
		t.Fatalf("未配置身份读用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	_ = createCaseAs(t, engine, plain, project.Id, mod.Id, "未配置身份用例")

	// 无身份用户不受限——读 200、写 201
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases",
		"", cookieHeader(noRole)); w.Code != http.StatusOK {
		t.Fatalf("无身份读用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	_ = createCaseAs(t, engine, noRole, project.Id, mod.Id, "无身份用例")

	// admin 挂受限身份：全放行（不受身份限制）——读 200、建用例 201、GET /projects 200
	adminMe := meAs(t, engine, admin) // 拿 admin 用户 ID 以挂身份
	setJobRoleAs(t, engine, admin, adminMe.Id, "研发")
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/cases",
		"", cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("admin 挂受限身份读用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	_ = createCaseAs(t, engine, admin, project.Id, mod.Id, "管理员用例")
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/projects", "", cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("admin 挂受限身份 GET /projects 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// /auth/me 透出：配置=数组 / 未配置身份=null / 无身份=null（admin 也透出原始值）
	me := meAs(t, engine, restricted)
	if me.IdentityPermissions == nil || len(*me.IdentityPermissions) != 2 || (*me.IdentityPermissions)[0] != "cases:read" {
		t.Fatalf("受限身份 /auth/me identity_permissions = %v, 期望 [cases:read defects:write]", me.IdentityPermissions)
	}
	if me := meAs(t, engine, plain); me.IdentityPermissions != nil {
		t.Fatalf("未配置身份 /auth/me identity_permissions = %v, 期望 null", *me.IdentityPermissions)
	}
	if me := meAs(t, engine, noRole); me.IdentityPermissions != nil {
		t.Fatalf("无身份 /auth/me identity_permissions = %v, 期望 null", *me.IdentityPermissions)
	}
	if me := meAs(t, engine, admin); me.IdentityPermissions == nil || len(*me.IdentityPermissions) != 2 {
		t.Fatalf("admin /auth/me identity_permissions = %v, 期望透出原始配置", me.IdentityPermissions)
	}
}

// TestIdentityProjectEnvGates projects:read / envs:read / envs:write 三道独立身份门 +
// 项目管理 admin 专属（普通用户建项目恒 403「权限不足」，与身份门文案区分）。
func TestIdentityProjectEnvGates(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)

	// 「研发」只配 cases:read：无 projects:read、无 envs:write
	devID := findJobRoleID(t, engine, admin, "研发")
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(),
		`{"permissions":["cases:read"]}`, cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("配置「研发」权限状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	restrictedID := createUserAs(t, engine, admin, "perestr", "受限用户")
	setJobRoleAs(t, engine, admin, restrictedID, "研发")
	restricted := login(t, engine, "perestr", userPassword)

	// 受限身份：GET /projects 403（projects:read 身份门未命中）
	w := doJSON(t, engine, http.MethodGet, "/api/v1/projects", "", cookieHeader(restricted))
	if w.Code != http.StatusForbidden {
		t.Fatalf("受限身份 GET /projects 状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); msg != "身份权限不足" {
		t.Fatalf("受限身份 GET /projects 403 文案 = %q, 期望「身份权限不足」", msg)
	}

	// 普通用户建项目恒 403（项目管理 admin 专属，MR-12；文案「权限不足」而非「身份权限不足」）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects", `{"name":"越权项目"}`, cookieHeader(restricted))
	if w.Code != http.StatusForbidden {
		t.Fatalf("普通用户建项目状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); msg != "权限不足" {
		t.Fatalf("普通用户建项目 403 文案 = %q, 期望「权限不足」", msg)
	}

	// 环境创建门：受限身份（无 envs:write）建环境 403「身份权限不足」
	//（项目成员制退役，不再有"项目经理资格"前置，身份门直接判定）
	w = createEnvRaw(t, engine, restricted, `{"name":"越权环境","description":"envs:write 未命中"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("受限身份建环境状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); msg != "身份权限不足" {
		t.Fatalf("受限身份建环境 403 文案 = %q, 期望「身份权限不足」", msg)
	}

	// 环境列表读门：受限身份（无 envs:read）GET /envs 403，与创建/读写门对齐
	w = doJSON(t, engine, http.MethodGet, "/api/v1/envs", "", cookieHeader(restricted))
	if w.Code != http.StatusForbidden {
		t.Fatalf("受限身份 GET /envs 状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); msg != "身份权限不足" {
		t.Fatalf("受限身份 GET /envs 403 文案 = %q, 期望「身份权限不足」", msg)
	}

	// 对照：未配置身份的普通用户默认全开——建环境 201、GET /envs 200
	createUserAs(t, engine, admin, "freestr", "自由用户")
	freeUser := login(t, engine, "freestr", userPassword)
	_ = createEnvAs(t, engine, freeUser, "对照环境")
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/envs", "", cookieHeader(freeUser)); w.Code != http.StatusOK {
		t.Fatalf("未配置身份 GET /envs 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
}
