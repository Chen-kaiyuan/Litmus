package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestEvaluationPreviewSourcesAndNoWrites(t *testing.T) {
	agents, _, _ := newAgentServiceFixture(t)
	svc := NewEvaluationService(agents.db)
	preview, err := svc.Preview(agentAdminIdentity(), EvalPreviewInput{Source: "free_text", Text: "login works\nlogin works\n\nreject invalid password"})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Items) != 2 || preview.Analysis.Duplicates != 1 || preview.Analysis.BoundaryCases != 0 {
		t.Fatalf("preview=%+v analysis=%+v", preview.Items, preview.Analysis)
	}
	var count int64
	if err := agents.db.Model(&store.EvalSet{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("preview must not write: count=%d err=%v", count, err)
	}
	csvPreview, err := svc.Preview(agentAdminIdentity(), EvalPreviewInput{Source: "file", FileName: "cases.csv", Data: []byte("query,expected,tags\nlogin,ok,functional\nempty token,reject,boundary\n")})
	if err != nil || len(csvPreview.Items) != 2 || csvPreview.Items[0].Expected != "ok" {
		t.Fatalf("csv preview=%+v err=%v", csvPreview, err)
	}
	generated, err := svc.Preview(agentAdminIdentity(), EvalPreviewInput{Source: "requirement", Requirement: "Users log in and reset passwords", MaxItems: 4})
	if err != nil || len(generated.Items) != 4 || generated.Analysis.Coverage["functional"] != 1 {
		t.Fatalf("generated=%+v err=%v", generated, err)
	}
	if _, err := svc.Preview(agentAdminIdentity(), EvalPreviewInput{Source: "requirement", Requirement: "x", MaxItems: 51}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("max items err=%v", err)
	}
	duplicatePreview, err := svc.Preview(agentAdminIdentity(), EvalPreviewInput{Source: "free_text", Text: "same\nsame"})
	if err != nil || duplicatePreview.Analysis.Duplicates != 1 {
		t.Fatalf("duplicate preview=%+v err=%v", duplicatePreview, err)
	}
}

