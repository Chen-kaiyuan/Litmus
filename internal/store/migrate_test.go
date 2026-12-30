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
		{"000029_iteration.up.sql", "optimization_target TEXT NOT NULL"},
		{"000029_iteration.up.sql", "output_text TEXT NOT NULL"},
		{"000030_vault_worker.up.sql", "ciphertext TEXT NOT NULL"},
		{"000030_vault_worker.up.sql", "allowed_patterns_json TEXT NOT NULL"},
		{"000030_vault_worker.up.sql", "registration_token_hash TEXT NOT NULL"},
		{"000031_watchplans.up.sql", "creator_principal_json TEXT NOT NULL"},
		{"000031_watchplans.up.sql", "evidence_json TEXT NOT NULL"},
		{"000032_system_audit.up.sql", "request_id TEXT NOT NULL DEFAULT ''"},
		{"000033_session_instructions.up.sql", "input TEXT NOT NULL"},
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
	for _, table := range []string{"sessions", "personal_access_tokens", "audit_logs", "projects", "modules", "test_cases", "test_case_versions", "ai_generation_sessions", "ai_generation_designs", "ai_plan_items", "ai_case_drafts", "test_plans", "test_plan_items", "test_plan_step_results", "attachments", "defect_drafts", "envs", "env_projects", "env_vars", "defects", "defect_case_links", "defect_comments", "defect_ai_analyses", "knowledge_nodes", "knowledge_docs", "knowledge_doc_versions", "job_roles", "settings", "code_analyses", "analysis_dimensions", "skills", "skill_versions", "agent_skill_mounts", "skill_market_entries", "skill_market_versions", "iteration_tasks", "iteration_rounds", "iteration_results", "vault_secrets", "vault_secret_grants", "workers", "security_audit_logs"} {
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
	if version != 35 {
		t.Errorf("迁移版本 = %d, 期望 35", version)
	}

	var mode string
	if err := db.Raw("PRAGMA journal_mode").Scan(&mode).Error; err != nil {
		t.Fatalf("读取 journal_mode 失败: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, 期望 wal", mode)
	}
}

