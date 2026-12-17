package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

// integrationsAPIFixture 集成配置接口测试装配：config 种子（AI openai-compatible 完整组 +
// GitLab 完整组；飞书未配置），SettingsService 挂载热重建容器；engine 只装 auth/users/settings
// 三个域（其余路由不触碰）。返回 holders 供热重建断言。
func integrationsAPIFixture(t *testing.T) (engine *gin.Engine, holders *service.IntegrationHolders, admin, normal *http.Cookie) {
	t.Helper()
	db := openTestDB(t)
	cfg := config.Default()
	cfg.AI = config.AIConfig{Type: "openai-compatible", BaseURL: "http://ai.example.com/v1",
		APIKey: "sk-test-123456", Model: "test-model"}
	cfg.Gitlab = config.GitlabConfig{BaseURL: "http://gitlab.example.com", APIToken: "glpat-seed-token"}

	holders = service.NewIntegrationHolders()
	settingsSvc := service.NewSettingsService(db, config.SecurityConfig{EncryptionKey: testEnvKeyB64()}, cfg, holders)
	if err := settingsSvc.EnsureSettings(cfg); err != nil {
		t.Fatalf("种子失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	authSvc := service.New(db)
	engine = gin.New()
	engine.Use(middleware.Audit(db), gin.Recovery())
	RegisterHandlersWithOptions(engine, &Server{
		Auth:     authSvc,
		Users:    service.NewUserService(db),
		Settings: settingsSvc,
	}, GinServerOptions{
		Middlewares: []MiddlewareFunc{MiddlewareFunc(middleware.Auth(authSvc))},
	})

	admin = loginAdmin(t, engine)
	_ = createUserAs(t, engine, admin, "iusr", "普通用户")
	normal = login(t, engine, "iusr", userPassword)
	return engine, holders, admin, normal
}

// getIntegrationsAs GET /integrations 并断言状态码。
func getIntegrationsAs(t *testing.T, engine *gin.Engine, who *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodGet, "/api/v1/integrations", "", cookieHeader(who))
}

// patchIntegrationsAs PATCH /integrations 并返回原始响应。
func patchIntegrationsAs(t *testing.T, engine *gin.Engine, who *http.Cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPatch, "/api/v1/integrations", body, cookieHeader(who))
}

