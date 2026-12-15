package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const (
	aiModelFormatOpenAIChat      = "openai-chat"
	aiModelFormatOpenAIResponses = "openai-responses"
	aiModelFormatAnthropic       = "anthropic-messages"
	aiModelRequestTimeout        = 600 * time.Second
)

var aiModelHTTPClient = &http.Client{Timeout: aiModelRequestTimeout}

// AIModelInput 自定义模型完整入参。Enabled 为 false 时创建停用模型。
type AIModelInput struct {
	APIFormat     string
	ModelID       string
	DisplayName   string
	BaseURL       string
	APIKey        string
	Temperature   float64
	VisionEnabled bool
	Enabled       bool
}

// AIModelPatch 自定义模型补丁；nil 表示不修改，空 API Key 同样表示保留原密钥。
type AIModelPatch struct {
	APIFormat     *string
	ModelID       *string
	DisplayName   *string
	BaseURL       *string
	APIKey        *string
	Temperature   *float64
	VisionEnabled *bool
	Enabled       *bool
}

// AIModelView 自定义模型脱敏视图，不包含密文，APIKey 仅返回掩码。
type AIModelView struct {
	ID            int64
	APIFormat     string
	ModelID       string
	DisplayName   string
	BaseURL       string
	APIKey        *string
	Temperature   float64
	VisionEnabled bool
	Enabled       bool
	IsDefault     bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ListAIModels 返回全部模型（仅全局管理员），按 ID 升序。
func (s *SettingsService) ListAIModels(actor *Identity) ([]AIModelView, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	var rows []store.AIModel
	if err := s.db.Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询 AI 模型列表: %w", err)
	}
	views := make([]AIModelView, 0, len(rows))
	for _, row := range rows {
		plain, err := s.decryptAIModelKey(row)
		if err != nil {
			return nil, err
		}
		views = append(views, newAIModelView(row, plain))
	}
	return views, nil
}

// CreateAIModel 创建模型并立即重建运行时。
func (s *SettingsService) CreateAIModel(actor *Identity, in AIModelInput) (*AIModelView, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	format, modelID, baseURL, err := validateAIModelFields(in.APIFormat, in.ModelID, in.BaseURL, in.Temperature)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.APIKey) == "" {
		return nil, fmt.Errorf("%w: API Key 不能为空", ErrInvalidArgument)
	}
	ciphertext, err := s.encryptAIModelKey(in.APIKey)
	if err != nil {
		return nil, err
	}
	row := store.AIModel{
		APIFormat: format, ModelID: modelID, DisplayName: strings.TrimSpace(in.DisplayName),
		BaseURL: baseURL, APIKeyCiphertext: ciphertext, Temperature: in.Temperature,
		VisionEnabled: in.VisionEnabled, Enabled: in.Enabled,
	}

	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	if err := s.db.Create(&row).Error; err != nil {
		return nil, fmt.Errorf("创建 AI 模型: %w", err)
	}
	if err := s.rebuild(); err != nil {
		return nil, err
	}
	view := newAIModelView(row, in.APIKey)
	return &view, nil
}

