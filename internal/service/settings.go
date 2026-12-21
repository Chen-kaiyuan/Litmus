// 系统集成配置服务（M6）：settings KV 表的读写、首启种子、快照与客户端热重建。
//
// 设计（docs 总体方案「Settings 表 + 保存即时生效」）：
//   - config.yaml 降级为「首启种子 + 兜底」：启动时 EnsureSettings 把 config 的集成凭据
//     幂等导入库（DB 有值不覆盖）；运行期修改一律走 PATCH /api/v1/integrations。
//   - 敏感值（ai.api_key / feishu.app_secret / gitlab.api_token）AES-256-GCM 加密落库
//     （同 env_vars.value_cipher 模式，密钥来自 config security 段，零密钥入库）；
//     读接口对敏感值只回脱敏掩码（前 4 后 4，长度 <8 全 *），无明文回读。
//   - 热重建：service 层各集成使用方（Generation/Defect/Notify/GitlabSync）持 Holder
//     可替换容器，每次使用时 Get；本服务在启动种子后与每次保存后 Rebuild——按当前
//     快照重建 AI Provider / 飞书客户端 / GitLab 客户端并整体替换 Holder 内容，
//     配置修改即时生效、无需重启。
//   - 读取顺序：settings 行存在即用 settings 值（含显式清空后的空值，不回弹 config）；
//     行不存在才回退 config.yaml（防御：种子未覆盖到的场景）。
//   - AI 集成的 type/temperature/mock_responses 仍走 config（页面只管理 base_url/model/
//     api_key 连接参数；type 决定 Provider 实现，切换类型需改 config.yaml 后重启）。
//   - GitLab webhook secret 与入向开关仍走 config（不入库，页面只读提示）。
//
// 快照字段完整性约束（沿用各集成段「全配或全空」约定，PATCH 前置校验）：
//   - AI（type=openai-compatible 时）：base_url/api_key/model 须同时有值或同时清空；
//   - 飞书：app_id/app_secret 同上；GitLab：base_url/api_token 同上。
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/feishu"
	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// settings 表 key 常量（业务命名，TEXT 主键）。
const (
	SettingAIBaseURL = "ai.base_url"
	SettingAIAPIKey  = "ai.api_key" // 敏感（加密落库）
	SettingAIModel   = "ai.model"

	SettingFeishuAppID     = "feishu.app_id"
	SettingFeishuAppSecret = "feishu.app_secret" // 敏感（加密落库）

	SettingGitlabBaseURL  = "gitlab.base_url"
	SettingGitlabAPIToken = "gitlab.api_token" // 敏感（加密落库）
	// SettingGitlabLegacyLitmusProjectID 存量单项目映射的 litmus 项目 ID（config 种子），
	// 用于首启迁移到 projects.gitlab_project_id（见 migrateLegacyGitlabMapping）。
	SettingGitlabLegacyLitmusProjectID = "gitlab.legacy_litmus_project_id"

	SettingFigmaMCPURL         = "figma_mcp.url"
	SettingFigmaMCPAccessToken = "figma_mcp.access_token" // 敏感（加密落库）
)

// IntegrationsSnapshot 三组集成配置的结构化快照（装配/热重建用）：
// 值为合并结果（settings 行存在用 settings 值，否则回退 config）；空串=未配置。
type IntegrationsSnapshot struct {
	AI struct {
		BaseURL string
		APIKey  string
		Model   string
		Enabled bool
	}
	Feishu struct {
		AppID   string
		AppKey  string
		Enabled bool
	}
	Gitlab struct {
		BaseURL  string
		APIToken string
		Enabled  bool
	}
	Figma struct {
		URL         string
		AccessToken string
		Enabled     bool
	}
}

// AIModelRuntime 已装配的自定义模型运行时。
type AIModelRuntime struct {
	ID          int64
	DisplayName string
	Provider    ai.Provider
	Type        string
	Model       string
	Vision      bool
	Enabled     bool
}

