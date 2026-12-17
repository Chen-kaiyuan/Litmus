package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// testSettingsKey 测试用 AES-256 密钥（同 api 包 testEnvKeyB64 取值）。
func testSettingsKey() config.SecurityConfig {
	return config.SecurityConfig{EncryptionKey: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))}
}

// newSettingsDB 建库 + 迁移 + 一个管理员用户（updated_by 引用用）。
func newSettingsDB(t *testing.T) (*store.User, *gorm.DB) {
	t.Helper()
	db := newTestDB(t)
	if err := EnsureAdmin(db, "admin", "pass-123456"); err != nil {
		t.Fatalf("创建管理员失败: %v", err)
	}
	var admin store.User
	if err := db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("查询管理员失败: %v", err)
	}
	return &admin, db
}

// settingsCfgWithAI 构造带 openai-compatible AI 段的 config（base_url 由调用方注入假端点）。
func settingsCfgWithAI(baseURL string) *config.Config {
	cfg := config.Default()
	cfg.AI = config.AIConfig{Type: "openai-compatible", BaseURL: baseURL, APIKey: "sk-test-123456", Model: "test-model"}
	return cfg
}

// TestSettingsEnsureSeedsAndIdempotent 首启种子：config 值全部落库（敏感项加密），
// 重复执行不覆盖（DB 有值优先），修改 config 后再跑也不动库内值。
func TestSettingsEnsureSeedsAndIdempotent(t *testing.T) {
	admin, db := newSettingsDB(t)
	cfg := settingsCfgWithAI("http://ai.example.com/v1")
	cfg.Feishu = config.FeishuConfig{AppID: "cli_test", AppKey: "fs-secret-987654321"}
	cfg.Gitlab = config.GitlabConfig{BaseURL: "http://gitlab.example.com", APIToken: "glpat-seed-token", WebhookSecret: "wh-sec"}

	svc := NewSettingsService(db, testSettingsKey(), cfg, nil)
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatalf("首启种子失败: %v", err)
	}

	// 明文项原样、敏感项密文落库（读回明文一致）
	for key, want := range map[string]string{
		SettingAIBaseURL:     "http://ai.example.com/v1",
		SettingAIModel:       "test-model",
		SettingFeishuAppID:   "cli_test",
		SettingGitlabBaseURL: "http://gitlab.example.com",
	} {
		got, ok, err := svc.Get(key)
		if err != nil || !ok || got != want {
			t.Fatalf("Get(%s) = (%q, %v, %v), 期望 (%q, true, nil)", key, got, ok, err, want)
		}
	}
	for key, want := range map[string]string{
		SettingAIAPIKey:        "sk-test-123456",
		SettingFeishuAppSecret: "fs-secret-987654321",
		SettingGitlabAPIToken:  "glpat-seed-token",
	} {
		got, ok, err := svc.Get(key)
		if err != nil || !ok || got != want {
			t.Fatalf("Get(%s) 敏感项解密失败 = (%q, %v, %v), 期望 (%q, true, nil)", key, got, ok, err, want)
		}
		// 库内应为密文（不等于明文且 encrypted=1）
		var row store.Setting
		if err := db.Where("key = ?", key).First(&row).Error; err != nil {
			t.Fatalf("查询种子行 %s 失败: %v", key, err)
		}
		if !row.Encrypted || row.Value == want {
			t.Fatalf("敏感项 %s 库内应为密文（encrypted=%v, value 原文泄露?）", key, row.Encrypted)
		}
	}

	// 幂等：改 config 值再跑 → 库内值不被覆盖
	cfg.AI.Model = "changed-model"
	cfg.Gitlab.APIToken = "glpat-other"
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatalf("重复种子失败: %v", err)
	}
	if v, _, _ := svc.Get(SettingAIModel); v != "test-model" {
		t.Fatalf("重复种子后 model = %q, 期望保持 %q", v, "test-model")
	}
	if v, _, _ := svc.Get(SettingGitlabAPIToken); v != "glpat-seed-token" {
		t.Fatalf("重复种子后 token = %q, 期望保持种子值", v)
	}
	_ = admin
}

