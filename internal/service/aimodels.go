package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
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

type AIModelOption struct {
	ID            int64  `json:"id"`
	DisplayName   string `json:"display_name"`
	ModelID       string `json:"model_id"`
	IsDefault     bool   `json:"is_default"`
	VisionEnabled bool   `json:"vision_enabled"`
}

type GenerationOptions struct {
	Models          []AIModelOption `json:"models"`
	FigmaMCPEnabled bool            `json:"figma_mcp_enabled"`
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

// GenerationOptions 返回登录用户可生成时选择的启用模型与 Figma 可用状态，不包含连接密钥。
func (s *SettingsService) GenerationOptions(actor *Identity) (GenerationOptions, error) {
	if err := RequireLogin(actor); err != nil {
		return GenerationOptions{}, err
	}
	out := GenerationOptions{Models: []AIModelOption{}}
	if s.holders == nil {
		return out, nil
	}
	runtime := s.holders.AI.Get()
	for _, model := range runtime.Models {
		if !model.Enabled {
			continue
		}
		out.Models = append(out.Models, AIModelOption{
			ID: model.ID, DisplayName: model.DisplayName, ModelID: model.Model,
			IsDefault: model.ID == runtime.DefaultModelID, VisionEnabled: model.Vision,
		})
	}
	sort.Slice(out.Models, func(i, j int) bool { return out.Models[i].ID < out.Models[j].ID })
	out.FigmaMCPEnabled = s.holders.Figma.Get() != nil
	return out, nil
}

// CreateAIModel 创建模型，候选运行时构建成功且事务提交后立即发布。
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
	if err := s.commitAIModelChange(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("创建 AI 模型: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	view := newAIModelView(row, in.APIKey)
	return &view, nil
}

// UpdateAIModel 仅更新补丁字段；空 API Key 保留原密文，提供新 Key 时不读取旧密文。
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
	var next store.AIModel
	var plain string
	err := s.commitAIModelChange(func(tx *gorm.DB) error {
		row, err := loadAIModelForUpdate(tx, modelID)
		if err != nil {
			return err
		}
		if row.IsDefault && patch.Enabled != nil && !*patch.Enabled {
			return fmt.Errorf("%w: 默认 AI 模型不能停用，请先切换默认模型", ErrConflict)
		}
		next = row
		updates := map[string]any{}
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
			return err
		}
		if patch.APIFormat != nil {
			updates["api_format"] = next.APIFormat
		}
		if patch.ModelID != nil {
			updates["model_id"] = next.ModelID
		}
		if patch.DisplayName != nil {
			updates["display_name"] = next.DisplayName
		}
		if patch.BaseURL != nil {
			updates["base_url"] = next.BaseURL
		}
		if patch.Temperature != nil {
			updates["temperature"] = next.Temperature
		}
		if patch.VisionEnabled != nil {
			updates["vision_enabled"] = next.VisionEnabled
		}
		if patch.Enabled != nil {
			updates["enabled"] = next.Enabled
		}
		if patch.APIKey != nil && strings.TrimSpace(*patch.APIKey) != "" {
			plain = *patch.APIKey
			next.APIKeyCiphertext, err = s.encryptAIModelKey(plain)
			if err != nil {
				return err
			}
			updates["api_key_ciphertext"] = next.APIKeyCiphertext
		} else {
			plain, err = s.decryptAIModelKey(row)
			if err != nil {
				return err
			}
		}
		updates["updated_at"] = time.Now()
		if err := tx.Model(&store.AIModel{}).Where("id = ?", modelID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新 AI 模型: %w", err)
		}
		next, err = loadAIModelForUpdate(tx, modelID)
		return err
	})
	if err != nil {
		return nil, err
	}
	view := newAIModelView(next, plain)
	return &view, nil
}

// SetDefaultAIModel 将一个启用模型设为全局唯一默认模型，并在事务提交后发布运行时。
func (s *SettingsService) SetDefaultAIModel(actor *Identity, modelID int64) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	return s.commitAIModelChange(func(tx *gorm.DB) error {
		row, err := loadAIModelForUpdate(tx, modelID)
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
}

// DeleteAIModel 删除未设为默认且未被生成会话引用的模型，并在事务提交后发布运行时。
func (s *SettingsService) DeleteAIModel(actor *Identity, modelID int64) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	return s.commitAIModelChange(func(tx *gorm.DB) error {
		row, err := loadAIModelForUpdate(tx, modelID)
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
		if err := tx.Model(&store.AgentVersion{}).Where("model_id = ?", modelID).Count(&refs).Error; err != nil {
			return fmt.Errorf("统计 Agent 版本模型引用: %w", err)
		}
		if refs > 0 {
			return fmt.Errorf("%w: AI 模型仍被 %d 个 Agent 版本引用，不能删除", ErrConflict, refs)
		}
		res := tx.Where("id = ? AND is_default = ?", modelID, false).Delete(&store.AIModel{})
		if res.Error != nil {
			return fmt.Errorf("删除 AI 模型: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: AI 模型默认状态已变化或已被删除", ErrConflict)
		}
		return nil
	})
}

