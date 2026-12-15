// Package config 负责服务配置加载，优先级：默认值 < config.yaml < 环境变量。
// 真实 config.yaml 不入库（仓库零密钥），仓库仅提供 config.example.yaml。
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// 环境变量名
const (
	EnvServerAddr   = "LITMUS_SERVER_ADDR"
	EnvDBType       = "LITMUS_DB_TYPE"
	EnvDBSQLitePath = "LITMUS_DB_SQLITE_PATH"
	EnvDBPgDSN      = "LITMUS_DB_POSTGRES_DSN"

	EnvAdminUsername = "LITMUS_ADMIN_USERNAME"
	EnvAdminPassword = "LITMUS_ADMIN_PASSWORD"

	EnvAIType          = "LITMUS_AI_TYPE"
	EnvAIBaseURL       = "LITMUS_AI_BASE_URL"
	EnvAIAPIKey        = "LITMUS_AI_API_KEY"
	EnvAIModel         = "LITMUS_AI_MODEL"
	EnvAITemperature   = "LITMUS_AI_TEMPERATURE"
	EnvAIMockResponses = "LITMUS_AI_MOCK_RESPONSES"

	EnvFeishuAppID  = "LITMUS_FEISHU_APP_ID"
	EnvFeishuAppKey = "LITMUS_FEISHU_APP_KEY"
	// EnvFeishuRedirectURI Lark OAuth 回调地址环境变量覆盖（静态配置，改动需重启）。
	EnvFeishuRedirectURI = "LITMUS_FEISHU_REDIRECT_URI"

	EnvGitlabBaseURL        = "LITMUS_GITLAB_BASE_URL"
	EnvGitlabAPIToken       = "LITMUS_GITLAB_API_TOKEN"
	EnvGitlabWebhookSecret  = "LITMUS_GITLAB_WEBHOOK_SECRET"
	EnvGitlabProjectID      = "LITMUS_GITLAB_PROJECT_ID"
	EnvGitlabLitmusProject  = "LITMUS_GITLAB_LITMUS_PROJECT_ID"
	EnvGitlabSSHBaseURL     = "LITMUS_GITLAB_SSH_BASE_URL"
	EnvGitlabSSHKeyPath     = "LITMUS_GITLAB_SSH_KEY_PATH"

	EnvSecurityEncryptionKey = "LITMUS_ENCRYPTION_KEY"
)

type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	// AI Provider 配置（密钥仅走配置文件/环境变量，遵守仓库零密钥约定）。
	AI AIConfig `yaml:"ai"`
	// 飞书应用配置（PRD 文档读取用；密钥仅走配置文件/环境变量，遵守仓库零密钥约定）。
	Feishu FeishuConfig `yaml:"feishu"`
	// GitLab 双向同步配置（M4-3）；零密钥入库，密钥仅走配置文件/环境变量。
	// 段内所有字段要么全配置（同步启用，映射完整性由 service.NewGitlabSyncService 校验），
	// 要么全空（同步功能整体关闭：不触发出向、webhook 一律 401——降级同 ai 段模式）。
	Gitlab GitlabConfig `yaml:"gitlab"`
	// Security 加密配置（M3-2 起提供 AES-256-GCM 密钥；未配置不阻塞启动，敏感值功能（M3-3）
	// 使用时由 EncryptionKeyBytes 返回明确错误）。
	Security SecurityConfig `yaml:"security"`
	// Admin 初始管理员（仅环境变量注入；密码禁止进入配置文件，遵守仓库零密钥约定）。
	Admin AdminConfig `yaml:"-"`
}

type AdminConfig struct {
	// Username 初始管理员用户名，默认 admin
	Username string
	// Password 初始管理员密码；为空时服务首次启动生成随机密码并打印一次
	Password string
}

type ServerConfig struct {
	// Addr HTTP 监听地址
	Addr string `yaml:"addr"`
}

type DatabaseConfig struct {
	// Type 数据库类型：sqlite | postgres
	Type string `yaml:"type"`
	// SQLitePath SQLite 数据库文件路径（type=sqlite 时生效）
	SQLitePath string `yaml:"sqlite_path"`
	// PostgresDSN PostgreSQL 连接串（type=postgres 时生效）
	PostgresDSN string `yaml:"postgres_dsn"`
}

// AIConfig AI Provider 配置；参数合法性由 internal/ai.NewFromConfig 校验。
type AIConfig struct {
	// Type Provider 类型：mock | openai-compatible
	Type string `yaml:"type"`
	// BaseURL OpenAI 兼容服务地址（填到版本根，如 https://api.deepseek.com/v1）
	BaseURL string `yaml:"base_url"`
	// APIKey 服务密钥（零密钥入库，走配置文件/环境变量）
	APIKey string `yaml:"api_key"`
	// Model 模型名
	Model string `yaml:"model"`
	// Temperature 采样温度
	Temperature float64 `yaml:"temperature"`
	// MockResponses type=mock 时注入的固定响应，按调用次序返回（耗尽后循环）
	MockResponses []string `yaml:"mock_responses"`
}