// AIRuntime AI 集成运行时（Holder 单元）：Provider nil=未配置（生成/分析降级 400），
// Type/Model 供会话与缺陷分析落库记录（mock / openai-compatible + 模型名）。
// Models/DefaultModelID/DefaultVision 随整个 AIRuntime 值由 Holder 原子替换。
type AIRuntime struct {
	Provider       ai.Provider
	Type           string
	Model          string
	Models         map[int64]AIModelRuntime
	DefaultModelID int64
	DefaultVision  bool
}

// Resolve 解析模型运行时：id=0 使用显式默认注册模型，未配置注册默认时回退旧集成配置。
func (r AIRuntime) Resolve(id int64) (AIModelRuntime, error) {
	if id == 0 {
		if r.DefaultModelID != 0 {
			return r.Resolve(r.DefaultModelID)
		}
		return AIModelRuntime{Provider: r.Provider, Type: r.Type, Model: r.Model, Vision: r.DefaultVision, Enabled: r.Provider != nil}, nil
	}
	m, ok := r.Models[id]
	if !ok || !m.Enabled || m.Provider == nil {
		return AIModelRuntime{}, fmt.Errorf("%w: 模型不可用", ErrInvalidArgument)
	}
	return m, nil
}

// IntegrationHolders 热重建容器集（main 装配一次，本服务保存后整体替换内容）：
//   - AI：GenerationService 与 DefectService 共用（同一 AI 集成）；
//   - FeishuFetch：GenerationService 的 PRD 文档拉取（nil=未配置）；
//   - FeishuClient：NotifyService 群通知客户端（nil=未配置）；
//   - Gitlab：GitlabSyncService 出向客户端（nil=未配置，出向跳过）。
type IntegrationHolders struct {
	AI           *Holder[AIRuntime]
	ModelGateway *modelgateway.Factory
	FeishuFetch  *Holder[FeishuFetcher]
	FeishuClient *Holder[*feishu.Client]
	Gitlab       *Holder[*gitlab.Client]
	Figma        *Holder[figma.DesignFetcher]
}

// NewIntegrationHolders 构造空容器集（值由 Rebuild 注入；FeishuFetcher 为函数类型，
// nil 即未配置）。
func NewIntegrationHolders() *IntegrationHolders {
	return &IntegrationHolders{
		AI:           NewHolder(AIRuntime{}),
		ModelGateway: modelgateway.NewFactory(),
		FeishuFetch:  NewHolder[FeishuFetcher](nil),
		FeishuClient: NewHolder[*feishu.Client](nil),
		Gitlab:       NewHolder[*gitlab.Client](nil),
		Figma:        NewHolder[figma.DesignFetcher](nil),
	}
}

// IntegrationsPatch PATCH /integrations 的 service 层入参（字段 nil=不修改）：
// 非敏感字段传值即覆盖（含空串=清空）；敏感字段 nil=不修改（API 层已把缺省/空串归并），
// 非 nil 时 "" = 清空（禁用该集成）。
type IntegrationsPatch struct {
	AI struct {
		BaseURL *string
		Model   *string
		APIKey  *string
	}
	Feishu struct {
		AppID     *string
		AppSecret *string
	}
	Gitlab struct {
		BaseURL  *string
		APIToken *string
	}
	Figma struct {
		URL         *string
		AccessToken *string
	}
}

// IntegrationView GET/PATCH /integrations 的脱敏视图：敏感字段为掩码（未配置为 nil）。
type IntegrationView struct {
	AI struct {
		BaseURL string
		Model   string
		APIKey  *string
		Enabled bool
	}
	Feishu struct {
		AppID     string
		AppSecret *string
		Enabled   bool
	}
	Gitlab struct {
		BaseURL  string
		APIToken *string
		Enabled  bool
	}
	Figma struct {
		URL         string
		AccessToken *string
		Enabled     bool
	}
}

// settingCacheEntry 内存缓存条目（明文值 + 是否加密存储；读多写少，写后同步失效）。
type settingCacheEntry struct {
	value     string
	encrypted bool
}

