package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestWorkerRegistrationHeartbeatControlsAndUpgrade(t *testing.T) {
	agents, project, candidate := newAgentServiceFixture(t)
	agent, err := agents.CreateAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Kind: "case_designer", Name: "worker-agent", Version: validAgentVersionInput(candidate.ID)})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewWorkerService(agents.db)
	created, err := svc.CreateWorker(agentAdminIdentity(), CreateWorkerInput{ProjectID: project.ID, Name: "worker-a", Labels: []string{"macos", "ui"}, AgentIDs: []int64{agent.ID}})
	if err != nil || created.RegistrationToken == "" {
		t.Fatalf("created=%+v err=%v", created, err)
	}
	if len(created.AgentIDs) != 1 || created.AgentIDs[0] != agent.ID {
		t.Fatalf("agent IDs=%+v", created.AgentIDs)
	}
	var raw store.Worker
	if err := agents.db.First(&raw, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if raw.RegistrationTokenHash == "" || strings.Contains(raw.RegistrationTokenHash, created.RegistrationToken) {
		t.Fatal("worker token was not hashed")
	}

	registered, err := svc.RegisterWorker(created.RegistrationToken, WorkerRegistrationInput{Hostname: "mac-mini", Version: "2.1.0", EnvironmentInfo: map[string]string{"os": "darwin", "arch": "arm64"}, Capabilities: []string{"browser", "shell"}, CallbackURL: "https://worker.example.com/callback"})
	if err != nil || registered.Status != "online" || registered.Hostname != "mac-mini" {
		t.Fatalf("registered=%+v err=%v", registered, err)
	}
	if registered.RegistrationToken != "" {
		t.Fatal("registration token returned more than once")
	}
	heartbeat, err := svc.HeartbeatWorker(created.RegistrationToken, WorkerHeartbeatInput{RunningTasks: 2, WaitingTasks: 3, Status: "executing", Version: "2.1.0"})
	if err != nil || heartbeat.RunningTasks != 2 || heartbeat.WaitingTasks != 3 || heartbeat.Status != "executing" || heartbeat.LastHeartbeatAt == nil {
		t.Fatalf("heartbeat=%+v err=%v", heartbeat, err)
	}
	available, err := svc.ListAvailableWorkers(agentAdminIdentity(), project.ID, agent.ID, []string{"ui"})
	if err != nil || len(available) != 1 {
		t.Fatalf("available=%+v err=%v", available, err)
	}
	available, err = svc.ListAvailableWorkers(agentAdminIdentity(), project.ID, agent.ID, []string{"windows"})
	if err != nil || len(available) != 0 {
		t.Fatalf("label filtering=%+v err=%v", available, err)
	}

	upgrade, err := svc.StartWorkerUpgrade(agentAdminIdentity(), created.ID, "2.2.0")
	if err != nil || upgrade.UpgradeStatus != "rolling" || upgrade.UpgradeTargetVersion != "2.2.0" {
		t.Fatalf("upgrade=%+v err=%v", upgrade, err)
	}
	upgraded, err := svc.HeartbeatWorker(created.RegistrationToken, WorkerHeartbeatInput{Status: "idle", Version: "2.2.0"})
	if err != nil || upgraded.UpgradeStatus != "completed" || upgraded.Version != "2.2.0" {
		t.Fatalf("upgraded=%+v err=%v", upgraded, err)
	}
	stopped, err := svc.SetWorkerEnabled(agentAdminIdentity(), created.ID, false)
	if err != nil || stopped.Enabled || stopped.Status != "stopped" {
		t.Fatalf("stopped=%+v err=%v", stopped, err)
	}
	if _, err := svc.HeartbeatWorker(created.RegistrationToken, WorkerHeartbeatInput{Status: "idle"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stopped heartbeat err=%v", err)
	}
	if _, err := svc.RegisterWorker("wrong-token", WorkerRegistrationInput{}); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("bad token err=%v", err)
	}

	audits, err := NewVaultService(agents.db, nil).ListAudit(agentAdminIdentity(), project.ID, SecurityAuditFilter{ResourceType: "worker", ResourceID: created.ID, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, audit := range audits {
		actions[audit.Action] = true
	}
	for _, action := range []string{"worker.created", "worker.registered", "worker.heartbeat", "worker.upgrade_started", "worker.upgrade_completed", "worker.stopped"} {
		if !actions[action] {
			t.Errorf("missing worker audit %s", action)
		}
	}
	data, _ := json.Marshal(audits)
	if strings.Contains(string(data), created.RegistrationToken) {
		t.Fatal("worker token leaked into audit")
	}
}

func TestWorkerOfflineDetection(t *testing.T) {
	agents, project, _ := newAgentServiceFixture(t)
	svc := NewWorkerService(agents.db)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	created, err := svc.CreateWorker(agentAdminIdentity(), CreateWorkerInput{ProjectID: project.ID, Name: "worker-offline"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RegisterWorker(created.RegistrationToken, WorkerRegistrationInput{Hostname: "host", Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(91 * time.Second)
	workers, err := svc.ListWorkers(agentAdminIdentity(), project.ID)
	if err != nil || len(workers) != 1 || workers[0].Status != "offline" {
		t.Fatalf("workers=%+v err=%v", workers, err)
	}
}

func TestWorkerTokenRotationInvalidatesOldToken(t *testing.T) {
	agents, project, _ := newAgentServiceFixture(t)
	svc := NewWorkerService(agents.db)
	created, err := svc.CreateWorker(agentAdminIdentity(), CreateWorkerInput{ProjectID: project.ID, Name: "worker-rotate"})
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := svc.RotateWorkerToken(agentAdminIdentity(), created.ID)
	if err != nil || rotated.RegistrationToken == "" || rotated.RegistrationToken == created.RegistrationToken {
		t.Fatalf("rotated=%+v err=%v", rotated, err)
	}
	if _, err := svc.HeartbeatWorker(created.RegistrationToken, WorkerHeartbeatInput{}); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("old token err=%v", err)
	}
	if _, err := svc.HeartbeatWorker(rotated.RegistrationToken, WorkerHeartbeatInput{}); err != nil {
		t.Fatalf("new token err=%v", err)
	}
	var raw store.Worker
	if err := agents.db.First(&raw, created.ID).Error; err != nil {
		t.Fatal(err)
	}
	if raw.RegistrationTokenHash == "" || strings.Contains(raw.RegistrationTokenHash, rotated.RegistrationToken) {
		t.Fatal("rotated token was not hashed")
	}
}