// FeishuConfig 飞书应用配置（PRD 文档读取用）；凭据合法性由 internal/feishu.NewFromConfig 校验，
// 未配置时构造客户端返回明确错误（区别于网络错误）。
type FeishuConfig struct {
	// AppID 飞书应用 App ID
	AppID string `yaml:"app_id"`
	// AppKey 飞书应用 App Secret（对应飞书开放平台后台的应用凭据）
	AppKey string `yaml:"app_key"`
	// BaseURL 飞书开放平台地址；为空时客户端使用默认 https://open.feishu.cn
	BaseURL string `yaml:"base_url"`
	// RedirectURI Lark OAuth 登录回调地址（完整 URL，如 https://litmus.example.com/api/v1/auth/lark/callback）。
	// 静态配置不入 settings（同 gitlab.ssh 模式，改动需重启生效）；须与飞书开放平台应用后台
	// 登记的重定向 URL 一致，否则授权会被拒绝。未配置时 Lark 登录整体不可用（按钮隐藏）。
	RedirectURI string `yaml:"redirect_uri"`
}

// GitlabConfig GitLab 双向同步配置（M4-3，单项目映射模式）：
// 一个 litmus 项目 ↔ 一个 GitLab 项目。出向（建 issue/状态/评论）与入向（webhook）共用该映射。
// 全部字段为空 → 同步整体关闭；部分配置（非全空但缺项）→ 服务启动时报明确错误（映射不完整）。
type GitlabConfig struct {
	// BaseURL GitLab 根地址（填到域名根，不带 /api/v4，如 https://gitlab.example.com）
	BaseURL string `yaml:"base_url"`
	// APIToken 出向同步用的访问令牌（Bearer；个人/项目 access token，仓库零密钥）
	APIToken string `yaml:"api_token"`
	// WebhookSecret 入向 webhook 校验用 secret（X-Gitlab-Token 头须与其一致；未配置时 webhook 一律 401）
	WebhookSecret string `yaml:"webhook_secret"`
	// ProjectID GitLab 项目 ID（映射的 Git 侧目标）
	ProjectID int64 `yaml:"project_id"`
	// LitmusProjectID 映射的 litmus 项目 ID（出向仅同步该项目的缺陷；入向事件建缺陷落在该项目）
	LitmusProjectID int64 `yaml:"litmus_project_id"`
	// SSHBaseURL 代码分析 SSH 数据源通道根地址（形如 ssh://git@gitlab.example.com:22222；
	// 与 ssh_key_path 同时配置时，完整 MR URL 发起的代码分析改走 SSH 拉取 MR——适用于
	// 服务器到 GitLab HTTPS 不通但 SSH 可达的环境）。独立子能力：不参与同步启停判定、
	// 不进 settings 种子（静态配置，改动需重启生效），仅代码分析通道选择消费
	SSHBaseURL string `yaml:"ssh_base_url"`
	// SSHKeyPath 代码分析 SSH 通道私钥路径（目标 GitLab 项目授权的只读 deploy key；
	// 支持 ~/ 前缀）
	SSHKeyPath string `yaml:"ssh_key_path"`
}

// Configured 段内任一字段非零值即视为已配置。M6 起集成配置入 settings 表后本方法不再
// 决定同步启停（出向=base_url+api_token、入向=webhook_secret 独立判定，见
// service/settings.go 与 gitlabsync.go），仅保留作段级判空工具。SSH 通道字段
//（ssh_base_url/ssh_key_path）为独立子能力（仅代码分析通道选择用），不计入本判定。
func (g GitlabConfig) Configured() bool {
	return g.BaseURL != "" || g.APIToken != "" || g.WebhookSecret != "" ||
		g.ProjectID != 0 || g.LitmusProjectID != 0
}

// SecurityConfig 安全配置：敏感值加密密钥（AES-256-GCM，32 字节 base64）。
// 零密钥入库：真实值仅出现在 config.yaml（不入库）或环境变量 LITMUS_ENCRYPTION_KEY。
// 未配置不阻塞服务启动（其余功能正常），敏感值功能首次使用密钥时由
// EncryptionKeyBytes 返回明确错误（M3-3 语义）。
type SecurityConfig struct {
	// EncryptionKey 32 字节密钥的 base64 文本（openssl rand -base64 32 生成）
	EncryptionKey string `yaml:"encryption_key"`
}