// UpdateAIModel 更新模型并立即重建运行时；空 API Key 保留原密文。
func (s *SettingsService) UpdateAIModel(actor *Identity, modelID int64, patch AIModelPatch) (*AIModelView, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	if patch.APIFormat == nil && patch.ModelID == nil && patch.DisplayName == nil && patch.BaseURL == nil &&
		patch.APIKey == nil && patch.Temperature == nil && patch.VisionEnabled == nil && patch.Enabled == nil {
		return nil, fmt.Errorf("%w: 至少提供一个模型字段", ErrInvalidArgument)
	}

	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	row, err := loadAIModel(s.db, modelID)
	if err != nil {
		return nil, err
	}
	plain, err := s.decryptAIModelKey(row)
	if err != nil {
		return nil, err
	}
	next := row
	if patch.APIFormat != nil {
		next.APIFormat = *patch.APIFormat
	}
	if patch.ModelID != nil {
		next.ModelID = *patch.ModelID
	}
	if patch.DisplayName != nil {
		next.DisplayName = strings.TrimSpace(*patch.DisplayName)
	}
	if patch.BaseURL != nil {
		next.BaseURL = *patch.BaseURL
	}
	if patch.Temperature != nil {
		next.Temperature = *patch.Temperature
	}
	if patch.VisionEnabled != nil {
		next.VisionEnabled = *patch.VisionEnabled
	}
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	next.APIFormat, next.ModelID, next.BaseURL, err = validateAIModelFields(next.APIFormat, next.ModelID, next.BaseURL, next.Temperature)
	if err != nil {
		return nil, err
	}
	if patch.APIKey != nil && strings.TrimSpace(*patch.APIKey) != "" {
		plain = *patch.APIKey
		next.APIKeyCiphertext, err = s.encryptAIModelKey(plain)
		if err != nil {
			return nil, err
		}
	}
	next.UpdatedAt = time.Now()
	if err := s.db.Save(&next).Error; err != nil {
		return nil, fmt.Errorf("更新 AI 模型: %w", err)
	}
	if err := s.rebuild(); err != nil {
		return nil, err
	}
	view := newAIModelView(next, plain)
	return &view, nil
}

// SetDefaultAIModel 将一个启用模型设为全局唯一默认模型并立即重建运行时。
func (s *SettingsService) SetDefaultAIModel(actor *Identity, modelID int64) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		row, err := loadAIModel(tx, modelID)
		if err != nil {
			return err
		}
		if !row.Enabled {
			return fmt.Errorf("%w: 停用模型不能设为默认", ErrInvalidArgument)
		}
		now := time.Now()
		if err := tx.Model(&store.AIModel{}).Where("is_default = ?", true).
			Updates(map[string]any{"is_default": false, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("清除旧默认 AI 模型: %w", err)
		}
		if err := tx.Model(&store.AIModel{}).Where("id = ?", modelID).
			Updates(map[string]any{"is_default": true, "updated_at": now}).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: 默认 AI 模型设置冲突", ErrConflict)
			}
			return fmt.Errorf("设置默认 AI 模型: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.rebuild()
}

// DeleteAIModel 删除未设为默认且未被生成会话引用的模型，并立即重建运行时。
func (s *SettingsService) DeleteAIModel(actor *Identity, modelID int64) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		row, err := loadAIModel(tx, modelID)
		if err != nil {
			return err
		}
		if row.IsDefault {
			return fmt.Errorf("%w: 默认 AI 模型不能删除，请先切换默认模型", ErrConflict)
		}
		var refs int64
		if err := tx.Model(&store.AIGenerationSession{}).Where("model_id = ?", modelID).Count(&refs).Error; err != nil {
			return fmt.Errorf("统计 AI 模型会话引用: %w", err)
		}
		if refs > 0 {
			return fmt.Errorf("%w: AI 模型仍被 %d 个生成会话引用，不能删除", ErrConflict, refs)
		}
		res := tx.Delete(&store.AIModel{}, modelID)
		if res.Error != nil {
			return fmt.Errorf("删除 AI 模型: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.rebuild()
}

// TestAIModel 使用候选配置发送最小真实请求。savedModelID 非零时校验已保存模型已启用，
// 候选 API Key 留空则临时解密使用原密钥；两种情况均不会写入模型表。
func (s *SettingsService) TestAIModel(actor *Identity, savedModelID int64, in AIModelInput) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	if savedModelID != 0 {
		row, err := loadAIModel(s.db, savedModelID)
		if err != nil {
			return err
		}
		if !row.Enabled {
			return fmt.Errorf("%w: 停用模型不能进行连接测试", ErrInvalidArgument)
		}
		if strings.TrimSpace(in.APIKey) == "" {
			plain, err := s.decryptAIModelKey(row)
			if err != nil {
				return err
			}
			in.APIKey = plain
		}
	}
	format, modelID, baseURL, err := validateAIModelFields(in.APIFormat, in.ModelID, in.BaseURL, in.Temperature)
	if err != nil {
		return err
	}
	if strings.TrimSpace(in.APIKey) == "" {
		return fmt.Errorf("%w: API Key 不能为空", ErrInvalidArgument)
	}
	provider, err := newAIModelProvider(format, modelID, baseURL, in.APIKey, in.Temperature)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := provider.ChatCompletion(ctx, []ai.Message{{Role: "user", Content: "Reply with OK."}}); err != nil {
		return fmt.Errorf("AI 模型连接测试失败: %w", err)
	}
	return nil
}

