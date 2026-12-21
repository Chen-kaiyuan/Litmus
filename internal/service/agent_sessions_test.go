package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/driver/postgres"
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
	normalizedRetry := input
	normalizedRetry.PRDRef = ""
	normalizedRetry.PRDContent = ""
	retry, err := svc.Create(agentAdminIdentity(), normalizedRetry)
	if err != nil || retry.ID != created.ID {
		t.Fatalf("规范化后相同的输入应幂等成功: view=%+v err=%v", retry, err)
	}
	retryInput := input
	retryInput.AgentID = otherAgent.ID
	if _, err := svc.Create(agentAdminIdentity(), retryInput); !errors.Is(err, ErrConflict) {
		t.Fatalf("同键不同 Agent err=%v, want ErrConflict", err)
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

func TestAgentSessionIdempotencyInputConflict(t *testing.T) {
	svc, agentSvc, agent := newAgentSessionFixture(t)
	v1 := readAgentVersion(t, svc.db, agent.ID, 1)
	otherAgent, err := agentSvc.CreateAgent(agentAdminIdentity(), AgentInput{
		ProjectID: agent.ProjectID, Name: "幂等冲突 Agent", Version: validAgentVersionInput(v1.ModelID),
	})
	if err != nil {
		t.Fatal(err)
	}
	env := createAgentSessionEnv(t, svc.db, agent.ProjectID)
	otherEnv := &store.Env{ID: store.NewID(), Name: "other-env", CreatedBy: 1}
	if err := svc.db.Create(otherEnv).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Create(&store.EnvProject{EnvID: otherEnv.ID, ProjectID: agent.ProjectID}).Error; err != nil {
		t.Fatal(err)
	}
	input := CreateAgentSessionInput{
		AgentID: agent.ID, EnvID: &env.ID, ClientRequestID: "request-conflict-1",
		PRDSource: "text", PRDRef: "original-ref", PRDContent: "original-private-prd", DesignRef: "original-design",
	}
	created, err := svc.Create(agentAdminIdentity(), input)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		mutate     func(*CreateAgentSessionInput)
		hiddenText string
	}{
		{"AgentID", func(in *CreateAgentSessionInput) { in.AgentID = otherAgent.ID }, ""},
		{"EnvID 从有到无", func(in *CreateAgentSessionInput) { in.EnvID = nil }, ""},
		{"EnvID 切换", func(in *CreateAgentSessionInput) { in.EnvID = &otherEnv.ID }, ""},
		{"PRD 正文", func(in *CreateAgentSessionInput) { in.PRDContent = "changed-private-prd" }, "changed-private-prd"},
		{"PRD 引用", func(in *CreateAgentSessionInput) { in.PRDRef = "changed-private-ref" }, "changed-private-ref"},
		{"DesignRef", func(in *CreateAgentSessionInput) { in.DesignRef = "changed-private-design" }, "changed-private-design"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changed := input
			tt.mutate(&changed)
			view, err := svc.Create(agentAdminIdentity(), changed)
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("同键不同输入 view=%+v err=%v, want ErrConflict", view, err)
			}
			if tt.hiddenText != "" && strings.Contains(err.Error(), tt.hiddenText) {
				t.Fatalf("幂等冲突错误回显了敏感输入: %v", err)
			}
		})
	}
	unchanged, err := svc.Create(agentAdminIdentity(), input)
	if err != nil || unchanged.ID != created.ID {
		t.Fatalf("完全相同输入应返回原 Session: view=%+v err=%v", unchanged, err)
	}

	// 强制跳过每次 Create 的第一次 Session 预检查，使后续 INSERT 确定性进入 OnConflict。
	skipPrecheck := false
	if err := svc.db.Callback().Query().Before("gorm:query").Register("test:force_agent_session_on_conflict", func(db *gorm.DB) {
		if db.Statement.Table == "agent_sessions" && skipPrecheck {
			skipPrecheck = false
			db.Error = gorm.ErrRecordNotFound
		}
	}); err != nil {
		t.Fatal(err)
	}
	conflictInput := input
	conflictInput.PRDContent = "on-conflict-private-prd"
	skipPrecheck = true
	if _, err := svc.Create(agentAdminIdentity(), conflictInput); !errors.Is(err, ErrConflict) {
		t.Fatalf("OnConflict 不同输入 err=%v, want ErrConflict", err)
	} else if strings.Contains(err.Error(), conflictInput.PRDContent) {
		t.Fatalf("OnConflict 错误回显敏感输入: %v", err)
	}
	skipPrecheck = true
	unchanged, err = svc.Create(agentAdminIdentity(), input)
	if err != nil || unchanged.ID != created.ID {
		t.Fatalf("OnConflict 相同输入应返回原 Session: view=%+v err=%v", unchanged, err)
	}
	var count int64
	if err := svc.db.Model(&store.AgentSession{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("冲突请求写入了额外 Session: %d", count)
	}
}