// SettingsService 系统集成配置服务。
type SettingsService struct {
	db  *gorm.DB
	sec config.SecurityConfig
	// cfg 配置兜底与 AI type 等不入库项的来源（快照回退 + Rebuild 构建参数）。
	cfg *config.Config
	// holders 热重建容器（nil=纯 KV 用途，如测试：仅迁移模型，不发布运行时）。
	holders *IntegrationHolders
	// modelFactory 保存当前模型凭据，并为钉版 Run 构造使用最新凭据的 Gateway。
	modelFactory *modelgateway.Factory

	// modelMu 串行化模型变更、legacy 种子与运行时重建，防止空表并发迁移和默认切换竞争。
	modelMu sync.Mutex
	// integrationsMu 串行化集成补丁的事务提交、缓存发布与 Holder 重建，避免并发提交倒序发布旧缓存。
	integrationsMu sync.Mutex
	mu             sync.RWMutex
	cache          map[string]settingCacheEntry
}

// NewSettingsService 构造集成配置服务；holders 可为 nil（不挂载热重建，仅 KV 读写）。
// 可选 factory 供 Agent Runner 与 Settings 共用；缺省复用/创建 holders.ModelGateway。
func NewSettingsService(db *gorm.DB, sec config.SecurityConfig, cfg *config.Config, holders *IntegrationHolders, factories ...*modelgateway.Factory) *SettingsService {
	if cfg == nil {
		cfg = &config.Config{}
	}
	factory := modelgateway.NewFactory()
	if holders != nil && holders.ModelGateway != nil {
		factory = holders.ModelGateway
	}
	if len(factories) > 0 && factories[0] != nil {
		factory = factories[0]
	}
	if holders != nil {
		holders.ModelGateway = factory
	}
	return &SettingsService{db: db, sec: sec, cfg: cfg, holders: holders, modelFactory: factory, cache: map[string]settingCacheEntry{}}
}

// EnsureSettings 首启种子：把 config 的集成凭据幂等导入 settings 表（DB 有值不覆盖，
// 空值不种）；随后执行存量单项目 GitLab 映射迁移并热重建。敏感项加密需 security 密钥，
// 未配置密钥时跳过该项并 WARN（不阻塞启动，语义同 M3-3 敏感变量）。
func (s *SettingsService) EnsureSettings(cfg *config.Config) error {
	if cfg == nil {
		cfg = s.cfg
	}
	type seed struct {
		key     string
		value   string
		encrypt bool
	}
	seeds := []seed{
		{SettingAIBaseURL, cfg.AI.BaseURL, false},
		{SettingAIAPIKey, cfg.AI.APIKey, true},
		{SettingAIModel, cfg.AI.Model, false},
		{SettingFeishuAppID, cfg.Feishu.AppID, false},
		{SettingFeishuAppSecret, cfg.Feishu.AppKey, true},
		{SettingGitlabBaseURL, cfg.Gitlab.BaseURL, false},
		{SettingGitlabAPIToken, cfg.Gitlab.APIToken, true},
		{SettingGitlabLegacyLitmusProjectID, strconv.FormatInt(cfg.Gitlab.LitmusProjectID, 10), false},
	}
	legacySeeded := false
	for _, sd := range seeds {
		if sd.value == "" {
			continue // 未配置项不种（保持行缺失，读取回退 config 同值）
		}
		_, exists, err := s.Get(sd.key)
		if err != nil {
			return err
		}
		if exists {
			continue // 幂等：DB 有值不覆盖
		}
		stored := sd.value
		if sd.encrypt {
			key, err := s.sec.EncryptionKeyBytes()
			if err != nil {
				slog.Warn("敏感集成配置未种子入库（加密密钥未配置，功能可用后再经页面配置）",
					"key", sd.key, "err", err)
				continue
			}
			stored, err = store.Encrypt(key, []byte(sd.value))
			if err != nil {
				return fmt.Errorf("种子加密 %s: %w", sd.key, err)
			}
		}
		if err := s.upsert(nil, sd.key, stored, sd.encrypt); err != nil {
			return err
		}
		if sd.key == SettingGitlabLegacyLitmusProjectID {
			legacySeeded = true
		}
	}
	// 存量单项目映射迁移（仅在 legacy 种子本次首次落库时执行，见方法注释）
	if legacySeeded {
		if err := s.migrateLegacyGitlabMapping(cfg); err != nil {
			return err
		}
	}
	return s.Rebuild()
}