// EncryptionKeyBytes 解码并校验加密密钥，返回 32 字节 AES-256 密钥。
// 未配置、非 base64 或长度不为 32 字节时返回明确错误（不 panic、不降级）。
func (c SecurityConfig) EncryptionKeyBytes() ([]byte, error) {
	const aesKeyLen = 32 // AES-256（与 store.AESKeyLen 一致；config 不反向依赖 store，取字面量）
	if c.EncryptionKey == "" {
		return nil, errors.New("security.encryption_key 未配置（config.yaml security 段，或环境变量 LITMUS_ENCRYPTION_KEY；openssl rand -base64 32 生成）")
	}
	key, err := base64.StdEncoding.DecodeString(c.EncryptionKey)
	if err != nil {
		return nil, fmt.Errorf("security.encryption_key 不是合法 base64: %w", err)
	}
	if len(key) != aesKeyLen {
		return nil, fmt.Errorf("security.encryption_key 解码后为 %d 字节，期望 %d 字节（AES-256）", len(key), aesKeyLen)
	}
	return key, nil
}

// Default 返回默认配置：监听 :8080，SQLite（litmus.db），初始管理员 admin。
func Default() *Config {
	return &Config{
		Server:   ServerConfig{Addr: ":8080"},
		Database: DatabaseConfig{Type: "sqlite", SQLitePath: "litmus.db"},
		Admin:    AdminConfig{Username: "admin"},
	}
}

// Load 加载配置：默认值 -> YAML 文件（存在才读取）-> 环境变量覆盖 -> 校验。
func Load(path string) (*Config, error) {
	cfg := Default()
	if path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			if err := yaml.Unmarshal(data, cfg); err != nil {
				return nil, fmt.Errorf("解析配置文件 %s: %w", path, err)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("读取配置文件 %s: %w", path, err)
		}
	}
	applyEnv(cfg)
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func applyEnv(cfg *Config) {
	if v := os.Getenv(EnvServerAddr); v != "" {
		cfg.Server.Addr = v
	}
	if v := os.Getenv(EnvDBType); v != "" {
		cfg.Database.Type = v
	}
	if v := os.Getenv(EnvDBSQLitePath); v != "" {
		cfg.Database.SQLitePath = v
	}
	if v := os.Getenv(EnvDBPgDSN); v != "" {
		cfg.Database.PostgresDSN = v
	}
	if v := os.Getenv(EnvAdminUsername); v != "" {
		cfg.Admin.Username = v
	}
	if v := os.Getenv(EnvAdminPassword); v != "" {
		cfg.Admin.Password = v
	}
	if v := os.Getenv(EnvAIType); v != "" {
		cfg.AI.Type = v
	}
	if v := os.Getenv(EnvAIBaseURL); v != "" {
		cfg.AI.BaseURL = v
	}
	if v := os.Getenv(EnvAIAPIKey); v != "" {
		cfg.AI.APIKey = v
	}
	if v := os.Getenv(EnvAIModel); v != "" {
		cfg.AI.Model = v
	}
	if v := os.Getenv(EnvAITemperature); v != "" {
		if t, err := strconv.ParseFloat(v, 64); err == nil {
			cfg.AI.Temperature = t
		}
	}
	if v := os.Getenv(EnvAIMockResponses); v != "" {
		cfg.AI.MockResponses = splitComma(v)
	}
	if v := os.Getenv(EnvFeishuAppID); v != "" {
		cfg.Feishu.AppID = v
	}
	if v := os.Getenv(EnvFeishuAppKey); v != "" {
		cfg.Feishu.AppKey = v
	}
	if v := os.Getenv(EnvFeishuRedirectURI); v != "" {
		cfg.Feishu.RedirectURI = v
	}
	if v := os.Getenv(EnvGitlabBaseURL); v != "" {
		cfg.Gitlab.BaseURL = v
	}
	if v := os.Getenv(EnvGitlabAPIToken); v != "" {
		cfg.Gitlab.APIToken = v
	}
	if v := os.Getenv(EnvGitlabWebhookSecret); v != "" {
		cfg.Gitlab.WebhookSecret = v
	}
	if v := os.Getenv(EnvGitlabProjectID); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			cfg.Gitlab.ProjectID = n
		}
	}
	if v := os.Getenv(EnvGitlabLitmusProject); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			cfg.Gitlab.LitmusProjectID = n
		}
	}
	if v := os.Getenv(EnvGitlabSSHBaseURL); v != "" {
		cfg.Gitlab.SSHBaseURL = v
	}
	if v := os.Getenv(EnvGitlabSSHKeyPath); v != "" {
		cfg.Gitlab.SSHKeyPath = v
	}
	if v := os.Getenv(EnvSecurityEncryptionKey); v != "" {
		cfg.Security.EncryptionKey = v
	}
}

// splitComma 按逗号切分为非空字符串列表（供环境变量覆盖列表型配置）。
func splitComma(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (c *Config) validate() error {
	switch c.Database.Type {
	case "sqlite":
		if c.Database.SQLitePath == "" {
			return errors.New("sqlite 数据库路径不能为空")
		}
	case "postgres":
		if c.Database.PostgresDSN == "" {
			return errors.New("postgres DSN 不能为空")
		}
	default:
		return fmt.Errorf("不支持的数据库类型 %q（可选 sqlite/postgres）", c.Database.Type)
	}
	return nil
}