func TestAgentSessionSQLiteInvisibleConflictRemainsConflict(t *testing.T) {
	svc, _, agent := newAgentSessionFixture(t)
	input := CreateAgentSessionInput{AgentID: agent.ID, ClientRequestID: "request-sqlite-conflict", PRDSource: "none"}
	created, err := svc.Create(agentAdminIdentity(), input)
	if err != nil {
		t.Fatal(err)
	}
	queries := 0
	if err := svc.db.Callback().Query().Before("gorm:query").Register("test:sqlite_invisible_agent_session", func(db *gorm.DB) {
		if db.Statement.Table == "agent_sessions" {
			queries++
			db.Error = gorm.ErrRecordNotFound
		}
	}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(agentAdminIdentity(), input)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("SQLite 不应暴露 PG 重试信号: created=%d err=%v", created.ID, err)
	}
	if queries != 2 {
		t.Fatalf("SQLite 应保持单次事务原路径，Session 查询次数=%d, want 2", queries)
	}
}

func TestAgentSessionEnvironmentCanonicalOrderIndependentOfDatabase(t *testing.T) {
	svc, _, agent := newAgentSessionFixture(t)
	env := &store.Env{ID: store.NewID(), Name: "collation-test", CreatedBy: 1}
	if err := svc.db.Create(env).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Create(&store.EnvProject{EnvID: env.ID, ProjectID: agent.ProjectID}).Error; err != nil {
		t.Fatal(err)
	}
	keys := []string{"é", "a", "中", "A", "ä", "Z", "e", "z"}
	for _, key := range keys {
		if err := svc.db.Create(&store.EnvVar{EnvID: env.ID, Key: key, ValueCipher: "stored-" + key}).Error; err != nil {
			t.Fatal(err)
		}
	}
	// 模拟采用不同 collation 的数据库：即使 SQL 已排序，也把返回行整体反转。
	if err := svc.db.Callback().Query().After("gorm:query").Register("test:reverse_agent_session_env_vars", func(db *gorm.DB) {
		if vars, ok := db.Statement.Dest.(*[]store.EnvVar); ok {
			for left, right := 0, len(*vars)-1; left < right; left, right = left+1, right-1 {
				(*vars)[left], (*vars)[right] = (*vars)[right], (*vars)[left]
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	view, err := svc.Create(agentAdminIdentity(), CreateAgentSessionInput{
		AgentID: agent.ID, EnvID: &env.ID, ClientRequestID: "request-collation", PRDSource: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	row := readAgentSessionRow(t, svc.db, view.ID)
	var snapshot agentSessionEnvironmentSnapshot
	if err := json.Unmarshal([]byte(row.EnvironmentSnapshot), &snapshot); err != nil {
		t.Fatal(err)
	}
	want := []string{"A", "Z", "a", "e", "z", "ä", "é", "中"}
	got := make([]string, 0, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		got = append(got, entry.Key)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("canonical key 顺序依赖 DB 返回顺序:\ngot=%q\nwant=%q\nsnapshot=%s", got, want, row.EnvironmentSnapshot)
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
	wantOrder := []int64{real.ID, analysis.ID, generation.ID}
	for i, wantID := range wantOrder {
		if items[i].ID != wantID {
			t.Errorf("联合列表第 %d 项 ID=%d, want %d；完整顺序=%+v", i, items[i].ID, wantID, items)
		}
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

type agentSessionTxProbeDriver struct {
	options   []driver.TxOptions
	commits   int
	rollbacks int
}

type agentSessionTxProbeConn struct{ probe *agentSessionTxProbeDriver }

type agentSessionTxProbeTx struct{ probe *agentSessionTxProbeDriver }

func (d *agentSessionTxProbeDriver) Open(string) (driver.Conn, error) {
	return &agentSessionTxProbeConn{probe: d}, nil
}

func (c *agentSessionTxProbeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("agent session tx probe: unexpected Prepare")
}
func (c *agentSessionTxProbeConn) Close() error { return nil }
func (c *agentSessionTxProbeConn) Begin() (driver.Tx, error) {
	return &agentSessionTxProbeTx{probe: c.probe}, nil
}
func (c *agentSessionTxProbeConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.probe.options = append(c.probe.options, opts)
	return &agentSessionTxProbeTx{probe: c.probe}, nil
}
func (tx *agentSessionTxProbeTx) Commit() error {
	tx.probe.commits++
	return nil
}
func (tx *agentSessionTxProbeTx) Rollback() error {
	tx.probe.rollbacks++
	return nil
}

var agentSessionTxProbeSequence atomic.Uint64

func newAgentSessionTxProbe(t *testing.T) (*gorm.DB, *agentSessionTxProbeDriver) {
	t.Helper()
	probe := &agentSessionTxProbeDriver{}
	driverName := fmt.Sprintf("agent_session_tx_probe_%d", agentSessionTxProbeSequence.Add(1))
	sql.Register(driverName, probe)
	sqlDB, err := sql.Open(driverName, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	return db, probe
}

type agentSessionSQLStateError struct{ state string }

func (e agentSessionSQLStateError) Error() string    { return "driver transaction failure" }
func (e agentSessionSQLStateError) SQLState() string { return e.state }

func TestAgentSessionPostgresTransactionSnapshot(t *testing.T) {
	db, probe := newAgentSessionTxProbe(t)
	svc := &AgentSessionService{db: db}
	stop := errors.New("stop after BeginTx")
	if err := svc.transaction(func(*gorm.DB) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("事务探针应只验证 BeginTx 并回滚: %v", err)
	}
	if len(probe.options) != 1 || sql.IsolationLevel(probe.options[0].Isolation) != sql.LevelRepeatableRead {
		t.Fatalf("Postgres BeginTx options=%+v, want 一次 REPEATABLE READ", probe.options)
	}
	if probe.rollbacks != 1 || probe.commits != 0 {
		t.Fatalf("普通错误事务生命周期 commits=%d rollbacks=%d", probe.commits, probe.rollbacks)
	}
}

func TestAgentSessionPostgresTransactionRetriesSerialization(t *testing.T) {
	db, probe := newAgentSessionTxProbe(t)
	svc := &AgentSessionService{db: db}
	attempts := 0
	err := svc.transaction(func(tx *gorm.DB) error {
		attempts++
		if tx == nil {
			t.Fatal("重试未提供新事务")
		}
		if attempts <= 2 {
			return fmt.Errorf("读取钉版版本: %w", agentSessionSQLStateError{state: "40001"})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("前两次 40001 后应完整重试成功: %v", err)
	}
	if attempts != 3 || len(probe.options) != 3 || probe.rollbacks != 2 || probe.commits != 1 {
		t.Fatalf("40001 重试生命周期异常: attempts=%d begins=%d rollbacks=%d commits=%d", attempts, len(probe.options), probe.rollbacks, probe.commits)
	}
	for i, option := range probe.options {
		if sql.IsolationLevel(option.Isolation) != sql.LevelRepeatableRead {
			t.Errorf("第 %d 次重试未使用新 RR 快照: %+v", i+1, option)
		}
	}
}

func TestAgentSessionPostgresTransactionRetriesInvisibleConflict(t *testing.T) {
	db, probe := newAgentSessionTxProbe(t)
	svc := &AgentSessionService{db: db}
	attempts := 0
	err := svc.transaction(func(*gorm.DB) error {
		attempts++
		if attempts == 1 {
			return errAgentSessionSnapshotConflict
		}
		return nil
	})
	if err != nil {
		t.Fatalf("旧快照临时不可见冲突应在新事务成功: %v", err)
	}
	if attempts != 2 || len(probe.options) != 2 || probe.rollbacks != 1 || probe.commits != 1 {
		t.Fatalf("临时不可见冲突重试异常: attempts=%d begins=%d rollbacks=%d commits=%d", attempts, len(probe.options), probe.rollbacks, probe.commits)
	}
}

func TestAgentSessionPostgresTransactionDoesNotRetryPermanentErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"参数校验", ErrInvalidArgument},
		{"上下文取消", context.Canceled},
		{"普通唯一冲突", agentSessionSQLStateError{state: "23505"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, probe := newAgentSessionTxProbe(t)
			svc := &AgentSessionService{db: db}
			attempts := 0
			err := svc.transaction(func(*gorm.DB) error {
				attempts++
				return tt.err
			})
			if !errors.Is(err, tt.err) && err.Error() != tt.err.Error() {
				t.Fatalf("普通错误被替换: %v", err)
			}
			if attempts != 1 || len(probe.options) != 1 || probe.rollbacks != 1 || probe.commits != 0 {
				t.Fatalf("普通错误不应重试: attempts=%d begins=%d rollbacks=%d commits=%d", attempts, len(probe.options), probe.rollbacks, probe.commits)
			}
		})
	}
}

func TestAgentSessionPostgresTransactionRetryIsBounded(t *testing.T) {
	db, probe := newAgentSessionTxProbe(t)
	svc := &AgentSessionService{db: db}
	attempts := 0
	err := svc.transaction(func(*gorm.DB) error {
		attempts++
		return agentSessionSQLStateError{state: "40001"}
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("重试耗尽 err=%v, want ErrConflict", err)
	}
	if strings.Contains(err.Error(), "40001") {
		t.Fatalf("重试耗尽泄露底层错误: %v", err)
	}
	if attempts != 3 || len(probe.options) != 3 || probe.rollbacks != 3 || probe.commits != 0 {
		t.Fatalf("重试必须有界且每次回滚: attempts=%d begins=%d rollbacks=%d commits=%d", attempts, len(probe.options), probe.rollbacks, probe.commits)
	}
}