// TestSettingsSetAndGet Set 覆盖与加密回读：upsert 更新（updated_by 落值）、空串清空、
// 未配置 key Get 返回 false。
func TestSettingsSetAndGet(t *testing.T) {
	admin, db := newSettingsDB(t)
	svc := NewSettingsService(db, testSettingsKey(), config.Default(), nil)
	actor := &Identity{UserID: admin.ID, Username: "admin", IsAdmin: true}

	if err := svc.Set(actor, SettingAIModel, "m1", false); err != nil {
		t.Fatalf("Set 明文失败: %v", err)
	}
	if err := svc.Set(actor, SettingAIAPIKey, "sk-plain-key-98765", true); err != nil {
		t.Fatalf("Set 敏感失败: %v", err)
	}
	if v, ok, _ := svc.Get(SettingAIModel); !ok || v != "m1" {
		t.Fatalf("Get model = (%q, %v)", v, ok)
	}
	if v, ok, _ := svc.Get(SettingAIAPIKey); !ok || v != "sk-plain-key-98765" {
		t.Fatalf("Get api_key 解密 = (%q, %v)", v, ok)
	}
	var row store.Setting
	db.Where("key = ?", SettingAIAPIKey).First(&row)
	if row.UpdatedBy == nil || *row.UpdatedBy != admin.ID {
		t.Fatalf("updated_by 应落操作者: %v", row.UpdatedBy)
	}

	// upsert 覆盖 + 清空（敏感空串 → 明文空值落库，读回空）
	if err := svc.Set(actor, SettingAIAPIKey, "sk-new-key-123456", true); err != nil {
		t.Fatalf("Set 覆盖失败: %v", err)
	}
	if v, _, _ := svc.Get(SettingAIAPIKey); v != "sk-new-key-123456" {
		t.Fatalf("覆盖后 Get = %q", v)
	}
	if err := svc.Set(actor, SettingAIAPIKey, "", true); err != nil {
		t.Fatalf("Set 清空失败: %v", err)
	}
	if v, ok, _ := svc.Get(SettingAIAPIKey); !ok || v != "" {
		t.Fatalf("清空后 Get = (%q, %v), 期望 (\"\", true)", v, ok)
	}

	// 未配置 key
	if _, ok, _ := svc.Get("not.exist"); ok {
		t.Fatal("未配置 key Get 应返回 false")
	}
}

// TestSettingsSensitiveSetWithoutKey 未配置加密密钥时写敏感值 → 明确错误（M3-3 语义）。
func TestSettingsSensitiveSetWithoutKey(t *testing.T) {
	_, db := newSettingsDB(t)
	svc := NewSettingsService(db, config.SecurityConfig{}, config.Default(), nil)
	err := svc.Set(nil, SettingAIAPIKey, "sk-anything", true)
	if err == nil {
		t.Fatal("无密钥写敏感值应报错")
	}
}

// TestSettingsSnapshotFallback 回退语义：行不存在回退 config 值；行存在（含清空空值）
// 用 settings 值不回弹。
func TestSettingsSnapshotFallback(t *testing.T) {
	_, db := newSettingsDB(t)
	cfg := settingsCfgWithAI("http://fallback.example.com/v1")
	svc := NewSettingsService(db, testSettingsKey(), cfg, nil)

	// 无行 → 回退 config
	snap, err := svc.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot 失败: %v", err)
	}
	if snap.AI.BaseURL != "http://fallback.example.com/v1" || !snap.AI.Enabled {
		t.Fatalf("无行时应回退 config: %+v", snap.AI)
	}

	// 种入 + 清空 api_key → 行存在空值：不回弹 config，AI 禁用
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatalf("种子失败: %v", err)
	}
	if err := svc.Set(nil, SettingAIAPIKey, "", true); err != nil {
		t.Fatalf("清空失败: %v", err)
	}
	snap, err = svc.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot 失败: %v", err)
	}
	if snap.AI.APIKey != "" || snap.AI.Enabled {
		t.Fatalf("清空后不应回弹 config 值: %+v", snap.AI)
	}
}