// buildAIModelRuntime 在 legacy 运行时之上装配全新模型 map；默认模型即使停用也保留
// DefaultModelID，使 Resolve(0) 明确失败而不是静默回退 legacy。
func (s *SettingsService) buildAIModelRuntime(snap IntegrationsSnapshot) (AIRuntime, error) {
	if err := s.seedLegacyAIModel(snap); err != nil {
		return AIRuntime{}, err
	}
	rt, err := buildAIRuntime(s.cfg, snap)
	if err != nil {
		return AIRuntime{}, err
	}
	var rows []store.AIModel
	if err := s.db.Order("id").Find(&rows).Error; err != nil {
		return AIRuntime{}, fmt.Errorf("查询 AI 模型注册表: %w", err)
	}
	rt.Models = make(map[int64]AIModelRuntime, len(rows))
	rt.DefaultModelID = 0
	rt.DefaultVision = false
	for _, row := range rows {
		plain, err := s.decryptAIModelKey(row)
		if err != nil {
			return AIRuntime{}, err
		}
		provider, err := newAIModelProvider(row.APIFormat, row.ModelID, row.BaseURL, plain, row.Temperature)
		if err != nil {
			return AIRuntime{}, fmt.Errorf("构造 AI 模型 %d 的 Provider: %w", row.ID, err)
		}
		rt.Models[row.ID] = AIModelRuntime{
			ID: row.ID, DisplayName: row.DisplayName, Provider: provider, Type: row.APIFormat,
			Model: row.ModelID, Vision: row.VisionEnabled, Enabled: row.Enabled,
		}
		if row.IsDefault {
			rt.DefaultModelID = row.ID
			rt.DefaultVision = row.VisionEnabled
			if row.Enabled {
				rt.Provider = provider
				rt.Type = row.APIFormat
				rt.Model = row.ModelID
			}
		}
	}
	return rt, nil
}

// seedLegacyAIModel 仅在空表且旧 OpenAI 兼容配置完整时种子一条默认业务模型。
// modelMu 串行化本进程重建，ON CONFLICT DO NOTHING 与数据库唯一索引兜底并发启动。
func (s *SettingsService) seedLegacyAIModel(snap IntegrationsSnapshot) error {
	if s.cfg.AI.Type != ai.TypeOpenAICompat || !snap.AI.Enabled {
		return nil
	}
	key, err := s.sec.EncryptionKeyBytes()
	if err != nil {
		return fmt.Errorf("迁移 legacy AI 模型需要加密密钥: %w", err)
	}
	ciphertext, err := store.Encrypt(key, []byte(snap.AI.APIKey))
	if err != nil {
		return fmt.Errorf("加密迁移的 legacy AI API Key: %w", err)
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&store.AIModel{}).Count(&count).Error; err != nil {
			return fmt.Errorf("检查 AI 模型注册表: %w", err)
		}
		if count != 0 {
			return nil
		}
		baseURL := strings.TrimRight(strings.TrimSpace(snap.AI.BaseURL), "/")
		row := store.AIModel{
			APIFormat: aiModelFormatOpenAIChat, ModelID: snap.AI.Model, DisplayName: snap.AI.Model,
			BaseURL: baseURL, APIKeyCiphertext: ciphertext, Temperature: s.cfg.AI.Temperature,
			Enabled: true, IsDefault: true,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return fmt.Errorf("迁移 legacy AI 模型: %w", err)
		}
		return nil
	})
}

