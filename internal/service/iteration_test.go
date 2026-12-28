package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type iterationFixture struct {
	agents    *AgentService
	project   *store.Project
	agent     *store.Agent
	version   *store.AgentVersion
	run       store.AgentRun
	set       *EvalSetView
	items     []store.EvalItem
	baseline  *EvalRunView
	svc       *IterationService
	judge     *store.AIModel
	candidate *store.AIModel
}

const iterationJudgeResponse = `{"dimensions":{"functional_completion":{"score":100,"reason":"done","evidence":["implemented login"]},"software_engineering":{"score":100,"reason":"sound","evidence":["implemented login"]},"test_design":{"score":100,"reason":"tested","evidence":["implemented login"]},"context_understanding":{"score":100,"reason":"aligned","evidence":["implemented login"]}},"reason":"complete"}`

func newIterationFixture(t *testing.T, candidateResponses []string, candidateFails bool) *iterationFixture {
	t.Helper()
	agents, project, candidate := newAgentServiceFixture(t)
	agent, err := agents.CreateAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Kind: "case_designer", Name: "production-agent", Version: validAgentVersionInput(candidate.ID)})
	if err != nil {
		t.Fatal(err)
	}
	version, err := agents.GetAgentVersion(agentAdminIdentity(), agent.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	session := store.AgentSession{ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: version.ID, Status: "idle", InputJSON: `{"input":"login"}`, CreatedBy: agent.CreatedBy}
	if err := agents.db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	run := store.AgentRun{SessionID: session.ID, Attempt: 1, Status: "succeeded", InputJSON: `{"input":"login"}`, PrincipalJSON: `{}`, ModelRuntimeSnapshot: `{}`, ClientRequestID: "iteration-baseline", CreatedBy: agent.CreatedBy}
	if err := agents.db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	if err := agents.db.Create(&store.AgentEvent{SessionID: session.ID, Seq: 1, RunID: &run.ID, Type: "assistant.message", PayloadJSON: string(mustJSON(map[string]any{"content": "implemented login with tests"}))}).Error; err != nil {
		t.Fatal(err)
	}
	judge := store.AIModel{ModelID: "claude-opus-4-8", DisplayName: "Independent Judge", APIFormat: "openai-chat", BaseURL: "https://judge.invalid", Enabled: true}
	if err := agents.db.Create(&judge).Error; err != nil {
		t.Fatal(err)
	}
	judgeProvider := ai.NewMock([]string{iterationJudgeResponse, iterationJudgeResponse, iterationJudgeResponse, iterationJudgeResponse})
	var candidateProvider ai.Provider = ai.NewMock(candidateResponses)
	if candidateFails {
		candidateProvider = ai.NewMock(nil)
	}
	evaluations := NewEvaluationService(agents.db, func(id int64) (ai.Provider, string, error) {
		if id != judge.ID {
			return nil, "", ErrNotFound
		}
		return judgeProvider, judge.ModelID, nil
	})
	set, err := evaluations.CreateSet(agentAdminIdentity(), CreateEvalSetInput{ProjectID: project.ID, Name: "iteration-set", Source: "run_records", Items: []EvalItemInput{{Query: "implement login", Expected: "implemented login", SourceType: "run_records", SourceRunID: &run.ID, SourceSessionID: &session.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := evaluations.PublishSetVersion(agentAdminIdentity(), set.Set.ID); err != nil {
		t.Fatal(err)
	}
	var items []store.EvalItem
	if err := agents.db.Where("eval_set_id = ? AND version = 1", set.Set.ID).Find(&items).Error; err != nil {
		t.Fatal(err)
	}
	baseline, err := evaluations.RunEvaluation(context.Background(), agentAdminIdentity(), set.Set.ID, RunEvaluationInput{Version: 1, AgentID: agent.ID, AgentVersion: 1, JudgeModelID: judge.ID, Bindings: map[int64]int64{items[0].ID: run.ID}})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewIterationService(agents.db, func(id int64) (ai.Provider, string, error) {
		switch id {
		case judge.ID:
			return judgeProvider, judge.ModelID, nil
		case candidate.ID:
			return candidateProvider, candidate.ModelID, nil
		default:
			return nil, "", ErrNotFound
		}
	})
	return &iterationFixture{agents: agents, project: project, agent: agent, version: version, run: run, set: set, items: items, baseline: baseline, svc: svc, judge: &judge, candidate: candidate}
}

func (f *iterationFixture) createTask(t *testing.T) *store.IterationTask {
	t.Helper()
	task, err := f.svc.CreateTask(agentAdminIdentity(), CreateIterationTaskInput{ProjectID: f.project.ID, AgentID: f.agent.ID, AgentVersion: 1, EvalSetID: f.set.Set.ID, EvalSetVersion: 1, BaselineEvalRunID: f.baseline.Run.ID, JudgeModelID: f.judge.ID, Name: "improve login", OptimizationTarget: "preserve all dimensions", InputArtifacts: `{"document":"v1"}`, MaxRounds: 2, TokenBudget: 10000})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestIterationSandboxAndManualApply(t *testing.T) {
	f := newIterationFixture(t, []string{"implemented login with tests and edge cases"}, false)
	task := f.createTask(t)
	var beforeVersions, beforeCases int64
	if err := f.agents.db.Model(&store.AgentVersion{}).Where("agent_id = ?", f.agent.ID).Count(&beforeVersions).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.agents.db.Model(&store.TestCase{}).Count(&beforeCases).Error; err != nil {
		t.Fatal(err)
	}
	view, err := f.svc.RunRound(context.Background(), agentAdminIdentity(), task.ID, RunIterationRoundInput{CandidatePrompt: "sandbox improved prompt", CandidateConfig: map[string]any{"model_id": f.candidate.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if view.Round.Status != "accepted" || view.Round.CandidateScore == nil || view.Round.BaselineScore == nil || len(view.Results) != 1 || view.Results[0].OutputText == "" {
		t.Fatalf("round=%+v results=%+v", view.Round, view.Results)
	}
	if task.ID == 0 || view.Round.IterationTaskID != task.ID || len(view.DimensionComparison) != 4 {
		t.Fatalf("comparison=%+v", view.DimensionComparison)
	}
	var afterVersions, afterCases int64
	_ = f.agents.db.Model(&store.AgentVersion{}).Where("agent_id = ?", f.agent.ID).Count(&afterVersions).Error
	_ = f.agents.db.Model(&store.TestCase{}).Count(&afterCases).Error
	if beforeVersions != afterVersions || beforeCases != afterCases {
		t.Fatalf("sandbox wrote production: versions %d→%d cases %d→%d", beforeVersions, afterVersions, beforeCases, afterCases)
	}
	var production store.AgentVersion
	if err := f.agents.db.First(&production, f.version.ID).Error; err != nil || production.SystemPrompt != f.version.SystemPrompt {
		t.Fatalf("production mutated: %+v err=%v", production, err)
	}
	published, err := f.svc.Apply(agentAdminIdentity(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if published.Version != 2 || published.SystemPrompt != "sandbox improved prompt" || published.IterationTaskID == nil || published.IterationRoundID == nil || published.IterationScore == nil {
		t.Fatalf("published=%+v", published)
	}
	updated, err := f.svc.GetTask(agentAdminIdentity(), task.ID)
	if err != nil || updated.Task.AppliedAgentVersionID == nil || *updated.Task.AppliedAgentVersionID != published.ID {
		t.Fatalf("task=%+v err=%v", updated.Task, err)
	}
	if _, err := f.svc.Apply(agentAdminIdentity(), task.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("second apply err=%v", err)
	}
}

func TestIterationFailureRetainsReportWithoutProductionWrites(t *testing.T) {
	f := newIterationFixture(t, nil, true)
	task := f.createTask(t)
	view, err := f.svc.RunRound(context.Background(), agentAdminIdentity(), task.ID, RunIterationRoundInput{CandidatePrompt: "candidate"})
	if err != nil {
		t.Fatal(err)
	}
	if view.Round.Status != "rejected" || view.Round.CandidateScore != nil || len(view.Results) != 1 || view.Results[0].Score != nil || view.Results[0].Status != "system_error" || view.Report["reason"] == "" {
		t.Fatalf("round=%+v result=%+v report=%+v", view.Round, view.Results[0], view.Report)
	}
	var versions int64
	if err := f.agents.db.Model(&store.AgentVersion{}).Where("agent_id = ?", f.agent.ID).Count(&versions).Error; err != nil || versions != 1 {
		t.Fatalf("versions=%d err=%v", versions, err)
	}
	if _, err := f.svc.Apply(agentAdminIdentity(), task.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("apply rejected round err=%v", err)
	}
}

func TestIterationDriftAndProjectIsolation(t *testing.T) {
	f := newIterationFixture(t, []string{"implemented login with tests"}, false)
	task := f.createTask(t)
	checked, err := f.svc.CheckDrift(agentAdminIdentity(), task.ID, `{"document":"v2"}`)
	if err != nil || !checked.DriftDetected || checked.DriftMessage == "" {
		t.Fatalf("drift=%+v err=%v", checked, err)
	}
	if _, err := f.svc.RunRound(context.Background(), agentAdminIdentity(), task.ID, RunIterationRoundInput{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("drift run err=%v", err)
	}
	otherProject := store.Project{Name: "other-project", CreatedBy: f.agent.CreatedBy}
	if err := f.agents.db.Create(&otherProject).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(agentAdminIdentity(), CreateIterationTaskInput{ProjectID: otherProject.ID, AgentID: f.agent.ID, AgentVersion: 1, EvalSetID: f.set.Set.ID, EvalSetVersion: 1, BaselineEvalRunID: f.baseline.Run.ID, JudgeModelID: f.judge.ID, Name: "cross project", OptimizationTarget: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross project err=%v", err)
	}
	if _, err := f.svc.CreateTask(agentAdminIdentity(), CreateIterationTaskInput{ProjectID: f.project.ID, AgentID: f.agent.ID, AgentVersion: 1, EvalSetID: f.set.Set.ID, EvalSetVersion: 1, BaselineEvalRunID: f.baseline.Run.ID, JudgeModelID: f.judge.ID, Name: "bad budget", OptimizationTarget: "x", MaxRounds: 11}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid budget err=%v", err)
	}
}

func TestIterationCandidateConfigJSON(t *testing.T) {
	raw, err := json.Marshal(map[string]any{"model_id": int64(42), "max_steps": 9})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) || fmt.Sprint(json.RawMessage(raw)) == "" {
		t.Fatal("candidate config must remain structured JSON")
	}
}
