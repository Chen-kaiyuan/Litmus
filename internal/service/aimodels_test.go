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
	"sync/atomic"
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

func TestUpdateAIModelNewKeyRepairsCorruptCiphertext(t *testing.T) {
	s, db := newAIModelServiceForTest(t)
	created, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&store.AIModel{}).Where("id = ?", created.ID).
		Update("api_key_ciphertext", "corrupt-ciphertext").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{
		DisplayName: ptr(" repaired "), APIKey: ptr("replacement-secret"),
	}); err != nil {
		t.Fatalf("提供新 API Key 时不应依赖损坏旧密文: %v", err)
	}
	var row store.AIModel
	if err := db.First(&row, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	plain, err := store.Decrypt(testEncryptionKey(t), row.APIKeyCiphertext)
	if err != nil || string(plain) != "replacement-secret" {
		t.Fatalf("新 API Key 未正确修复密文: err=%v", err)
	}
	if row.DisplayName != "repaired" {
		t.Fatalf("同事务其他字段未保存: %q", row.DisplayName)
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
		{name: "Base URL 畸形", mutate: func(in *AIModelInput) { in.BaseURL = "://bad" }},
		{name: "Base URL 非 HTTP", mutate: func(in *AIModelInput) { in.BaseURL = "ftp://ai.example.com/v1" }},
		{name: "Base URL 仅端口", mutate: func(in *AIModelInput) { in.BaseURL = "http://:8080" }},
		{name: "Base URL 空 Hostname 带 userinfo", mutate: func(in *AIModelInput) { in.BaseURL = "http://userinfo@:8080" }},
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

func TestAIModelDisableDefaultRejected(t *testing.T) {
	s, db := newAIModelServiceForTest(t)
	created, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultAIModel(adminIdentity(), created.ID); err != nil {
		t.Fatal(err)
	}
	oldRuntime := s.holders.AI.Get()
	if _, err := s.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{Enabled: ptr(false)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("停用默认模型 err=%v, want ErrConflict", err)
	}
	var row store.AIModel
	if err := db.First(&row, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !row.Enabled || !row.IsDefault {
		t.Fatal("被拒绝的默认模型停用不应写库")
	}
	if current := s.holders.AI.Get(); current.Provider != oldRuntime.Provider || current.DefaultModelID != created.ID {
		t.Fatal("被拒绝的默认模型停用不应替换运行时")
	}
}

func TestAIModelAnomalousDisabledDefaultNeverFallsBackToLegacy(t *testing.T) {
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
	// 模拟历史或异常数据绕过 service 留下停用的默认模型。
	if err := db.Model(&store.AIModel{}).Where("id = ?", created.ID).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Rebuild(); err != nil {
		t.Fatal(err)
	}
	rt := s.holders.AI.Get()
	if rt.Provider != nil || rt.Type != "" || rt.Model != "" {
		t.Fatalf("停用默认模型不应暴露 legacy 运行时: %+v", rt)
	}
	if rt.DefaultModelID != created.ID {
		t.Fatalf("默认模型 ID 丢失: %d", rt.DefaultModelID)
	}
	if _, err := rt.Resolve(0); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("停用默认模型 Resolve(0) 应失败: %v", err)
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

func TestAIModelDisjointPatchesAcrossServicesDoNotLoseFields(t *testing.T) {
	s1, db := newAIModelServiceForTest(t)
	created, err := s1.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	s2 := NewSettingsService(db, testSettingsKey(), config.Default(), NewIntegrationHolders())

	// 让第一个实例在读取后暂停，第二个实例先完成不相交 PATCH。PostgreSQL 的行锁会
	// 串行化此处；SQLite immediate 事务下由超时放行，两种路径最终都必须保留双方字段。
	const callbackName = "test:pause_first_ai_model_patch"
	entered := make(chan struct{})
	release := make(chan struct{})
	var paused atomic.Bool
	if err := db.Callback().Query().After("gorm:after_query").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table != "ai_models" {
			return
		}
		if _, ok := tx.Statement.Dest.(*store.AIModel); !ok {
			return
		}
		if paused.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Query().Remove(callbackName) })

	firstDone := make(chan error, 1)
	go func() {
		_, err := s1.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{APIKey: ptr("new-secret")})
		firstDone <- err
	}()
	<-entered
	var secondErr error
	secondDone := make(chan struct{})
	go func() {
		_, secondErr = s2.UpdateAIModel(adminIdentity(), created.ID, AIModelPatch{DisplayName: ptr("renamed-by-other")})
		close(secondDone)
	}()
	select {
	case <-secondDone:
	case <-time.After(250 * time.Millisecond):
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("第一个实例更新失败: %v", err)
	}
	<-secondDone
	if secondErr != nil {
		t.Fatalf("第二个实例更新失败: %v", secondErr)
	}

	var row store.AIModel
	if err := db.First(&row, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.DisplayName != "renamed-by-other" {
		t.Fatalf("整行覆盖丢失了另一实例的 DisplayName: %q", row.DisplayName)
	}
	plain, err := store.Decrypt(testEncryptionKey(t), row.APIKeyCiphertext)
	if err != nil || string(plain) != "new-secret" {
		t.Fatalf("整行覆盖丢失了另一实例的 API Key: err=%v", err)
	}
}

func TestAIModelDeleteFailsWhenDefaultChangesBeforeDelete(t *testing.T) {
	s, db := newAIModelServiceForTest(t)
	created, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	// SQLite 无法复现 PostgreSQL 两事务行锁交错，用同事务真实写入模拟默认检查后的
	// 竞争切换；DELETE 必须再次以 is_default=false 约束目标，不能删除新默认。
	const callbackName = "test:promote_ai_model_before_delete"
	if err := db.Callback().Delete().Before("gorm:delete").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table == "ai_models" {
			tx.Exec("UPDATE ai_models SET is_default = true WHERE id = ?", created.ID)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Delete().Remove(callbackName) })
	if err := s.DeleteAIModel(adminIdentity(), created.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("默认切换后的删除 err=%v, want ErrConflict", err)
	}
	var count int64
	if err := db.Model(&store.AIModel{}).Where("id = ?", created.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("竞态删除不应移除已经设为默认的模型")
	}
}

func TestAIModelConcurrentSetDefaultAndDeleteAcrossServices(t *testing.T) {
	for i := 0; i < 6; i++ {
		s1, db := newAIModelServiceForTest(t)
		first, err := s1.CreateAIModel(adminIdentity(), validAIModelInput())
		if err != nil {
			t.Fatal(err)
		}
		secondInput := validAIModelInput()
		secondInput.ModelID = "delete-race-target"
		second, err := s1.CreateAIModel(adminIdentity(), secondInput)
		if err != nil {
			t.Fatal(err)
		}
		if err := s1.SetDefaultAIModel(adminIdentity(), first.ID); err != nil {
			t.Fatal(err)
		}
		s2 := NewSettingsService(db, testSettingsKey(), config.Default(), NewIntegrationHolders())
		start := make(chan struct{})
		deleteDone := make(chan error, 1)
		defaultDone := make(chan error, 1)
		go func() {
			<-start
			deleteDone <- s1.DeleteAIModel(adminIdentity(), second.ID)
		}()
		go func() {
			<-start
			defaultDone <- s2.SetDefaultAIModel(adminIdentity(), second.ID)
		}()
		close(start)
		deleteErr, defaultErr := <-deleteDone, <-defaultDone

		var target store.AIModel
		err = db.First(&target, second.ID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if deleteErr != nil || !errors.Is(defaultErr, ErrNotFound) {
				t.Fatalf("删除先提交时 SetDefault 应失败: delete=%v default=%v", deleteErr, defaultErr)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if target.IsDefault {
			if defaultErr != nil || !errors.Is(deleteErr, ErrConflict) {
				t.Fatalf("默认切换先提交时 Delete 应冲突: delete=%v default=%v", deleteErr, defaultErr)
			}
		}
		var defaults int64
		if err := db.Model(&store.AIModel{}).Where("is_default = ?", true).Count(&defaults).Error; err != nil {
			t.Fatal(err)
		}
		if defaults != 1 {
			t.Fatalf("竞态后默认模型数=%d, delete=%v default=%v", defaults, deleteErr, defaultErr)
		}
	}
}

func TestAIModelWriteRollbackWhenCandidateRebuildFails(t *testing.T) {
	for _, tc := range []struct {
		name      string
		act       func(*SettingsService, *store.AIModel, *store.AIModel) error
		assertRow func(*testing.T, *gorm.DB, *store.AIModel, *store.AIModel)
	}{
		{
			name: "Create",
			act: func(s *SettingsService, _, _ *store.AIModel) error {
				in := validAIModelInput()
				in.ModelID = "create-rollback"
				_, err := s.CreateAIModel(adminIdentity(), in)
				return err
			},
			assertRow: func(t *testing.T, db *gorm.DB, _, _ *store.AIModel) {
				var count int64
				if err := db.Model(&store.AIModel{}).Where("model_id = ?", "create-rollback").Count(&count).Error; err != nil {
					t.Fatal(err)
				}
				if count != 0 {
					t.Fatal("候选重建失败后新建模型未回滚")
				}
			},
		},
		{
			name: "Update",
			act: func(s *SettingsService, first, _ *store.AIModel) error {
				_, err := s.UpdateAIModel(adminIdentity(), first.ID, AIModelPatch{DisplayName: ptr("不应提交")})
				return err
			},
			assertRow: func(t *testing.T, db *gorm.DB, first, _ *store.AIModel) {
				var row store.AIModel
				if err := db.First(&row, first.ID).Error; err != nil {
					t.Fatal(err)
				}
				if row.DisplayName != first.DisplayName {
					t.Fatalf("候选重建失败后更新未回滚: %q", row.DisplayName)
				}
			},
		},
		{
			name: "SetDefault",
			act: func(s *SettingsService, _, second *store.AIModel) error {
				return s.SetDefaultAIModel(adminIdentity(), second.ID)
			},
			assertRow: func(t *testing.T, db *gorm.DB, first, second *store.AIModel) {
				var rows []store.AIModel
				if err := db.Where("id IN ?", []int64{first.ID, second.ID}).Find(&rows).Error; err != nil {
					t.Fatal(err)
				}
				for _, row := range rows {
					wantDefault := row.ID == first.ID
					if row.IsDefault != wantDefault {
						t.Fatalf("候选重建失败后默认切换未回滚: %+v", rows)
					}
				}
			},
		},
		{
			name: "Delete",
			act: func(s *SettingsService, _, second *store.AIModel) error {
				return s.DeleteAIModel(adminIdentity(), second.ID)
			},
			assertRow: func(t *testing.T, db *gorm.DB, _, second *store.AIModel) {
				var count int64
				if err := db.Model(&store.AIModel{}).Where("id = ?", second.ID).Count(&count).Error; err != nil {
					t.Fatal(err)
				}
				if count != 1 {
					t.Fatal("候选重建失败后删除未回滚")
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := newAIModelServiceForTest(t)
			firstView, err := s.CreateAIModel(adminIdentity(), validAIModelInput())
			if err != nil {
				t.Fatal(err)
			}
			secondInput := validAIModelInput()
			secondInput.ModelID = "second"
			secondInput.DisplayName = "第二模型"
			secondView, err := s.CreateAIModel(adminIdentity(), secondInput)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetDefaultAIModel(adminIdentity(), firstView.ID); err != nil {
				t.Fatal(err)
			}
			var first, second store.AIModel
			if err := db.First(&first, firstView.ID).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.First(&second, secondView.ID).Error; err != nil {
				t.Fatal(err)
			}
			oldRuntime := s.holders.AI.Get()
			if err := db.Create(&store.AIModel{
				APIFormat: "openai-chat", ModelID: "broken", BaseURL: "https://example.com/v1",
				APIKeyCiphertext: "not-valid-ciphertext", Enabled: true,
			}).Error; err != nil {
				t.Fatal(err)
			}

			if err := tc.act(s, &first, &second); err == nil {
				t.Fatal("存在损坏密文时写操作应因候选重建失败而返回错误")
			}
			tc.assertRow(t, db, &first, &second)
			currentRuntime := s.holders.AI.Get()
			if currentRuntime.Provider != oldRuntime.Provider || currentRuntime.DefaultModelID != oldRuntime.DefaultModelID ||
				currentRuntime.Model != oldRuntime.Model {
				t.Fatal("候选重建失败不应替换已发布运行时")
			}
		})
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
