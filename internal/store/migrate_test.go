package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/migrations"
)

func TestCustomAIModelMigrationPortableSchema(t *testing.T) {
	for _, tc := range []struct {
		path, declaration string
	}{
		{"000017_integration_settings.up.sql", "encrypted BOOLEAN NOT NULL DEFAULT FALSE"},
		{"000018_code_analysis.up.sql", "truncated BOOLEAN NOT NULL DEFAULT FALSE"},
		{"000023_custom_ai_models.up.sql", "temperature REAL NOT NULL DEFAULT 0"},
		{"000023_custom_ai_models.up.sql", "vision_enabled BOOLEAN NOT NULL DEFAULT FALSE"},
		{"000023_custom_ai_models.up.sql", "enabled BOOLEAN NOT NULL DEFAULT TRUE"},
		{"000023_custom_ai_models.up.sql", "is_default BOOLEAN NOT NULL DEFAULT FALSE"},
		// 完整声明以分号结尾，确保 model_id 未附加 NOT NULL，且跨库使用 BIGINT 外键。
		{"000023_custom_ai_models.up.sql", "ALTER TABLE ai_generation_sessions ADD COLUMN model_id BIGINT REFERENCES ai_models(id);"},
		{"000024_generation_designs.up.sql", "session_id BIGINT PRIMARY KEY REFERENCES ai_generation_sessions(id) ON DELETE CASCADE"},
		{"000024_generation_designs.up.sql", "screenshot BYTEA NOT NULL"},
	} {
		sql, err := migrations.FS.ReadFile(tc.path)
		if err != nil {
			t.Fatalf("读取迁移 %s 失败: %v", tc.path, err)
		}
		if !strings.Contains(string(sql), tc.declaration) {
			t.Errorf("迁移 %s 应使用 PostgreSQL 兼容声明 %q", tc.path, tc.declaration)
		}
	}
}

func TestMigrateSQLite(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}

	if err := Migrate(db); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}

	// 迁移幂等：再跑一次应无错误
	if err := Migrate(db); err != nil {
		t.Fatalf("重复执行迁移失败: %v", err)
	}

	var count int64
	if err := db.Raw("SELECT count(*) FROM users").Scan(&count).Error; err != nil {
		t.Fatalf("users 表应存在: %v", err)
	}
	for _, table := range []string{"sessions", "personal_access_tokens", "audit_logs", "projects", "modules", "test_cases", "test_case_versions", "ai_generation_sessions", "ai_generation_designs", "ai_plan_items", "ai_case_drafts", "test_plans", "test_plan_items", "test_plan_step_results", "attachments", "defect_drafts", "envs", "env_projects", "env_vars", "defects", "defect_case_links", "defect_comments", "defect_ai_analyses", "knowledge_nodes", "knowledge_docs", "knowledge_doc_versions", "job_roles", "settings", "code_analyses", "analysis_dimensions"} {
		if err := db.Raw("SELECT count(*) FROM " + table).Scan(&count).Error; err != nil {
			t.Fatalf("%s 表应存在: %v", table, err)
		}
	}
	// 000022：项目成员制退役，project_members 表应已删除
	if db.Migrator().HasTable("project_members") {
		t.Fatal("000022 后 project_members 表应已删除")
	}

	// 000019：code_analyses.branch 列存在（空表无行时 Scan 不报错，列缺失才报错）
	if err := db.Raw("SELECT branch FROM code_analyses LIMIT 1").Scan(new(string)).Error; err != nil {
		t.Fatalf("code_analyses.branch 列应存在（000019）: %v", err)
	}
	// 000020：code_analyses.gitlab_path 列存在（重新分析的路径存档）
	if err := db.Raw("SELECT gitlab_path FROM code_analyses LIMIT 1").Scan(new(string)).Error; err != nil {
		t.Fatalf("code_analyses.gitlab_path 列应存在（000020）: %v", err)
	}
	// 000021：users.lark_open_id 列存在（Lark OAuth 绑定）
	if err := db.Raw("SELECT lark_open_id FROM users LIMIT 1").Scan(new(string)).Error; err != nil {
		t.Fatalf("users.lark_open_id 列应存在（000021）: %v", err)
	}

	var version int
	if err := db.Raw("SELECT version FROM schema_migrations").Scan(&version).Error; err != nil {
		t.Fatalf("读取迁移版本失败: %v", err)
	}
	if version != 24 {
		t.Errorf("迁移版本 = %d, 期望 24", version)
	}

	var mode string
	if err := db.Raw("PRAGMA journal_mode").Scan(&mode).Error; err != nil {
		t.Fatalf("读取 journal_mode 失败: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, 期望 wal", mode)
	}
}

