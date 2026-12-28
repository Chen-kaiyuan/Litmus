package service

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func newWatchPlanFixture(t *testing.T) (*AgentService, *store.Agent, *store.TestEnv, *store.Project) {
	t.Helper()
	agents, project, candidate := newAgentServiceFixture(t)
	agent, err := agents.CreateAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Kind: "case_designer", Name: "watch-agent", Version: validAgentVersionInput(candidate.ID)})
	if err != nil {
		t.Fatal(err)
	}
	env := &store.TestEnv{ID: store.NewID(), ProjectID: project.ID, Name: "nightly", EnvType: "local", Status: "idle", CreatedBy: project.CreatedBy}
	if err := agents.db.Create(env).Error; err != nil {
		t.Fatal(err)
	}
	return agents, agent, env, project
}

func TestWatchPlanValidationQueueAndRealSessions(t *testing.T) {
	agents, agent, env, project := newWatchPlanFixture(t)
	svc := NewWatchPlanService(agents.db)
	actor := agentAdminIdentity()
	actor.SessionID = "watch-test-session"
	if _, err := svc.Create(actor, WatchPlanInput{ProjectID: project.ID, AgentID: agent.ID, TestEnvID: env.ID, Name: "too-fast", TriggerType: "cron", ScheduleType: "cron", CronExpression: "* * * * *", Timezone: "UTC"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("cron minimum interval err=%v", err)
	}
	plan, err := svc.Create(actor, WatchPlanInput{ProjectID: project.ID, AgentID: agent.ID, TestEnvID: env.ID, Name: "nightly", TriggerType: "cron", ScheduleType: "cron", CronExpression: "*/5 * * * *", Timezone: "UTC"})
	if err != nil || plan.NextRunAt == nil {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	first, err := svc.Trigger(actor, plan.ID, WatchTriggerInput{TriggerType: "manual", EventKey: "commit-1", Input: json.RawMessage(`{"commit":"1"}`)})
	if err != nil || first.Status != "running" || first.AgentSessionID == nil || first.AgentRunID == nil {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	duplicate, err := svc.Trigger(actor, plan.ID, WatchTriggerInput{TriggerType: "manual", EventKey: "commit-1"})
	if err != nil || duplicate.ID != first.ID {
		t.Fatalf("idempotency=%+v err=%v", duplicate, err)
	}
	second, err := svc.Trigger(actor, plan.ID, WatchTriggerInput{TriggerType: "webhook", EventKey: "commit-2"})
	if err != nil || second.Status != "queued" || second.AgentSessionID != nil {
		t.Fatalf("second=%+v err=%v", second, err)
	}
	completed, err := svc.Complete(actor, first.ID, WatchCompleteInput{Success: true, Evidence: json.RawMessage(`{"result":"passed"}`)})
	if err != nil || completed.Status != "succeeded" {
		t.Fatalf("completed=%+v err=%v", completed, err)
	}
	second, err = svc.GetRun(actor, second.ID)
	if err != nil || second.Status != "running" || second.AgentSessionID == nil || *second.AgentSessionID == *first.AgentSessionID {
		t.Fatalf("promoted=%+v err=%v", second, err)
	}
	if err := svc.SetEnabled(actor, plan.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Trigger(actor, plan.ID, WatchTriggerInput{TriggerType: "cron", EventKey: "disabled"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("disabled trigger err=%v", err)
	}
}

func TestWatchPlanWorkerLabelsAndQualityRollback(t *testing.T) {
	agents, agent, env, project := newWatchPlanFixture(t)
	svc := NewWatchPlanService(agents.db)
	actor := agentAdminIdentity()
	actor.SessionID = "watch-test-session"
	plan, err := svc.Create(actor, WatchPlanInput{ProjectID: project.ID, AgentID: agent.ID, TestEnvID: env.ID, Name: "quality", TriggerType: "webhook", ScheduleType: "fixed", WindowStart: "2026-01-01T00:00:00Z", WindowEnd: "2027-01-01T00:00:00Z", Timezone: "UTC", QualityGate: true, WorkerLabels: []string{"macos"}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.Trigger(actor, plan.ID, WatchTriggerInput{TriggerType: "webhook", EventKey: "quality-1"})
	if err != nil || run.Status != "queued" || run.AgentSessionID != nil {
		t.Fatalf("waiting worker=%+v err=%v", run, err)
	}
	workers := NewWorkerService(agents.db)
	worker, err := workers.CreateWorker(actor, CreateWorkerInput{ProjectID: project.ID, Name: "night-worker", Labels: []string{"macos"}, AgentIDs: []int64{agent.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workers.RegisterWorker(worker.RegistrationToken, WorkerRegistrationInput{Hostname: "worker"}); err != nil {
		t.Fatal(err)
	}
	if err := agents.db.Create(&store.Session{ID: actor.SessionID, UserID: actor.UserID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := workers.HeartbeatWorker(worker.RegistrationToken, WorkerHeartbeatInput{Status: "idle", Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	run, _ = svc.GetRun(actor, run.ID)
	if run.Status != "precheck" || run.WorkerID == nil || *run.WorkerID != worker.ID {
		t.Fatalf("assigned=%+v", run)
	}
	for _, phase := range []string{"precheck", "fix", "retest"} {
		run, err = svc.Advance(actor, run.ID, WatchAdvanceInput{Phase: phase, Success: true, Evidence: json.RawMessage(`{"phase":"` + phase + `","ok":true}`)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if run.Status != "publishing" {
		t.Fatalf("status=%s", run.Status)
	}
	v1, err := agents.GetAgentVersion(actor, agent.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := agents.PublishVersion(actor, agent.ID, agentVersionInputFromSnapshot(v1))
	if err != nil {
		t.Fatal(err)
	}
	run, err = svc.Advance(actor, run.ID, WatchAdvanceInput{Phase: "publish", Success: false, CandidateVersion: candidate.Version, ErrorMessage: "regression", Evidence: json.RawMessage(`{"regression":"test failed"}`)})
	if err != nil || run.Status != "rolled_back" {
		t.Fatalf("rollback=%+v err=%v", run, err)
	}
	current, err := agents.GetAgent(actor, agent.ID)
	if err != nil || current.LatestVersion != 3 {
		t.Fatalf("latest=%+v err=%v", current, err)
	}
	rollback, err := agents.GetAgentVersion(actor, agent.ID, 3)
	if err != nil || rollback.ConfigSnapshot == "" {
		t.Fatalf("rollback version=%+v err=%v", rollback, err)
	}
	if len(run.Evidence) == 0 {
		t.Fatal("failure evidence must be retained")
	}
}

func TestWatchPlanDispatchDueUsesPersistedIdentity(t *testing.T) {
	agents, agent, env, project := newWatchPlanFixture(t)
	svc := NewWatchPlanService(agents.db)
	actor := agentAdminIdentity()
	actor.SessionID = "watch-due-session"
	if err := agents.db.Create(&store.Session{ID: actor.SessionID, UserID: actor.UserID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	plan, err := svc.Create(actor, WatchPlanInput{ProjectID: project.ID, AgentID: agent.ID, TestEnvID: env.ID, Name: "due", TriggerType: "cron", ScheduleType: "cron", CronExpression: "*/5 * * * *", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if err := agents.db.Model(&store.WatchPlan{}).Where("id = ?", plan.ID).Update("next_run_at", now.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	ids, err := svc.DispatchDue(now)
	if err != nil || len(ids) != 1 {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
	run, err := svc.GetRun(actor, ids[0])
	if err != nil || run.Status != "running" || run.AgentRunID == nil {
		t.Fatalf("run=%+v err=%v", run, err)
	}
	updated, err := svc.Get(actor, project.ID, plan.ID)
	if err != nil || updated.NextRunAt == nil || !updated.NextRunAt.After(now) {
		t.Fatalf("next=%v err=%v", updated.NextRunAt, err)
	}
}