// lastAIURL 假 AI 端点最近一次命中的服务标识（TestSettingsRebuildHotSwapsAIProvider 用）。
var lastAIURL string

// TestSettingsRebuildHotSwapsAIProvider 热重建：旧配置迁移为业务模型后，初建请求打
// A 端点；修改模型 base_url 立即重建，第二次请求打 B 端点（Holder 语义 + 装配验证）。
func TestSettingsRebuildHotSwapsAIProvider(t *testing.T) {
	_, db := newSettingsDB(t)
	hit := func(name string) *httptest.Server { // 记录请求命中的假 OpenAI 兼容端点
		var mu sync.Mutex
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			lastAIURL = name
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
		}))
		return srv
	}
	srvA, srvB := hit("A"), hit("B")
	t.Cleanup(srvA.Close)
	t.Cleanup(srvB.Close)

	cfg := settingsCfgWithAI(srvA.URL)
	holders := NewIntegrationHolders()
	svc := NewSettingsService(db, testSettingsKey(), cfg, holders)
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatalf("种子失败: %v", err)
	}

	rt := holders.AI.Get()
	if rt.Provider == nil || rt.Type != "openai-chat" || rt.Model != "test-model" || rt.DefaultModelID == 0 {
		t.Fatalf("初建运行时异常: %+v", rt)
	}
	if _, err := rt.Provider.ChatCompletion(context.Background(),
		[]ai.Message{{Role: "user", Content: "ping"}}); err != nil {
		t.Fatalf("首次调用失败: %v", err)
	}
	if lastAIURL != "A" {
		t.Fatalf("首次请求应打 A 端点, got %q", lastAIURL)
	}

	// 模型保存即时生效，不再读取已经迁移的 legacy base_url。
	if _, err := svc.UpdateAIModel(adminIdentity(), rt.DefaultModelID, AIModelPatch{BaseURL: ptr(srvB.URL)}); err != nil {
		t.Fatalf("更新模型失败: %v", err)
	}
	rt2 := holders.AI.Get()
	if _, err := rt2.Provider.ChatCompletion(context.Background(),
		[]ai.Message{{Role: "user", Content: "pong"}}); err != nil {
		t.Fatalf("重建后调用失败: %v", err)
	}
	if lastAIURL != "B" {
		t.Fatalf("重建后请求应打 B 端点, got %q", lastAIURL)
	}
}

// TestSettingsRebuildFeishuAndGitlabHolders 飞书/GitLab Holder 热重建：配置完整 →
// 客户端非 nil；清空 → nil。
func TestSettingsRebuildFeishuAndGitlabHolders(t *testing.T) {
	_, db := newSettingsDB(t)
	cfg := config.Default()
	cfg.Feishu = config.FeishuConfig{AppID: "cli_x", AppKey: "secret-y"}
	cfg.Gitlab = config.GitlabConfig{BaseURL: "http://gitlab.example.com", APIToken: "glpat-x"}
	holders := NewIntegrationHolders()
	svc := NewSettingsService(db, testSettingsKey(), cfg, holders)
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatalf("种子失败: %v", err)
	}
	if holders.FeishuClient.Get() == nil || holders.FeishuFetch.Get() == nil {
		t.Fatal("飞书配置完整时 Holder 应有客户端/拉取函数")
	}
	if holders.Gitlab.Get() == nil {
		t.Fatal("GitLab 配置完整时 Holder 应有客户端")
	}

	// 清空飞书与 GitLab 配置（整组）→ Rebuild 后均为 nil（禁用）
	for k, v := range map[string]string{
		SettingFeishuAppID:     "",
		SettingFeishuAppSecret: "",
		SettingGitlabBaseURL:   "",
		SettingGitlabAPIToken:  "",
	} {
		if err := svc.Set(nil, k, v, false); err != nil {
			t.Fatalf("清空 %s 失败: %v", k, err)
		}
	}
	if err := svc.Rebuild(); err != nil {
		t.Fatalf("Rebuild 失败: %v", err)
	}
	if holders.FeishuClient.Get() != nil || holders.FeishuFetch.Get() != nil || holders.Gitlab.Get() != nil {
		t.Fatal("清空后 Holder 内容应为 nil（集成禁用）")
	}
}

