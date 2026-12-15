package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestAIRuntimeResolveUsesLegacyDefault(t *testing.T) {
	provider := ai.NewMock([]string{"ok"})
	rt := AIRuntime{Provider: provider, Type: ai.TypeMock, Model: "legacy-model", DefaultVision: true}

	got, err := rt.Resolve(0)
	if err != nil {
		t.Fatalf("Resolve(0) 失败: %v", err)
	}
	if got.Provider != provider || got.Type != ai.TypeMock || got.Model != "legacy-model" || !got.Vision || !got.Enabled {
		t.Fatalf("旧默认运行时解析结果异常: %+v", got)
	}
}

func TestAIRuntimeResolveSelectsRegistryModels(t *testing.T) {
	legacy := ai.NewMock([]string{"legacy"})
	selected := ai.NewMock([]string{"selected"})
	rt := AIRuntime{
		Provider: legacy, Type: ai.TypeMock, Model: "legacy-model",
		DefaultModelID: 7,
		Models: map[int64]AIModelRuntime{
			7: {ID: 7, DisplayName: "默认业务模型", Provider: selected, Type: "openai-chat", Model: "gpt-test", Vision: true, Enabled: true},
		},
	}

	for _, tc := range []struct {
		name string
		id   int64
	}{
		{name: "默认模型", id: 0},
		{name: "显式选择", id: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rt.Resolve(tc.id)
			if err != nil {
				t.Fatalf("Resolve(%d) 失败: %v", tc.id, err)
			}
			if got.ID != 7 || got.DisplayName != "默认业务模型" || got.Provider != selected ||
				got.Type != "openai-chat" || got.Model != "gpt-test" || !got.Vision || !got.Enabled {
				t.Fatalf("注册模型解析结果异常: %+v", got)
			}
		})
	}
}

func TestAIRuntimeResolveRejectsDisabledModel(t *testing.T) {
	rt := AIRuntime{Models: map[int64]AIModelRuntime{7: {Enabled: false}}}
	if _, err := rt.Resolve(7); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("err=%v, want ErrInvalidArgument", err)
	}
}

func TestAIRuntimeResolveRejectsUnavailableModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		rt   AIRuntime
	}{
		{name: "不存在", rt: AIRuntime{}},
		{name: "Provider 为空", rt: AIRuntime{Models: map[int64]AIModelRuntime{7: {Enabled: true}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.rt.Resolve(7); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v, want ErrInvalidArgument", err)
			}
		})
	}
}

func adminIdentity() *Identity {
	return &Identity{UserID: 1, Username: "admin", IsAdmin: true}
}

func ptr[T any](v T) *T { return &v }

func testEncryptionKey(t *testing.T) []byte {
	t.Helper()
	key, err := testSettingsKey().EncryptionKeyBytes()
	if err != nil {
		t.Fatalf("读取测试加密密钥失败: %v", err)
	}
	return key
}

func newAIModelServiceForTest(t *testing.T) (*SettingsService, *gorm.DB) {
	t.Helper()
	_, db := newSettingsDB(t)
	return NewSettingsService(db, testSettingsKey(), config.Default(), NewIntegrationHolders()), db
}

func validAIModelInput() AIModelInput {
	return AIModelInput{
		APIFormat: "openai-chat", ModelID: "gpt-test", DisplayName: "测试模型",
		BaseURL: "https://example.com/v1///", APIKey: "original", Temperature: 0.2,
		VisionEnabled: true, Enabled: true,
	}
}

