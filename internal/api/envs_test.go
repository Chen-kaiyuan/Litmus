package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M3-3 接口级测试（验收核心）：敏感值（创建→详情/列表恒 ****、库中为密文且不含原文、
// 未配加密密钥 400）、权限矩阵（创建=项目经理/管理员；读=关联项目成员；写=关联项目经理；
// 非成员 404；PAT scope envs）、环境 CRUD（撞名 409、级联删除变量与关联）、审计留痕。

// testEnvKeyB64 测试固定加密密钥（32 字节 base64，AES-256；仅测试用，仓库零密钥约定不受影响）。
func testEnvKeyB64() string {
	return base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
}

// envPath 环境子路径拼接。
func envPath(envID store.ID, sub string) string {
	if sub == "" {
		return "/api/v1/envs/" + envID.String()
	}
	return "/api/v1/envs/" + envID.String() + "/" + sub
}

// createEnvRaw 以指定用户建环境（自定义 body）返回原始响应。
func createEnvRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPost, "/api/v1/envs", body, cookieHeader(who))
}

// createEnvAs 以指定用户建环境并断言 201，返回详情。
func createEnvAs(t *testing.T, engine *gin.Engine, who *http.Cookie, name string) EnvDetail {
	t.Helper()
	w := createEnvRaw(t, engine, who, fmt.Sprintf(`{"name":"%s","description":"M3-3 验收环境"}`, name))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建环境 %s 状态码 = %d, 期望 201, 响应 %s", name, w.Code, w.Body.String())
	}
	var d EnvDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析创建环境响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// createEnvVarRaw 以指定用户建环境变量（自定义 body）返回原始响应。
func createEnvVarRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, envID store.ID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPost, envPath(envID, "vars"), body, cookieHeader(who))
}