func TestAgentControlPlaneMigration(t *testing.T) {
	t.Run("schema and constraints", func(t *testing.T) {
		db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "agent.db")})
		if err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatal(err)
		}

		var version int
		if err := db.Raw("SELECT version FROM schema_migrations").Scan(&version).Error; err != nil {
			t.Fatal(err)
		}
		if version != 35 {
			t.Fatalf("迁移版本 = %d, 期望 35", version)
		}
		for _, table := range []string{"agents", "agent_versions", "agent_sessions", "agent_runs", "agent_events", "pending_actions", "agent_session_files", "agent_session_instructions"} {
			if !db.Migrator().HasTable(table) {
				t.Errorf("000025 后 %s 表应存在", table)
			}
		}
		if !hasTableColumn(t, db, "projects", "case_designer_enabled") {
			t.Fatal("000025 后 projects.case_designer_enabled 列应存在")
		}
		if !hasTableColumn(t, db, "agent_sessions", "skill_snapshot_json") {
			t.Fatal("000026 后 agent_sessions.skill_snapshot_json 列应存在")
		}
		for _, column := range []string{"enabled"} {
			if !hasTableColumn(t, db, "agents", column) {
				t.Fatalf("000027 后 agents.%s 列应存在", column)
			}
		}
		for _, column := range []string{"skill_snapshot", "config_snapshot", "note"} {
			if !hasTableColumn(t, db, "agent_versions", column) {
				t.Fatalf("000027 后 agent_versions.%s 列应存在", column)
			}
		}
		for _, column := range []string{"source", "agent_session_id", "agent_run_id", "origin_pending_action_id"} {
			requireNullableColumn(t, db, "test_cases", column)
		}
		for _, column := range []string{"principal_json", "model_runtime_snapshot", "credential_sha256"} {
			if !hasTableColumn(t, db, "agent_runs", column) {
				t.Errorf("agent_runs.%s 列应存在", column)
			}
		}
		requireNullableColumn(t, db, "pending_actions", "decision_principal_json")

		session := insertAgentControlPlaneSessionFixture(t, db)
		first := AgentRun{
			SessionID: session.ID, Attempt: 1, Status: "queued", InputJSON: "{}",
			PrincipalJSON:        `{"user_id":"1","source":"web","session_id":"web-session"}`,
			ModelRuntimeSnapshot: `{"model_id":"gpt-test"}`, ClientRequestID: "run-1", CreatedBy: session.CreatedBy,
		}
		if err := db.Create(&first).Error; err != nil {
			t.Fatal(err)
		}
		second := AgentRun{
			SessionID: session.ID, Attempt: 1, Status: "queued", InputJSON: "{}",
			PrincipalJSON:        `{"user_id":"1","source":"web","session_id":"web-session"}`,
			ModelRuntimeSnapshot: `{"model_id":"gpt-test"}`, ClientRequestID: "run-2", CreatedBy: session.CreatedBy,
		}
		if err := db.Create(&second).Error; err == nil {
			t.Fatal("重复 session_id/attempt 必须失败")
		}
	})

	t.Run("legacy case sources stay null", func(t *testing.T) {
		db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "agent.db")})
		if err != nil {
			t.Fatal(err)
		}
		m, err := newMigrator(db)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Migrate(24); err != nil {
			t.Fatal(err)
		}
		user := User{Username: "legacy-user", PasswordHash: "x", DisplayName: "旧用户"}
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		// 夹具必须先匹配 v24 的真实列集合；当前 GORM Project 含 v25 字段，
		// 直接 Create 会向旧 schema 写入不存在的 case_designer_enabled。
		projectID := NewID()
		if err := db.Exec("INSERT INTO projects (id, name, description, code, impact_ends, created_by) VALUES (?, ?, '', ?, '[]', ?)", projectID, "旧项目", "LEGACY", user.ID).Error; err != nil {
			t.Fatal(err)
		}
		project := Project{ID: projectID, Name: "旧项目", Code: "LEGACY", CreatedBy: user.ID}
		module := Module{ProjectID: project.ID, Name: "旧模块", Path: "旧模块", CreatedBy: user.ID}
		if err := db.Create(&module).Error; err != nil {
			t.Fatal(err)
		}
		caseID := NewID()
		if err := db.Exec("INSERT INTO test_cases (id, project_id, module_id, case_no, title, priority, created_by) VALUES (?, ?, ?, 'LEGACY-TC-001', '旧用例', 'P1', ?)", caseID, project.ID, module.ID, user.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := m.Up(); err != nil {
			t.Fatal(err)
		}

		var row struct {
			Source                *string
			AgentSessionID        *int64
			AgentRunID            *int64
			OriginPendingActionID *int64
		}
		if err := db.Raw("SELECT source, agent_session_id, agent_run_id, origin_pending_action_id FROM test_cases WHERE id = ?", caseID).Scan(&row).Error; err != nil {
			t.Fatal(err)
		}
		if row.Source != nil || row.AgentSessionID != nil || row.AgentRunID != nil || row.OriginPendingActionID != nil {
			t.Fatalf("旧用例来源必须保持 NULL: %+v", row)
		}
		var eventCount int64
		if err := db.Raw("SELECT count(*) FROM agent_events").Scan(&eventCount).Error; err != nil {
			t.Fatal(err)
		}
		if eventCount != 0 {
			t.Fatalf("不得为 V1 历史数据回填事件, count=%d", eventCount)
		}
	})

	t.Run("down on empty database", func(t *testing.T) {
		db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "agent.db")})
		if err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatal(err)
		}
		m, err := newMigrator(db)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Steps(-10); err != nil {
			t.Fatal(err)
		}
		var version int
		if err := db.Raw("SELECT version FROM schema_migrations").Scan(&version).Error; err != nil {
			t.Fatal(err)
		}
		if version != 25 {
			t.Fatalf("回滚版本 = %d, 期望 25", version)
		}
		for _, table := range []string{"agent_session_instructions", "skills", "skill_versions", "agent_skill_mounts", "skill_market_entries", "skill_market_versions"} {
			if db.Migrator().HasTable(table) {
				t.Errorf("回滚 000026 后 %s 表应删除", table)
			}
		}
		if hasTableColumn(t, db, "agent_sessions", "skill_snapshot_json") {
			t.Fatal("回滚 000026 后 agent_sessions.skill_snapshot_json 列应删除")
		}
		for _, table := range []string{"agents", "agent_versions", "agent_sessions", "agent_runs", "agent_events", "pending_actions", "agent_session_files"} {
			if !db.Migrator().HasTable(table) {
				t.Errorf("回滚 000026 不应删除 000025 表 %s", table)
			}
		}
	})
}