// migrateLegacyGitlabMapping 存量单项目映射迁移到项目级列：config gitlab 段的
// litmus_project_id ↔ project_id 映射，写入对应 litmus 项目行的 gitlab_project_id。
// 仅在 legacy 种子首次落库（新升级首启）且 projects.gitlab_project_id 全空时执行；
// 幂等（列已非空跳过，不会覆盖管理员经页面配置的项目级映射）。
func (s *SettingsService) migrateLegacyGitlabMapping(cfg *config.Config) error {
	if cfg.Gitlab.LitmusProjectID == 0 || cfg.Gitlab.ProjectID == 0 {
		return nil // legacy 映射不完整：无从迁移（保持各项目未映射）
	}
	var mapped int64
	if err := s.db.Model(&store.Project{}).
		Where("gitlab_project_id IS NOT NULL").Count(&mapped).Error; err != nil {
		return fmt.Errorf("查询项目 GitLab 映射: %w", err)
	}
	if mapped > 0 {
		return nil // 已有项目级映射：跳过
	}
	res := s.db.Model(&store.Project{}).
		Where("id = ?", cfg.Gitlab.LitmusProjectID).
		Update("gitlab_project_id", cfg.Gitlab.ProjectID)
	if res.Error != nil {
		return fmt.Errorf("迁移 legacy GitLab 单项目映射: %w", res.Error)
	}
	if res.RowsAffected > 0 {
		slog.Info("已将 config 的 GitLab 单项目映射迁移到项目级列",
			"litmus_project_id", cfg.Gitlab.LitmusProjectID, "gitlab_project_id", cfg.Gitlab.ProjectID)
	}
	return nil
}

// Get 读单个配置（解密后明文值）；行不存在返回 false。
func (s *SettingsService) Get(key string) (string, bool, error) {
	s.mu.RLock()
	e, ok := s.cache[key]
	s.mu.RUnlock()
	if ok {
		return e.value, true, nil
	}
	var row store.Setting
	err := s.db.Where("key = ?", key).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("查询配置 %s: %w", key, err)
	}
	value, err := s.decryptIfNeeded(row)
	if err != nil {
		return "", true, err
	}
	s.mu.Lock()
	s.cache[key] = settingCacheEntry{value: value, encrypted: row.Encrypted}
	s.mu.Unlock()
	return value, true, nil
}

// GetAll 批量读取（仅返回存在的 key；值为解密后明文）。
func (s *SettingsService) GetAll(keys ...string) map[string]string {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok, err := s.Get(k)
		if err != nil || !ok {
			continue // 单 key 解密失败不炸整体：快照由调用方决定错误语义（Snapshot 会先 Get 校验）
		}
		out[k] = v
	}
	return out
}

// Set 写单个配置（upsert + updated_by/updated_at，写后更新内存缓存）。
// encrypt=true 且值非空时 AES-256-GCM 加密落库；清空（空串）落明文空值。
func (s *SettingsService) Set(actor *Identity, key, value string, encrypt bool) error {
	stored := value
	enc := encrypt && value != ""
	if enc {
		keyBytes, err := s.sec.EncryptionKeyBytes()
		if err != nil {
			return fmt.Errorf("%w: 敏感配置 %s 需要加密密钥（config.yaml security 段）: %v",
				ErrInvalidArgument, key, err)
		}
		stored, err = store.Encrypt(keyBytes, []byte(value))
		if err != nil {
			return fmt.Errorf("加密配置 %s: %w", key, err)
		}
	}
	if err := s.upsert(actor, key, stored, enc); err != nil {
		return err
	}
	s.mu.Lock()
	s.cache[key] = settingCacheEntry{value: value, encrypted: enc}
	s.mu.Unlock()
	return nil
}