// TestSettingsLegacyGitlabMigration legacy 单项目映射迁移：首种时写入对应项目行；
// 再次 EnsureSettings 不重复执行（不覆盖管理员后续清空）；已有项目级映射时不迁移。
func TestSettingsLegacyGitlabMigration(t *testing.T) {
	admin, db := newSettingsDB(t)

	// 造两个项目（P01 为 legacy 映射目标）
	db.Create(&store.Project{ID: 1001, Name: "P01", Code: "P01", CreatedBy: admin.ID})
	db.Create(&store.Project{ID: 1002, Name: "P02", Code: "P02", CreatedBy: admin.ID})

	cfg := config.Default()
	cfg.Gitlab = config.GitlabConfig{
		BaseURL: "http://gitlab.example.com", APIToken: "glpat-x",
		LitmusProjectID: 1001, ProjectID: 42,
	}
	svc := NewSettingsService(db, testSettingsKey(), cfg, nil)
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatalf("首启种子失败: %v", err)
	}
	var proj, proj2, proj3 store.Project
	if err := db.First(&proj, 1001).Error; err != nil {
		t.Fatalf("查询 P01 失败: %v", err)
	}
	if proj.GitlabProjectID == nil || *proj.GitlabProjectID != 42 {
		t.Fatalf("legacy 迁移后 P01.gitlab_project_id = %v, 期望 42", proj.GitlabProjectID)
	}
	if err := db.First(&proj2, 1002).Error; err != nil {
		t.Fatalf("查询 P02 失败: %v", err)
	}
	if proj2.GitlabProjectID != nil {
		t.Fatalf("P02 不应被 legacy 迁移动到: %v", proj2.GitlabProjectID)
	}

	// 幂等：清掉 P01 映射再跑 → legacy 种子已存在（非首种）不重复迁移，保持管理员清空语义
	db.Model(&store.Project{}).Where("id = ?", 1001).Update("gitlab_project_id", nil)
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatalf("重复种子失败: %v", err)
	}
	if err := db.First(&proj3, 1001).Error; err != nil {
		t.Fatalf("重复查询 P01 失败: %v", err)
	}
	if proj3.GitlabProjectID != nil {
		t.Fatalf("重复启动不应重放 legacy 迁移: %v", proj3.GitlabProjectID)
	}

	// 已有项目级映射时（新库首次种子）不迁移：Q02 已映射 → Q01 保持空
	db2 := newTestDB(t)
	if err := EnsureAdmin(db2, "admin", "pass-123456"); err != nil {
		t.Fatalf("建管理员失败: %v", err)
	}
	var admin2 store.User
	db2.Where("username = ?", "admin").First(&admin2)
	db2.Create(&store.Project{ID: 2001, Name: "Q01", Code: "Q01", CreatedBy: admin2.ID})
	db2.Create(&store.Project{ID: 2002, Name: "Q02", Code: "Q02", CreatedBy: admin2.ID})
	db2.Model(&store.Project{}).Where("id = ?", 2002).Update("gitlab_project_id", 99)
	cfg2 := config.Default()
	cfg2.Gitlab = config.GitlabConfig{LitmusProjectID: 2001, ProjectID: 42}
	svc2 := NewSettingsService(db2, testSettingsKey(), cfg2, nil)
	if err := svc2.EnsureSettings(cfg2); err != nil {
		t.Fatalf("种子失败: %v", err)
	}
	var q1 store.Project
	db2.First(&q1, 2001)
	if q1.GitlabProjectID != nil {
		t.Fatalf("已有项目级映射时 legacy 不应迁移覆盖: %v", q1.GitlabProjectID)
	}
}

