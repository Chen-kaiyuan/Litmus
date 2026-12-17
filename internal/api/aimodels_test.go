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

func aiModelsAPIFixture(t *testing.T) (*gin.Engine, *service.IntegrationHolders, *http.Cookie, *http.Cookie) {
	t.Helper()
	db := openTestDB(t)
	holders := service.NewIntegrationHolders()
	cfg := config.Default()
	settingsSvc := service.NewSettingsService(db, config.SecurityConfig{EncryptionKey: testEnvKeyB64()}, cfg, holders)
	if err := settingsSvc.EnsureSettings(cfg); err != nil {
		t.Fatalf("种子失败: %v", err)
	}
	authSvc := service.New(db)
	engine := gin.New()
	engine.Use(middleware.Audit(db), gin.Recovery())
	RegisterHandlersWithOptions(engine, &Server{
		Auth: authSvc, Users: service.NewUserService(db), Settings: settingsSvc,
	}, GinServerOptions{Middlewares: []MiddlewareFunc{MiddlewareFunc(middleware.Auth(authSvc))}})
	admin := loginAdmin(t, engine)
	_ = createUserAs(t, engine, admin, "model-user", "模型普通用户")
	normal := login(t, engine, "model-user", userPassword)
	return engine, holders, admin, normal
}

func newAIModelUpstream(t *testing.T, wantKey string, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("上游路径=%q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+wantKey {
			t.Errorf("Authorization=%q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}]}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"error":{"message":"upstream rejected %s"}}`, wantKey)
	}))
}

func createAIModelAs(t *testing.T, engine *gin.Engine, admin *http.Cookie, upstream *httptest.Server, name string, enabled bool) map[string]any {
	t.Helper()
	body := fmt.Sprintf(`{"api_format":"openai-chat","model_id":%q,"display_name":%q,"base_url":%q,"api_key":"sk-model-secret","temperature":0.2,"vision_enabled":true,"enabled":%t}`,
		name+"-id", name, upstream.URL+"/v1", enabled)
	w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models", body, cookieHeader(admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建模型状态=%d body=%s", w.Code, w.Body.String())
	}
	var model map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &model); err != nil {
		t.Fatal(err)
	}
	return model
}