// upsert 落一行 settings（主键冲突时更新 value/encrypted/updated_by/updated_at）。
func (s *SettingsService) upsert(actor *Identity, key, stored string, enc bool) error {
	row := store.Setting{
		Key: key, Value: stored, Encrypted: enc,
		UpdatedAt: time.Now(),
	}
	if actor != nil {
		row.UpdatedBy = &actor.UserID
	}
	err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "encrypted", "updated_by", "updated_at"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("写入配置 %s: %w", key, err)
	}
	return nil
}

// decryptIfNeeded 按 encrypted 标志解出行明文（密钥不符/密文损坏返回明确错误）。
func (s *SettingsService) decryptIfNeeded(row store.Setting) (string, error) {
	if !row.Encrypted || row.Value == "" {
		return row.Value, nil
	}
	key, err := s.sec.EncryptionKeyBytes()
	if err != nil {
		return "", fmt.Errorf("读取加密配置 %s 失败（加密密钥未配置）: %w", row.Key, err)
	}
	plain, err := store.Decrypt(key, row.Value)
	if err != nil {
		return "", fmt.Errorf("解密配置 %s 失败（密钥不符或数据损坏）: %w", row.Key, err)
	}
	return string(plain), nil
}

// Snapshot 读取三组集成的合并快照：settings 行存在用 settings 值（显式清空不回弹
// config），行不存在回退 config 值（防御）。任一加密项解密失败返回错误（调用方 500 /
// 启动失败——数据存在但不可读属运维错误，fail-fast 提示修正密钥或重配值）。
func (s *SettingsService) Snapshot() (IntegrationsSnapshot, error) {
	var snap IntegrationsSnapshot
	pick := func(key, fallback string) (string, error) {
		v, ok, err := s.Get(key)
		if err != nil {
			return "", err
		}
		if !ok {
			return fallback, nil
		}
		return v, nil
	}
	var err error
	if snap.AI.BaseURL, err = pick(SettingAIBaseURL, s.cfg.AI.BaseURL); err != nil {
		return snap, err
	}
	if snap.AI.APIKey, err = pick(SettingAIAPIKey, s.cfg.AI.APIKey); err != nil {
		return snap, err
	}
	if snap.AI.Model, err = pick(SettingAIModel, s.cfg.AI.Model); err != nil {
		return snap, err
	}
	if snap.Feishu.AppID, err = pick(SettingFeishuAppID, s.cfg.Feishu.AppID); err != nil {
		return snap, err
	}
	if snap.Feishu.AppKey, err = pick(SettingFeishuAppSecret, s.cfg.Feishu.AppKey); err != nil {
		return snap, err
	}
	if snap.Gitlab.BaseURL, err = pick(SettingGitlabBaseURL, s.cfg.Gitlab.BaseURL); err != nil {
		return snap, err
	}
	if snap.Gitlab.APIToken, err = pick(SettingGitlabAPIToken, s.cfg.Gitlab.APIToken); err != nil {
		return snap, err
	}
	if snap.Figma.URL, err = pick(SettingFigmaMCPURL, ""); err != nil {
		return snap, err
	}
	if snap.Figma.AccessToken, err = pick(SettingFigmaMCPAccessToken, ""); err != nil {
		return snap, err
	}
	snap.AI.Enabled = aiConfigComplete(s.cfg.AI.Type, snap.AI.BaseURL, snap.AI.APIKey, snap.AI.Model)
	snap.Feishu.Enabled = snap.Feishu.AppID != "" && snap.Feishu.AppKey != ""
	snap.Gitlab.Enabled = snap.Gitlab.BaseURL != "" && snap.Gitlab.APIToken != ""
	figmaURL, figmaURLErr := normalizeFigmaMCPURL(snap.Figma.URL)
	snap.Figma.Enabled = figmaURLErr == nil && figmaURL != ""
	if figmaURLErr == nil {
		snap.Figma.URL = figmaURL
	}
	return snap, nil
}

