package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func newAgentServiceFixture(t *testing.T) (*AgentService, *store.Project, *store.AIModel) {
	t.Helper()
	db := newTestDB(t)
	admin := store.User{ID: 1, Username: "admin", DisplayName: "管理员", IsAdmin: true}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	project := store.Project{ID: store.NewID(), Name: "Agent 项目", Code: "AGENT", CreatedBy: 1}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&store.Project{}).Where("id = ?", project.ID).Update("case_designer_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	settings := NewSettingsService(db, testSettingsKey(), config.Default(), NewIntegrationHolders())
	view, err := settings.CreateAIModel(adminIdentity(), validAIModelInput())
	if err != nil {
		t.Fatal(err)
	}
	var model store.AIModel
	if err := db.First(&model, view.ID).Error; err != nil {
		t.Fatal(err)
	}
	return NewAgentService(db), &project, &model
}

func agentAdminIdentity() *Identity {
	actor := adminIdentity()
	actor.Source = SourceWeb
	return actor
}

func validAgentVersionInput(modelID int64) AgentVersionInput {
	return AgentVersionInput{
		SystemPrompt: "v1", ModelID: modelID,
		ToolPolicies: map[string]ToolPolicy{"list_cases": PolicyAllow, "create_case": PolicyAsk},
		MaxSteps:     10, MaxInputTokens: 16000, MaxOutputTokens: 2048,
	}
}

func newAgentServiceWithV1(t *testing.T) (*AgentService, *store.Agent) {
	t.Helper()
	svc, project, model := newAgentServiceFixture(t)
	agent, err := svc.CreateAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Name: "Case Designer", Description: "测试 Agent", Version: validAgentVersionInput(model.ID)})
	if err != nil {
		t.Fatalf("创建 v1 Agent: %v", err)
	}
	return svc, agent
}

func readAgentVersion(t *testing.T, db *gorm.DB, agentID int64, version int) store.AgentVersion {
	t.Helper()
	var row store.AgentVersion
	if err := db.Where("agent_id = ? AND version = ?", agentID, version).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func TestAgentVersionToolPolicyMatrix(t *testing.T) {
	svc, project, model := newAgentServiceFixture(t)
	actor := agentAdminIdentity()
	for _, tc := range []struct {
		name  string
		pol   map[string]ToolPolicy
		valid bool
	}{
		{name: "read-only ask", pol: map[string]ToolPolicy{"read_prd": PolicyAsk}, valid: false},
		{name: "search ask", pol: map[string]ToolPolicy{"search_knowledge": PolicyAsk}, valid: false},
		{name: "write allow", pol: map[string]ToolPolicy{"create_case": PolicyAllow}, valid: false},
		{name: "propose_plan allow", pol: map[string]ToolPolicy{"propose_plan": PolicyAllow}, valid: false},
		{name: "read-only deny", pol: map[string]ToolPolicy{"read_prd": PolicyDeny}, valid: true},
		{name: "write deny", pol: map[string]ToolPolicy{"propose_plan": PolicyDeny, "create_case": PolicyDeny}, valid: true},
		{name: "partial valid", pol: map[string]ToolPolicy{"list_cases": PolicyAllow}, valid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := validAgentVersionInput(model.ID)
			in.ToolPolicies = tc.pol
			_, err := svc.CreateAgent(actor, AgentInput{ProjectID: project.ID, Name: "策略矩阵 " + tc.name, Version: in})
			if tc.valid && err != nil {
				t.Fatalf("合法策略被拒绝: %v", err)
			}
			if !tc.valid && !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("非法策略错误=%v, want ErrInvalidArgument", err)
			}
		})
	}
}