func TestAIModelCRUDAndMaskedViews(t *testing.T) {
	s, db := newAIModelServiceForTest(t)
	created, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	if created.BaseURL != "https://example.com/v1" || !created.Enabled || !created.VisionEnabled {
		t.Fatalf("创建视图异常: %+v", created)
	}
	if created.APIKey == nil || strings.Contains(*created.APIKey, "original") {
		t.Fatal("API Key 视图必须脱敏")
	}
	var row store.AIModel
	if err := db.First(&row, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.APIKeyCiphertext == "" || row.APIKeyCiphertext == "original" {
		t.Fatal("API Key 必须加密落库")
	}
	plain, err := store.Decrypt(testEncryptionKey(t), row.APIKeyCiphertext)
	if err != nil || string(plain) != "original" {
		t.Fatalf("解密结果不符: %v", err)
	}

	views, err := s.ListAIModels(adminIdentity())
	if err != nil || len(views) != 1 {
		t.Fatalf("ListAIModels len=%d err=%v", len(views), err)
	}
	encoded, err := json.Marshal(views[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "original") || strings.Contains(string(encoded), row.APIKeyCiphertext) {
		t.Fatal("列表 JSON 泄露 API Key 或密文")
	}

	updated, err := s.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{DisplayName: ptr("已改名")})
	if err != nil || updated.DisplayName != "已改名" {
		t.Fatalf("UpdateAIModel view=%+v err=%v", updated, err)
	}
	if err := s.DeleteAIModel(adminIdentity(), created.ID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&store.AIModel{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("删除后模型数=%d err=%v", count, err)
	}
	if _, ok := s.holders.AI.Get().Models[created.ID]; ok {
		t.Fatal("删除后运行时仍保留模型")
	}
}

func TestUpdateAIModelBlankKeyPreservesCiphertext(t *testing.T) {
	s, db := newAIModelServiceForTest(t)
	created, err := s.CreateAIModel(adminIdentity(), AIModelInput{APIFormat: "openai-chat", ModelID: "gpt-test", BaseURL: "https://example.com/v1", APIKey: "original", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var before store.AIModel
	if err := db.First(&before, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	_, err = s.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{DisplayName: ptr("renamed"), APIKey: ptr("")})
	if err != nil {
		t.Fatal(err)
	}
	var row store.AIModel
	if err := db.First(&row, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.APIKeyCiphertext != before.APIKeyCiphertext {
		t.Fatal("留空 API Key 不应重新加密或覆盖密文")
	}
	plain, err := store.Decrypt(testEncryptionKey(t), row.APIKeyCiphertext)
	if err != nil || string(plain) != "original" {
		t.Fatalf("plaintext=%q err=%v", plain, err)
	}
}

func TestAIModelInputValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*AIModelInput)
	}{
		{name: "协议", mutate: func(in *AIModelInput) { in.APIFormat = "unknown" }},
		{name: "模型 ID", mutate: func(in *AIModelInput) { in.ModelID = " " }},
		{name: "Base URL", mutate: func(in *AIModelInput) { in.BaseURL = "" }},
		{name: "初始 API Key", mutate: func(in *AIModelInput) { in.APIKey = "" }},
		{name: "温度过小", mutate: func(in *AIModelInput) { in.Temperature = -0.1 }},
		{name: "温度过高", mutate: func(in *AIModelInput) { in.Temperature = 2.1 }},
		{name: "温度 NaN", mutate: func(in *AIModelInput) { in.Temperature = math.NaN() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := newAIModelServiceForTest(t)
			in := validAIModelInput()
			tc.mutate(&in)
			if _, err := s.CreateAIModel(adminIdentity(), in); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v, want ErrInvalidArgument", err)
			}
			var count int64
			if err := db.Model(&store.AIModel{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("非法输入不应落库: count=%d err=%v", count, err)
			}
		})
	}
}

func TestAIModelRequiresAdmin(t *testing.T) {
	s, _ := newAIModelServiceForTest(t)
	nonAdmin := &Identity{UserID: 2, Username: "user"}
	if _, err := s.ListAIModels(nonAdmin); !errors.Is(err, ErrForbidden) {
		t.Fatalf("List err=%v", err)
	}
	if _, err := s.CreateAIModel(nonAdmin, validAIModelInput()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("Create err=%v", err)
	}
	if err := s.TestAIModel(nonAdmin, 0, validAIModelInput()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("Test err=%v", err)
	}
}

func TestAIModelDefaultUniqueness(t *testing.T) {
	s, db := newAIModelServiceForTest(t)
	first, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	secondInput := validAIModelInput()
	secondInput.ModelID = "gpt-second"
	second, err := s.CreateAIModel(adminIdentity(), secondInput)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultAIModel(adminIdentity(), first.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultAIModel(adminIdentity(), second.ID); err != nil {
		t.Fatal(err)
	}
	var rows []store.AIModel
	if err := db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	var defaults int
	for _, row := range rows {
		if row.IsDefault {
			defaults++
			if row.ID != second.ID {
				t.Fatal("旧默认模型未被清除")
			}
		}
	}
	if defaults != 1 {
		t.Fatalf("默认模型数=%d, want 1", defaults)
	}
	rt := s.holders.AI.Get()
	if rt.DefaultModelID != second.ID || rt.Model != "gpt-second" || rt.Type != "openai-chat" {
		t.Fatalf("默认运行时异常: %+v", rt)
	}
}

func TestAIModelDisabledDefaultAndSetDefaultRejection(t *testing.T) {
	_, db := newSettingsDB(t)
	cfg := config.Default()
	cfg.AI = config.AIConfig{Type: ai.TypeMock, MockResponses: []string{"legacy"}}
	s := NewSettingsService(db, testSettingsKey(), cfg, NewIntegrationHolders())
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultAIModel(adminIdentity(), created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	rt := s.holders.AI.Get()
	if rt.Provider == nil || rt.Type != ai.TypeMock {
		t.Fatal("测试应保留可检测的 legacy mock 运行时")
	}
	if _, err := rt.Resolve(0); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("停用默认模型不应回退 legacy: %v", err)
	}
	if _, err := rt.Resolve(created.ID); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("显式解析停用模型应失败: %v", err)
	}
	if err := s.SetDefaultAIModel(adminIdentity(), created.ID); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("停用模型设默认应失败: %v", err)
	}
}

func TestAIModelDeleteDefaultOrReferencedConflict(t *testing.T) {
	s, db := newAIModelServiceForTest(t)
	defaultModel, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultAIModel(adminIdentity(), defaultModel.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAIModel(adminIdentity(), defaultModel.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("删除默认模型 err=%v, want ErrConflict", err)
	}

	referencedInput := validAIModelInput()
	referencedInput.ModelID = "referenced"
	referenced, err := s.CreateAIModel(adminIdentity(), referencedInput)
	if err != nil {
		t.Fatal(err)
	}
	var admin store.User
	if err := db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	project := store.Project{Name: "P", Code: "P", CreatedBy: admin.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	sess := store.AIGenerationSession{
		ProjectID: project.ID, CreatedBy: admin.ID, PRDSource: "text", PRDContent: "prd",
		Status: GenStatusDraft, ProviderType: "openai-chat", Model: "referenced", ModelID: &referenced.ID,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAIModel(adminIdentity(), referenced.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("删除被引用模型 err=%v, want ErrConflict", err)
	}
	var count int64
	if err := db.Model(&store.AIModel{}).Where("id = ?", referenced.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("冲突删除不应移除模型: count=%d err=%v", count, err)
	}
}

func TestAIModelHotRebuildUsesFreshRuntime(t *testing.T) {
	hits := make(chan string, 2)
	server := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits <- name
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
		}))
	}
	serverA, serverB := server("A"), server("B")
	t.Cleanup(serverA.Close)
	t.Cleanup(serverB.Close)

	s, _ := newAIModelServiceForTest(t)
	in := validAIModelInput()
	in.BaseURL = serverA.URL
	created, err := s.CreateAIModel(adminIdentity(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultAIModel(adminIdentity(), created.ID); err != nil {
		t.Fatal(err)
	}
	oldRuntime := s.holders.AI.Get()
	if _, err := oldRuntime.Provider.ChatCompletion(context.Background(), []ai.Message{{Role: "user", Content: "ping"}}); err != nil {
		t.Fatal(err)
	}
	if hit := <-hits; hit != "A" {
		t.Fatalf("首次请求命中 %s", hit)
	}

	if _, err := s.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{BaseURL: ptr(serverB.URL + "///"), ModelID: ptr("gpt-b")}); err != nil {
		t.Fatal(err)
	}
	newRuntime := s.holders.AI.Get()
	if newRuntime.Model != "gpt-b" || newRuntime.Models[created.ID].Model != "gpt-b" {
		t.Fatalf("新运行时未更新: %+v", newRuntime)
	}
	if oldRuntime.Models[created.ID].Model != "gpt-test" {
		t.Fatal("重建修改了已发布的 Models map")
	}
	if _, err := newRuntime.Provider.ChatCompletion(context.Background(), []ai.Message{{Role: "user", Content: "ping"}}); err != nil {
		t.Fatal(err)
	}
	if hit := <-hits; hit != "B" {
		t.Fatalf("更新后请求命中 %s", hit)
	}
}

type recordedAIModelRequest struct {
	path   string
	auth   string
	apiKey string
	body   map[string]any
}

func TestAIModelCandidateConnectivityUsesRealProtocolsWithoutPersisting(t *testing.T) {
	for _, tc := range []struct {
		name       string
		format     string
		baseSuffix string
		wantPath   string
		response   string
	}{
		{name: "OpenAI Chat", format: "openai-chat", baseSuffix: "/v1///", wantPath: "/v1/chat/completions", response: `{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`},
		{name: "OpenAI Responses", format: "openai-responses", baseSuffix: "/v1/", wantPath: "/v1/responses", response: `{"output_text":"OK"}`},
		{name: "Anthropic Messages", format: "anthropic-messages", wantPath: "/v1/messages", response: `{"content":[{"type":"text","text":"OK"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan recordedAIModelRequest, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("解码请求失败: %v", err)
				}
				requests <- recordedAIModelRequest{path: r.URL.Path, auth: r.Header.Get("Authorization"), apiKey: r.Header.Get("x-api-key"), body: body}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tc.response)
			}))
			t.Cleanup(upstream.Close)

			s, db := newAIModelServiceForTest(t)
			in := validAIModelInput()
			in.APIFormat = tc.format
			in.BaseURL = upstream.URL + tc.baseSuffix
			in.APIKey = "candidate-secret"
			if err := s.TestAIModel(adminIdentity(), 0, in); err != nil {
				t.Fatal(err)
			}
			got := <-requests
			if got.path != tc.wantPath {
				t.Fatalf("请求路径=%q, want %q", got.path, tc.wantPath)
			}
			if tc.format == "anthropic-messages" {
				if got.apiKey != "candidate-secret" {
					t.Fatal("Anthropic 请求未使用候选 API Key")
				}
			} else if got.auth != "Bearer candidate-secret" {
				t.Fatal("OpenAI 请求未使用候选 API Key")
			}
			encoded, _ := json.Marshal(got.body)
			if !strings.Contains(string(encoded), "Reply with OK.") {
				t.Fatalf("连通性测试未发送最小 ping: %s", encoded)
			}
			var count int64
			if err := db.Model(&store.AIModel{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("候选测试不应持久化: count=%d err=%v", count, err)
			}
		})
	}
}

func TestAIModelSavedConnectivityBlankKeyUsesStoredSecret(t *testing.T) {
	auth := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
	}))
	t.Cleanup(upstream.Close)

	s, db := newAIModelServiceForTest(t)
	in := validAIModelInput()
	in.BaseURL = upstream.URL
	in.APIKey = "stored-secret"
	created, err := s.CreateAIModel(adminIdentity(), in)
	if err != nil {
		t.Fatal(err)
	}
	in.APIKey = ""
	if err := s.TestAIModel(adminIdentity(), created.ID, in); err != nil {
		t.Fatal(err)
	}
	if got := <-auth; got != "Bearer stored-secret" {
		t.Fatal("已保存模型留空 API Key 时未复用原密钥")
	}
	var count int64
	if err := db.Model(&store.AIModel{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("已保存模型测试不应新增记录: count=%d err=%v", count, err)
	}
}

func TestAIModelSavedConnectivityRejectsDisabledModel(t *testing.T) {
	s, _ := newAIModelServiceForTest(t)
	created, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if err := s.TestAIModel(adminIdentity(), created.ID, validAIModelInput()); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("停用模型连接测试 err=%v, want ErrInvalidArgument", err)
	}
}

func TestLegacyAIModelConcurrentRebuildSeedsOnce(t *testing.T) {
	_, db := newSettingsDB(t)
	cfg := settingsCfgWithAI("http://ai.example.com/v1")
	s := NewSettingsService(db, testSettingsKey(), cfg, NewIntegrationHolders())
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.Rebuild()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("并发 Rebuild 失败: %v", err)
		}
	}
	var count int64
	if err := db.Model(&store.AIModel{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("并发迁移模型数=%d, want 1, err=%v", count, err)
	}
}

func TestAIModelViewTimestamps(t *testing.T) {
	s, _ := newAIModelServiceForTest(t)
	before := time.Now().Add(-time.Second)
	created, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	if created.CreatedAt.Before(before) || created.UpdatedAt.Before(created.CreatedAt) {
		t.Fatalf("模型时间戳异常: created=%s updated=%s", created.CreatedAt, created.UpdatedAt)
	}
}