// normalizeFigmaMCPURL 统一保存、连接测试与可用性判断的绝对 HTTP(S) URL 规则。
func normalizeFigmaMCPURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("%w: Figma MCP URL 必须是带 Host 的绝对 http/https URL", ErrInvalidArgument)
	}
	return raw, nil
}

// aiConfigComplete AI 集成可用性判定：type=mock 即可用（连接参数仅落库展示）；
// type=openai-compatible 须 base_url/api_key/model 全配；type 未配置（空）=不可用。
func aiConfigComplete(typ, baseURL, apiKey, model string) bool {
	switch typ {
	case ai.TypeMock:
		return true
	case ai.TypeOpenAICompat:
		return baseURL != "" && apiKey != "" && model != ""
	default:
		return false
	}
}

// Rebuild 按当前快照重建模型注册表与三组集成客户端并整体替换 Holder 内容（启动种子后
// 与每次保存后调用）。模型 CRUD 持有 modelMu 时调用内部 rebuild，避免重复加锁。
func (s *SettingsService) Rebuild() error {
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	return s.rebuild()
}

func (s *SettingsService) rebuild() error {
	snap, err := s.Snapshot()
	if err != nil {
		return err
	}
	var rt AIRuntime
	var publishGateways func()
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		rt, publishGateways, err = s.buildAIModelRuntime(tx, snap)
		return err
	}); err != nil {
		return err
	}
	if publishGateways != nil {
		publishGateways()
	}
	if s.holders == nil {
		return nil // 未挂载热重建（纯 KV 用途），legacy 模型迁移仍已完成
	}
	s.holders.AI.Set(rt)

	var feishuClient *feishu.Client
	var feishuFetch FeishuFetcher
	if snap.Feishu.AppID != "" && snap.Feishu.AppKey != "" {
		feishuClient, err = feishu.NewClient(snap.Feishu.AppID, snap.Feishu.AppKey, s.cfg.Feishu.BaseURL)
		if err != nil {
			return fmt.Errorf("构造飞书客户端失败: %w", err)
		}
		feishuFetch = feishuClient.FetchDocument
	}
	s.holders.FeishuClient.Set(feishuClient)
	s.holders.FeishuFetch.Set(feishuFetch)

	var gitlabClient *gitlab.Client
	if snap.Gitlab.BaseURL != "" && snap.Gitlab.APIToken != "" {
		gitlabClient = gitlab.NewClient(snap.Gitlab.BaseURL, snap.Gitlab.APIToken)
	}
	s.holders.Gitlab.Set(gitlabClient)

	var figmaFetch figma.DesignFetcher
	if snap.Figma.Enabled {
		figmaFetch = figma.NewClient(snap.Figma.URL, snap.Figma.AccessToken)
	}
	s.holders.Figma.Set(figmaFetch)
	return nil
}

// TestFigmaMCP 使用候选或已保存配置执行真实 MCP 握手与工具检查，不持久化候选值。
func (s *SettingsService) TestFigmaMCP(actor *Identity, candidateURL, candidateToken string) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	snap, err := s.Snapshot()
	if err != nil {
		return err
	}
	if strings.TrimSpace(candidateURL) == "" {
		candidateURL = snap.Figma.URL
		if candidateToken == "" {
			candidateToken = snap.Figma.AccessToken
		}
	}
	if strings.TrimSpace(candidateURL) == "" {
		return fmt.Errorf("%w: Figma MCP URL 不能为空", ErrInvalidArgument)
	}
	candidateURL, err = normalizeFigmaMCPURL(candidateURL)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return figma.NewClient(candidateURL, candidateToken).Ping(ctx)
}

