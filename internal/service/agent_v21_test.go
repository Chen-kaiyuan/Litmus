package service

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestAgentV21ImmutableAggregateSnapshotAndRollback(t *testing.T) {
	svc, project, model := newAgentServiceFixture(t)
	skillID := store.NewID()
	skill := store.Skill{ID: skillID, ProjectID: project.ID, Name: "评审清单", CurrentVersion: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := svc.db.Create(&skill).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Create(&store.SkillVersion{ID: store.NewID(), SkillID: skillID, Version: 1, ContentMD: "v1", CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}

	input := validAgentVersionInput(model.ID)
	input.Note = "initial review configuration"
	input.SkillIDs = []int64{skillID}
	input.ContextTokens = 96000
	input.RAG = AgentRAGConfig{Enabled: true, KnowledgeGroupIDs: []int64{11, 12}, TopK: 6}
	input.MCP = []AgentMCPConfig{{Name: "figma-mcp", Endpoint: "https://mcp.example.test", SecretRef: "vault/figma"}}
	agent, err := svc.CreateAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Kind: "code_reviewer", Name: "Reviewer", Description: "reviews changes", Version: input})
	if err != nil {
		t.Fatalf("create aggregate v1: %v", err)
	}
	if !agent.Enabled || agent.Kind != "code_reviewer" {
		t.Fatalf("agent defaults = %+v", agent)
	}
	v1, err := svc.GetAgentVersion(agentAdminIdentity(), agent.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if v1.Note != input.Note || v1.ConfigSnapshot == "" || !strings.Contains(v1.SkillSnapshot, strconv.FormatInt(skillID, 10)) || !strings.Contains(v1.SkillSnapshot, `"version":1`) {
		t.Fatalf("incomplete v1 snapshot: %+v", v1)
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(v1.ConfigSnapshot), &config); err != nil {
		t.Fatal(err)
	}
	if config["context_tokens"] != float64(96000) || config["system_prompt"] != input.SystemPrompt {
		t.Fatalf("config = %#v", config)
	}
	if strings.Contains(v1.ConfigSnapshot, "secret-value") {
		t.Fatal("secret material in config snapshot")
	}
	var mounts []store.AgentSkillMount
	if err := svc.db.Where("agent_id = ?", agent.ID).Find(&mounts).Error; err != nil {
		t.Fatal(err)
	}
	if len(mounts) != 1 || mounts[0].SkillID != skillID {
		t.Fatalf("mounts = %+v", mounts)
	}

	if err := svc.db.Model(&store.Skill{}).Where("id = ?", skillID).Update("current_version", 2).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Create(&store.SkillVersion{ID: store.NewID(), SkillID: skillID, Version: 2, ContentMD: "v2", CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	input.Note = "second"
	input.SystemPrompt = "v2 uses a different prompt and context budget"
	input.ContextTokens = 64000
	input.RAG.TopK = 3
	input.MCP = nil
	v2, err := svc.PublishVersion(agentAdminIdentity(), agent.ID, input)
	if err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	if v2.Version != 2 || !strings.Contains(v2.SkillSnapshot, `"version":2`) {
		t.Fatalf("v2 = %+v", v2)
	}
	v1Again, _ := svc.GetAgentVersion(agentAdminIdentity(), agent.ID, 1)
	if v1Again.ConfigSnapshot != v1.ConfigSnapshot || !strings.Contains(v1Again.SkillSnapshot, `"version":1`) {
		t.Fatal("v1 mutated")
	}

	v3, err := svc.RollbackAgentVersion(agentAdminIdentity(), agent.ID, 1, "restore review baseline")
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if v3.Version != 3 || v3.Note != "restore review baseline" || v3.SystemPrompt != v1.SystemPrompt || v3.ConfigSnapshot != v1.ConfigSnapshot || v3.ModelSnapshot != v1.ModelSnapshot || v3.ToolPolicies != v1.ToolPolicies || !strings.Contains(v3.SkillSnapshot, `"version":1`) {
		t.Fatalf("rollback v3 = %+v", v3)
	}
	versions, err := svc.ListAgentVersions(agentAdminIdentity(), agent.ID)
	if err != nil || len(versions) != 3 {
		t.Fatalf("versions=%d err=%v", len(versions), err)
	}
}

func TestAgentV21TrialRunAndLifecycle(t *testing.T) {
	svc, project, model := newAgentServiceFixture(t)
	input := validAgentVersionInput(model.ID)
	beforeAgents, beforeVersions := countAgentRows(t, svc)
	trial, err := svc.TrialRunAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Kind: "runner", Name: "Dry run", Version: input})
	if err != nil {
		t.Fatalf("trial: %v", err)
	}
	if trial.Agent.Name != "Dry run" || trial.Agent.LatestVersion != 1 || trial.Usage.EstimatedInputTokens <= 0 {
		t.Fatalf("trial = %+v", trial)
	}
	afterAgents, afterVersions := countAgentRows(t, svc)
	if beforeAgents != afterAgents || beforeVersions != afterVersions {
		t.Fatal("trial run persisted data")
	}

	agent, err := svc.CreateAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Kind: "runner", Name: "Runner", Version: input})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetAgentEnabled(agentAdminIdentity(), agent.ID, false); err != nil {
		t.Fatal(err)
	}
	disabled, err := svc.GetAgent(agentAdminIdentity(), agent.ID)
	if err != nil || disabled.Enabled {
		t.Fatalf("disabled=%+v err=%v", disabled, err)
	}
	clone, err := svc.CloneAgent(agentAdminIdentity(), agent.ID, "Runner Copy")
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	if clone.ID == agent.ID || clone.Name != "Runner Copy" || !clone.Enabled || clone.LatestVersion != 1 {
		t.Fatalf("clone=%+v", clone)
	}
	if err := svc.SetAgentEnabled(agentAdminIdentity(), agent.ID, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("repeat disable err=%v", err)
	}
}

func countAgentRows(t *testing.T, svc *AgentService) (int64, int64) {
	t.Helper()
	var agents, versions int64
	if err := svc.db.Model(&store.Agent{}).Count(&agents).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.AgentVersion{}).Count(&versions).Error; err != nil {
		t.Fatal(err)
	}
	return agents, versions
}