func TestEvaluationSetVersionsAreImmutable(t *testing.T) {
	agents, project, _ := newAgentServiceFixture(t)
	svc := NewEvaluationService(agents.db)
	created, err := svc.CreateSet(agentAdminIdentity(), CreateEvalSetInput{ProjectID: project.ID, Name: "release", Source: "free_text", Items: []EvalItemInput{{Query: "q1", Expected: "a1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(created.Rubric.Dimensions) != 4 || created.Rubric.Dimensions[0].Weight != 35 {
		t.Fatalf("rubric=%+v", created.Rubric)
	}
	v1, err := svc.PublishSetVersion(agentAdminIdentity(), created.Set.ID)
	if err != nil || v1.Version != 1 {
		t.Fatalf("v1=%+v err=%v", v1, err)
	}
	query := "q2"
	if _, err := svc.UpdateSet(agentAdminIdentity(), created.Set.ID, UpdateEvalSetInput{Items: &[]EvalItemInput{{Query: query}}}); err != nil {
		t.Fatal(err)
	}
	v2, err := svc.PublishSetVersion(agentAdminIdentity(), created.Set.ID)
	if err != nil || v2.Version != 2 {
		t.Fatalf("v2=%+v err=%v", v2, err)
	}
	var oldItems []store.EvalItem
	if err := agents.db.Where("eval_set_id = ? AND version = 1", created.Set.ID).Find(&oldItems).Error; err != nil {
		t.Fatal(err)
	}
	if len(oldItems) != 1 || oldItems[0].Query != "q1" {
		t.Fatalf("v1 mutated: %+v", oldItems)
	}
	if _, err := svc.CreateSet(agentAdminIdentity(), CreateEvalSetInput{ProjectID: project.ID, Name: "duplicate", Source: "free_text", Items: []EvalItemInput{{Query: "same"}, {Query: "same"}}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate err=%v", err)
	}
}

// Evaluation judge test doubles implement the real provider interface.
type evaluationJudgeFake struct {
	response string
	messages []ai.Message
}

func (f *evaluationJudgeFake) ChatCompletion(_ context.Context, messages []ai.Message) (string, error) {
	f.messages = messages
	return f.response, nil
}

func TestEvaluationRunRubricEvidenceAndSystemErrors(t *testing.T) {
	agents, project, model := newAgentServiceFixture(t)
	agent, err := agents.CreateAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Kind: "code_reviewer", Name: "reviewer", Version: validAgentVersionInput(model.ID)})
	if err != nil {
		t.Fatal(err)
	}
	agentVersion, err := agents.GetAgentVersion(agentAdminIdentity(), agent.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	judgeModel := store.AIModel{ModelID: "claude-opus-4-8", DisplayName: "Independent Judge", APIFormat: "openai-chat", BaseURL: "https://judge.invalid", Enabled: true}
	if err := agents.db.Create(&judgeModel).Error; err != nil {
		t.Fatal(err)
	}
	output := "implemented login with tests and context"
	session := store.AgentSession{ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: agentVersion.ID, Status: "idle", InputJSON: `{"input":"login"}`, CreatedBy: agent.CreatedBy}
	if err := agents.db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	run := store.AgentRun{SessionID: session.ID, Attempt: 1, Status: "succeeded", InputJSON: `{"input":"login"}`, PrincipalJSON: `{}`, ModelRuntimeSnapshot: `{}`, ClientRequestID: "eval-run-1", CreatedBy: agent.CreatedBy}
	if err := agents.db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	if err := agents.db.Create(&store.AgentEvent{SessionID: session.ID, Seq: 1, RunID: &run.ID, Type: "assistant.message", PayloadJSON: string(mustJSON(map[string]any{"content": output}))}).Error; err != nil {
		t.Fatal(err)
	}
	judge := &evaluationJudgeFake{response: `{"dimensions":{"functional_completion":{"score":100,"reason":"done","evidence":["implemented login"]},"software_engineering":{"score":80,"reason":"sound","evidence":["with tests"]},"test_design":{"score":60,"reason":"more edge cases","evidence":["with tests"]},"context_understanding":{"score":40,"reason":"missed context","evidence":["and context"]}},"reason":"weighted result"}`}
	svc := NewEvaluationService(agents.db, func(id int64) (ai.Provider, string, error) {
		if id != judgeModel.ID {
			return nil, "", ErrNotFound
		}
		return judge, judgeModel.ModelID, nil
	})
	set, err := svc.CreateSet(agentAdminIdentity(), CreateEvalSetInput{ProjectID: project.ID, Name: "rubric", Source: "run_records", Items: []EvalItemInput{
		{Query: "passed", SourceType: "run_records", SourceRunID: &run.ID, SourceSessionID: &session.ID},
		{Query: "missing output"},
	}, Rubric: EvalRubric{Assertions: []EvalAssertion{{Name: "login-code", Type: "code", Expression: `output matches "login" && len(output) > 10`}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishSetVersion(agentAdminIdentity(), set.Set.ID); err != nil {
		t.Fatal(err)
	}
	var items []store.EvalItem
	if err := agents.db.Where("eval_set_id = ? AND version = 1", set.Set.ID).Order("ordinal").Find(&items).Error; err != nil {
		t.Fatal(err)
	}
	next := agent.ID
	view, err := svc.RunEvaluation(context.Background(), agentAdminIdentity(), set.Set.ID, RunEvaluationInput{AgentID: agent.ID, AgentVersion: 1, Bindings: map[int64]int64{items[0].ID: run.ID}, NextAgentID: &next})
	if err != nil {
		t.Fatal(err)
	}
	if view.Run.JudgeModelID != judgeModel.ID || view.Run.ScoredCount != 1 || view.Run.SystemErrorCount != 1 || view.Run.Score == nil || *view.Run.Score != 76 || view.Run.NextAgentUnlocked {
		t.Fatalf("run=%+v results=%+v", view.Run, view.Results)
	}
	if len(view.Results) != 2 || view.Results[0].Result.Score == nil || *view.Results[0].Result.Score != 76 || view.Results[1].Result.Score != nil || view.Results[1].Result.Passed != nil {
		t.Fatalf("results=%+v", view.Results)
	}
	var dimensions []EvalDimensionResult
	if err := json.Unmarshal([]byte(view.Results[0].Result.DimensionsJSON), &dimensions); err != nil {
		t.Fatal(err)
	}
	if len(dimensions) != 4 || dimensions[0].Weight != 35 || dimensions[0].Evidence[0].Start != 0 || dimensions[0].Evidence[0].End != len("implemented login") {
		t.Fatalf("dimensions=%+v", dimensions)
	}
	if !strings.Contains(view.Results[0].Result.RevisionFeedback, "test_design") || !strings.Contains(view.Results[0].Result.RevisionFeedback, "context_understanding") {
		t.Fatalf("feedback=%s", view.Results[0].Result.RevisionFeedback)
	}
	if len(judge.messages) == 0 || !strings.Contains(judge.messages[len(judge.messages)-1].Content, output) {
		t.Fatal("judge did not receive actual output")
	}
	if _, err := svc.RunEvaluation(context.Background(), agentAdminIdentity(), set.Set.ID, RunEvaluationInput{AgentID: agent.ID, AgentVersion: 1, JudgeModelID: model.ID, Bindings: map[int64]int64{items[0].ID: run.ID}}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("self judge err=%v", err)
	}
}

func TestEvaluationRunImportFiltersAndDeterministicSampling(t *testing.T) {
	agents, project, model := newAgentServiceFixture(t)
	svc := NewEvaluationService(agents.db)
	agent := store.Agent{ProjectID: project.ID, Name: "runner", Kind: "code_reviewer", LatestVersion: 1, Enabled: true, CreatedBy: agentAdminIdentity().UserID}
	if err := agents.db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	version := store.AgentVersion{AgentID: agent.ID, Version: 1, ModelID: model.ID, CreatedBy: agentAdminIdentity().UserID}
	if err := agents.db.Create(&version).Error; err != nil {
		t.Fatal(err)
	}
	session := store.AgentSession{ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: version.ID, CreatedBy: agentAdminIdentity().UserID}
	if err := agents.db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	for i, output := range []string{"alpha output", "beta output"} {
		run := store.AgentRun{SessionID: session.ID, Attempt: i + 1, Status: "succeeded", InputJSON: fmt.Sprintf(`{"task":"%s"}`, output), ClientRequestID: fmt.Sprintf("run-%d", i), CreatedBy: agentAdminIdentity().UserID}
		if err := agents.db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		event := store.AgentEvent{SessionID: session.ID, RunID: &run.ID, Seq: int64(i + 1), Type: "assistant.message", PayloadJSON: fmt.Sprintf(`{"content":%q}`, output)}
		if err := agents.db.Create(&event).Error; err != nil {
			t.Fatal(err)
		}
	}
	filtered, err := svc.ListRunCandidates(agentAdminIdentity(), EvalRunFilter{ProjectID: project.ID, AgentID: &agent.ID, Task: "alpha", Result: "succeeded"})
	if err != nil || len(filtered) != 1 || filtered[0].Output != "alpha output" {
		t.Fatalf("filtered=%+v err=%v", filtered, err)
	}
	sampleFilter := EvalRunFilter{ProjectID: project.ID, SampleRate: 0.5, SampleSeed: "fixed"}
	first, err := svc.ListRunCandidates(agentAdminIdentity(), sampleFilter)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.ListRunCandidates(agentAdminIdentity(), sampleFilter)
	if err != nil || len(first) != len(second) {
		t.Fatalf("sampling not deterministic: %d/%d err=%v", len(first), len(second), err)
	}
	for i := range first {
		if first[i].Run.ID != second[i].Run.ID {
			t.Fatalf("sampling order changed: %+v / %+v", first, second)
		}
	}
	imported, err := svc.ImportRuns(agentAdminIdentity(), CreateEvalSetInput{ProjectID: project.ID, Name: "real runs"}, EvalRunFilter{ProjectID: project.ID, AgentID: &agent.ID, Task: "alpha", Result: "succeeded"})
	if err != nil || len(imported.Items) != 1 || imported.Items[0].SourceRunID == nil || imported.Items[0].SourceType != "run_records" {
		t.Fatalf("imported=%+v err=%v", imported, err)
	}
}

func TestEvaluationImportCasesUsesContractSource(t *testing.T) {
	agents, project, _ := newAgentServiceFixture(t)
	svc := NewEvaluationService(agents.db)
	module := store.Module{ProjectID: project.ID, Name: "Auth", Path: "Auth", CreatedBy: agentAdminIdentity().UserID}
	if err := agents.db.Create(&module).Error; err != nil {
		t.Fatal(err)
	}
	testCase := store.TestCase{ProjectID: project.ID, ModuleID: module.ID, CaseNo: "C-1", Title: "Login", Priority: "P1", CreatedBy: agentAdminIdentity().UserID}
	if err := agents.db.Create(&testCase).Error; err != nil {
		t.Fatal(err)
	}
	created, err := svc.ImportCases(agentAdminIdentity(), CreateEvalSetInput{ProjectID: project.ID, Name: "case source"}, []int64{testCase.ID})
	if err != nil {
		t.Fatal(err)
	}
	if created.Set.Source != "test_cases" {
		t.Fatalf("source=%q, want test_cases", created.Set.Source)
	}
}

func TestEvaluationRejectsMismatchedRunBindings(t *testing.T) {
	agents, project, model := newAgentServiceFixture(t)
	actor := agentAdminIdentity()
	subject := store.Agent{ProjectID: project.ID, Name: "subject", Kind: "code_reviewer", LatestVersion: 2, Enabled: true, CreatedBy: actor.UserID}
	other := store.Agent{ProjectID: project.ID, Name: "other", Kind: "code_reviewer", LatestVersion: 1, Enabled: true, CreatedBy: actor.UserID}
	if err := agents.db.Create(&subject).Error; err != nil {
		t.Fatal(err)
	}
	if err := agents.db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	subjectV1 := store.AgentVersion{AgentID: subject.ID, Version: 1, ModelID: model.ID, CreatedBy: actor.UserID}
	subjectV2 := store.AgentVersion{AgentID: subject.ID, Version: 2, ModelID: model.ID, CreatedBy: actor.UserID}
	otherV1 := store.AgentVersion{AgentID: other.ID, Version: 1, ModelID: model.ID, CreatedBy: actor.UserID}
	for _, version := range []*store.AgentVersion{&subjectV1, &subjectV2, &otherV1} {
		if err := agents.db.Create(&version).Error; err != nil {
			t.Fatal(err)
		}
	}
	judgeModel := store.AIModel{ModelID: "claude-opus-4-8", DisplayName: "Judge", Enabled: true}
	if err := agents.db.Create(&judgeModel).Error; err != nil {
		t.Fatal(err)
	}
	svc := NewEvaluationService(agents.db, func(int64) (ai.Provider, string, error) {
		return &evaluationJudgeFake{}, judgeModel.ModelID, nil
	})
	set, err := svc.CreateSet(actor, CreateEvalSetInput{ProjectID: project.ID, Name: "binding validation", Source: "free_text", Items: []EvalItemInput{{Query: "q"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishSetVersion(actor, set.Set.ID); err != nil {
		t.Fatal(err)
	}
	items, err := svc.sortedItems(set.Set.ID, 1)
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	newRun := func(name string, agent store.Agent, version store.AgentVersion, status string) store.AgentRun {
		session := store.AgentSession{ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: version.ID, ClientRequestID: name + "-session", CreatedBy: actor.UserID}
		if err := agents.db.Create(&session).Error; err != nil {
			t.Fatal(err)
		}
		run := store.AgentRun{SessionID: session.ID, Attempt: 1, Status: status, ClientRequestID: name, CreatedBy: actor.UserID}
		if err := agents.db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		return run
	}
	cases := []struct {
		name string
		run  store.AgentRun
	}{
		{name: "cross agent", run: newRun("cross-agent", other, otherV1, "succeeded")},
		{name: "cross version", run: newRun("cross-version", subject, subjectV2, "succeeded")},
		{name: "unfinished run", run: newRun("unfinished", subject, subjectV1, "failed")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.RunEvaluation(context.Background(), actor, set.Set.ID, RunEvaluationInput{AgentID: subject.ID, AgentVersion: 1, JudgeModelID: judgeModel.ID, Bindings: map[int64]int64{items[0].ID: tc.run.ID}})
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("binding must be rejected before scoring: err=%v", err)
			}
			var count int64
			if err := agents.db.Model(&store.EvalRun{}).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Fatalf("invalid binding persisted %d evaluation runs", count)
			}
		})
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("json: %v", err))
	}
	return b
}

func evalID(id int64) string { return strconv.FormatInt(id, 10) }