func TestCustomAIModelMigration(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}

	if !db.Migrator().HasTable("ai_models") {
		t.Fatal("000023 后 ai_models 表应存在")
	}
	if !hasTableColumn(t, db, "ai_generation_sessions", "model_id") {
		t.Fatal("000023 后 ai_generation_sessions.model_id 列应存在")
	}
	var notNull int
	if err := db.Raw(`SELECT "notnull" FROM pragma_table_info('ai_generation_sessions') WHERE name = 'model_id'`).Scan(&notNull).Error; err != nil {
		t.Fatalf("读取 ai_generation_sessions.model_id 空值约束失败: %v", err)
	}
	if notNull != 0 {
		t.Fatal("ai_generation_sessions.model_id 应可空")
	}

	const plaintext = "sk-custom-model-secret"
	ciphertext, err := Encrypt(make([]byte, AESKeyLen), []byte(plaintext))
	if err != nil {
		t.Fatalf("加密 API Key 失败: %v", err)
	}
	if ciphertext == plaintext {
		t.Fatal("加密后的 API Key 不应等于明文")
	}
	model := AIModel{
		APIFormat: "openai-chat", ModelID: "gpt-test", DisplayName: "测试模型",
		BaseURL: "https://ai.example.com/v1", APIKeyCiphertext: ciphertext,
		Temperature: 0.5, VisionEnabled: true, Enabled: true, IsDefault: true,
	}
	if err := db.Create(&model).Error; err != nil {
		t.Fatalf("创建 AI 模型失败: %v", err)
	}
	if model.ID == 0 {
		t.Fatal("创建 AI 模型应生成应用层主键")
	}
	var stored AIModel
	if err := db.First(&stored, model.ID).Error; err != nil {
		t.Fatalf("查询 AI 模型失败: %v", err)
	}
	if stored.APIKeyCiphertext != ciphertext || stored.APIKeyCiphertext == plaintext {
		t.Fatal("api_key_ciphertext 应原样保存密文，不得保存明文")
	}
	plain, err := Decrypt(make([]byte, AESKeyLen), stored.APIKeyCiphertext)
	if err != nil || string(plain) != plaintext {
		t.Fatalf("持久化密文解密结果 = %q, err=%v", plain, err)
	}
}

func TestGenerationDesignMigration(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasTable("ai_generation_designs") {
		t.Fatal("000024 后 ai_generation_designs 表应存在")
	}
	if err := db.Exec("INSERT INTO users (id, username, password_hash, display_name, is_admin, created_at, updated_at) VALUES (1, 'u', 'x', 'u', 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO projects (id, name, description, code, created_by, created_at, updated_at) VALUES (2, 'P', '', 'P01', 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO ai_generation_sessions (id, project_id, created_by, prd_source, prd_content, status, provider_type, model, created_at, updated_at) VALUES (3, 2, 1, 'none', '', 'draft', 'mock', 'mock', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)").Error; err != nil {
		t.Fatal(err)
	}
	screenshot := []byte{0x89, 0x50, 0x4e, 0x47}
	if err := db.Exec("INSERT INTO ai_generation_designs (session_id, design_ref, file_key, node_id, content, screenshot, screenshot_mime) VALUES (3, ?, 'abc', '1:2', '设计文本', ?, 'image/png')", testGenerationDesignURLForStoreTest, screenshot).Error; err != nil {
		t.Fatalf("写入设计快照失败: %v", err)
	}
	var row struct {
		Screenshot []byte
	}
	if err := db.Raw("SELECT screenshot FROM ai_generation_designs WHERE session_id = 3").Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if string(row.Screenshot) != string(screenshot) {
		t.Fatalf("截图二进制持久化异常: %v", row.Screenshot)
	}
	if err := db.Exec("DELETE FROM ai_generation_sessions WHERE id = 3").Error; err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Raw("SELECT count(*) FROM ai_generation_designs WHERE session_id = 3").Scan(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("删除会话应级联删除设计快照, count=%d", count)
	}
}