func TestLegacyAIModelMigrationSeedsEncryptedDefaultOnce(t *testing.T) {
	_, db := newSettingsDB(t)
	cfg := settingsCfgWithAI("http://ai.example.com/v1///")
	holders := NewIntegrationHolders()
	svc := NewSettingsService(db, testSettingsKey(), cfg, holders)
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureSettings(cfg); err != nil {
		t.Fatal(err)
	}
	var rows []store.AIModel
	if err := db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("legacy 迁移模型数=%d, want 1", len(rows))
	}
	row := rows[0]
	if row.APIFormat != "openai-chat" || row.ModelID != "test-model" || row.BaseURL != "http://ai.example.com/v1" ||
		!row.Enabled || !row.IsDefault || row.Temperature != cfg.AI.Temperature {
		t.Fatalf("legacy 迁移字段异常: %+v", row)
	}
	if row.APIKeyCiphertext == cfg.AI.APIKey {
		t.Fatal("legacy API Key 未加密")
	}
	plain, err := store.Decrypt(testEncryptionKey(t), row.APIKeyCiphertext)
	if err != nil || string(plain) != cfg.AI.APIKey {
		t.Fatalf("legacy API Key 解密失败: %v", err)
	}
	rt := holders.AI.Get()
	if rt.DefaultModelID != row.ID || rt.Type != "openai-chat" || rt.Model != row.ModelID || rt.Models[row.ID].Provider == nil {
		t.Fatalf("legacy 默认运行时异常: %+v", rt)
	}
}

func TestLegacyAIModelMigrationRejectsBaseURLEmptyAfterNormalization(t *testing.T) {
	_, db := newSettingsDB(t)
	cfg := settingsCfgWithAI(" / ")
	svc := NewSettingsService(db, testSettingsKey(), cfg, NewIntegrationHolders())
	if err := svc.EnsureSettings(cfg); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("规范化后为空的 legacy BaseURL err=%v, want ErrInvalidArgument", err)
	}
	var count int64
	if err := db.Model(&store.AIModel{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("非法 legacy 配置不应写入业务模型")
	}
}

func TestLegacyAIModelMigrationSkipsMockAndIncompleteConfig(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     *config.Config
		wantErr bool
	}{
		{name: "mock", cfg: func() *config.Config {
			cfg := config.Default()
			cfg.AI = config.AIConfig{Type: ai.TypeMock, MockResponses: []string{"ok"}}
			return cfg
		}()},
		{name: "配置不完整", wantErr: true, cfg: func() *config.Config {
			cfg := settingsCfgWithAI("http://ai.example.com/v1")
			cfg.AI.APIKey = ""
			return cfg
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, db := newSettingsDB(t)
			holders := NewIntegrationHolders()
			svc := NewSettingsService(db, testSettingsKey(), tc.cfg, holders)
			err := svc.EnsureSettings(tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("EnsureSettings err=%v, wantErr=%v", err, tc.wantErr)
			}
			var count int64
			if err := db.Model(&store.AIModel{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("不应迁移业务模型: count=%d err=%v", count, err)
			}
			rt := holders.AI.Get()
			if tc.cfg.AI.Type == ai.TypeMock {
				if rt.Provider == nil || rt.Type != ai.TypeMock || rt.DefaultModelID != 0 {
					t.Fatalf("mock 运行时未保留: %+v", rt)
				}
				got, err := rt.Resolve(0)
				if err != nil || got.Provider == nil || got.Model != "mock" {
					t.Fatalf("mock 默认解析异常: runtime=%+v err=%v", got, err)
				}
			}
		})
	}
}