func newAIModelProvider(format, modelID, baseURL, apiKey string, temperature float64) (ai.Provider, error) {
	switch format {
	case aiModelFormatOpenAIChat:
		return ai.NewOpenAICompat(baseURL, apiKey, modelID,
			ai.WithTemperature(temperature), ai.WithTimeout(aiModelRequestTimeout))
	case aiModelFormatOpenAIResponses:
		return ai.NewOpenAIResponses(baseURL, apiKey, modelID, temperature, aiModelHTTPClient)
	case aiModelFormatAnthropic:
		return ai.NewAnthropic(baseURL, apiKey, modelID, temperature, aiModelHTTPClient)
	default:
		return nil, fmt.Errorf("%w: 不支持的 API format %q", ErrInvalidArgument, format)
	}
}

func validateAIModelFields(format, modelID, baseURL string, temperature float64) (string, string, string, error) {
	format = strings.TrimSpace(format)
	switch format {
	case aiModelFormatOpenAIChat, aiModelFormatOpenAIResponses, aiModelFormatAnthropic:
	default:
		return "", "", "", fmt.Errorf("%w: API format 仅支持 openai-chat / openai-responses / anthropic-messages", ErrInvalidArgument)
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return "", "", "", fmt.Errorf("%w: 模型 ID 不能为空", ErrInvalidArgument)
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return "", "", "", fmt.Errorf("%w: Base URL 不能为空", ErrInvalidArgument)
	}
	if math.IsNaN(temperature) || math.IsInf(temperature, 0) || temperature < 0 || temperature > 2 {
		return "", "", "", fmt.Errorf("%w: temperature 必须在 0～2 之间", ErrInvalidArgument)
	}
	return format, modelID, baseURL, nil
}

func (s *SettingsService) encryptAIModelKey(plain string) (string, error) {
	key, err := s.sec.EncryptionKeyBytes()
	if err != nil {
		return "", fmt.Errorf("%w: AI 模型 API Key 需要加密密钥: %v", ErrInvalidArgument, err)
	}
	ciphertext, err := store.Encrypt(key, []byte(plain))
	if err != nil {
		return "", fmt.Errorf("加密 AI 模型 API Key: %w", err)
	}
	return ciphertext, nil
}

func (s *SettingsService) decryptAIModelKey(row store.AIModel) (string, error) {
	key, err := s.sec.EncryptionKeyBytes()
	if err != nil {
		return "", fmt.Errorf("读取 AI 模型 %d 的加密密钥失败: %w", row.ID, err)
	}
	plain, err := store.Decrypt(key, row.APIKeyCiphertext)
	if err != nil {
		return "", fmt.Errorf("解密 AI 模型 %d 的 API Key 失败（密钥不符或数据损坏）: %w", row.ID, err)
	}
	return string(plain), nil
}

func newAIModelView(row store.AIModel, plain string) AIModelView {
	return AIModelView{
		ID: row.ID, APIFormat: row.APIFormat, ModelID: row.ModelID, DisplayName: row.DisplayName,
		BaseURL: row.BaseURL, APIKey: maskedPtr(plain), Temperature: row.Temperature,
		VisionEnabled: row.VisionEnabled, Enabled: row.Enabled, IsDefault: row.IsDefault,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func loadAIModel(tx *gorm.DB, modelID int64) (store.AIModel, error) {
	var row store.AIModel
	if err := tx.First(&row, modelID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return store.AIModel{}, ErrNotFound
		}
		return store.AIModel{}, fmt.Errorf("查询 AI 模型: %w", err)
	}
	return row, nil
}