func TestAIModelAPICRDAndMaskedSecrets(t *testing.T) {
	engine, _, admin, normal := aiModelsAPIFixture(t)
	upstream := newAIModelUpstream(t, "sk-model-secret", http.StatusOK)
	defer upstream.Close()

	created := createAIModelAs(t, engine, admin, upstream, "主模型", true)
	id := created["id"].(string)
	if created["api_key"] == "sk-model-secret" || !strings.Contains(created["api_key"].(string), "****") {
		t.Fatalf("创建响应未脱敏: %v", created["api_key"])
	}
	if strings.Contains(string(mustJSON(t, created)), "sk-model-secret") {
		t.Fatal("创建响应泄露 API Key")
	}

	w := doJSON(t, engine, http.MethodGet, "/api/v1/ai-models", "", cookieHeader(admin))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "sk-model-secret") || !strings.Contains(w.Body.String(), "****") {
		t.Fatalf("列表状态=%d body=%s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/ai-models", "", cookieHeader(normal)); w.Code != http.StatusForbidden {
		t.Fatalf("普通用户列表状态=%d", w.Code)
	}

	w = doJSON(t, engine, http.MethodPatch, "/api/v1/ai-models/"+id,
		`{"display_name":"改名模型","api_key":""}`, cookieHeader(admin))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "改名模型") {
		t.Fatalf("更新状态=%d body=%s", w.Code, w.Body.String())
	}

	w = doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/"+id+"/default", "", cookieHeader(admin))
	if w.Code != http.StatusNoContent {
		t.Fatalf("设默认状态=%d body=%s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/ai-models/"+id, "", cookieHeader(admin))
	if w.Code != http.StatusConflict {
		t.Fatalf("删除默认模型状态=%d body=%s", w.Code, w.Body.String())
	}

	second := createAIModelAs(t, engine, admin, upstream, "备用模型", true)
	secondID := second["id"].(string)
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/"+secondID+"/default", "", cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("切换默认状态=%d body=%s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/ai-models/"+id, "", cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("删除状态=%d body=%s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/ai-models/"+id, "", cookieHeader(admin)); w.Code != http.StatusNotFound {
		t.Fatalf("删除不存在模型状态=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAIModelAPIRejectsInvalidBaseURLsWithoutPersistence(t *testing.T) {
	engine, _, admin, _ := aiModelsAPIFixture(t)
	upstream := newAIModelUpstream(t, "sk-model-secret", http.StatusOK)
	defer upstream.Close()
	created := createAIModelAs(t, engine, admin, upstream, "原模型", true)
	id := created["id"].(string)

	for _, invalidURL := range []string{"://bad", "ftp://ai.example.com/v1", "http://:8080", "http://userinfo@:8080"} {
		createBody := fmt.Sprintf(`{"api_format":"openai-chat","model_id":"invalid","display_name":"不应创建","base_url":%q,"api_key":"sk-model-secret","temperature":0.2,"vision_enabled":false,"enabled":true}`, invalidURL)
		if w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models", createBody, cookieHeader(admin)); w.Code != http.StatusBadRequest {
			t.Fatalf("Create URL %q 状态=%d body=%s", invalidURL, w.Code, w.Body.String())
		}
		updateBody := fmt.Sprintf(`{"display_name":"不应更新","base_url":%q}`, invalidURL)
		if w := doJSON(t, engine, http.MethodPatch, "/api/v1/ai-models/"+id, updateBody, cookieHeader(admin)); w.Code != http.StatusBadRequest {
			t.Fatalf("Update URL %q 状态=%d body=%s", invalidURL, w.Code, w.Body.String())
		}
		candidateBody := fmt.Sprintf(`{"api_format":"openai-chat","model_id":"candidate","base_url":%q,"api_key":"sk-model-secret","temperature":0.2}`, invalidURL)
		if w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/test", candidateBody, cookieHeader(admin)); w.Code != http.StatusBadRequest {
			t.Fatalf("候选 Test URL %q 状态=%d body=%s", invalidURL, w.Code, w.Body.String())
		}
		savedBody := fmt.Sprintf(`{"api_format":"openai-chat","model_id":"原模型-id","base_url":%q,"api_key":"","temperature":0.2}`, invalidURL)
		if w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/"+id+"/test", savedBody, cookieHeader(admin)); w.Code != http.StatusBadRequest {
			t.Fatalf("已保存 Test URL %q 状态=%d body=%s", invalidURL, w.Code, w.Body.String())
		}

		w := doJSON(t, engine, http.MethodGet, "/api/v1/ai-models", "", cookieHeader(admin))
		var models []AIModelInfo
		if err := json.Unmarshal(w.Body.Bytes(), &models); err != nil {
			t.Fatal(err)
		}
		if len(models) != 1 || models[0].DisplayName != "原模型" || models[0].BaseUrl != upstream.URL+"/v1" {
			t.Fatalf("URL %q 失败后模型表发生变化: %+v", invalidURL, models)
		}
	}
}

func TestAIModelAPIConnectionTests(t *testing.T) {
	engine, _, admin, normal := aiModelsAPIFixture(t)
	upstream := newAIModelUpstream(t, "sk-model-secret", http.StatusOK)
	defer upstream.Close()
	created := createAIModelAs(t, engine, admin, upstream, "测试模型", true)
	id := created["id"].(string)

	candidate := fmt.Sprintf(`{"api_format":"openai-chat","model_id":"candidate","display_name":"候选","base_url":%q,"api_key":"sk-model-secret","temperature":0.2}`,
		upstream.URL+"/v1")
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/test", candidate, cookieHeader(normal)); w.Code != http.StatusForbidden {
		t.Fatalf("普通用户候选测试状态=%d", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/test", candidate, cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("候选测试状态=%d body=%s", w.Code, w.Body.String())
	}

	// 保存配置测试留空 API Key，必须复用创建时保存的密钥（上方 PATCH 也验证空串不清空）。
	patch := doJSON(t, engine, http.MethodPatch, "/api/v1/ai-models/"+id, `{"api_key":""}`, cookieHeader(admin))
	if patch.Code != http.StatusOK {
		t.Fatalf("空密钥 PATCH 状态=%d", patch.Code)
	}
	saved := fmt.Sprintf(`{"api_format":"openai-chat","model_id":"测试模型-id","display_name":"测试模型","base_url":%q,"api_key":"","temperature":0.2}`, upstream.URL+"/v1")
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/"+id+"/test", saved, cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("保存配置测试状态=%d body=%s", w.Code, w.Body.String())
	}

	failedUpstream := newAIModelUpstream(t, "sk-model-secret", http.StatusUnauthorized)
	defer failedUpstream.Close()
	failed := fmt.Sprintf(`{"api_format":"openai-chat","model_id":"candidate","display_name":"候选","base_url":%q,"api_key":"sk-model-secret","temperature":0.2}`, failedUpstream.URL+"/v1")
	w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/test", failed, cookieHeader(admin))
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "sk-model-secret") {
		t.Fatalf("失败测试状态=%d body=%s", w.Code, w.Body.String())
	}
}