func TestAgentCreateWritesVersionOneAtomically(t *testing.T) {
	svc, agent := newAgentServiceWithV1(t)
	if agent.LatestVersion != 1 || agent.Kind != "case_designer" || agent.CreatedBy != 1 {
		t.Fatalf("Agent 初始字段异常: %+v", agent)
	}
	v1 := readAgentVersion(t, svc.db, agent.ID, 1)
	if v1.SystemPrompt != "v1" || v1.ApprovalTimeoutSeconds != 900 {
		t.Fatalf("v1 默认值异常: %+v", v1)
	}
	if v1.ToolPolicies != `{"create_case":"ask","figma_context":"allow","get_case":"allow","list_cases":"allow","list_modules":"allow","propose_plan":"ask","read_prd":"allow","search_knowledge":"allow"}` {
		t.Fatalf("tool policy 未按 key 规范化并补齐八项默认值: %s", v1.ToolPolicies)
	}
	var model store.AIModel
	if err := svc.db.First(&model, v1.ModelID).Error; err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{model.APIKeyCiphertext, "original", "api_key_ciphertext", "api_key"} {
		if strings.Contains(v1.ModelSnapshot, secret) {
			t.Fatalf("模型快照泄露敏感字段 %q: %s", secret, v1.ModelSnapshot)
		}
	}
	var snapshot map[string]any
	if err := json.Unmarshal([]byte(v1.ModelSnapshot), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot) != 6 {
		t.Fatalf("模型快照字段异常: %#v", snapshot)
	}
	for _, key := range []string{"api_format", "base_url", "display_name", "model_id", "temperature", "vision_enabled"} {
		if _, ok := snapshot[key]; !ok {
			t.Errorf("模型快照缺少 %s", key)
		}
	}

	other, project, otherModel := newAgentServiceFixture(t)
	input := AgentInput{ProjectID: project.ID, Name: "不能部分创建", Version: validAgentVersionInput(otherModel.ID)}
	input.Version.ModelID++
	if _, err := other.CreateAgent(agentAdminIdentity(), input); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("非法模型 err=%v, want ErrInvalidArgument", err)
	}
	var agents, versions int64
	if err := other.db.Model(&store.Agent{}).Count(&agents).Error; err != nil {
		t.Fatal(err)
	}
	if err := other.db.Model(&store.AgentVersion{}).Count(&versions).Error; err != nil {
		t.Fatal(err)
	}
	if agents != 0 || versions != 0 {
		t.Fatalf("失败创建留下部分数据: agents=%d versions=%d", agents, versions)
	}
}