func TestFigmaSettingsEncryptMaskAndRebuild(t *testing.T) {
	admin, db := newSettingsDB(t)
	actor := &Identity{UserID: admin.ID, IsAdmin: true}
	holders := NewIntegrationHolders()
	s := NewSettingsService(db, testSettingsKey(), config.Default(), holders)
	const url = "http://figma.example.com/mcp"
	const token = "figma-secret-token"
	update := func(url, token *string) error {
		var patch IntegrationsPatch
		patch.Figma.URL = url
		patch.Figma.AccessToken = token
		_, err := s.UpdateIntegrations(actor, patch)
		return err
	}
	if err := update(ptr(url), ptr(token)); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Figma.Enabled || snap.Figma.URL != url || snap.Figma.AccessToken != token || holders.Figma.Get() == nil {
		t.Fatalf("Figma 快照/Holder 异常: %+v holder=%v", snap.Figma, holders.Figma.Get() != nil)
	}
	view, err := s.IntegrationView(actor)
	if err != nil {
		t.Fatal(err)
	}
	if !view.Figma.Enabled || view.Figma.AccessToken == nil || *view.Figma.AccessToken != "figm****oken" {
		t.Fatalf("Figma 管理视图异常: %+v", view.Figma)
	}
	var setting store.Setting
	if err := db.Where("key = ?", SettingFigmaMCPAccessToken).First(&setting).Error; err != nil {
		t.Fatal(err)
	}
	if setting.Value == token || !setting.Encrypted {
		t.Fatal("Figma Token 明文落库")
	}
	plain, err := store.Decrypt(testEncryptionKey(t), setting.Value)
	if err != nil || string(plain) != token {
		t.Fatalf("Figma Token 解密失败: %v", err)
	}

	// service 层 nil 表示不修改；显式空串清空 Token，但 URL 完整时仍保持启用。
	if err := update(nil, nil); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot()
	if snap.Figma.AccessToken != token {
		t.Fatal("缺省不应清空 Figma Token")
	}
	if err := update(nil, ptr("")); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot()
	if snap.Figma.AccessToken != "" || !snap.Figma.Enabled || holders.Figma.Get() == nil {
		t.Fatalf("无 Token 不应禁用 Figma: %+v", snap.Figma)
	}
	if err := update(ptr(""), nil); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot()
	if snap.Figma.Enabled || holders.Figma.Get() != nil {
		t.Fatalf("空 URL 应禁用 Figma: %+v", snap.Figma)
	}
}

func TestFigmaSettingsRejectInvalidURLWithoutChanges(t *testing.T) {
	admin, db := newSettingsDB(t)
	actor := &Identity{UserID: admin.ID, IsAdmin: true}
	holders := NewIntegrationHolders()
	s := NewSettingsService(db, testSettingsKey(), config.Default(), holders)
	const originalURL = "http://figma.example.com/mcp"
	const originalToken = "figma-secret-token"
	var initial IntegrationsPatch
	initial.Figma.URL = ptr(originalURL)
	initial.Figma.AccessToken = ptr(originalToken)
	if _, err := s.UpdateIntegrations(actor, initial); err != nil {
		t.Fatal(err)
	}
	originalHolder := holders.Figma.Get()

	for _, invalidURL := range []string{"://bad", "figma.example.com/mcp", "ftp://figma.example.com/mcp", "http:///missing-host", "http://:8080", "http://userinfo@:8080"} {
		var patch IntegrationsPatch
		patch.Figma.URL = ptr(invalidURL)
		patch.Figma.AccessToken = ptr("replacement-must-not-be-saved")
		if _, err := s.UpdateIntegrations(actor, patch); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("URL %q err=%v, want ErrInvalidArgument", invalidURL, err)
		}
		snap, err := s.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if snap.Figma.URL != originalURL || snap.Figma.AccessToken != originalToken || holders.Figma.Get() != originalHolder {
			t.Fatalf("URL %q 非法更新改变了配置或 Holder: %+v", invalidURL, snap.Figma)
		}
	}

	// 合法绝对 URL 先 trim 再落库。
	var trimmed IntegrationsPatch
	trimmed.Figma.URL = ptr("  https://figma.example.com/new/mcp  ")
	if _, err := s.UpdateIntegrations(actor, trimmed); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot()
	if err != nil || snap.Figma.URL != "https://figma.example.com/new/mcp" || !snap.Figma.Enabled {
		t.Fatalf("合法 URL 未 trim 或启用: %+v err=%v", snap.Figma, err)
	}

	// 历史直写配置可能非法，Snapshot/Rebuild 必须将其视为禁用。
	if err := s.Set(actor, SettingFigmaMCPURL, "ftp://figma.example.com/mcp", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	snap, err = s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Figma.Enabled || holders.Figma.Get() != nil {
		t.Fatalf("历史非法 URL 不应启用或创建 Holder: %+v", snap.Figma)
	}
}