// createEnvVarAs 以指定用户建环境变量并断言 201，返回变量信息（value 已脱敏）。
func createEnvVarAs(t *testing.T, engine *gin.Engine, who *http.Cookie, envID store.ID, body string) EnvVarInfo {
	t.Helper()
	w := createEnvVarRaw(t, engine, who, envID, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建变量状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var v EnvVarInfo
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("解析创建变量响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return v
}

// getEnvAs 拉取环境详情并断言 200。
func getEnvAs(t *testing.T, engine *gin.Engine, who *http.Cookie, envID store.ID) EnvDetail {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("环境详情状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var d EnvDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析环境详情失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// TestEnvSensitiveValue 敏感值全链路（M3-3 验收核心）：创建敏感变量 → 创建/列表/详情恒 **** →
// 库中 value_cipher 为密文（不含原文，可解密还原）→ 非敏感变量明文返回 → key 重复 409 →
// 响应体不携带明文 → 审计留痕。
func TestEnvSensitiveValue(t *testing.T) {
	engine, db, pm, tster, _, _, _, project := plansFixture(t)

	env := createEnvAs(t, engine, pm, "预发环境")
	envID := store.ID(env.Id)
	if env.Status != Enabled || env.ProjectCount != 0 || env.VarCount != 0 {
		t.Fatalf("新建环境基础字段异常: %+v", env)
	}

	// 先关联项目（成员可见性走 env_projects），后续以成员 tester 视角读
	if w := doJSON(t, engine, http.MethodPost, envPath(envID, "projects/"+project.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusCreated {
		t.Fatalf("关联项目状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// 敏感变量 → 201 返回脱敏值；非敏感变量 → 201 明文返回
	sensitive := createEnvVarAs(t, engine, pm, envID,
		`{"key":"DB_PASSWORD","value":"Secret123","is_sensitive":true,"remark":"预发库密码"}`)
	if sensitive.Value != "****" || !sensitive.IsSensitive || sensitive.Key != "DB_PASSWORD" ||
		sensitive.Remark != "预发库密码" || sensitive.EnvId != envID {
		t.Fatalf("敏感变量创建响应异常: %+v", sensitive)
	}
	plain := createEnvVarAs(t, engine, pm, envID,
		`{"key":"BASE_URL","value":"https://pre.example.com"}`)
	if plain.Value != "https://pre.example.com" || plain.IsSensitive {
		t.Fatalf("非敏感变量创建响应异常: %+v", plain)
	}

	// 详情与列表恒脱敏（成员 tester 读）；var_count=2；关联项目回显
	d := getEnvAs(t, engine, tster, envID)
	if len(d.Vars) != 2 || d.VarCount != 2 {
		t.Fatalf("环境详情变量数异常: %+v", d)
	}
	if d.ProjectCount != 1 || len(d.Projects) != 1 || d.Projects[0].ProjectId != project.Id || d.Projects[0].ProjectName != project.Name {
		t.Fatalf("关联项目后详情异常: %+v", d)
	}
	for _, v := range d.Vars {
		if v.Key == "DB_PASSWORD" && v.Value != "****" {
			t.Fatalf("详情中敏感变量未脱敏: %+v", v)
		}
	}
	w := doJSON(t, engine, http.MethodGet, envPath(envID, "vars"), "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("变量列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var list []EnvVarInfo
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 2 || list[0].Value != "****" || list[1].Value != "https://pre.example.com" {
		t.Fatalf("变量列表脱敏异常: %+v", list)
	}

	// 库级断言：敏感值 value_cipher 为密文（不含原文、非明文存储、密钥可解密还原）；
	// 非敏感值明文存储（读接口原样返回的来源）
	var row store.EnvVar
	if err := db.Where("env_id = ? AND key = ?", int64(envID), "DB_PASSWORD").First(&row).Error; err != nil {
		t.Fatalf("查询变量行失败: %v", err)
	}
	if strings.Contains(row.ValueCipher, "Secret123") {
		t.Fatalf("库中敏感值含原文: %q", row.ValueCipher)
	}
	if row.ValueCipher == "Secret123" {
		t.Fatal("库中敏感值为明文")
	}
	keyBytes, err := base64.StdEncoding.DecodeString(testEnvKeyB64())
	if err != nil {
		t.Fatalf("解码测试密钥失败: %v", err)
	}
	decrypted, err := store.Decrypt(keyBytes, row.ValueCipher)
	if err != nil || string(decrypted) != "Secret123" {
		t.Fatalf("敏感值解密失败或与原文不符: err=%v plain=%q", err, string(decrypted))
	}
	var plainRow store.EnvVar
	if err := db.Where("env_id = ? AND key = ?", int64(envID), "BASE_URL").First(&plainRow).Error; err != nil {
		t.Fatalf("查询非敏感变量行失败: %v", err)
	}
	if plainRow.ValueCipher != "https://pre.example.com" {
		t.Fatalf("非敏感值库中应为明文原文: %q", plainRow.ValueCipher)
	}

	// 响应体整体不携带敏感明文（详情 + 变量列表 + 创建响应）
	for _, path := range []string{envPath(envID, ""), envPath(envID, "vars")} {
		body := mustBody(t, engine, tster, http.MethodGet, path, "")
		if strings.Contains(body, "Secret123") {
			t.Fatalf("读接口响应体携带敏感明文: %s", path)
		}
	}

	// key 重复 → 409（修改变量 = 删旧建新，无 PATCH 端点）
	if w := createEnvVarRaw(t, engine, pm, envID, `{"key":"DB_PASSWORD","value":"other","is_sensitive":true}`); w.Code != http.StatusConflict {
		t.Fatalf("重复 key 状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 空变量名 → 400
	if w := createEnvVarRaw(t, engine, pm, envID, `{"key":"","value":"x"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("空 key 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// ID 一律字符串化（顶层字段 + 嵌套 vars/projects 元素）
	body := mustBody(t, engine, pm, http.MethodGet, envPath(envID, ""), "")
	assertIDString(t, body, "id")
	assertIDString(t, body, "created_by")
	for _, field := range []string{`"env_id":"`, `"project_id":"`} {
		if !strings.Contains(body, field) {
			t.Fatalf("详情响应嵌套元素应含字符串化 ID: %s", field)
		}
	}

	// 审计留痕：env.create / env.var.create / env.project.link
	for _, action := range []string{"env.create", "env.var.create", "env.project.link"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
}

// TestEnvVarWithoutEncryptionKey 未配置 encryption_key：创建敏感变量 → 400（提示配置
// LITMUS_ENCRYPTION_KEY）；非敏感变量不受影响 → 201。
func TestEnvVarWithoutEncryptionKey(t *testing.T) {
	// 独立无密钥服务（空 SecurityConfig = 未配置 encryption_key，其余功能不受影响）
	engine, _, _ := newServerWithSecurity(t, nil, nil, nil, config.SecurityConfig{})
	admin := loginAdmin(t, engine)
	env := createEnvAs(t, engine, admin, "无密钥环境")
	envID := store.ID(env.Id)

	w := createEnvVarRaw(t, engine, admin, envID, `{"key":"TOKEN","value":"abc","is_sensitive":true}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("无密钥创建敏感变量状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "LITMUS_ENCRYPTION_KEY") {
		t.Fatalf("无密钥 400 提示应指明 LITMUS_ENCRYPTION_KEY: %s", w.Body.String())
	}
	if w := createEnvVarRaw(t, engine, admin, envID, `{"key":"BASE_URL","value":"https://example.com"}`); w.Code != http.StatusCreated {
		t.Fatalf("无密钥创建非敏感变量状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
}

// TestEnvPermissionMatrix 环境权限矩阵（身份门语义）：任何登录用户均可读（envs:read 全员可见）、
// 写/删/关联（envs:write/delete，默认身份不配置=全开）；PAT scope 三层校验仍生效。
func TestEnvPermissionMatrix(t *testing.T) {
	engine, db, pm, tster, dev, viewer, outsider, project := plansFixture(t)

	// tester 建环境 → 201（envs:write 身份门，默认全开）
	if w := createEnvRaw(t, engine, tster, `{"name":"tester环境"}`); w.Code != http.StatusCreated {
		t.Fatalf("tester 建环境状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	// 局外人建环境 → 201
	if w := createEnvRaw(t, engine, outsider, `{"name":"局外人环境"}`); w.Code != http.StatusCreated {
		t.Fatalf("局外人建环境状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// 项目经理建环境 → 201；关联项目 → 201
	env := createEnvAs(t, engine, pm, "权限矩阵环境")
	envID := store.ID(env.Id)
	if w := doJSON(t, engine, http.MethodPost, envPath(envID, "projects/"+project.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusCreated {
		t.Fatalf("关联项目状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	patchBody := `{"description":"改描述"}`

	// tester：读 200；写（PATCH/建变量）均放行（envs:write 身份门，默认身份全开）
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(tster)); w.Code != http.StatusOK {
		t.Fatalf("tester 读环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPatch, envPath(envID, ""), patchBody, cookieHeader(tster)); w.Code != http.StatusOK {
		t.Fatalf("tester 改环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := createEnvVarRaw(t, engine, tster, envID, `{"key":"K","value":"v"}`); w.Code != http.StatusCreated {
		t.Fatalf("tester 建变量状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	// developer：读 200；PATCH 200
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(dev)); w.Code != http.StatusOK {
		t.Fatalf("developer 读环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPatch, envPath(envID, ""), patchBody, cookieHeader(dev)); w.Code != http.StatusOK {
		t.Fatalf("developer 改环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	// viewer：读 200；删临时环境 204（envs:delete 全开，不动主环境）
	viewerEnv := createEnvAs(t, engine, viewer, "viewer待删环境")
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(viewer)); w.Code != http.StatusOK {
		t.Fatalf("viewer 读环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete, envPath(store.ID(viewerEnv.Id), ""), "", cookieHeader(viewer)); w.Code != http.StatusNoContent {
		t.Fatalf("viewer 删环境状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	// 局外人：读 200；PATCH 200（read 全员可见，写门全开）
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("局外人读环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPatch, envPath(envID, ""), patchBody, cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("局外人改环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 未登录 → 401
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录读环境状态码 = %d, 期望 401, 响应 %s", w.Code, w.Body.String())
	}

	// 列表按权限过滤：tester（成员）含本环境；局外人不含；未关联前 pm2（其他项目经理）不可见
	// 列表全员可见全部环境（tester环境/局外人环境/权限矩阵环境，viewer 临时环境已删）
	w := doJSON(t, engine, http.MethodGet, "/api/v1/envs", "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("tester 环境列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var tsterList []EnvInfo
	_ = json.Unmarshal(w.Body.Bytes(), &tsterList)
	if len(tsterList) != 3 {
		t.Fatalf("tester 环境列表应含全部 3 条: %+v", tsterList)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/envs", "", cookieHeader(outsider))
	var outList []EnvInfo
	_ = json.Unmarshal(w.Body.Bytes(), &outList)
	if len(outList) != 3 {
		t.Fatalf("局外人环境列表应含全部 3 条: %+v", outList)
	}

	// 任意登录用户可关联/解关联项目（保留 env.project.unlink 审计动作）
	admin := loginAdmin(t, engine)
	projB := createProjectAs(t, engine, admin, "环境项目乙")
	if w := doJSON(t, engine, http.MethodPost, envPath(envID, "projects/"+projB.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusCreated {
		t.Fatalf("关联项目乙状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete, envPath(envID, "projects/"+projB.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusNoContent {
		t.Fatalf("解除项目乙状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}

	// 全局管理员全通：读 200 / 建 201 / 删 204
	w = doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("管理员读环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	adminEnv := createEnvAs(t, engine, admin, "管理员环境")
	if w := doJSON(t, engine, http.MethodDelete, envPath(store.ID(adminEnv.Id), ""), "", cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("管理员删环境状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/envs", "", cookieHeader(admin))
	var adminList []EnvInfo
	_ = json.Unmarshal(w.Body.Bytes(), &adminList)
	found := false
	for _, e := range adminList {
		if e.Id == envID {
			found = true
		}
	}
	if !found {
		t.Fatalf("管理员环境列表应含全部环境: %+v", adminList)
	}

	// PAT scope：无关 scope → 读 403；envs:read → 读 200 写 403；envs:write → 写 200
	otherPat := createPatAs(t, engine, pm, []string{"cases:read"})
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "",
		map[string]string{"Authorization": "Bearer " + otherPat}); w.Code != http.StatusForbidden {
		t.Fatalf("cases:read PAT 读环境状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	readPat := createPatAs(t, engine, pm, []string{"envs:read"})
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "",
		map[string]string{"Authorization": "Bearer " + readPat}); w.Code != http.StatusOK {
		t.Fatalf("envs:read PAT 读环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPatch, envPath(envID, ""), patchBody,
		map[string]string{"Authorization": "Bearer " + readPat}); w.Code != http.StatusForbidden {
		t.Fatalf("envs:read PAT 改环境状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	writePat := createPatAs(t, engine, pm, []string{"envs:write"})
	if w := doJSON(t, engine, http.MethodPatch, envPath(envID, ""), patchBody,
		map[string]string{"Authorization": "Bearer " + writePat}); w.Code != http.StatusOK {
		t.Fatalf("envs:write PAT 改环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 写动作审计留痕：env.update / env.project.unlink
	for _, action := range []string{"env.update", "env.project.unlink"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
}

// TestEnvCrudAndCascade 环境 CRUD 与级联：撞名 409、PATCH 校验（空 body/非法状态/撞名）、
// 关联重复 409、删变量、删环境级联清空 env_vars 与 env_projects、创建者可见未关联环境。
func TestEnvCrudAndCascade(t *testing.T) {
	engine, db, pm, tster, _, _, outsider, project := plansFixture(t)

	// 撞名 → 409
	env := createEnvAs(t, engine, pm, "CRUD环境")
	envID := store.ID(env.Id)
	if w := createEnvRaw(t, engine, pm, `{"name":"CRUD环境"}`); w.Code != http.StatusConflict {
		t.Fatalf("环境撞名状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	// 空名 → 400
	if w := createEnvRaw(t, engine, pm, `{"name":""}`); w.Code != http.StatusBadRequest {
		t.Fatalf("空环境名状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 列表全员可见（未关联环境也在列）；tester 读详情 200（read 全员可见）
	w := doJSON(t, engine, http.MethodGet, "/api/v1/envs", "", cookieHeader(pm))
	var pmList []EnvInfo
	_ = json.Unmarshal(w.Body.Bytes(), &pmList)
	if len(pmList) != 1 || pmList[0].Id != envID {
		t.Fatalf("创建者环境列表应含未关联环境: %+v", pmList)
	}
	w = doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("未关联时 tester 读环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// PATCH：空 body 400；非法状态 400；改名/改状态 200；撞名 409
	if w := doJSON(t, engine, http.MethodPatch, envPath(envID, ""), `{}`, cookieHeader(pm)); w.Code != http.StatusBadRequest {
		t.Fatalf("空 PATCH 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPatch, envPath(envID, ""), `{"status":"paused"}`, cookieHeader(pm)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法状态状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch, envPath(envID, ""), `{"name":"CRUD环境改","status":"disabled"}`, cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH 环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patched EnvDetail
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.Name != "CRUD环境改" || patched.Status != Disabled {
		t.Fatalf("PATCH 后环境字段异常: %+v", patched)
	}
	// 另建环境再撞名（PATCH 到他名）→ 409
	env2 := createEnvAs(t, engine, pm, "另一环境")
	env2ID := store.ID(env2.Id)
	if w := doJSON(t, engine, http.MethodPatch, envPath(env2ID, ""), `{"name":"CRUD环境改"}`, cookieHeader(pm)); w.Code != http.StatusConflict {
		t.Fatalf("PATCH 撞名状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 变量：删旧建新 = 修改变量语义
	v1 := createEnvVarAs(t, engine, pm, envID, `{"key":"K1","value":"v1"}`)
	if w := doJSON(t, engine, http.MethodDelete, envPath(envID, "vars/"+v1.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusNoContent {
		t.Fatalf("删变量状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete, envPath(envID, "vars/"+v1.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusNotFound {
		t.Fatalf("重复删变量状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}
	// 变量不属于该环境 → 404（用 env2 的变量挂 env 路径）
	v2 := createEnvVarAs(t, engine, pm, env2ID, `{"key":"K2","value":"v2"}`)
	if w := doJSON(t, engine, http.MethodDelete, envPath(envID, "vars/"+v2.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusNotFound {
		t.Fatalf("跨环境删变量状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}

	// 关联：重复 409；不存在项目 404；解除不存在的关联 404
	if w := doJSON(t, engine, http.MethodPost, envPath(envID, "projects/"+project.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusCreated {
		t.Fatalf("关联项目状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPost, envPath(envID, "projects/"+project.Id.String()), "", cookieHeader(pm)); w.Code != http.StatusConflict {
		t.Fatalf("重复关联状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPost, envPath(envID, "projects/999"), "", cookieHeader(pm)); w.Code != http.StatusNotFound {
		t.Fatalf("关联不存在项目状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete, envPath(envID, "projects/999"), "", cookieHeader(pm)); w.Code != http.StatusNotFound {
		t.Fatalf("解除不存在关联状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}

	// 局外人读 → 200（read 全员可见，与项目关联无关）
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("局外人读环境状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 删除环境 → 204，级联清空 env_vars 与 env_projects；再读 404
	if w := doJSON(t, engine, http.MethodDelete, envPath(envID, ""), "", cookieHeader(pm)); w.Code != http.StatusNoContent {
		t.Fatalf("删环境状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, envPath(envID, ""), "", cookieHeader(pm)); w.Code != http.StatusNotFound {
		t.Fatalf("删除后读环境状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}
	var vars, links int64
	db.Model(&store.EnvVar{}).Where("env_id = ?", int64(envID)).Count(&vars)
	db.Model(&store.EnvProject{}).Where("env_id = ?", int64(envID)).Count(&links)
	if vars != 0 || links != 0 {
		t.Fatalf("删除后应级联清空: vars=%d links=%d", vars, links)
	}

	// 非法路径 ID → 400；不存在环境 → 404
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/envs/not-a-number", "", cookieHeader(pm)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法环境 ID 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/envs/999", "", cookieHeader(pm)); w.Code != http.StatusNotFound {
		t.Fatalf("不存在环境状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}

	// 审计留痕：env.delete / env.var.delete
	for _, action := range []string{"env.delete", "env.var.delete"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
}