func TestGenerationOptionsAPIHidesConnectionSecrets(t *testing.T) {
	engine, _, admin, normal := aiModelsAPIFixture(t)
	upstream := newAIModelUpstream(t, "sk-model-secret", http.StatusOK)
	defer upstream.Close()
	enabled := createAIModelAs(t, engine, admin, upstream, "启用模型", true)
	id := enabled["id"].(string)
	createAIModelAs(t, engine, admin, upstream, "停用模型", false)
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/ai-models/"+id+"/default", "", cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("设默认状态=%d", w.Code)
	}
	if w := patchIntegrationsAs(t, engine, admin, `{"figma_mcp":{"url":"http://figma.example.com/mcp"}}`); w.Code != http.StatusOK {
		t.Fatalf("配置 Figma 状态=%d body=%s", w.Code, w.Body.String())
	}

	w := doJSON(t, engine, http.MethodGet, "/api/v1/generation-options", "", cookieHeader(normal))
	if w.Code != http.StatusOK {
		t.Fatalf("生成选项状态=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, forbidden := range []string{"sk-model-secret", "base_url", "api_key", "access_token", "停用模型", upstream.URL, "figma.example.com"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("生成选项泄露或包含 %q: %s", forbidden, body)
		}
	}
	var got struct {
		Models []struct {
			ID            string `json:"id"`
			DisplayName   string `json:"display_name"`
			ModelID       string `json:"model_id"`
			IsDefault     bool   `json:"is_default"`
			VisionEnabled bool   `json:"vision_enabled"`
		} `json:"models"`
		FigmaMCPEnabled bool `json:"figma_mcp_enabled"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Models) != 1 || got.Models[0].ID != id || !got.Models[0].IsDefault || !got.Models[0].VisionEnabled || !got.FigmaMCPEnabled {
		t.Fatalf("生成选项内容异常: %+v", got)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/generation-options", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录生成选项状态=%d", w.Code)
	}
}

func newFigmaTestServer(t *testing.T, wantToken string, compatible bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantAuthorization := ""
		if wantToken != "" {
			wantAuthorization = "Bearer " + wantToken
		}
		if r.Header.Get("Authorization") != wantAuthorization {
			t.Errorf("Figma Authorization=%q, want %q", r.Header.Get("Authorization"), wantAuthorization)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("解析 MCP 请求: %v", err)
			return
		}
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fake", "version": "1"}}
		case "tools/list":
			tools := []any{map[string]any{"name": "get_design_context"}}
			if compatible {
				tools = append(tools, map[string]any{"name": "get_screenshot"})
			}
			result = map[string]any{"tools": tools}
		default:
			t.Errorf("未知 MCP 方法 %q", req.Method)
			result = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
}

func TestFigmaSettingsAndConnectionAPI(t *testing.T) {
	engine, holders, admin, normal := integrationsAPIFixture(t)
	savedServer := newFigmaTestServer(t, "figma-saved-token", true)
	defer savedServer.Close()

	patch := fmt.Sprintf(`{"figma_mcp":{"url":%q,"access_token":"figma-saved-token"}}`, savedServer.URL)
	if w := patchIntegrationsAs(t, engine, normal, patch); w.Code != http.StatusForbidden {
		t.Fatalf("普通用户 PATCH 状态=%d", w.Code)
	}
	w := patchIntegrationsAs(t, engine, admin, patch)
	if w.Code != http.StatusOK || holders.Figma.Get() == nil {
		t.Fatalf("Figma PATCH 状态=%d body=%s holder=%v", w.Code, w.Body.String(), holders.Figma.Get() != nil)
	}
	if strings.Contains(w.Body.String(), "figma-saved-token") || !strings.Contains(w.Body.String(), "figm****oken") {
		t.Fatalf("Figma PATCH 脱敏异常: %s", w.Body.String())
	}
	w = patchIntegrationsAs(t, engine, admin, `{"figma_mcp":{"access_token":""}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("仅空 Token 应视为空 patch: status=%d body=%s", w.Code, w.Body.String())
	}
	if got := getIntegrationsAs(t, engine, admin); !strings.Contains(got.Body.String(), "figm****oken") {
		t.Fatalf("空 Token patch 不应清空原 Token: %s", got.Body.String())
	}
	w = patchIntegrationsAs(t, engine, admin, fmt.Sprintf(`{"figma_mcp":{"url":%q,"access_token":""}}`, savedServer.URL+"/updated"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "figm****oken") {
		t.Fatalf("有效 URL 更新时空 Token 应保留: status=%d body=%s", w.Code, w.Body.String())
	}

	if w := doJSON(t, engine, http.MethodPost, "/api/v1/integrations/figma_mcp/test", `{}`, cookieHeader(normal)); w.Code != http.StatusForbidden {
		t.Fatalf("普通用户连接测试状态=%d", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/integrations/figma_mcp/test", `{}`, cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("保存配置测试状态=%d body=%s", w.Code, w.Body.String())
	}

	candidateServer := newFigmaTestServer(t, "figma-candidate-token", true)
	defer candidateServer.Close()
	candidate := fmt.Sprintf(`{"url":%q,"access_token":"figma-candidate-token"}`, candidateServer.URL)
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/integrations/figma_mcp/test", candidate, cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("候选配置测试状态=%d body=%s", w.Code, w.Body.String())
	}
	if got := getIntegrationsAs(t, engine, admin); !strings.Contains(got.Body.String(), savedServer.URL) || strings.Contains(got.Body.String(), candidateServer.URL) {
		t.Fatalf("候选测试不应持久化: %s", got.Body.String())
	}

	// 非空候选 URL 即使 Token 留空，也不得把已保存 Token 发往候选主机。
	unauthenticatedCandidate := newFigmaTestServer(t, "", true)
	defer unauthenticatedCandidate.Close()
	blankTokenCandidate := fmt.Sprintf(`{"url":%q,"access_token":""}`, unauthenticatedCandidate.URL)
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/integrations/figma_mcp/test", blankTokenCandidate, cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("空 Token 候选测试不得复用旧 Token: status=%d body=%s", w.Code, w.Body.String())
	}
	if got := getIntegrationsAs(t, engine, admin); !strings.Contains(got.Body.String(), savedServer.URL) || !strings.Contains(got.Body.String(), "figm****oken") || strings.Contains(got.Body.String(), unauthenticatedCandidate.URL) {
		t.Fatalf("空 Token 候选测试不应写库或清除旧 Token: %s", got.Body.String())
	}

	incompatible := newFigmaTestServer(t, "figma-saved-token", false)
	defer incompatible.Close()
	badCandidate := fmt.Sprintf(`{"url":%q,"access_token":"figma-saved-token"}`, incompatible.URL)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/integrations/figma_mcp/test", badCandidate, cookieHeader(admin))
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "figma-saved-token") {
		t.Fatalf("不兼容工具状态=%d body=%s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/integrations/figma_mcp/test", `{"url":"://bad","access_token":"figma-saved-token"}`, cookieHeader(admin))
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "figma-saved-token") {
		t.Fatalf("非法 URL 状态=%d body=%s", w.Code, w.Body.String())
	}

	w = patchIntegrationsAs(t, engine, admin, `{"figma_mcp":{"access_token":null}}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"access_token":null`) || !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatalf("清空 Token 后视图异常: %s", w.Body.String())
	}
	w = patchIntegrationsAs(t, engine, admin, `{"figma_mcp":{"url":""}}`)
	if w.Code != http.StatusOK || holders.Figma.Get() != nil || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("清空 URL 后未禁用: status=%d body=%s", w.Code, w.Body.String())
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
