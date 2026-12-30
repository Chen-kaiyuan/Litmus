package service

import (
	"errors"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestEnvV21SupportsFiveExecutionTypes(t *testing.T) {
	s, project, _ := newAgentServiceFixture(t)
	actor := agentAdminIdentity()
	for envType, executor := range map[string]string{"ssh": "ssh", "winrm": "winrm", "browser": "playwright", "mobile": "appium", "http": "http"} {
		env, err := s.CreateEnv(actor, ExecutionEnvInput{ProjectID: project.ID, Name: "env-" + envType, EnvType: envType, Host: "localhost", Status: "maintenance"})
		if err != nil || env.ExecutorType != executor || env.Status != "maintenance" {
			t.Fatalf("CreateEnv(%s): env=%+v err=%v", envType, env, err)
		}
		usage, err := s.GetEnvUsage(actor, env.ID)
		if err != nil || !usage.CanArchive {
			t.Fatalf("GetEnvUsage(%s): usage=%+v err=%v", envType, usage, err)
		}
	}
}

func TestEnvV21CRUDArchiveUsageAndIsolation(t *testing.T) {
	s, project, model := newAgentServiceFixture(t)
	db := s.db
	actor := agentAdminIdentity()
	created, err := s.CreateEnv(actor, ExecutionEnvInput{ProjectID: project.ID, Name: "staging-ssh", EnvType: "ssh", Host: "10.0.0.8", Port: 22, Status: "ready", ExecutorType: "ssh", VaultRef: "vault/litmus/staging", Network: []string{"api.example.com"}, OnlineStatus: "online"})
	if err != nil {
		t.Fatalf("CreateEnv: %v", err)
	}
	if created.Archived || created.VaultRef == "" || len(created.Network) != 1 || created.Network[0] != "api.example.com" {
		t.Fatalf("unexpected env: %+v", created)
	}
	updated, err := s.UpdateEnv(actor, created.ID, ExecutionEnvInput{ProjectID: project.ID, Name: "staging-ssh-2", EnvType: "ssh", Host: "10.0.0.9", Port: 2222, Status: "ready", ExecutorType: "ssh", VaultRef: "vault/litmus/staging-2", Network: []string{"grid.example.com"}, OnlineStatus: "offline"})
	if err != nil || updated.Name != "staging-ssh-2" || updated.Port != 2222 || len(updated.Network) != 1 || updated.Network[0] != "grid.example.com" {
		t.Fatalf("UpdateEnv: %+v %v", updated, err)
	}
	other := agentAdminIdentity()
	other.UserID = 9
	if _, err := s.UpdateEnv(other, created.ID, ExecutionEnvInput{ProjectID: project.ID + 1, Name: "cross"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-project update = %v", err)
	}
	archived, err := s.SetEnvArchived(actor, created.ID, true)
	if err != nil || !archived.Archived {
		t.Fatalf("archive: %+v %v", archived, err)
	}
	if _, err := s.SetEnvArchived(actor, created.ID, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate archive = %v", err)
	}
	restored, err := s.SetEnvArchived(actor, created.ID, false)
	if err != nil || restored.Archived {
		t.Fatalf("restore: %+v %v", restored, err)
	}

	envID := created.ID
	agent, err := s.CreateAgent(actor, AgentInput{ProjectID: project.ID, Name: "env-user", Version: validAgentVersionInput(model.ID)})
	if err != nil {
		t.Fatal(err)
	}
	version, err := s.GetAgentVersion(actor, agent.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	session := store.AgentSession{ID: 501, AgentID: agent.ID, AgentVersionID: version.ID, ProjectID: project.ID, TestEnvID: &envID, Status: "running", SkillSnapshotJSON: "[]", CreatedBy: 1}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	usage, err := s.GetEnvUsage(actor, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(usage.AgentIDs) != 1 || usage.AgentIDs[0] != agent.ID {
		t.Fatalf("usage: %+v", usage)
	}
	list, err := s.ListEnvs(actor, project.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err := s.CreateEnv(actor, ExecutionEnvInput{ProjectID: project.ID, Name: "bad", EnvType: "ssh", Host: "secret:password@host", Port: 22, ExecutorType: "ssh"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("credential host accepted: %v", err)
	}
}