func TestAgentControlPlaneGORMDefaults(t *testing.T) {
	db := openMigratedAgentDB(t)
	session := insertAgentControlPlaneSessionFixture(t, db)

	var agent Agent
	if err := db.First(&agent, session.AgentID).Error; err != nil {
		t.Fatal(err)
	}
	if agent.Kind != "case_designer" {
		t.Errorf("Agent.Kind = %q, 期望 case_designer", agent.Kind)
	}
	var version AgentVersion
	if err := db.First(&version, session.AgentVersionID).Error; err != nil {
		t.Fatal(err)
	}
	if version.ApprovalTimeoutSeconds != 900 {
		t.Errorf("AgentVersion.ApprovalTimeoutSeconds = %d, 期望 900", version.ApprovalTimeoutSeconds)
	}
	run := insertAgentControlPlaneRunFixture(t, db, session, 1, "default-run")
	var stored AgentRun
	if err := db.First(&stored, run.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.FencingToken != 1 {
		t.Errorf("AgentRun.FencingToken = %d, 期望 1", stored.FencingToken)
	}
}

func TestAgentControlPlaneIdempotency(t *testing.T) {
	t.Run("test case origin pending action", func(t *testing.T) {
		db := openMigratedAgentDB(t)
		session := insertAgentControlPlaneSessionFixture(t, db)
		run := insertAgentControlPlaneRunFixture(t, db, session, 1, "case-origin-run")
		action := PendingAction{
			RunID: run.ID, ToolCallID: "call-1", Revision: 1, ToolName: "create_case",
			ArgsJSON: "{}", ArgsSHA256: "args-sha", Status: "pending", RequestSnapshotJSON: "{}",
		}
		if err := db.Create(&action).Error; err != nil {
			t.Fatal(err)
		}
		module := Module{ProjectID: session.ProjectID, Name: "来源模块", Path: "来源模块", CreatedBy: session.CreatedBy}
		if err := db.Create(&module).Error; err != nil {
			t.Fatal(err)
		}
		newCase := func(caseNo string, originPendingActionID *int64) TestCase {
			return TestCase{
				ProjectID: session.ProjectID, ModuleID: module.ID, CaseNo: caseNo, Title: "来源用例",
				Priority: "P1", Tags: TagList{}, Steps: StepList{}, Version: 1,
				OriginPendingActionID: originPendingActionID, CreatedBy: session.CreatedBy,
			}
		}
		first := newCase("AGENT-TC-001", &action.ID)
		if err := db.Create(&first).Error; err != nil {
			t.Fatalf("首个非空来源用例应写入成功: %v", err)
		}
		duplicate := newCase("AGENT-TC-002", &action.ID)
		requireUniqueViolation(t, db.Create(&duplicate).Error, "test_cases.origin_pending_action_id")
		for _, caseNo := range []string{"AGENT-TC-003", "AGENT-TC-004"} {
			withoutOrigin := newCase(caseNo, nil)
			if err := db.Create(&withoutOrigin).Error; err != nil {
				t.Fatalf("多个 NULL 来源用例应写入成功: %v", err)
			}
		}
	})

	t.Run("agent session file artifact", func(t *testing.T) {
		db := openMigratedAgentDB(t)
		session := insertAgentControlPlaneSessionFixture(t, db)
		run := insertAgentControlPlaneRunFixture(t, db, session, 1, "artifact-run")
		newFile := func(kind string) AgentSessionFile {
			return AgentSessionFile{
				SessionID: session.ID, RunID: &run.ID, Kind: kind, FileName: "result.txt",
				Size: 1, ContentType: "text/plain", SHA256: "same-sha", StoragePath: "agent/result.txt",
				UploadedBy: session.CreatedBy,
			}
		}
		first := newFile("artifact")
		if err := db.Create(&first).Error; err != nil {
			t.Fatalf("首个 artifact 应写入成功: %v", err)
		}
		duplicate := newFile("artifact")
		requireUniqueViolation(t, db.Create(&duplicate).Error, "agent_session_files.run_id, agent_session_files.kind, agent_session_files.sha256")
		outsidePredicate := newFile("input")
		if err := db.Create(&outsidePredicate).Error; err != nil {
			t.Fatalf("谓词之外的非 artifact 记录应写入成功: %v", err)
		}
	})

	t.Run("agent session client request", func(t *testing.T) {
		db := openMigratedAgentDB(t)
		session := insertAgentControlPlaneSessionFixture(t, db)
		duplicate := AgentSession{
			ProjectID: session.ProjectID, AgentID: session.AgentID, AgentVersionID: session.AgentVersionID,
			EnvironmentSnapshot: "{}", InputJSON: "{}", ContextSnapshotJSON: "{}", Status: "idle",
			ClientRequestID: session.ClientRequestID, CreatedBy: session.CreatedBy,
		}
		requireUniqueViolation(t, db.Create(&duplicate).Error, "agent_sessions.project_id, agent_sessions.created_by, agent_sessions.client_request_id")
	})

	t.Run("agent run client request", func(t *testing.T) {
		db := openMigratedAgentDB(t)
		session := insertAgentControlPlaneSessionFixture(t, db)
		insertAgentControlPlaneRunFixture(t, db, session, 1, "same-client-request")
		duplicate := AgentRun{
			SessionID: session.ID, Attempt: 2, Status: "queued", InputJSON: "{}",
			PrincipalJSON:        `{"user_id":"1","source":"web","session_id":"web-session"}`,
			ModelRuntimeSnapshot: `{"model_id":"gpt-test"}`, ClientRequestID: "same-client-request", CreatedBy: session.CreatedBy,
		}
		requireUniqueViolation(t, db.Create(&duplicate).Error, "agent_runs.session_id, agent_runs.client_request_id")
	})
}

func TestAgentEventSequenceUnique(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "agent.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	session := insertAgentControlPlaneSessionFixture(t, db)
	first := AgentEvent{SessionID: session.ID, Seq: 1, Type: "run.created", PayloadJSON: "{}"}
	if err := db.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := AgentEvent{SessionID: session.ID, Seq: 1, Type: "run.started", PayloadJSON: "{}"}
	if err := db.Create(&second).Error; err == nil {
		t.Fatal("重复 session_id/seq 必须失败")
	}
}

func openMigratedAgentDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "agent.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertAgentControlPlaneRunFixture(t *testing.T, db *gorm.DB, session AgentSession, attempt int, clientRequestID string) AgentRun {
	t.Helper()
	run := AgentRun{
		SessionID: session.ID, Attempt: attempt, Status: "queued", InputJSON: "{}",
		PrincipalJSON:        `{"user_id":"1","source":"web","session_id":"web-session"}`,
		ModelRuntimeSnapshot: `{"model_id":"gpt-test"}`, ClientRequestID: clientRequestID, CreatedBy: session.CreatedBy,
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatalf("创建 Agent 运行失败: %v", err)
	}
	return run
}