// buildAIRuntime 按快照与 config 构建 AI 运行时（settings 值覆盖 config 值；type/
// temperature/mock_responses 取 config）。type 未配置返回零值运行时（Provider nil）。
func buildAIRuntime(cfg *config.Config, snap IntegrationsSnapshot) (AIRuntime, error) {
	aiCfg := cfg.AI
	if snap.AI.BaseURL != "" {
		aiCfg.BaseURL = snap.AI.BaseURL
	}
	if snap.AI.APIKey != "" {
		aiCfg.APIKey = snap.AI.APIKey
	}
	if snap.AI.Model != "" {
		aiCfg.Model = snap.AI.Model
	}
	provider, err := ai.NewFromConfig(aiCfg)
	if err != nil {
		return AIRuntime{}, err
	}
	model := aiCfg.Model
	if aiCfg.Type == ai.TypeMock && model == "" {
		model = "mock"
	}
	return AIRuntime{Provider: provider, Type: aiCfg.Type, Model: model}, nil
}

// IntegrationView 读取脱敏视图（GET /integrations；仅全局管理员——权限在 service 判定，
// 同 users 管理域模式）。
func (s *SettingsService) IntegrationView(id *Identity) (*IntegrationView, error) {
	if err := RequireAdmin(id); err != nil {
		return nil, err
	}
	snap, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	view := &IntegrationView{}
	view.AI.BaseURL = snap.AI.BaseURL
	view.AI.Model = snap.AI.Model
	view.AI.APIKey = maskedPtr(snap.AI.APIKey)
	view.AI.Enabled = snap.AI.Enabled
	view.Feishu.AppID = snap.Feishu.AppID
	view.Feishu.AppSecret = maskedPtr(snap.Feishu.AppKey)
	view.Feishu.Enabled = snap.Feishu.Enabled
	view.Gitlab.BaseURL = snap.Gitlab.BaseURL
	view.Gitlab.APIToken = maskedPtr(snap.Gitlab.APIToken)
	view.Gitlab.Enabled = snap.Gitlab.Enabled
	view.Figma.URL = snap.Figma.URL
	view.Figma.AccessToken = maskedPtr(snap.Figma.AccessToken)
	view.Figma.Enabled = snap.Figma.Enabled
	return view, nil
}