const testGenerationDesignURLForStoreTest = "https://www.figma.com/design/abc/File?node-id=1-2"

// TestMigrateBackfillsProjectCode 存量库升级路径（MR-4 核心）：
// 先迁移到 000003 模拟 MR-3 时代的库，插入两个存量项目后升到 000004，
// 验证 code 按 id 升序（雪花 ID 时间有序即创建顺序）回填 P01/P02，且唯一索引生效。
func TestMigrateBackfillsProjectCode(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	m, err := newMigrator(db)
	if err != nil {
		t.Fatalf("初始化迁移器失败: %v", err)
	}
	if err := m.Migrate(3); err != nil {
		t.Fatalf("迁移到 000003 失败: %v", err)
	}

	// 造存量数据：一个用户 + 两个项目（id 50 < 101，即创建顺序在前）
	if err := db.Exec("INSERT INTO users (id, username, password_hash, display_name, is_admin, created_at, updated_at) " +
		"VALUES (1, 'u', 'x', 'u', 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)").Error; err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}
	for _, id := range []int64{50, 101} {
		if err := db.Exec("INSERT INTO projects (id, name, description, created_by, created_at, updated_at) "+
			"VALUES (?, ?, '', 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)", id, "存量项目").Error; err != nil {
			t.Fatalf("插入存量项目 %d 失败: %v", id, err)
		}
	}

	// 升级到 000004：code 回填
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("升级到 000004 失败: %v", err)
	}
	type row struct {
		ID   int64
		Code string
	}
	var rows []row
	if err := db.Raw("SELECT id, code FROM projects ORDER BY id").Scan(&rows).Error; err != nil {
		t.Fatalf("查询回填结果失败: %v", err)
	}
	if len(rows) != 2 || rows[0].Code != "P01" || rows[1].Code != "P02" {
		t.Fatalf("code 回填结果异常: %+v（期望 id=50→P01, id=101→P02）", rows)
	}

	// 回填后 code 唯一索引生效：同码插入应被拒
	err = db.Exec("UPDATE projects SET code = 'P01' WHERE id = 101").Error
	if err == nil {
		t.Fatal("code 唯一索引未生效：重复 P01 更新成功")
	}

	// 回滚 000024：设计快照表删除，会话保留。
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000024 失败: %v", err)
	}
	if db.Migrator().HasTable("ai_generation_designs") {
		t.Fatal("回滚 000024 后 ai_generation_designs 表应已删除")
	}

	// 回滚 000023：会话模型引用列与模型注册表均应删除。
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000023 失败: %v", err)
	}
	if hasTableColumn(t, db, "ai_generation_sessions", "model_id") {
		t.Fatal("回滚 000023 后 ai_generation_sessions.model_id 列应已删除")
	}
	if db.Migrator().HasTable("ai_models") {
		t.Fatal("回滚 000023 后 ai_models 表应已删除")
	}

	// 回滚 000022（项目成员制退役 DROP project_members）：表按 000003 结构重建
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000022 失败: %v", err)
	}
	if !db.Migrator().HasTable("project_members") {
		t.Fatal("回滚 000022 后 project_members 表应已重建")
	}

	// 回滚 000021（users.lark_open_id Lark OAuth 绑定列）：列删、users 表仍在
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000021 失败: %v", err)
	}
	if hasTableColumn(t, db, "users", "lark_open_id") {
		t.Fatal("回滚 000021 后 users.lark_open_id 列应已删除")
	}
	if err := db.Raw("SELECT count(*) FROM users").Scan(new(int64)).Error; err != nil {
		t.Fatalf("回滚 000021 后 users 表应存在: %v", err)
	}

	// 回滚 000020（code_analyses.gitlab_path 路径存档列）：列删、表仍在
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000020 失败: %v", err)
	}
	if hasTableColumn(t, db, "code_analyses", "gitlab_path") {
		t.Fatal("回滚 000020 后 code_analyses.gitlab_path 列应已删除")
	}
	// 回滚 000019（code_analyses.branch/base_branch 分支标记列）：列删、表仍在
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000019 失败: %v", err)
	}
	if hasTableColumn(t, db, "code_analyses", "branch") {
		t.Fatal("回滚 000019 后 code_analyses.branch 列应已删除")
	}
	if err := db.Raw("SELECT count(*) FROM code_analyses").Scan(new(int64)).Error; err != nil {
		t.Fatalf("回滚 000019 后 code_analyses 表应存在: %v", err)
	}

	// 回滚到 000003：连续回滚 000018（代码分析两表）、000017（settings KV 表与
	// projects.gitlab_project_id 映射列）、000016（知识库文档版本表）、000015
	//（job_roles.permissions 身份权限列）、000014（job_roles 身份字典表）、000013
	//（users.job_role 身份列）、000012（projects.feishu_chat_id 通知配置列）、000011
	//（知识库两表）、000010（缺陷四表与 projects.impact_ends/草稿转正式列）、000009
	//（环境管理三表）、000008（附件/缺陷草稿两表）、000007（测试计划三表）、000006
	//（生成会话三表）、000005（版本链表与 version 列）与 000004（模块/用例表与 code 列）
	if err := m.Steps(-15); err != nil {
		t.Fatalf("回滚到 000003 失败: %v", err)
	}
	for _, table := range []string{"modules", "test_cases", "ai_generation_sessions", "ai_plan_items", "ai_case_drafts", "test_plans", "test_plan_items", "test_plan_step_results", "attachments", "defect_drafts", "envs", "env_projects", "env_vars", "defects", "defect_case_links", "defect_comments", "defect_ai_analyses", "knowledge_nodes", "knowledge_docs", "knowledge_doc_versions", "job_roles", "settings", "code_analyses", "analysis_dimensions"} {
		if err := db.Raw("SELECT count(*) FROM " + table).Scan(new(int64)).Error; nil == err {
			t.Fatalf("回滚后 %s 表应已删除", table)
		}
	}
	if err := db.Raw("SELECT code FROM projects LIMIT 1").Scan(new(string)).Error; nil == err {
		t.Fatal("回滚后 projects.code 列应已删除")
	}
	if err := db.Raw("SELECT gitlab_project_id FROM projects LIMIT 1").Scan(new(int64)).Error; nil == err {
		t.Fatal("回滚后 projects.gitlab_project_id 列应已删除")
	}
}

// hasTableColumn 直查 pragma_table_info 判断列存在（gorm HasColumn 对 sqlite 是子串
// LIKE 匹配，同名列含目标名（如 source_branch 含 branch）时会误报存在）。
func hasTableColumn(t *testing.T, db *gorm.DB, table, column string) bool {
	t.Helper()
	var names []string
	if err := db.Raw("SELECT name FROM pragma_table_info(?)", table).Scan(&names).Error; err != nil {
		t.Fatalf("读取 %s 列清单失败: %v", table, err)
	}
	for _, n := range names {
		if n == column {
			return true
		}
	}
	return false
}

// newMigrator 构建 golang-migrate 实例（复用 Migrate 的驱动桥接，供测试控制目标版本）。
func newMigrator(gdb *gorm.DB) (*migrate.Migrate, error) {
	sqlDB, err := gdb.DB()
	if err != nil {
		return nil, err
	}
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return nil, err
	}
	return migrate.NewWithInstance("iofs", src, "litmus", &sqlDriver{db: sqlDB, pg: false})
}
