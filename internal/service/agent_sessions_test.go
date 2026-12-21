package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func newAgentSessionFixture(t *testing.T) (*AgentSessionService, *AgentService, *store.Agent) {
	t.Helper()
	agentSvc, agent := newAgentServiceWithV1(t)
	return NewAgentSessionService(agentSvc.db), agentSvc, agent
}

func createAgentSessionEnv(t *testing.T, db *gorm.DB, projectID int64) *store.Env {
	t.Helper()
	env := &store.Env{ID: store.NewID(), Name: "staging-old", CreatedBy: 1}
	if err := db.Create(env).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&store.EnvProject{EnvID: env.ID, ProjectID: projectID}).Error; err != nil {
		t.Fatal(err)
	}
	vars := []store.EnvVar{
		{EnvID: env.ID, Key: "API_URL", ValueCipher: "https://old.internal", IsSensitive: false, Remark: "服务地址"},
		{EnvID: env.ID, Key: "TOKEN", ValueCipher: "cipher-original", IsSensitive: true, Remark: "访问令牌"},
	}
	for i := range vars {
		if err := db.Create(&vars[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	return env
}

func createAgentSessionForTest(t *testing.T, svc *AgentSessionService, agentID int64, envID *int64, requestID string) *AgentSessionView {
	t.Helper()
	view, err := svc.Create(agentAdminIdentity(), CreateAgentSessionInput{
		AgentID: agentID, EnvID: envID, ClientRequestID: requestID,
		PRDSource: "url", PRDRef: "https://prd.example.com/old", DesignRef: "https://figma.example.com/old",
	})
	if err != nil {
		t.Fatalf("创建 Agent Session: %v", err)
	}
	return view
}

func readAgentSessionRow(t *testing.T, db *gorm.DB, id int64) store.AgentSession {
	t.Helper()
	var row store.AgentSession
	if err := db.First(&row, id).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func TestAgentSessionPinning(t *testing.T) {
	svc, agentSvc, agent := newAgentSessionFixture(t)
	env := createAgentSessionEnv(t, svc.db, agent.ProjectID)
	created := createAgentSessionForTest(t, svc, agent.ID, &env.ID, "request-pin-0001")
	v1 := readAgentVersion(t, svc.db, agent.ID, 1)
	if created.AgentVersionID != v1.ID || created.AgentVersion != 1 || created.Source != "agent" {
		t.Fatalf("Session 未固定 v1: %+v", created)
	}
	if created.EnvID == nil || *created.EnvID != env.ID || created.EnvName != "staging-old" || len(created.EnvSnapshot) != 2 {
		t.Fatalf("环境安全快照异常: %+v", created)
	}
	if created.Status != "idle" || created.ContextSnapshotted || created.LastSeq != 0 || created.ActiveRunID != nil || created.LastRunID != nil {
		t.Fatalf("Session 初始投影异常: %+v", created)
	}
	beforeRow := readAgentSessionRow(t, svc.db, created.ID)
	digest := sha256.Sum256([]byte(beforeRow.EnvironmentSnapshot))
	if created.EnvironmentSHA256 != hex.EncodeToString(digest[:]) || created.EnvironmentSHA256 == "" {
		t.Fatalf("环境 SHA 不是存储 canonical 字节的 SHA-256: %q", created.EnvironmentSHA256)
	}
	var internalSnapshot struct {
		EnvID   int64  `json:"env_id"`
		EnvName string `json:"env_name"`
		Entries []struct {
			Key         string `json:"key"`
			ValueCipher string `json:"value_cipher"`
			IsSensitive bool   `json:"is_sensitive"`
			Remark      string `json:"remark"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(beforeRow.EnvironmentSnapshot), &internalSnapshot); err != nil {
		t.Fatal(err)
	}
	if internalSnapshot.EnvID != env.ID || internalSnapshot.EnvName != env.Name || len(internalSnapshot.Entries) != 2 ||
		internalSnapshot.Entries[0].Key != "API_URL" || internalSnapshot.Entries[0].ValueCipher != "https://old.internal" ||
		internalSnapshot.Entries[1].Key != "TOKEN" || internalSnapshot.Entries[1].ValueCipher != "cipher-original" || !internalSnapshot.Entries[1].IsSensitive {
		t.Fatalf("内部环境快照未逐行钉版: %s", beforeRow.EnvironmentSnapshot)
	}
	beforeModelSnapshot := v1.ModelSnapshot

	if _, err := agentSvc.PublishVersion(agentAdminIdentity(), agent.ID, AgentVersionInput{
		SystemPrompt: "v2", ModelID: v1.ModelID, ToolPolicies: map[string]ToolPolicy{"list_cases": PolicyAllow},
		MaxSteps: 20, MaxInputTokens: 32000, MaxOutputTokens: 4096,
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.Env{}).Where("id = ?", env.ID).Update("name", "production-new").Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.EnvVar{}).Where("env_id = ? AND key = ?", env.ID, "TOKEN").
		Updates(map[string]any{"value_cipher": "cipher-rotated", "remark": "已轮换"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.AIModel{}).Where("id = ?", v1.ModelID).Updates(map[string]any{
		"api_format": "openai-responses", "base_url": "https://new-model.example.com/v1", "model_id": "gpt-new", "display_name": "新模型",
	}).Error; err != nil {
		t.Fatal(err)
	}

	got, err := svc.Get(agentAdminIdentity(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	afterV1 := readAgentVersion(t, svc.db, agent.ID, 1)
	afterRow := readAgentSessionRow(t, svc.db, created.ID)
	if got.AgentVersionID != created.AgentVersionID || got.AgentVersion != 1 || got.EnvironmentSHA256 != created.EnvironmentSHA256 ||
		afterV1.ModelSnapshot != beforeModelSnapshot || afterRow.EnvironmentSnapshot != beforeRow.EnvironmentSnapshot {
		t.Fatal("发布版本或修改 registry/环境后，旧 Session 钉版发生漂移")
	}
	if got.EnvName != "staging-old" || !reflect.DeepEqual(got.EnvSnapshot, created.EnvSnapshot) || got.PRDRef != created.PRDRef || got.DesignRef != created.DesignRef {
		t.Fatalf("Get 未从钉版快照重建安全视图:\nbefore=%+v\nafter=%+v", created, got)
	}
}

func TestAgentSessionIdempotency(t *testing.T) {
	svc, agentSvc, agent := newAgentSessionFixture(t)
	v1 := readAgentVersion(t, svc.db, agent.ID, 1)
	input := CreateAgentSessionInput{
		AgentID: agent.ID, ClientRequestID: "request-idem-001", PRDSource: "none",
		PRDRef: "https://stale.example.com", PRDContent: "stale content",
	}
	created, err := svc.Create(agentAdminIdentity(), input)
	if err != nil {
		t.Fatal(err)
	}
	row := readAgentSessionRow(t, svc.db, created.ID)
	var storedInput map[string]string
	if err := json.Unmarshal([]byte(row.InputJSON), &storedInput); err != nil {
		t.Fatal(err)
	}
	if storedInput["prd_source"] != "none" || storedInput["prd_ref"] != "" || storedInput["prd_content"] != "" {
		t.Fatalf("prd_source=none 未清空 PRD 字段: %s", row.InputJSON)
	}

	otherAgent, err := agentSvc.CreateAgent(agentAdminIdentity(), AgentInput{
		ProjectID: agent.ProjectID, Name: "另一个 Agent", Version: validAgentVersionInput(v1.ModelID),
	})
	if err != nil {
		t.Fatal(err)
	}
	retryInput := input
	retryInput.AgentID = otherAgent.ID
	retry, err := svc.Create(agentAdminIdentity(), retryInput)
	if err != nil {
		t.Fatalf("同项目唯一请求键重试应命中原 Session: %v", err)
	}
	if retry.ID != created.ID || retry.AgentID != agent.ID || retry.AgentVersionID != created.AgentVersionID {
		t.Fatalf("幂等重试未返回原 Session: %+v", retry)
	}

	if err := svc.db.Model(&store.AIModel{}).Where("id = ?", v1.ModelID).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.Project{}).Where("id = ?", agent.ProjectID).Update("case_designer_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	afterDisabled, err := svc.Create(agentAdminIdentity(), input)
	if err != nil || afterDisabled.ID != created.ID {
		t.Fatalf("停用模型/关闭项目开关后幂等重试失败: view=%+v err=%v", afterDisabled, err)
	}
	var sessionCount, eventCount int64
	if err := svc.db.Model(&store.AgentSession{}).Count(&sessionCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.AgentEvent{}).Count(&eventCount).Error; err != nil {
		t.Fatal(err)
	}
	if sessionCount != 1 || eventCount != 0 {
		t.Fatalf("幂等重试产生额外持久行: sessions=%d events=%d", sessionCount, eventCount)
	}
	newInput := input
	newInput.ClientRequestID = "request-idem-002"
	if _, err := svc.Create(agentAdminIdentity(), newInput); !errors.Is(err, ErrConflict) {
		t.Fatalf("项目开关只应阻止新 Session，err=%v", err)
	}
}

func TestAgentSessionSecretRedaction(t *testing.T) {
	svc, _, agent := newAgentSessionFixture(t)
	env := createAgentSessionEnv(t, svc.db, agent.ProjectID)
	view, err := svc.Create(agentAdminIdentity(), CreateAgentSessionInput{
		AgentID: agent.ID, EnvID: &env.ID, ClientRequestID: "request-safe-001",
		PRDSource: "text", PRDContent: "private-prd-body", DesignRef: "figma-safe-ref",
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, forbidden := range []string{
		"value_cipher", "input_json", "environment_snapshot", "prd_content", "model_snapshot", "api_key",
		"cipher-original", "https://old.internal", "private-prd-body", "original",
	} {
		if strings.Contains(text, forbidden) {
			t.Errorf("公开 Session 视图泄露 %q: %s", forbidden, text)
		}
	}
	for _, entry := range view.EnvSnapshot {
		if entry.Key == "TOKEN" && !entry.IsSensitive {
			t.Error("敏感标记未保留")
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["env_snapshot"]; !ok {
		t.Fatal("公开响应缺少安全 env_snapshot")
	}
}

func TestAgentSessionLegacyReadOnly(t *testing.T) {
	svc, _, agent := newAgentSessionFixture(t)
	real := createAgentSessionForTest(t, svc, agent.ID, nil, "request-real-001")
	now := time.Now()
	generation := store.AIGenerationSession{
		ID: store.NewID(), ProjectID: agent.ProjectID, CreatedBy: 1, PRDSource: "text", PRDContent: "old prd",
		Status: GenStatusCasesReview, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-time.Hour),
	}
	analysis := store.CodeAnalysis{
		ID: store.NewID(), ProjectID: agent.ProjectID, CreatedBy: 1, Status: AnalysisStatusDone,
		CreatedAt: now.Add(-90 * time.Minute), UpdatedAt: now.Add(-30 * time.Minute),
	}
	if err := svc.db.Create(&generation).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Create(&analysis).Error; err != nil {
		t.Fatal(err)
	}
	var beforeGeneration store.AIGenerationSession
	var beforeAnalysis store.CodeAnalysis
	if err := svc.db.First(&beforeGeneration, generation.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.First(&beforeAnalysis, analysis.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.Project{}).Where("id = ?", agent.ProjectID).Update("case_designer_enabled", false).Error; err != nil {
		t.Fatal(err)
	}

	onlyAgent, err := svc.List(agentAdminIdentity(), agent.ProjectID, false)
	if err != nil || len(onlyAgent) != 1 || onlyAgent[0].ID != real.ID {
		t.Fatalf("includeLegacy=false 异常: items=%+v err=%v", onlyAgent, err)
	}
	items, err := svc.List(agentAdminIdentity(), agent.ProjectID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("联合列表数量=%d, want 3: %+v", len(items), items)
	}
	seen := map[string]AgentSessionView{}
	for _, item := range items {
		if item.Source == "agent" {
			continue
		}
		seen[item.LegacyKind] = item
		if item.Source != "legacy" || !item.ReadOnly || item.LegacyID == nil || item.ID != *item.LegacyID ||
			item.ActiveRunID != nil || item.LastRunID != nil || item.LastSeq != 0 {
			t.Errorf("Legacy 只读映射异常: %+v", item)
		}
	}
	if item := seen["generation"]; item.LegacyID == nil || *item.LegacyID != generation.ID || item.Status != "waiting_approval" {
		t.Errorf("generation 原 ID/状态未保留: %+v", item)
	}
	if item := seen["code_analysis"]; item.LegacyID == nil || *item.LegacyID != analysis.ID || item.Status != "completed" {
		t.Errorf("code_analysis 原 ID/状态未保留: %+v", item)
	}
	if _, err := svc.Get(agentAdminIdentity(), generation.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get 不应把 Legacy ID 映射为 Agent Session: %v", err)
	}
	var gotGeneration store.AIGenerationSession
	var gotAnalysis store.CodeAnalysis
	if err := svc.db.First(&gotGeneration, generation.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.First(&gotAnalysis, analysis.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotGeneration, beforeGeneration) || !reflect.DeepEqual(gotAnalysis, beforeAnalysis) {
		t.Fatal("只读列表修改或回填了 V1 行")
	}
	var sessionCount, eventCount int64
	if err := svc.db.Model(&store.AgentSession{}).Count(&sessionCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.AgentEvent{}).Count(&eventCount).Error; err != nil {
		t.Fatal(err)
	}
	if sessionCount != 1 || eventCount != 0 {
		t.Fatalf("Legacy 列表写入了 Session/Event: sessions=%d events=%d", sessionCount, eventCount)
	}
}

func TestAgentSessionDisabledModel(t *testing.T) {
	svc, _, agent := newAgentSessionFixture(t)
	created := createAgentSessionForTest(t, svc, agent.ID, nil, "request-live-001")
	v1 := readAgentVersion(t, svc.db, agent.ID, 1)
	if err := svc.db.Model(&store.AIModel{}).Where("id = ?", v1.ModelID).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(agentAdminIdentity(), created.ID)
	if err != nil || got.ID != created.ID {
		t.Fatalf("模型停用不应使既有 Session 失效: view=%+v err=%v", got, err)
	}
	_, err = svc.Create(agentAdminIdentity(), CreateAgentSessionInput{
		AgentID: agent.ID, ClientRequestID: "request-live-002", PRDSource: "none",
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("模型停用应阻止新 Session: %v", err)
	}
}

func TestAgentSessionDesignRefVisionGate(t *testing.T) {
	svc, agentSvc, agent := newAgentSessionFixture(t)
	v1 := readAgentVersion(t, svc.db, agent.ID, 1)
	if err := svc.db.Model(&store.AIModel{}).Where("id = ?", v1.ModelID).Update("vision_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := agentSvc.PublishVersion(agentAdminIdentity(), agent.ID, validAgentVersionInput(v1.ModelID)); err != nil {
		t.Fatal(err)
	}
	// registry 当前值重新打开也不能覆盖已发布 v2 的 vision_enabled=false 快照。
	if err := svc.db.Model(&store.AIModel{}).Where("id = ?", v1.ModelID).Update("vision_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	_, err := svc.Create(agentAdminIdentity(), CreateAgentSessionInput{
		AgentID: agent.ID, ClientRequestID: "request-vision-1", PRDSource: "none", DesignRef: "figma-ref",
	})
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("DesignRef 未按钉版视觉能力拒绝: %v", err)
	}
}

func TestAgentSessionInputValidationAndAuthorization(t *testing.T) {
	svc, _, agent := newAgentSessionFixture(t)
	valid := CreateAgentSessionInput{AgentID: agent.ID, ClientRequestID: "request-valid-1", PRDSource: "none"}
	if _, err := svc.Create(nil, valid); !errors.Is(err, ErrForbidden) {
		t.Fatalf("nil actor err=%v, want ErrForbidden", err)
	}
	if _, err := svc.Create(&Identity{UserID: 1, Source: SourceAPI, Scopes: []string{"cases:read"}}, valid); !errors.Is(err, ErrForbidden) {
		t.Fatalf("缺少 cases:write err=%v, want ErrForbidden", err)
	}
	tests := []struct {
		name   string
		mutate func(*CreateAgentSessionInput)
	}{
		{"请求键过短", func(in *CreateAgentSessionInput) { in.ClientRequestID = "short" }},
		{"PRD 来源非法", func(in *CreateAgentSessionInput) { in.PRDSource = "file" }},
		{"文本 PRD 为空", func(in *CreateAgentSessionInput) { in.PRDSource = "text" }},
		{"URL PRD 缺引用", func(in *CreateAgentSessionInput) { in.PRDSource = "url" }},
		{"飞书 PRD 缺引用", func(in *CreateAgentSessionInput) { in.PRDSource = "feishu" }},
		{"DesignRef 过长", func(in *CreateAgentSessionInput) { in.DesignRef = strings.Repeat("设", 2049) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := valid
			tt.mutate(&in)
			if _, err := svc.Create(agentAdminIdentity(), in); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v, want ErrInvalidArgument", err)
			}
		})
	}
	created, err := svc.Create(agentAdminIdentity(), valid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(nil, created.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("nil Get actor err=%v", err)
	}
	if _, err := svc.List(nil, agent.ProjectID, true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("nil List actor err=%v", err)
	}
	readDenied := &Identity{UserID: 1, Source: SourceAPI, Scopes: []string{"cases:write"}}
	if _, err := svc.Get(readDenied, created.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("Get 缺少 cases:read err=%v", err)
	}
	if _, err := svc.List(readDenied, agent.ProjectID, true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("List 缺少 cases:read err=%v", err)
	}
}