func TestUpdateIntegrationsRollsBackDBAndCacheOnSecondFieldFailure(t *testing.T) {
	admin, db := newSettingsDB(t)
	actor := &Identity{UserID: admin.ID, IsAdmin: true}
	holders := NewIntegrationHolders()
	// 无加密密钥：先写 URL 成功，随后非空 Token 加密必然失败。
	s := NewSettingsService(db, config.SecurityConfig{}, config.Default(), holders)
	const originalURL = "http://figma.example.com/original"
	const originalToken = "figma-original-token"
	if err := s.Set(actor, SettingFigmaMCPURL, originalURL, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(actor, SettingFigmaMCPAccessToken, originalToken, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	originalHolder := holders.Figma.Get()

	var patch IntegrationsPatch
	patch.Figma.URL = ptr("http://figma.example.com/replacement")
	patch.Figma.AccessToken = ptr("figma-replacement-token")
	if _, err := s.UpdateIntegrations(actor, patch); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("缺少加密密钥 err=%v, want ErrInvalidArgument", err)
	}
	var row store.Setting
	if err := db.Where("key = ?", SettingFigmaMCPURL).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Value != originalURL {
		t.Fatalf("第二字段失败后 DB 首字段被部分提交: got %q want %q", row.Value, originalURL)
	}
	cachedURL, ok, err := s.Get(SettingFigmaMCPURL)
	if err != nil || !ok || cachedURL != originalURL {
		t.Fatalf("第二字段失败后缓存首字段改变: got %q ok=%t err=%v", cachedURL, ok, err)
	}
	cachedToken, ok, err := s.Get(SettingFigmaMCPAccessToken)
	if err != nil || !ok || cachedToken != originalToken {
		t.Fatalf("第二字段失败后缓存 Token 改变: got %q ok=%t err=%v", cachedToken, ok, err)
	}
	if holders.Figma.Get() != originalHolder {
		t.Fatal("失败补丁不应替换 Figma Holder")
	}
}

func TestGenerationOptionsOnlyExposeEnabledSafeModels(t *testing.T) {
	holders := NewIntegrationHolders()
	holders.AI.Set(AIRuntime{
		DefaultModelID: 7,
		Models: map[int64]AIModelRuntime{
			7: {ID: 7, DisplayName: "默认模型", Model: "gpt-safe", Vision: true, Enabled: true},
			8: {ID: 8, DisplayName: "停用模型", Model: "gpt-disabled", Enabled: false},
		},
	})
	holders.Figma.Set(figma.NewClient("http://figma.example.com/mcp", ""))
	s := &SettingsService{holders: holders}
	got, err := s.GenerationOptions(&Identity{UserID: 9})
	if err != nil {
		t.Fatal(err)
	}
	if !got.FigmaMCPEnabled || len(got.Models) != 1 {
		t.Fatalf("GenerationOptions=%+v", got)
	}
	model := got.Models[0]
	if model.ID != 7 || model.DisplayName != "默认模型" || model.ModelID != "gpt-safe" || !model.IsDefault || !model.VisionEnabled {
		t.Fatalf("模型选项异常: %+v", model)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"base_url", "api_key", "access_token", "Provider", "停用模型"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("生成选项包含 %q: %s", forbidden, encoded)
		}
	}
	if _, err := s.GenerationOptions(nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("未登录 err=%v, want ErrForbidden", err)
	}
}
