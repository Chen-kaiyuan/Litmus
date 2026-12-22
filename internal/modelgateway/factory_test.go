package modelgateway_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	mg "github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type factoryRequestRecord struct {
	Path   string
	Auth   string
	APIKey string
	Model  string
	Stream bool
}

func credentialSHA(ciphertext string) string {
	sum := sha256.Sum256([]byte(ciphertext))
	return hex.EncodeToString(sum[:])
}

func newFactoryProtocolServer(t *testing.T, anthropic bool) (*httptest.Server, chan factoryRequestRecord) {
	t.Helper()
	records := make(chan factoryRequestRecord, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		records <- factoryRequestRecord{Path: r.URL.Path, Auth: r.Header.Get("Authorization"), APIKey: r.Header.Get("x-api-key"), Model: body.Model, Stream: body.Stream}
		if anthropic {
			writeSSE(w, "data: {\"type\":\"message_stop\"}\n\n")
			return
		}
		writeSSE(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, records
}

func drainFactoryGateway(t *testing.T, gateway mg.Gateway, model string) {
	t.Helper()
	if err := gateway.Stream(context.Background(), mg.Request{Model: model}, func(mg.StreamEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestFactoryPinnedRuntimeUsesCurrentCredential(t *testing.T) {
	oldServer, oldRequests := newFactoryProtocolServer(t, false)
	newServer, newRequests := newFactoryProtocolServer(t, true)
	factory := mg.NewFactory()
	snapshot := mg.RuntimeSnapshot{ModelID: 42, APIFormat: "openai-chat", Model: "gpt-pinned", BaseURL: oldServer.URL + "/v1", Temperature: 0.1}
	oldConfig := mg.Config{APIFormat: "openai-chat", Model: "gpt-pinned", BaseURL: oldServer.URL + "/v1", APIKey: "sk-old-secret", Temperature: 0.1, CredentialSHA256: credentialSHA("ciphertext-old")}
	if err := factory.Replace(map[int64]mg.Config{42: oldConfig}); err != nil {
		t.Fatal(err)
	}
	currentBefore, err := factory.Resolve(42)
	if err != nil {
		t.Fatal(err)
	}
	first, err := factory.ResolvePinned(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if first.CredentialSHA256 != credentialSHA("ciphertext-old") || !reflect.DeepEqual(first.Snapshot, snapshot) {
		t.Fatalf("首次钉版解析异常: %+v", first)
	}
	drainFactoryGateway(t, first.Gateway, snapshot.Model)
	firstRequest := <-oldRequests
	if firstRequest.Path != "/v1/chat/completions" || firstRequest.Auth != "Bearer sk-old-secret" || firstRequest.Model != "gpt-pinned" {
		t.Fatalf("首次请求异常: %+v", firstRequest)
	}

	newConfig := mg.Config{APIFormat: "anthropic-messages", Model: "claude-current", BaseURL: newServer.URL, APIKey: "sk-new-secret", Temperature: 0.9, CredentialSHA256: credentialSHA("ciphertext-new")}
	if err := factory.Replace(map[int64]mg.Config{42: newConfig}); err != nil {
		t.Fatal(err)
	}
	second, err := factory.ResolvePinned(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if second.CredentialSHA256 != credentialSHA("ciphertext-new") || !reflect.DeepEqual(second.Snapshot, snapshot) {
		t.Fatalf("第二次钉版解析异常: %+v", second)
	}
	encoded, err := json.Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"sk-old-secret", "sk-new-secret", "ciphertext-old", "ciphertext-new"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("ResolvedRuntime JSON 泄露 %q: %s", secret, encoded)
		}
	}
	drainFactoryGateway(t, second.Gateway, snapshot.Model)
	secondRequest := <-oldRequests
	if secondRequest.Path != "/v1/chat/completions" || secondRequest.Auth != "Bearer sk-new-secret" || secondRequest.Model != "gpt-pinned" || secondRequest.APIKey != "" {
		t.Fatalf("钉版协议/URL/模型或当前 Key 异常: %+v", secondRequest)
	}
	select {
	case record := <-newRequests:
		t.Fatalf("钉版请求误用 registry 当前非敏感配置: %+v", record)
	default:
	}

	current, err := factory.Resolve(42)
	if err != nil {
		t.Fatal(err)
	}
	drainFactoryGateway(t, current, "claude-current")
	currentRequest := <-newRequests
	if currentRequest.Path != "/v1/messages" || currentRequest.APIKey != "sk-new-secret" || currentRequest.Model != "claude-current" {
		t.Fatalf("普通 Resolve 未使用当前配置: %+v", currentRequest)
	}

	// Replace 前取得的 Gateway 保留旧协议、旧地址和旧 Key，不受后续原子替换影响。
	drainFactoryGateway(t, currentBefore, "gpt-pinned")
	retained := <-oldRequests
	if retained.Auth != "Bearer sk-old-secret" || retained.Path != "/v1/chat/completions" {
		t.Fatalf("旧 Gateway 行为被修改: %+v", retained)
	}
}

func TestFactoryPublishCopiesPreparedSnapshot(t *testing.T) {
	config := mg.Config{APIFormat: "openai-chat", Model: "gpt", BaseURL: "https://example.com/v1", APIKey: "secret", CredentialSHA256: "sha"}
	prepared, err := mg.Prepare(map[int64]mg.Config{7: config})
	if err != nil {
		t.Fatal(err)
	}
	factory := mg.NewFactory()
	factory.Publish(prepared)
	original, err := factory.Resolve(7)
	if err != nil {
		t.Fatal(err)
	}

	delete(prepared, 7)
	prepared[8] = prepared[7]
	if current, err := factory.Resolve(7); err != nil || current != original {
		t.Fatalf("修改原 prepared map 破坏了已发布 Gateway: %v", err)
	}
	if _, err := factory.Resolve(8); err == nil {
		t.Fatal("向原 prepared map 添加条目不应改变 Factory")
	}
	snapshot := mg.RuntimeSnapshot{ModelID: 7, APIFormat: "openai-chat", Model: "gpt", BaseURL: "https://example.com/v1"}
	if resolved, err := factory.ResolvePinned(snapshot); err != nil || resolved.CredentialSHA256 != "sha" {
		t.Fatalf("修改原 prepared map 破坏了钉版凭据: %+v err=%v", resolved, err)
	}
}

func TestFactoryPublishedMapConcurrentCallerWritesAreSafe(t *testing.T) {
	prepared, err := mg.Prepare(map[int64]mg.Config{
		7: {APIFormat: "openai-chat", Model: "gpt", BaseURL: "https://example.com/v1", APIKey: "secret", CredentialSHA256: "sha"},
	})
	if err != nil {
		t.Fatal(err)
	}
	factory := mg.NewFactory()
	factory.Publish(prepared)
	snapshot := mg.RuntimeSnapshot{ModelID: 7, APIFormat: "openai-chat", Model: "gpt", BaseURL: "https://example.com/v1"}
	const iterations = 100
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			delete(prepared, 7)
			if current, err := mg.Prepare(map[int64]mg.Config{
				7: {APIFormat: "openai-chat", Model: "gpt", BaseURL: "https://example.com/v1", APIKey: "secret", CredentialSHA256: "sha"},
			}); err != nil {
				t.Errorf("并发准备测试条目失败: %v", err)
				return
			} else {
				prepared[7] = current[7]
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			if _, err := factory.Resolve(7); err != nil {
				t.Errorf("并发 Resolve 失败: %v", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			if _, err := factory.ResolvePinned(snapshot); err != nil {
				t.Errorf("并发 ResolvePinned 失败: %v", err)
				return
			}
		}
	}()
	wg.Wait()
}

func TestFactoryReplaceFailureIsAtomicAndErrorsDoNotLeakKeys(t *testing.T) {
	factory := mg.NewFactory()
	if _, err := factory.Resolve(7); err == nil {
		t.Fatal("空 Factory 不应解析模型")
	}
	valid := mg.Config{APIFormat: "openai-chat", Model: "gpt", BaseURL: "https://example.com/v1", APIKey: "old-secret", CredentialSHA256: "old-sha"}
	if err := factory.Replace(map[int64]mg.Config{7: valid}); err != nil {
		t.Fatal(err)
	}
	oldGateway, err := factory.Resolve(7)
	if err != nil {
		t.Fatal(err)
	}
	err = factory.Replace(map[int64]mg.Config{7: {APIFormat: "unsupported", Model: "bad", BaseURL: "https://new.example.com", APIKey: "new-secret", CredentialSHA256: "new-sha"}})
	assertSecretAbsent(t, err, "old-secret", "new-secret")
	current, resolveErr := factory.Resolve(7)
	if resolveErr != nil || current != oldGateway {
		t.Fatalf("Prepare 失败改变了已发布 map: current=%v err=%v", current, resolveErr)
	}
	_, err = factory.ResolvePinned(mg.RuntimeSnapshot{ModelID: 99, APIFormat: "openai-chat", Model: "missing", BaseURL: "https://example.com"})
	assertSecretAbsent(t, err, "old-secret", "new-secret")
}

func TestAIModelGatewayDisableRetainsPinnedCredential(t *testing.T) {
	oldServer, oldRequests := newFactoryProtocolServer(t, false)
	newServer, newRequests := newFactoryProtocolServer(t, true)
	db, err := store.Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "settings.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	holders := service.NewIntegrationHolders()
	security := config.SecurityConfig{EncryptionKey: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))}
	svc := service.NewSettingsService(db, security, config.Default(), holders)
	actor := &service.Identity{UserID: 1, Username: "admin", IsAdmin: true}
	created, err := svc.CreateAIModel(actor, service.AIModelInput{APIFormat: "openai-chat", ModelID: "gpt-pinned", BaseURL: oldServer.URL + "/v1", APIKey: "stored-old", Temperature: 0.2, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if holders.ModelGateway == nil {
		t.Fatal("SettingsService 未将 Gateway Factory 接入 IntegrationHolders")
	}
	if err := service.EnsureAdmin(db, "root", "root-pass"); err != nil {
		t.Fatal(err)
	}
	var admin store.User
	if err := db.Where("username = ?", "root").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	project := store.Project{Name: "Pinned Runtime", Code: "PINNED", CreatedBy: admin.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	agent := store.Agent{ProjectID: project.ID, Kind: "case_designer", Name: "pinned-agent", LatestVersion: 1, CreatedBy: admin.ID}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	snapshot := mg.RuntimeSnapshot{ModelID: created.ID, APIFormat: created.APIFormat, Model: created.ModelID, BaseURL: created.BaseURL, Temperature: created.Temperature}
	modelSnapshot, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	version := store.AgentVersion{
		AgentID: agent.ID, Version: 1, SystemPrompt: "historical pinned prompt",
		ModelID: created.ID, ModelSnapshot: string(modelSnapshot), ToolPolicies: "[]",
		MaxSteps: 5, MaxInputTokens: 4096, MaxOutputTokens: 1024,
		ApprovalTimeoutSeconds: 900, CreatedBy: admin.ID,
	}
	if err := db.Create(&version).Error; err != nil {
		t.Fatalf("建立真实 AgentVersion 外键关联失败: %v", err)
	}
	format, model, enabled := "anthropic-messages", "claude-current", false
	baseURL, key := newServer.URL, "stored-new"
	if _, err := svc.UpdateAIModel(actor, created.ID, service.AIModelPatch{APIFormat: &format, ModelID: &model, BaseURL: &baseURL, APIKey: &key, Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteAIModel(actor, created.ID); !errors.Is(err, service.ErrConflict) {
		t.Fatalf("真实 AgentVersion 引用的删除保护回归: %v", err)
	}
	var row store.AIModel
	if err := db.First(&row, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	resolved, err := holders.ModelGateway.ResolvePinned(snapshot)
	if err != nil {
		t.Fatalf("停用模型后钉版解析失败: %v", err)
	}
	if resolved.CredentialSHA256 != credentialSHA(row.APIKeyCiphertext) || !reflect.DeepEqual(resolved.Snapshot, snapshot) {
		t.Fatalf("停用模型钉版运行时异常: %+v", resolved)
	}
	drainFactoryGateway(t, resolved.Gateway, snapshot.Model)
	record := <-oldRequests
	if record.Auth != "Bearer stored-new" || record.Path != "/v1/chat/completions" || record.Model != "gpt-pinned" {
		t.Fatalf("停用模型未使用钉版配置与当前凭据: %+v", record)
	}
	select {
	case record := <-newRequests:
		t.Fatalf("停用模型钉版请求误用当前地址: %+v", record)
	default:
	}
}

func TestAIModelGatewayPrepareFailureKeepsBothRuntimes(t *testing.T) {
	db, err := store.Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "settings.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	holders := service.NewIntegrationHolders()
	security := config.SecurityConfig{EncryptionKey: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))}
	svc := service.NewSettingsService(db, security, config.Default(), holders)
	actor := &service.Identity{UserID: 1, Username: "admin", IsAdmin: true}
	created, err := svc.CreateAIModel(actor, service.AIModelInput{APIFormat: "openai-chat", ModelID: "gpt", BaseURL: "https://example.com/v1", APIKey: "stored", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	oldGateway, err := holders.ModelGateway.Resolve(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldRuntime := holders.AI.Get()
	invalidURL := "https://user:pass@example.com/v1"
	if _, err := ai.NewOpenAICompat(invalidURL, "valid-secret", "broken"); err != nil {
		t.Fatalf("前置条件失败：旧 ai.Provider 必须接受 userinfo BaseURL: %v", err)
	}
	keyBytes, err := base64.StdEncoding.DecodeString(security.EncryptionKey)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := store.Encrypt(keyBytes, []byte("valid-secret"))
	if err != nil {
		t.Fatal(err)
	}
	invalid := store.AIModel{APIFormat: "openai-chat", ModelID: "broken", BaseURL: invalidURL, APIKeyCiphertext: ciphertext, Enabled: true}
	if err := db.Create(&invalid).Error; err != nil {
		t.Fatal(err)
	}
	displayName := "must-rollback"
	_, err = svc.UpdateAIModel(actor, created.ID, service.AIModelPatch{DisplayName: &displayName})
	if err == nil || !strings.Contains(err.Error(), "Gateway Prepare") {
		t.Fatalf("失败必须明确来自 modelgateway.Prepare，而不是解密或旧 Provider: %v", err)
	}
	assertSecretAbsent(t, err, "valid-secret")
	if _, resolveErr := holders.ModelGateway.Resolve(invalid.ID); resolveErr == nil {
		t.Fatal("Prepare 失败的候选模型被发布")
	}
	currentGateway, err := holders.ModelGateway.Resolve(created.ID)
	if err != nil || currentGateway != oldGateway {
		t.Fatal("Prepare 失败发布了新 Gateway map")
	}
	currentRuntime := holders.AI.Get()
	if currentRuntime.Models[created.ID].Provider != oldRuntime.Models[created.ID].Provider || currentRuntime.Models[created.ID].DisplayName != oldRuntime.Models[created.ID].DisplayName {
		t.Fatal("Prepare 失败改变了旧 ai.Provider runtime")
	}
	var row store.AIModel
	if err := db.First(&row, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.DisplayName == displayName {
		t.Fatal("Prepare 失败后数据库更新未回滚")
	}
}