// TestGetIntegrationsMasking GET 视图：非敏感明文、敏感掩码（前 4 后 4）、未配置组 null +
// enabled=false；非管理员 403、未登录 401。
func TestGetIntegrationsMasking(t *testing.T) {
	engine, _, admin, normal := integrationsAPIFixture(t)

	w := getIntegrationsAs(t, engine, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("GET 状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	var info IntegrationInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatalf("解析集成配置响应失败: %v, 响应 %s", err, w.Body.String())
	}
	// AI 组：完整配置 → enabled + 掩码
	if info.Ai.BaseUrl != "http://ai.example.com/v1" || info.Ai.Model != "test-model" || !info.Ai.Enabled {
		t.Fatalf("AI 组视图异常: %+v", info.Ai)
	}
	if info.Ai.ApiKey == nil || *info.Ai.ApiKey != "sk-t****3456" {
		t.Fatalf("AI api_key 掩码 = %v, 期望 sk-t****3456", info.Ai.ApiKey)
	}
	// GitLab 组：完整配置 → enabled + 掩码
	if info.Gitlab.BaseUrl != "http://gitlab.example.com" || !info.Gitlab.Enabled {
		t.Fatalf("GitLab 组视图异常: %+v", info.Gitlab)
	}
	if info.Gitlab.ApiToken == nil || *info.Gitlab.ApiToken != "glpa****oken" {
		t.Fatalf("GitLab api_token 掩码 = %v, 期望 glpa****oken", info.Gitlab.ApiToken)
	}
	// 飞书组：未配置 → 敏感 null + enabled false
	if info.Feishu.AppSecret != nil || info.Feishu.Enabled || info.Feishu.AppId != "" {
		t.Fatalf("未配置飞书组视图异常: %+v", info.Feishu)
	}

	// 非管理员 403；未登录 401
	if w := getIntegrationsAs(t, engine, normal); w.Code != http.StatusForbidden {
		t.Fatalf("非管理员 GET 状态码 = %d, 期望 403", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/integrations", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 GET 状态码 = %d, 期望 401", w.Code)
	}
}

// TestUpdateIntegrationsPatch PATCH 语义：敏感空串=不修改、传值=更新（掩码变化+Holder 热重建）、
// 整组 null 清空=禁用（Holder 置 nil）；响应返回脱敏视图。
func TestUpdateIntegrationsPatch(t *testing.T) {
	engine, holders, admin, _ := integrationsAPIFixture(t)

	// 敏感字段空串 → 不修改（与另一字段同值重写组合提交，掩码保持不变）
	w := patchIntegrationsAs(t, engine, admin, `{"ai":{"model":"test-model","api_key":""}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("空串 PATCH 状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	var info IntegrationInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if info.Ai.ApiKey == nil || *info.Ai.ApiKey != "sk-t****3456" {
		t.Fatalf("空串不应修改 api_key: %v", info.Ai.ApiKey)
	}

	// 传值更新 → 新掩码 + Holder 热重建（AI Provider 仍装配）
	w = patchIntegrationsAs(t, engine, admin, `{"ai":{"api_key":"sk-brand-new-9999"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("传值 PATCH 状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	info = IntegrationInfo{}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if info.Ai.ApiKey == nil || *info.Ai.ApiKey != "sk-b****9999" {
		t.Fatalf("传值后掩码异常: %v", info.Ai.ApiKey)
	}
	if holders.AI.Get().Provider == nil {
		t.Fatal("PATCH 后 AI Holder 应热重建出 Provider")
	}

	// 整组清空（null）→ 禁用：gitlab base_url 空串 + api_token null
	w = patchIntegrationsAs(t, engine, admin, `{"gitlab":{"base_url":"","api_token":null}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("整组清空 PATCH 状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	info = IntegrationInfo{}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if info.Gitlab.ApiToken != nil || info.Gitlab.Enabled || info.Gitlab.BaseUrl != "" {
		t.Fatalf("整组清空后视图异常: %+v", info.Gitlab)
	}
	if holders.Gitlab.Get() != nil {
		t.Fatal("整组清空后 GitLab Holder 应为 nil（出向关闭）")
	}

	// 飞书整组配置 → Holder 热重建出客户端（此前未配置）
	w = patchIntegrationsAs(t, engine, admin, `{"feishu":{"app_id":"cli_new","app_secret":"fs-new-secret-123456"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("飞书整组 PATCH 状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	if holders.FeishuClient.Get() == nil || holders.FeishuFetch.Get() == nil {
		t.Fatal("飞书整组配置后 Holder 应有客户端/拉取函数")
	}
	info = IntegrationInfo{}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if !info.Feishu.Enabled || info.Feishu.AppSecret == nil || *info.Feishu.AppSecret != "fs-n****3456" {
		t.Fatalf("飞书配置后视图异常: %+v", info.Feishu)
	}
}

// TestUpdateIntegrationsGroupIncomplete 组内部分清空 → 400 明确提示（AI openai-compatible
// 下仅清 model，base_url/api_key 仍有值）。
func TestUpdateIntegrationsGroupIncomplete(t *testing.T) {
	engine, _, admin, _ := integrationsAPIFixture(t)

	w := patchIntegrationsAs(t, engine, admin, `{"ai":{"model":""}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("组不完整 PATCH 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "配置不完整") {
		t.Fatalf("组不完整提示异常: %s", w.Body.String())
	}
}

// TestUpdateIntegrationsGuard PATCH 守卫：空补丁 400、非管理员 403、未登录 401。
func TestUpdateIntegrationsGuard(t *testing.T) {
	engine, _, admin, normal := integrationsAPIFixture(t)

	if w := patchIntegrationsAs(t, engine, admin, `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("空补丁状态码 = %d, 期望 400", w.Code)
	}
	if w := patchIntegrationsAs(t, engine, normal, `{"ai":{"model":"m"}}`); w.Code != http.StatusForbidden {
		t.Fatalf("非管理员 PATCH 状态码 = %d, 期望 403", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/integrations", `{"ai":{"model":"m"}}`, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 PATCH 状态码 = %d, 期望 401", w.Code)
	}
}

func TestFigmaIntegrationRejectsInvalidURLWithoutChanges(t *testing.T) {
	engine, holders, admin, _ := integrationsAPIFixture(t)
	const originalURL = "http://figma.example.com/mcp"
	w := patchIntegrationsAs(t, engine, admin, `{"figma_mcp":{"url":"`+originalURL+`","access_token":"figma-secret-token"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("初始化 Figma 状态=%d body=%s", w.Code, w.Body.String())
	}
	before := getIntegrationsAs(t, engine, admin).Body.String()
	originalHolder := holders.Figma.Get()

	for _, invalidURL := range []string{"ftp://figma.example.com/mcp", "http://:8080", "http://userinfo@:8080"} {
		w = patchIntegrationsAs(t, engine, admin, fmt.Sprintf(`{"figma_mcp":{"url":%q,"access_token":"replacement-must-not-be-saved"}}`, invalidURL))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法 Figma URL %q 状态=%d body=%s", invalidURL, w.Code, w.Body.String())
		}
		after := getIntegrationsAs(t, engine, admin).Body.String()
		if after != before || holders.Figma.Get() != originalHolder {
			t.Fatalf("非法 PATCH %q 改变配置或 Holder:\nbefore=%s\nafter=%s", invalidURL, before, after)
		}
	}
}

func TestFigmaIntegrationDefaults(t *testing.T) {
	engine, holders, admin, _ := integrationsAPIFixture(t)
	w := getIntegrationsAs(t, engine, admin)
	var info IntegrationInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.FigmaMcp.Url != "" || info.FigmaMcp.AccessToken != nil || info.FigmaMcp.Enabled || holders.Figma.Get() != nil {
		t.Fatalf("Figma 默认配置应为空且禁用: %+v", info.FigmaMcp)
	}
}