// UpdateIntegrations 更新集成配置（仅全局管理员）：按补丁合并后校验各组「全配或全空」，
// 逐项落库并热重建，返回脱敏视图。敏感字段 nil=不修改、""=清空（禁用该集成）。
func (s *SettingsService) UpdateIntegrations(id *Identity, patch IntegrationsPatch) (*IntegrationView, error) {
	if err := RequireAdmin(id); err != nil {
		return nil, err
	}
	s.integrationsMu.Lock()
	defer s.integrationsMu.Unlock()
	snap, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	// 合并补丁 → 目标值
	aiBase, aiKey, aiModel := snap.AI.BaseURL, snap.AI.APIKey, snap.AI.Model
	if patch.AI.BaseURL != nil {
		aiBase = *patch.AI.BaseURL
	}
	if patch.AI.APIKey != nil {
		aiKey = *patch.AI.APIKey
	}
	if patch.AI.Model != nil {
		aiModel = *patch.AI.Model
	}
	fsAppID, fsSecret := snap.Feishu.AppID, snap.Feishu.AppKey
	if patch.Feishu.AppID != nil {
		fsAppID = *patch.Feishu.AppID
	}
	if patch.Feishu.AppSecret != nil {
		fsSecret = *patch.Feishu.AppSecret
	}
	glBase, glToken := snap.Gitlab.BaseURL, snap.Gitlab.APIToken
	if patch.Gitlab.BaseURL != nil {
		glBase = *patch.Gitlab.BaseURL
	}
	if patch.Gitlab.APIToken != nil {
		glToken = *patch.Gitlab.APIToken
	}
	figmaURL, figmaToken := snap.Figma.URL, snap.Figma.AccessToken
	if patch.Figma.URL != nil {
		var err error
		figmaURL, err = normalizeFigmaMCPURL(*patch.Figma.URL)
		if err != nil {
			return nil, err
		}
	}
	if patch.Figma.AccessToken != nil {
		figmaToken = *patch.Figma.AccessToken
	}

	// 组内完整性（全配或全空；沿用各集成段 fail-fast 语义，防止保存出不可用配置）
	if s.cfg.AI.Type == ai.TypeOpenAICompat {
		if err := validateGroupComplete("ai", []namedValue{
			{"base_url", aiBase}, {"api_key", aiKey}, {"model", aiModel}}); err != nil {
			return nil, err
		}
	}
	if err := validateGroupComplete("feishu", []namedValue{
		{"app_id", fsAppID}, {"app_secret", fsSecret}}); err != nil {
		return nil, err
	}
	if err := validateGroupComplete("gitlab", []namedValue{
		{"base_url", glBase}, {"api_token", glToken}}); err != nil {
		return nil, err
	}

	// 整份补丁在同一事务落库；事务内服务复用 Set 的加密/upsert 逻辑，但使用私有缓存。
	var committed map[string]settingCacheEntry
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		txSettings := NewSettingsService(tx, s.sec, s.cfg, nil)
		set := func(key, value string, encrypt bool) error {
			return txSettings.Set(id, key, value, encrypt)
		}
		if patch.AI.BaseURL != nil {
			if err := set(SettingAIBaseURL, aiBase, false); err != nil {
				return err
			}
		}
		if patch.AI.APIKey != nil {
			if err := set(SettingAIAPIKey, aiKey, true); err != nil {
				return err
			}
		}
		if patch.AI.Model != nil {
			if err := set(SettingAIModel, aiModel, false); err != nil {
				return err
			}
		}
		if patch.Feishu.AppID != nil {
			if err := set(SettingFeishuAppID, fsAppID, false); err != nil {
				return err
			}
		}
		if patch.Feishu.AppSecret != nil {
			if err := set(SettingFeishuAppSecret, fsSecret, true); err != nil {
				return err
			}
		}
		if patch.Gitlab.BaseURL != nil {
			if err := set(SettingGitlabBaseURL, glBase, false); err != nil {
				return err
			}
		}
		if patch.Gitlab.APIToken != nil {
			if err := set(SettingGitlabAPIToken, glToken, true); err != nil {
				return err
			}
		}
		if patch.Figma.URL != nil {
			if err := set(SettingFigmaMCPURL, figmaURL, false); err != nil {
				return err
			}
		}
		if patch.Figma.AccessToken != nil {
			if err := set(SettingFigmaMCPAccessToken, figmaToken, true); err != nil {
				return err
			}
		}
		committed = txSettings.cache
		return nil
	}); err != nil {
		return nil, err
	}

	// 仅在事务提交后一次性发布缓存，再按已提交快照重建 Holder。
	s.mu.Lock()
	for key, entry := range committed {
		s.cache[key] = entry
	}
	s.mu.Unlock()
	if err := s.Rebuild(); err != nil {
		return nil, err
	}
	return s.IntegrationView(id)
}

// namedValue 组内字段名与值（校验用，保持声明序以稳定错误文案）。
type namedValue struct {
	name  string
	value string
}

// validateGroupComplete 组内「全配或全空」校验：部分配置返回明确 400（列出空缺项）。
func validateGroupComplete(group string, fields []namedValue) error {
	var missing []string
	for _, f := range fields {
		if f.value == "" {
			missing = append(missing, f.name)
		}
	}
	if len(missing) == 0 || len(missing) == len(fields) {
		return nil
	}
	return fmt.Errorf("%w: %s 组配置不完整（缺 %s；须整组配置或整组清空以禁用）",
		ErrInvalidArgument, group, strings.Join(missing, "、"))
}

// maskedPtr 敏感值 → 掩码指针（未配置 nil）。
func maskedPtr(v string) *string {
	if v == "" {
		return nil
	}
	m := maskSecret(v)
	return &m
}

// maskSecret 掩码规则：前 4 后 4，中间 ****；长度 < 8 全 *。
func maskSecret(v string) string {
	if len(v) < 8 {
		return strings.Repeat("*", len(v))
	}
	return v[:4] + "****" + v[len(v)-4:]
}