func requireUniqueViolation(t *testing.T, err error, target string) {
	t.Helper()
	if err == nil {
		t.Fatalf("目标唯一约束 %s 必须拒绝重复记录", target)
	}
	if !strings.Contains(err.Error(), "UNIQUE constraint failed") || !strings.Contains(err.Error(), target) {
		t.Fatalf("错误应由目标唯一约束 %s 导致，实际为: %v", target, err)
	}
}

func insertAgentControlPlaneSessionFixture(t *testing.T, db *gorm.DB) AgentSession {
	t.Helper()
	user := User{Username: "agent-user", PasswordHash: "x", DisplayName: "Agent 用户"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建 Agent 用户失败: %v", err)
	}
	project := Project{Name: "Agent 项目", Code: "AGENT", CreatedBy: user.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatalf("创建 Agent 项目失败: %v", err)
	}
	model := AIModel{APIFormat: "openai-chat", ModelID: "gpt-test", DisplayName: "测试模型", BaseURL: "https://ai.example.com/v1", APIKeyCiphertext: "encrypted-test-key"}
	if err := db.Create(&model).Error; err != nil {
		t.Fatalf("创建 Agent 模型失败: %v", err)
	}
	agent := Agent{ProjectID: project.ID, Name: "用例设计器", CreatedBy: user.ID}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}
	version := AgentVersion{
		AgentID: agent.ID, Version: 1, SystemPrompt: "设计测试用例", ModelID: model.ID,
		ModelSnapshot: `{"model_id":"gpt-test"}`, ToolPolicies: "[]", MaxSteps: 10,
		MaxInputTokens: 1000, MaxOutputTokens: 1000, CreatedBy: user.ID,
	}
	if err := db.Create(&version).Error; err != nil {
		t.Fatalf("创建 Agent 版本失败: %v", err)
	}
	session := AgentSession{
		ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: version.ID,
		EnvironmentSnapshot: "{}", InputJSON: "{}", ContextSnapshotJSON: "{}",
		Status: "idle", ClientRequestID: "fixture-session", CreatedBy: user.ID,
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建 Agent 会话失败: %v", err)
	}
	return session
}

