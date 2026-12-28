package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestVaultAndWorkerHTTPContracts(t *testing.T) {
	engine, db, _ := newGenerationServer(t, nil, nil, nil)
	admin := loginAdmin(t, engine)
	project := createProjectAs(t, engine, admin, "Vault HTTP")
	var adminUser store.User
	if err := db.Where("username = ?", "admin").First(&adminUser).Error; err != nil {
		t.Fatal(err)
	}

	created := doJSON(t, engine, http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/vault/secrets", project.Id), `{"name":"GitLab Token","type":"bearer","scope":"private","target_url_patterns":["https://*.example.com/api/*"],"value":"vault-http-secret"}`, cookieHeader(admin))
	if created.Code != http.StatusCreated || strings.Contains(created.Body.String(), "vault-http-secret") || !strings.Contains(created.Body.String(), "masked_value") {
		t.Fatalf("create secret status=%d body=%s", created.Code, created.Body.String())
	}
	var secret map[string]any
	if err := json.Unmarshal(created.Body.Bytes(), &secret); err != nil {
		t.Fatal(err)
	}
	secretID := fmt.Sprint(secret["id"])
	listed := doJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/projects/%d/vault/secrets", project.Id), "", cookieHeader(admin))
	if listed.Code != http.StatusOK || strings.Contains(listed.Body.String(), "vault-http-secret") || strings.Contains(listed.Body.String(), "ciphertext") || !strings.Contains(listed.Body.String(), `"masked_value"`) {
		t.Fatalf("list secrets status=%d body=%s", listed.Code, listed.Body.String())
	}
	audited := doJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/projects/%d/security-audits?resource_type=vault_secret&resource_id=%s", project.Id, secretID), "", cookieHeader(admin))
	if audited.Code != http.StatusOK || strings.Contains(audited.Body.String(), "vault-http-secret") {
		t.Fatalf("audit status=%d body=%s", audited.Code, audited.Body.String())
	}
	var auditRows []map[string]any
	if err := json.Unmarshal(audited.Body.Bytes(), &auditRows); err != nil || len(auditRows) == 0 {
		t.Fatalf("audit rows=%s err=%v", audited.Body.String(), err)
	}
	if _, ok := auditRows[0]["details"].(map[string]any); !ok || auditRows[0]["request_id"] == "" || auditRows[0]["details_json"] != nil {
		t.Fatalf("audit contract=%+v", auditRows[0])
	}
	rotated := doJSON(t, engine, http.MethodPost, fmt.Sprintf("/api/v1/vault/secrets/%s/rotate", secretID), `{"value":"vault-http-secret-v2"}`, cookieHeader(admin))
	if rotated.Code != http.StatusOK || strings.Contains(rotated.Body.String(), "vault-http-secret-v2") {
		t.Fatalf("rotate status=%d body=%s", rotated.Code, rotated.Body.String())
	}

	injected := doJSON(t, engine, http.MethodPost, "/api/v1/vault/secrets/"+secretID+"/inject", `{"target_url":"https://api.example.com/api/v1/models","method":"GET"}`, cookieHeader(admin))
	if injected.Code != http.StatusOK || !strings.Contains(injected.Body.String(), `"allowed":true`) || strings.Contains(injected.Body.String(), "vault-http-secret") || strings.Contains(injected.Body.String(), `"headers"`) {
		t.Fatalf("injection response=%d %s", injected.Code, injected.Body.String())
	}
	denied := doJSON(t, engine, http.MethodPost, "/api/v1/vault/secrets/"+secretID+"/inject", `{"target_url":"https://evil.example.net/api/v1/models"}`, cookieHeader(admin))
	if denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), "vault-http-secret") {
		t.Fatalf("injection denial=%d %s", denied.Code, denied.Body.String())
	}

	workerCreated := doJSON(t, engine, http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/workers", project.Id), `{"name":"worker-http","labels":["macos"],"agent_ids":[]}`, cookieHeader(admin))
	if workerCreated.Code != http.StatusCreated || !strings.Contains(workerCreated.Body.String(), "registration_token") || strings.Contains(workerCreated.Body.String(), "registration_token_hash") {
		t.Fatalf("create worker status=%d body=%s", workerCreated.Code, workerCreated.Body.String())
	}
	var worker map[string]any
	if err := json.Unmarshal(workerCreated.Body.Bytes(), &worker); err != nil {
		t.Fatal(err)
	}
	token := fmt.Sprint(worker["registration_token"])
	workerID := fmt.Sprint(worker["id"])
	registered := doJSON(t, engine, http.MethodPost, "/api/v1/worker/registration", fmt.Sprintf(`{"token":%q,"hostname":"worker-host","version":"1.0.0","environment_info":{"os":"darwin"},"capabilities":["browser"]}`, token), nil)
	if registered.Code != http.StatusOK || !strings.Contains(registered.Body.String(), `"status":"online"`) || strings.Contains(registered.Body.String(), token) {
		t.Fatalf("register status=%d body=%s", registered.Code, registered.Body.String())
	}
	heartbeat := doJSON(t, engine, http.MethodPost, "/api/v1/worker/heartbeat", fmt.Sprintf(`{"token":%q,"running_tasks":1,"waiting_tasks":2,"status":"executing","version":"1.0.0"}`, token), nil)
	if heartbeat.Code != http.StatusOK || !strings.Contains(heartbeat.Body.String(), `"running_tasks":1`) {
		t.Fatalf("heartbeat status=%d body=%s", heartbeat.Code, heartbeat.Body.String())
	}
	upgrade := doJSON(t, engine, http.MethodPost, fmt.Sprintf("/api/v1/workers/%s/upgrade", workerID), `{"target_version":"1.1.0"}`, cookieHeader(admin))
	if upgrade.Code != http.StatusOK || !strings.Contains(upgrade.Body.String(), `"upgrade_status":"rolling"`) {
		t.Fatalf("upgrade status=%d body=%s", upgrade.Code, upgrade.Body.String())
	}
	rotatedToken := doJSON(t, engine, http.MethodPost, fmt.Sprintf("/api/v1/workers/%s/rotate-token", workerID), `{}`, cookieHeader(admin))
	if rotatedToken.Code != http.StatusOK || !strings.Contains(rotatedToken.Body.String(), "registration_token") {
		t.Fatalf("rotate token=%d %s", rotatedToken.Code, rotatedToken.Body.String())
	}
	var rotatedWorker map[string]any
	if err := json.Unmarshal(rotatedToken.Body.Bytes(), &rotatedWorker); err != nil {
		t.Fatal(err)
	}
	oldHeartbeat := doJSON(t, engine, http.MethodPost, "/api/v1/worker/heartbeat", fmt.Sprintf(`{"token":%q}`, token), nil)
	if oldHeartbeat.Code != http.StatusUnauthorized {
		t.Fatalf("old token heartbeat=%d %s", oldHeartbeat.Code, oldHeartbeat.Body.String())
	}
	newHeartbeat := doJSON(t, engine, http.MethodPost, "/api/v1/worker/heartbeat", fmt.Sprintf(`{"token":%q}`, fmt.Sprint(rotatedWorker["registration_token"])), nil)
	if newHeartbeat.Code != http.StatusOK {
		t.Fatalf("new token heartbeat=%d %s", newHeartbeat.Code, newHeartbeat.Body.String())
	}
}

func TestVaultUnavailableMapsToHTTP503(t *testing.T) {
	engine, _, _ := newGenerationServer(t, nil, nil, nil)
	admin := loginAdmin(t, engine)
	project := createProjectAs(t, engine, admin, "Vault unavailable")
	// 通过真实 service 错误映射验证降级契约；主程序在未配置密钥时注入同一个 nil-key service。
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/vault/secrets", project.Id), nil)
	writeServiceError(ctx, service.ErrUnavailable)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}
