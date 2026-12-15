package config

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	// 配置文件不存在时回退默认值
	cfg, err := Load(filepath.Join(t.TempDir(), "not-exist.yaml"))
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Server.Addr != ":8080" {
		t.Errorf("默认监听地址 = %q, 期望 :8080", cfg.Server.Addr)
	}
	if cfg.Database.Type != "sqlite" || cfg.Database.SQLitePath != "litmus.db" {
		t.Errorf("默认数据库配置异常: %+v", cfg.Database)
	}
	// 默认配置：feishu 凭据为空（未配置态，由 internal/feishu 构造客户端时校验）
	if cfg.Feishu.AppID != "" || cfg.Feishu.AppKey != "" {
		t.Errorf("默认配置的 feishu 凭据应为空: %+v", cfg.Feishu)
	}
}

func TestLoadFileAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := `
server:
  addr: ":9000"
database:
  type: postgres
  postgres_dsn: "host=127.0.0.1 user=litmus dbname=litmus"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// 文件值生效
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Server.Addr != ":9000" {
		t.Errorf("监听地址 = %q, 期望 :9000", cfg.Server.Addr)
	}
	if cfg.Database.Type != "postgres" || cfg.Database.PostgresDSN == "" {
		t.Errorf("数据库配置未按文件加载: %+v", cfg.Database)
	}

	// 环境变量覆盖文件值
	t.Setenv(EnvServerAddr, ":9999")
	t.Setenv(EnvDBType, "sqlite")
	t.Setenv(EnvDBSQLitePath, "test.db")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Server.Addr != ":9999" {
		t.Errorf("监听地址 = %q, 期望环境变量值 :9999", cfg.Server.Addr)
	}
	if cfg.Database.Type != "sqlite" {
		t.Errorf("数据库类型 = %q, 期望环境变量值 sqlite", cfg.Database.Type)
	}
	if cfg.Database.SQLitePath != "test.db" {
		t.Errorf("SQLite 路径 = %q, 期望环境变量值 test.db", cfg.Database.SQLitePath)
	}
}

func TestLoadGitlabSSHSectionAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := `
gitlab:
  ssh_base_url: "ssh://git@gitlab.example.com:22222"
  ssh_key_path: "~/.ssh/id_ed25519"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// 默认配置（无文件无环境变量）：SSH 通道字段为空（通道关闭）
	cfg, err := Load(filepath.Join(dir, "not-exist.yaml"))
	if err != nil {
		t.Fatalf("加载默认配置失败: %v", err)
	}
	if cfg.Gitlab.SSHBaseURL != "" || cfg.Gitlab.SSHKeyPath != "" {
		t.Errorf("默认配置的 SSH 通道字段应为空: %+v", cfg.Gitlab)
	}

	// 文件值生效；仅配置 SSH 通道时同步字段保持全空（独立子能力，不影响段语义）
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Gitlab.SSHBaseURL != "ssh://git@gitlab.example.com:22222" ||
		cfg.Gitlab.SSHKeyPath != "~/.ssh/id_ed25519" {
		t.Errorf("gitlab SSH 通道字段未按文件加载: %+v", cfg.Gitlab)
	}
	if cfg.Gitlab.BaseURL != "" || cfg.Gitlab.APIToken != "" || cfg.Gitlab.ProjectID != 0 {
		t.Errorf("仅配 SSH 时同步字段应保持为空: %+v", cfg.Gitlab)
	}

	// 环境变量覆盖文件值（真实密钥路径走环境变量注入，仓库零密钥）
	t.Setenv(EnvGitlabSSHBaseURL, "ssh://git@gl-env:2222")
	t.Setenv(EnvGitlabSSHKeyPath, "/etc/deploy/key")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Gitlab.SSHBaseURL != "ssh://git@gl-env:2222" || cfg.Gitlab.SSHKeyPath != "/etc/deploy/key" {
		t.Errorf("SSH 通道字段应为环境变量值: %+v", cfg.Gitlab)
	}
}

func TestValidateUnsupportedDBType(t *testing.T) {
	t.Setenv(EnvDBType, "mysql")
	if _, err := Load(""); err == nil {
		t.Error("不支持的数据库类型应返回错误")
	}
}

func TestLoadAISectionAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := `
ai:
  type: openai-compatible
  base_url: "https://api.deepseek.com/v1"
  api_key: "file-key"
  model: "deepseek-chat"
  temperature: 0.3
  mock_responses:
    - "响应一"
    - "响应二"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.AI.Type != "openai-compatible" || cfg.AI.BaseURL != "https://api.deepseek.com/v1" ||
		cfg.AI.APIKey != "file-key" || cfg.AI.Model != "deepseek-chat" || cfg.AI.Temperature != 0.3 {
		t.Errorf("ai 段未按文件加载: %+v", cfg.AI)
	}
	if len(cfg.AI.MockResponses) != 2 || cfg.AI.MockResponses[0] != "响应一" {
		t.Errorf("mock_responses 未按文件加载: %+v", cfg.AI.MockResponses)
	}

	// 环境变量覆盖文件值（真实密钥走环境变量注入，仓库零密钥）
	t.Setenv(EnvAIType, "mock")
	t.Setenv(EnvAIAPIKey, "env-key")
	t.Setenv(EnvAITemperature, "0.7")
	t.Setenv(EnvAIMockResponses, " 响应A , 响应B ,")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.AI.Type != "mock" {
		t.Errorf("ai 类型 = %q, 期望环境变量值 mock", cfg.AI.Type)
	}
	if cfg.AI.APIKey != "env-key" {
		t.Errorf("ai api_key = %q, 期望环境变量值 env-key", cfg.AI.APIKey)
	}
	if cfg.AI.Temperature != 0.7 {
		t.Errorf("ai temperature = %v, 期望环境变量值 0.7", cfg.AI.Temperature)
	}
	if got := cfg.AI.MockResponses; len(got) != 2 || got[0] != "响应A" || got[1] != "响应B" {
		t.Errorf("ai mock_responses = %+v, 期望按逗号切分为 [响应A 响应B]", got)
	}
}

func TestLoadFeishuSectionAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := `
feishu:
  app_id: "cli_file_app"
  app_key: "file-secret"
  base_url: "https://open.feishu.cn"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// 文件值生效
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Feishu.AppID != "cli_file_app" || cfg.Feishu.AppKey != "file-secret" || cfg.Feishu.BaseURL != "https://open.feishu.cn" {
		t.Errorf("feishu 段未按文件加载: %+v", cfg.Feishu)
	}

	// 环境变量覆盖文件值（真实密钥走环境变量注入，仓库零密钥）
	t.Setenv(EnvFeishuAppID, "cli_env_app")
	t.Setenv(EnvFeishuAppKey, "env-secret")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Feishu.AppID != "cli_env_app" {
		t.Errorf("feishu app_id = %q, 期望环境变量值 cli_env_app", cfg.Feishu.AppID)
	}
	if cfg.Feishu.AppKey != "env-secret" {
		t.Errorf("feishu app_key = %q, 期望环境变量值 env-secret", cfg.Feishu.AppKey)
	}
}

func TestLoadSecuritySectionAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	fileKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
	content := `
security:
  encryption_key: "` + fileKey + `"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// 文件值生效：未配置时返回明确错误，配置后可解出 32 字节密钥
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	key, err := cfg.Security.EncryptionKeyBytes()
	if err != nil {
		t.Fatalf("解码密钥失败: %v", err)
	}
	if len(key) != 32 || key[0] != 0x11 {
		t.Errorf("security 段未按文件加载: %v", key)
	}

	// 环境变量覆盖文件值（真实密钥走环境变量注入，仓库零密钥）
	envKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	t.Setenv(EnvSecurityEncryptionKey, envKey)
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	key, err = cfg.Security.EncryptionKeyBytes()
	if err != nil {
		t.Fatalf("解码密钥失败: %v", err)
	}
	if key[0] != 0x22 {
		t.Errorf("encryption_key = %v, 期望环境变量值", key)
	}
}

func TestEncryptionKeyBytesInvalid(t *testing.T) {
	// 未配置：明确错误（M3-3 敏感值功能首次用密钥时校验，不阻塞启动）
	cfg, err := Load(filepath.Join(t.TempDir(), "not-exist.yaml"))
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if _, err := cfg.Security.EncryptionKeyBytes(); err == nil || err.Error() == "" {
		t.Fatalf("未配置密钥应返回明确错误, got %v", err)
	}

	// 非 base64 / 长度不为 32 字节
	for _, bad := range []string{"not-base64!!", base64.StdEncoding.EncodeToString([]byte("short")), base64.StdEncoding.EncodeToString(make([]byte, 48))} {
		cfg.Security.EncryptionKey = bad
		if _, err := cfg.Security.EncryptionKeyBytes(); err == nil {
			t.Errorf("非法密钥 %q 应返回错误", bad)
		}
	}
}