func requireNullableColumn(t *testing.T, db *gorm.DB, table, column string) {
	t.Helper()
	if !hasTableColumn(t, db, table, column) {
		t.Fatalf("%s.%s 列应存在", table, column)
	}
	var notNull int
	if err := db.Raw(`SELECT "notnull" FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&notNull).Error; err != nil {
		t.Fatalf("读取 %s.%s 空值约束失败: %v", table, column, err)
	}
	if notNull != 0 {
		t.Fatalf("%s.%s 应可空", table, column)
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

	// 先回滚 000035、000034，再按既有顺序回滚 000033 及更早迁移。
	if err := m.Steps(-2); err != nil {
		t.Fatalf("回滚 000035、000034 失败: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000033 失败: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000032 失败: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000031 失败: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000030 失败: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000029 失败: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000028 失败: %v", err)
	}
	if db.Migrator().HasTable("eval_sets") {
		t.Fatal("回滚 000028 后 eval_sets 表应删除")
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000027 失败: %v", err)
	}
	for _, column := range []string{"enabled"} {
		if hasTableColumn(t, db, "agents", column) {
			t.Fatalf("回滚 000027 后 agents.%s 列应删除", column)
		}
	}
	for _, column := range []string{"skill_snapshot", "config_snapshot", "note"} {
		if hasTableColumn(t, db, "agent_versions", column) {
			t.Fatalf("回滚 000027 后 agent_versions.%s 列应删除", column)
		}
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000026 失败: %v", err)
	}
	for _, table := range []string{"agent_session_instructions", "skills", "skill_versions", "agent_skill_mounts", "skill_market_entries", "skill_market_versions"} {
		if db.Migrator().HasTable(table) {
			t.Fatalf("回滚 000026 后 %s 表应已删除", table)
		}
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("回滚 000025 失败: %v", err)
	}
	for _, table := range []string{"agents", "agent_versions", "agent_sessions", "agent_runs", "agent_events", "pending_actions", "agent_session_files", "agent_session_instructions"} {
		if db.Migrator().HasTable(table) {
			t.Fatalf("回滚 000025 后 %s 表应已删除", table)
		}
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

func TestIterationMigrationAndSnowflakeIDs(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "iteration.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"iteration_task_id", "iteration_round_id", "iteration_score"} {
		if !hasTableColumn(t, db, "agent_versions", column) {
			t.Fatalf("agent_versions.%s 应存在", column)
		}
	}
	if err := db.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
		t.Fatal(err)
	}
	task := IterationTask{ProjectID: 1, AgentID: 2, BaselineVersionID: 3, EvalSetID: 4, EvalSetVersionID: 5, BaselineEvalRunID: 6, JudgeModelID: 7, Name: "sandbox", OptimizationTarget: "improve", RubricSnapshotJSON: `{}`, CreatedBy: 1}
	if err := db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	round := IterationRound{IterationTaskID: task.ID, RoundNo: 1, Status: "accepted", CandidatePrompt: "candidate", CandidateConfigJSON: `{}`, DimensionComparisonJSON: `[]`, DiagnosisJSON: `[]`, ReportJSON: `{}`, CreatedBy: 1}
	if err := db.Create(&round).Error; err != nil {
		t.Fatal(err)
	}
	result := IterationResult{IterationRoundID: round.ID, EvalItemID: 8, Status: "system_error", OutputText: "", DimensionsJSON: `[]`, EvidenceJSON: `[]`, AssertionResultsJSON: `[]`}
	if err := db.Create(&result).Error; err != nil {
		t.Fatal(err)
	}
	if task.ID == 0 || round.ID == 0 || result.ID == 0 {
		t.Fatal("自迭代模型应生成应用层雪花 ID")
	}
	m, err := newMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-7); err != nil {
		t.Fatalf("回滚 000035 through 000029: %v", err)
	}
	for _, table := range []string{"iteration_results", "iteration_rounds", "iteration_tasks"} {
		if db.Migrator().HasTable(table) {
			t.Fatalf("回滚后 %s 应删除", table)
		}
	}
	for _, column := range []string{"iteration_task_id", "iteration_round_id", "iteration_score"} {
		if hasTableColumn(t, db, "agent_versions", column) {
			t.Fatalf("回滚后 agent_versions.%s 应删除", column)
		}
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