// commitAIModelChange 在写入事务的可见状态上构建候选 AI 运行时；任何构建错误都会
// 回滚写入，只有事务成功提交后才发布 Holder。构造 Provider 不发起外部请求。
func (s *SettingsService) commitAIModelChange(change func(*gorm.DB) error) error {
	snap, err := s.Snapshot()
	if err != nil {
		return err
	}
	var candidate AIRuntime
	var publishGateways func()
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := change(tx); err != nil {
			return err
		}
		candidate, publishGateways, err = s.buildAIModelRuntime(tx, snap)
		return err
	}); err != nil {
		return err
	}
	if publishGateways != nil {
		publishGateways()
	}
	if s.holders != nil {
		s.holders.AI.Set(candidate)
	}
	return nil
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

// buildAIModelRuntime 使用调用方事务装配全新模型 map；存在默认模型时先清除 legacy
// 对外 Provider，只有启用默认才填入具体 Provider，异常停用默认也不会静默回退。
// 返回的发布函数只能在事务提交后调用；Gateway Prepare 与 Provider 构造均不做网络 IO。
func (s *SettingsService) buildAIModelRuntime(tx *gorm.DB, snap IntegrationsSnapshot) (AIRuntime, func(), error) {
	if err := s.seedLegacyAIModel(tx, snap); err != nil {
		return AIRuntime{}, nil, err
	}
	rt, err := buildAIRuntime(s.cfg, snap)
	if err != nil {
		return AIRuntime{}, nil, err
	}
	var rows []store.AIModel
	if err := tx.Order("id").Find(&rows).Error; err != nil {
		return AIRuntime{}, nil, fmt.Errorf("查询 AI 模型注册表: %w", err)
	}
	rt.Models = make(map[int64]AIModelRuntime, len(rows))
	configs := make(map[int64]modelgateway.Config, len(rows))
	rt.DefaultModelID = 0
	rt.DefaultVision = false
	for _, row := range rows {
		plain, err := s.decryptAIModelKey(row)
		if err != nil {
			return AIRuntime{}, nil, err
		}
		provider, err := newAIModelProvider(row.APIFormat, row.ModelID, row.BaseURL, plain, row.Temperature)
		if err != nil {
			return AIRuntime{}, nil, fmt.Errorf("构造 AI 模型 %d 的 Provider: %w", row.ID, err)
		}
		credentialSHA := sha256.Sum256([]byte(row.APIKeyCiphertext))
		configs[row.ID] = modelgateway.Config{
			APIFormat: row.APIFormat, Model: row.ModelID, BaseURL: row.BaseURL, APIKey: plain,
			Temperature: row.Temperature, CredentialSHA256: hex.EncodeToString(credentialSHA[:]),
		}
		rt.Models[row.ID] = AIModelRuntime{
			ID: row.ID, DisplayName: row.DisplayName, Provider: provider, Type: row.APIFormat,
			Model: row.ModelID, Vision: row.VisionEnabled, Enabled: row.Enabled,
		}
		if row.IsDefault {
			rt.DefaultModelID = row.ID
			rt.DefaultVision = row.VisionEnabled
			rt.Provider = nil
			rt.Type = ""
			rt.Model = ""
			if row.Enabled {
				rt.Provider = provider
				rt.Type = row.APIFormat
				rt.Model = row.ModelID
			}
		}
	}
	var publish func()
	if s.modelFactory != nil {
		prepared, err := modelgateway.Prepare(configs)
		if err != nil {
			return AIRuntime{}, nil, fmt.Errorf("AI Gateway Prepare: %w", err)
		}
		publish = func() { s.modelFactory.Publish(prepared) }
	}
	return rt, publish, nil
}

// seedLegacyAIModel 仅在空表且旧 OpenAI 兼容配置完整时种子一条默认业务模型。
// 调用方提供事务；写库前使用与 CRUD 相同的规范化与字段校验。
func (s *SettingsService) seedLegacyAIModel(tx *gorm.DB, snap IntegrationsSnapshot) error {
	if s.cfg.AI.Type != ai.TypeOpenAICompat || !snap.AI.Enabled {
		return nil
	}
	var count int64
	if err := tx.Model(&store.AIModel{}).Count(&count).Error; err != nil {
		return fmt.Errorf("检查 AI 模型注册表: %w", err)
	}
	if count != 0 {
		return nil
	}
	format, modelID, baseURL, err := validateAIModelFields(aiModelFormatOpenAIChat, snap.AI.Model, snap.AI.BaseURL, s.cfg.AI.Temperature)
	if err != nil {
		return fmt.Errorf("legacy AI 模型配置非法: %w", err)
	}
	key, err := s.sec.EncryptionKeyBytes()
	if err != nil {
		return fmt.Errorf("迁移 legacy AI 模型需要加密密钥: %w", err)
	}
	ciphertext, err := store.Encrypt(key, []byte(snap.AI.APIKey))
	if err != nil {
		return fmt.Errorf("加密迁移的 legacy AI API Key: %w", err)
	}
	row := store.AIModel{
		APIFormat: format, ModelID: modelID, DisplayName: modelID,
		BaseURL: baseURL, APIKeyCiphertext: ciphertext, Temperature: s.cfg.AI.Temperature,
		Enabled: true, IsDefault: true,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return fmt.Errorf("迁移 legacy AI 模型: %w", err)
	}
	return nil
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
	parsedURL, err := url.Parse(baseURL)
	if err != nil || !parsedURL.IsAbs() || parsedURL.Hostname() == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return "", "", "", fmt.Errorf("%w: Base URL 必须是带 Host 的绝对 http/https URL", ErrInvalidArgument)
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

func loadAIModelForUpdate(tx *gorm.DB, modelID int64) (store.AIModel, error) {
	if tx.Dialector.Name() == "postgres" {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return loadAIModel(tx, modelID)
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