func TestPublishAgentVersionKeepsOriginalImmutable(t *testing.T) {
	svc, agent := newAgentServiceWithV1(t)
	before := readAgentVersion(t, svc.db, agent.ID, 1)
	v2, err := svc.PublishVersion(agentAdminIdentity(), agent.ID, AgentVersionInput{
		SystemPrompt: "v2", ModelID: before.ModelID, ToolPolicies: map[string]ToolPolicy{"create_case": PolicyAsk},
		MaxSteps: 12, MaxInputTokens: 32000, MaxOutputTokens: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version != 2 || v2.SystemPrompt != "v2" {
		t.Fatalf("v2 异常: %+v", v2)
	}
	after := readAgentVersion(t, svc.db, agent.ID, 1)
	if !reflect.DeepEqual(before, after) || before.ModelSnapshot != after.ModelSnapshot || before.SystemPrompt != "v1" {
		t.Fatalf("v1 被修改:\nbefore=%+v\nafter=%+v", before, after)
	}
	var stored store.Agent
	if err := svc.db.First(&stored, agent.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.LatestVersion != 2 {
		t.Fatalf("latest_version=%d, want 2", stored.LatestVersion)
	}
}

func TestAgentPublishVersionConflict(t *testing.T) {
	svc, agent := newAgentServiceWithV1(t)
	conflict := readAgentVersion(t, svc.db, agent.ID, 1)
	conflict.ID = store.NewID()
	conflict.Version = 2
	conflict.SystemPrompt = "并发版本"
	if err := svc.db.Create(&conflict).Error; err != nil {
		t.Fatal(err)
	}
	input := validAgentVersionInput(conflict.ModelID)
	input.SystemPrompt = "不能覆盖并发版本"
	if _, err := svc.PublishVersion(agentAdminIdentity(), agent.ID, input); !errors.Is(err, ErrConflict) {
		t.Fatalf("版本号冲突 err=%v, want ErrConflict", err)
	}
	var count int64
	if err := svc.db.Model(&store.AgentVersion{}).Where("agent_id = ?", agent.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("冲突后版本数=%d, want 2", count)
	}
}

func TestAgentRejectsInvalidVersionInput(t *testing.T) {
	svc, agent := newAgentServiceWithV1(t)
	base := validAgentVersionInput(readAgentVersion(t, svc.db, agent.ID, 1).ModelID)
	tests := []struct {
		name   string
		mutate func(*AgentVersionInput)
	}{
		{"模型 ID 为空", func(in *AgentVersionInput) { in.ModelID = 0 }},
		{"模型不存在", func(in *AgentVersionInput) { in.ModelID++ }},
		{"步数为零", func(in *AgentVersionInput) { in.MaxSteps = 0 }},
		{"步数过大", func(in *AgentVersionInput) { in.MaxSteps = 101 }},
		{"输入预算为零", func(in *AgentVersionInput) { in.MaxInputTokens = 0 }},
		{"输入预算过大", func(in *AgentVersionInput) { in.MaxInputTokens = 1000001 }},
		{"输出预算为零", func(in *AgentVersionInput) { in.MaxOutputTokens = 0 }},
		{"输出预算过大", func(in *AgentVersionInput) { in.MaxOutputTokens = 1000001 }},
		{"system prompt 为空", func(in *AgentVersionInput) { in.SystemPrompt = "" }},
		{"system prompt 过长", func(in *AgentVersionInput) { in.SystemPrompt = strings.Repeat("p", 65537) }},
		{"审批超时过小", func(in *AgentVersionInput) { in.ApprovalTimeoutSeconds = 59 }},
		{"审批超时过大", func(in *AgentVersionInput) { in.ApprovalTimeoutSeconds = 86401 }},
		{"未知策略", func(in *AgentVersionInput) { in.ToolPolicies = map[string]ToolPolicy{"create_case": "execute"} }},
		{"空策略", func(in *AgentVersionInput) { in.ToolPolicies = map[string]ToolPolicy{"create_case": ""} }},
		{"非法工具 key", func(in *AgentVersionInput) { in.ToolPolicies = map[string]ToolPolicy{"CreateCase": PolicyAsk} }},
		{"未知工具", func(in *AgentVersionInput) { in.ToolPolicies = map[string]ToolPolicy{"update_case": PolicyAsk} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := base
			tc.mutate(&input)
			if _, err := svc.PublishVersion(agentAdminIdentity(), agent.ID, input); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v, want ErrInvalidArgument", err)
			}
		})
	}
	var count int64
	if err := svc.db.Model(&store.AgentVersion{}).Where("agent_id = ?", agent.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("非法输入写入了版本，count=%d", count)
	}
}

func TestAgentAuthorizationAndProjectSwitch(t *testing.T) {
	svc, project, model := newAgentServiceFixture(t)
	newInput := func() AgentInput {
		return AgentInput{ProjectID: project.ID, Name: "授权 Agent", Version: validAgentVersionInput(model.ID)}
	}
	for _, actor := range []*Identity{
		nil,
		{UserID: 1, IsAdmin: true, Source: SourceAPI},
		{UserID: 1, IsAdmin: true, Source: SourceAPI, Scopes: []string{"cases:read"}},
	} {
		if _, err := svc.CreateAgent(actor, newInput()); !errors.Is(err, ErrForbidden) {
			t.Fatalf("缺少 cases:write 的 actor=%+v err=%v, want ErrForbidden", actor, err)
		}
	}
	identityDenied := &Identity{UserID: 1, Source: SourceAPI, Scopes: []string{"cases:write"}, JobRolePermissions: []string{"cases:read"}}
	if _, err := svc.CreateAgent(identityDenied, newInput()); !errors.Is(err, ErrIdentityForbidden) {
		t.Fatalf("当前身份权限不足 err=%v, want ErrIdentityForbidden", err)
	}
	web := &Identity{UserID: 1, Source: SourceWeb, JobRolePermissions: []string{"cases:write"}}
	agent, err := svc.CreateAgent(web, newInput())
	if err != nil {
		t.Fatalf("Web Session 不应受 PAT scope 约束: %v", err)
	}
	web.JobRolePermissions = []string{"cases:read"}
	if _, err := svc.PublishVersion(web, agent.ID, validAgentVersionInput(model.ID)); !errors.Is(err, ErrIdentityForbidden) {
		t.Fatalf("发布时身份权限不足 err=%v, want ErrIdentityForbidden", err)
	}

	if err := svc.db.Model(&store.Project{}).Where("id = ?", project.ID).Update("case_designer_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	disabledInput := newInput()
	disabledInput.Name = "开关关闭"
	if universal, err := svc.CreateAgent(agentAdminIdentity(), disabledInput); err != nil || universal.Kind != "case_designer" {
		t.Fatalf("通用 Agent 不应受 Case Designer 开关限制: agent=%+v err=%v", universal, err)
	}
	missing := newInput()
	missing.ProjectID = store.NewID()
	if _, err := svc.CreateAgent(agentAdminIdentity(), missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("项目不存在 err=%v, want ErrNotFound", err)
	}
}

func TestDeleteReferencedAIModelButAllowDefinitionUpdate(t *testing.T) {
	svc, agent := newAgentServiceWithV1(t)
	before := readAgentVersion(t, svc.db, agent.ID, 1)
	settings := NewSettingsService(svc.db, testSettingsKey(), config.Default(), NewIntegrationHolders())
	if _, err := settings.UpdateAIModel(adminIdentity(), before.ModelID, AIModelPatch{
		DisplayName: ptr("已原地更新"), ModelID: ptr("gpt-renamed"), APIKey: ptr("rotated-secret"),
	}); err != nil {
		t.Fatalf("被版本引用的模型定义仍应允许更新: %v", err)
	}
	after := readAgentVersion(t, svc.db, agent.ID, 1)
	if before.ModelSnapshot != after.ModelSnapshot {
		t.Fatal("原地更新模型不得改写历史版本快照")
	}
	if err := settings.DeleteAIModel(adminIdentity(), before.ModelID); !errors.Is(err, ErrConflict) {
		t.Fatalf("删除被 AgentVersion 引用的模型 err=%v, want ErrConflict", err)
	}
}

func TestDeleteReferencedEnv(t *testing.T) {
	svc, agent := newAgentServiceWithV1(t)
	v1 := readAgentVersion(t, svc.db, agent.ID, 1)
	env := store.Env{ID: store.NewID(), Name: "被引用环境", Status: "active", CreatedBy: 1}
	if err := svc.db.Create(&env).Error; err != nil {
		t.Fatal(err)
	}
	clientRequestID := "agent-env-ref"
	session := store.AgentSession{
		ID: store.NewID(), ProjectID: agent.ProjectID, AgentID: agent.ID, AgentVersionID: v1.ID,
		EnvID: &env.ID, EnvironmentSnapshot: "{}", InputJSON: "{}", ContextSnapshotJSON: "{}",
		Status: "idle", ClientRequestID: clientRequestID, CreatedBy: 1,
	}
	if err := svc.db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	envs := &EnvService{db: svc.db}
	if err := envs.DeleteEnv(adminIdentity(), env.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("删除被 AgentSession 引用的环境 err=%v, want ErrConflict", err)
	}
	if err := svc.db.Delete(&store.AgentSession{}, session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := envs.DeleteEnv(adminIdentity(), env.ID); err != nil {
		t.Fatalf("解除引用后应允许删除环境: %v", err)
	}
}

func TestAgentCanonicalArguments(t *testing.T) {
	raw := json.RawMessage(`{"z":1e2,"a":{"n":9007199254740993,"d":1.2300},"b":[true,null]}`)
	canonical, hash, err := CanonicalArguments(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":{"d":1.2300,"n":9007199254740993},"b":[true,null],"z":1e2}`
	if string(canonical) != want {
		t.Fatalf("canonical=%s, want %s", canonical, want)
	}
	if len(hash) != 64 || strings.ToLower(hash) != hash {
		t.Fatalf("SHA-256 格式异常: %q", hash)
	}
	reordered, reorderedHash, err := CanonicalArguments(json.RawMessage(`{"b":[true,null],"a":{"d":1.2300,"n":9007199254740993},"z":1e2}`))
	if err != nil || string(reordered) != want || reorderedHash != hash {
		t.Fatalf("key 顺序不应影响摘要: canonical=%s hash=%s err=%v", reordered, reorderedHash, err)
	}
	for _, invalid := range []string{"", "null", "[]", `"text"`, "{} {}", `{} trailing`} {
		if _, _, err := CanonicalArguments(json.RawMessage(invalid)); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("输入 %q err=%v, want ErrInvalidArgument", invalid, err)
		}
	}
}

func TestAgentVersionExplicitApprovalTimeout(t *testing.T) {
	svc, agent := newAgentServiceWithV1(t)
	input := validAgentVersionInput(readAgentVersion(t, svc.db, agent.ID, 1).ModelID)
	input.ApprovalTimeoutSeconds = 60
	input.SystemPrompt = "explicit timeout"
	v2, err := svc.PublishVersion(agentAdminIdentity(), agent.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if v2.ApprovalTimeoutSeconds != 60 {
		t.Fatalf("显式审批超时被覆盖: %+v", v2)
	}
}

func TestAgentAcceptsOpenAPIBoundaryValues(t *testing.T) {
	svc, project, model := newAgentServiceFixture(t)
	input := AgentInput{
		ProjectID: project.ID, Name: "边界 Agent", Description: strings.Repeat("d", 2048),
		Version: AgentVersionInput{
			SystemPrompt: strings.Repeat("p", 65536), ModelID: model.ID,
			ToolPolicies: map[string]ToolPolicy{}, MaxSteps: 100,
			MaxInputTokens: 1000000, MaxOutputTokens: 1000000, ApprovalTimeoutSeconds: 86400,
		},
	}
	agent, err := svc.CreateAgent(agentAdminIdentity(), input)
	if err != nil {
		t.Fatalf("OpenAPI 允许的上界应可创建: %v", err)
	}
	v1 := readAgentVersion(t, svc.db, agent.ID, 1)
	if v1.MaxSteps != 100 || v1.MaxInputTokens != 1000000 || v1.MaxOutputTokens != 1000000 || v1.ApprovalTimeoutSeconds != 86400 {
		t.Fatalf("边界值写入异常: %+v", v1)
	}
}

func TestAgentRejectsInvalidSource(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
	}{
		{name: "empty", source: ""},
		{name: "unknown", source: "session"},
	} {
		for _, operation := range []string{"create", "publish"} {
			t.Run(tc.name+"/"+operation, func(t *testing.T) {
				svc, project, model := newAgentServiceFixture(t)
				actor := &Identity{UserID: 1, IsAdmin: true, Source: tc.source}
				input := AgentInput{ProjectID: project.ID, Name: "合法 Agent", Version: validAgentVersionInput(model.ID)}
				if operation == "create" {
					if _, err := svc.CreateAgent(actor, input); !errors.Is(err, ErrForbidden) {
						t.Fatalf("空或未知 Source 创建 Agent err=%v, want ErrForbidden", err)
					}
					return
				}
				agent, err := svc.CreateAgent(agentAdminIdentity(), input)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := svc.PublishVersion(actor, agent.ID, validAgentVersionInput(model.ID)); !errors.Is(err, ErrForbidden) {
					t.Fatalf("空或未知 Source 发布版本 err=%v, want ErrForbidden", err)
				}
			})
		}
	}
}

func TestAgentRejectsModelBaseURLUserinfo(t *testing.T) {
	svc, project, _ := newAgentServiceFixture(t)
	const password = "snapshot-password-must-not-leak"
	model := store.AIModel{
		ID: store.NewID(), APIFormat: "openai-chat", ModelID: "unsafe-model", DisplayName: "直接插入模型",
		BaseURL:          "https://snapshot-user:" + password + "@example.com/v1",
		APIKeyCiphertext: "ciphertext", Temperature: 0.2, Enabled: true,
	}
	// 直接插入绕过 V1 UpdateAIModel/CreateAIModel 校验，验证 Agent 快照的独立防线。
	if err := svc.db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	_, err := svc.CreateAgent(agentAdminIdentity(), AgentInput{
		ProjectID: project.ID, Name: "拒绝 userinfo", Version: validAgentVersionInput(model.ID),
	})
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("带 userinfo 的模型 BaseURL err=%v, want ErrInvalidArgument", err)
	}
	if strings.Contains(err.Error(), password) || strings.Contains(err.Error(), "snapshot-user") {
		t.Fatalf("错误文本泄露 BaseURL userinfo: %v", err)
	}
	var versions int64
	if err := svc.db.Model(&store.AgentVersion{}).Count(&versions).Error; err != nil {
		t.Fatal(err)
	}
	if versions != 0 {
		t.Fatalf("带秘密的 URL 不应生成快照，版本数=%d", versions)
	}
}

type agentSQLCapture struct {
	statements []string
}

func (c *agentSQLCapture) LogMode(logger.LogLevel) logger.Interface      { return c }
func (c *agentSQLCapture) Info(context.Context, string, ...interface{})  {}
func (c *agentSQLCapture) Warn(context.Context, string, ...interface{})  {}
func (c *agentSQLCapture) Error(context.Context, string, ...interface{}) {}
func (c *agentSQLCapture) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	statement, _ := fc()
	c.statements = append(c.statements, statement)
}

func TestAgentModelSnapshotLockSQLByDialect(t *testing.T) {
	tests := []struct {
		name         string
		open         func(*testing.T, *agentSQLCapture) *gorm.DB
		wantKeyShare bool
	}{
		{
			name: "postgres dry run",
			open: func(t *testing.T, capture *agentSQLCapture) *gorm.DB {
				t.Helper()
				db, err := gorm.Open(postgres.New(postgres.Config{
					DSN: "host=localhost user=litmus dbname=litmus sslmode=disable", PreferSimpleProtocol: true,
				}), &gorm.Config{DryRun: true, DisableAutomaticPing: true, Logger: capture})
				if err != nil {
					t.Fatal(err)
				}
				return db
			},
			wantKeyShare: true,
		},
		{
			name: "sqlite dry run",
			open: func(t *testing.T, capture *agentSQLCapture) *gorm.DB {
				t.Helper()
				return newTestDB(t).Session(&gorm.Session{DryRun: true, Logger: capture})
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			capture := &agentSQLCapture{}
			db := tc.open(t, capture)
			_, err := buildAgentVersion(db, 1, 1, 1, 1, validAgentVersionInput(1), time.Now())
			if err != nil && !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("DryRun 构造快照查询失败: %v", err)
			}
			statements := strings.Join(capture.statements, "\n")
			if got := strings.Contains(statements, "FOR KEY SHARE"); got != tc.wantKeyShare {
				t.Fatalf("KEY SHARE=%v, want %v; SQL:\n%s", got, tc.wantKeyShare, statements)
			}
			if !tc.wantKeyShare && strings.Contains(statements, "FOR UPDATE") {
				t.Fatalf("SQLite 不应生成行锁 SQL:\n%s", statements)
			}
		})
	}
}
