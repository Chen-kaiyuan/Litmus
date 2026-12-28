package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"github.com/expr-lang/expr"
	"gorm.io/gorm"
)

type RunEvaluationInput struct {
	Version           int             `json:"version"`
	AgentID           int64           `json:"agent_id"`
	AgentVersion      int             `json:"agent_version"`
	JudgeModelID      int64           `json:"judge_model_id"`
	Bindings          map[int64]int64 `json:"bindings"`
	NextAgentID       *int64          `json:"next_agent_id"`
	ComparisonOfRunID *int64          `json:"comparison_of_run_id"`
	ContextPackage    json.RawMessage `json:"context_package"`
}

type EvalEvidence struct {
	SourceType string `json:"source_type"`
	RunID      int64  `json:"run_id"`
	SessionID  int64  `json:"session_id"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Quote      string `json:"quote"`
}

type EvalDimensionResult struct {
	Key      string         `json:"key"`
	Name     string         `json:"name"`
	Weight   float64        `json:"weight"`
	Score    float64        `json:"score"`
	Quantile string         `json:"quantile"`
	Reason   string         `json:"reason"`
	Evidence []EvalEvidence `json:"evidence"`
}

type EvalResultView struct {
	Result     store.EvalResult      `json:"result"`
	Dimensions []EvalDimensionResult `json:"dimensions,omitempty"`
}

type EvalRunView struct {
	Run     store.EvalRun    `json:"run"`
	Results []EvalResultView `json:"results"`
}

type judgeDimensionResponse struct {
	Score    float64  `json:"score"`
	Reason   string   `json:"reason"`
	Evidence []string `json:"evidence"`
}

type judgeEvaluationResponse struct {
	Dimensions map[string]judgeDimensionResponse `json:"dimensions"`
	Assertions map[string]bool                   `json:"assertions"`
	Reason     string                            `json:"reason"`
}

func (s *EvaluationService) RunEvaluation(ctx context.Context, actor *Identity, setID int64, in RunEvaluationInput) (*EvalRunView, error) {
	set, err := s.loadSet(setID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeProjectResource(actor, set.ProjectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	if s.judgeResolver == nil {
		return nil, fmt.Errorf("evaluation judge unavailable")
	}
	var agent store.Agent
	if err := s.db.Where("id = ? AND project_id = ?", in.AgentID, set.ProjectID).First(&agent).Error; err != nil {
		return nil, evalNotFound(err)
	}
	var agentVersion store.AgentVersion
	if err := s.db.Where("agent_id = ? AND version = ?", in.AgentID, in.AgentVersion).First(&agentVersion).Error; err != nil {
		return nil, evalNotFound(err)
	}
	if in.JudgeModelID == 0 {
		var defaultJudge store.AIModel
		if err := s.db.Where("model_id = ? AND enabled = ?", "claude-opus-4-8", true).First(&defaultJudge).Error; err != nil {
			return nil, ErrInvalidArgument
		}
		in.JudgeModelID = defaultJudge.ID
	}
	if in.JudgeModelID == agentVersion.ModelID {
		return nil, ErrInvalidArgument
	}
	provider, judgeName, err := s.judgeResolver(in.JudgeModelID)
	if err != nil || provider == nil {
		return nil, ErrInvalidArgument
	}
	if set.CurrentVersion == 0 {
		return nil, ErrInvalidArgument
	}
	version := in.Version
	if version == 0 {
		version = set.CurrentVersion
	}
	if version < 1 || version > set.CurrentVersion {
		return nil, ErrInvalidArgument
	}
	var setVersion store.EvalSetVersion
	if err := s.db.Where("eval_set_id = ? AND version = ?", setID, version).First(&setVersion).Error; err != nil {
		return nil, evalNotFound(err)
	}
	items, err := s.sortedItems(setID, version)
	if err != nil || len(items) == 0 {
		return nil, ErrInvalidArgument
	}
	if err := s.validateEvalRunBindings(items, in.Bindings, agent, agentVersion); err != nil {
		return nil, err
	}
	if in.ComparisonOfRunID != nil {
		var comparison store.AgentRun
		if err := s.db.First(&comparison, *in.ComparisonOfRunID).Error; err != nil {
			return nil, evalNotFound(err)
		}
		var comparisonSession store.AgentSession
		if err := s.db.First(&comparisonSession, comparison.SessionID).Error; err != nil {
			return nil, evalNotFound(err)
		}
		if comparisonSession.ProjectID != set.ProjectID {
			return nil, ErrNotFound
		}
		if comparisonSession.AgentID != in.AgentID || comparisonSession.AgentVersionID != agentVersion.ID || comparison.Status != "succeeded" {
			return nil, ErrConflict
		}
	}
	if in.NextAgentID != nil {
		var count int64
		if err := s.db.Model(&store.Agent{}).Where("id = ? AND project_id = ?", *in.NextAgentID, set.ProjectID).Count(&count).Error; err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, ErrNotFound
		}
	}
	rubric := EvalRubric{}
	if err := json.Unmarshal([]byte(set.RubricJSON), &rubric); err != nil {
		return nil, err
	}
	configSnapshot, _ := json.Marshal(map[string]any{"agent_id": in.AgentID, "agent_version": in.AgentVersion, "judge_model_id": in.JudgeModelID, "judge_model": judgeName, "bindings": in.Bindings, "next_agent_id": in.NextAgentID, "comparison_of_run_id": in.ComparisonOfRunID, "context_package": in.ContextPackage})
	run := store.EvalRun{ProjectID: set.ProjectID, EvalSetID: setID, EvalSetVersionID: setVersion.ID, AgentID: in.AgentID, AgentVersionID: agentVersion.ID, JudgeModelID: in.JudgeModelID, JudgeModelName: judgeName, Status: "running", TotalCount: len(items), NextAgentID: in.NextAgentID, ComparisonOfRunID: in.ComparisonOfRunID, ContextPackageJSON: string(configSnapshot), CreatedBy: actor.UserID}
	if err := s.db.Create(&run).Error; err != nil {
		return nil, err
	}
	results := make([]EvalResultView, 0, len(items))
	var weightedTotal float64
	for _, item := range items {
		result := s.evaluateItem(ctx, run, agent, item, rubric, in.Bindings, provider)
		result.JudgeModelID = &in.JudgeModelID
		result.JudgeModelName = judgeName
		if err := s.db.Create(&result).Error; err != nil {
			return nil, err
		}
		var dimensions []EvalDimensionResult
		_ = json.Unmarshal([]byte(result.DimensionsJSON), &dimensions)
		results = append(results, EvalResultView{Result: result, Dimensions: dimensions})
		if result.Score != nil {
			run.ScoredCount++
			weightedTotal += *result.Score
		} else {
			run.SystemErrorCount++
		}
		if result.Passed != nil && *result.Passed {
			run.PassedCount++
		}
	}
	if run.ScoredCount > 0 {
		average := weightedTotal / float64(run.ScoredCount)
		run.Score = &average
		passRate := float64(run.PassedCount) / float64(run.ScoredCount)
		run.PassRate = &passRate
	}
	run.Status = "succeeded"
	if run.SystemErrorCount > 0 {
		run.Status = "partial"
	}
	run.NextAgentUnlocked = in.NextAgentID != nil && run.SystemErrorCount == 0 && run.ScoredCount == len(items) && run.PassedCount == len(items)
	now := time.Now().UTC()
	run.CompletedAt = &now
	if err := s.db.Model(&store.EvalRun{}).Where("id = ?", run.ID).Updates(map[string]any{"status": run.Status, "scored_count": run.ScoredCount, "system_error_count": run.SystemErrorCount, "passed_count": run.PassedCount, "score": run.Score, "pass_rate": run.PassRate, "next_agent_unlocked": run.NextAgentUnlocked, "completed_at": run.CompletedAt}).Error; err != nil {
		return nil, err
	}
	return &EvalRunView{Run: run, Results: results}, nil
}

// validateEvalRunBindings rejects attribution errors before an EvalRun or any
// score is persisted. Missing bindings remain item-level system errors, but a
// binding that is present must identify the exact successful Agent/version run.
func (s *EvaluationService) validateEvalRunBindings(items []store.EvalItem, bindings map[int64]int64, agent store.Agent, agentVersion store.AgentVersion) error {
	knownItems := make(map[int64]struct{}, len(items))
	for _, item := range items {
		knownItems[item.ID] = struct{}{}
	}
	for itemID := range bindings {
		if _, ok := knownItems[itemID]; !ok {
			return ErrInvalidArgument
		}
	}
	validated := make(map[int64]struct{})
	for _, item := range items {
		sourceRunID := int64(0)
		if item.SourceRunID != nil {
			sourceRunID = *item.SourceRunID
		}
		boundRunID, explicitlyBound := bindings[item.ID]
		if explicitlyBound {
			if boundRunID == 0 {
				return ErrInvalidArgument
			}
			sourceRunID = boundRunID
		}
		if sourceRunID == 0 {
			continue
		}
		if _, ok := validated[sourceRunID]; ok {
			continue
		}
		var agentRun store.AgentRun
		if err := s.db.First(&agentRun, sourceRunID).Error; err != nil {
			return ErrInvalidArgument
		}
		var session store.AgentSession
		if err := s.db.First(&session, agentRun.SessionID).Error; err != nil {
			return ErrInvalidArgument
		}
		if session.ProjectID != agent.ProjectID || session.AgentID != agent.ID || session.AgentVersionID != agentVersion.ID || agentRun.Status != "succeeded" {
			return ErrInvalidArgument
		}
		validated[sourceRunID] = struct{}{}
	}
	return nil
}

func (s *EvaluationService) evaluateItem(ctx context.Context, evalRun store.EvalRun, agent store.Agent, item store.EvalItem, rubric EvalRubric, bindings map[int64]int64, provider ai.Provider) store.EvalResult {
	result := store.EvalResult{EvalRunID: evalRun.ID, EvalItemID: item.ID, Status: "system_error"}
	sourceRunID := int64(0)
	if item.SourceRunID != nil {
		sourceRunID = *item.SourceRunID
	}
	if bound, ok := bindings[item.ID]; ok {
		sourceRunID = bound
	}
	if sourceRunID == 0 {
		return evalSystemFailure(result, "missing real AgentRun binding")
	}
	result.AgentRunID = &sourceRunID
	var agentRun store.AgentRun
	if err := s.db.First(&agentRun, sourceRunID).Error; err != nil {
		return evalSystemFailure(result, "AgentRun not found")
	}
	var session store.AgentSession
	if err := s.db.First(&session, agentRun.SessionID).Error; err != nil {
		return evalSystemFailure(result, "AgentSession not found")
	}
	if session.ProjectID != agent.ProjectID {
		return evalSystemFailure(result, "cross-project AgentRun")
	}
	output := s.runOutput(agentRun.ID)
	if strings.TrimSpace(output) == "" {
		return evalSystemFailure(result, "AgentRun has no assistant output")
	}
	prompt := buildJudgePrompt(item, rubric, output)
	result.EvaluationPrompt = prompt
	result.OutputText = output
	rawJudge, err := provider.ChatCompletion(ctx, []ai.Message{{Role: "system", Content: "You are an independent evaluator. Return only JSON. Never invent evidence quotes."}, {Role: "user", Content: prompt}})
	if err != nil {
		return evalSystemFailure(result, "judge provider error: "+err.Error())
	}
	judge, err := parseJudgeResponse(rawJudge)
	if err != nil {
		return evalSystemFailure(result, "invalid judge response")
	}
	dimensions, score, feedback, err := buildDimensionResults(rubric.Dimensions, judge.Dimensions, output, agentRun, session)
	if err != nil {
		return evalSystemFailure(result, err.Error())
	}
	assertions, assertionFeedback, err := evaluateAssertions(rubric.Assertions, item, output, judge.Assertions)
	if err != nil {
		return evalSystemFailure(result, err.Error())
	}
	feedback = append(feedback, assertionFeedback...)
	dimensionJSON, _ := json.Marshal(dimensions)
	assertionJSON, _ := json.Marshal(assertions)
	result.DimensionsJSON = string(dimensionJSON)
	result.AssertionResultsJSON = string(assertionJSON)
	result.Score = &score
	passed := score >= evalDefaultPassThreshold
	for _, assertion := range assertions {
		if !assertion.Passed {
			passed = false
		}
	}
	result.Passed = &passed
	result.Status = "scored"
	result.Reason = judge.Reason
	evidenceJSON, _ := json.Marshal(collectEvalEvidence(dimensions))
	result.EvidenceJSON = string(evidenceJSON)
	result.TraceJSON = fmt.Sprintf(`{"agent_run_id":%d,"session_id":%d}`, agentRun.ID, session.ID)
	result.RevisionFeedback = strings.Join(feedback, "\n")
	return result
}

func evalSystemFailure(result store.EvalResult, reason string) store.EvalResult {
	result.Status = "system_error"
	result.Reason = reason
	result.Score = nil
	result.Passed = nil
	return result
}

func collectEvalEvidence(dimensions []EvalDimensionResult) []EvalEvidence {
	var evidence []EvalEvidence
	for _, dimension := range dimensions {
		evidence = append(evidence, dimension.Evidence...)
	}
	return evidence
}

func buildJudgePrompt(item store.EvalItem, rubric EvalRubric, output string) string {
	payload := map[string]any{"query": item.Query, "expected": item.Expected, "context": item.Context, "actual_output": output, "dimensions": rubric.Dimensions, "llm_assertions": rubric.Assertions, "response_schema": map[string]any{"dimensions": "map key -> {score:0..100, reason, evidence:[exact output quotes]}", "assertions": "map assertion name -> boolean for llm assertions", "reason": "overall reason"}}
	encoded, _ := json.Marshal(payload)
	return string(encoded)
}

func parseJudgeResponse(raw string) (*judgeEvaluationResponse, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	var response judgeEvaluationResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &response); err != nil {
		return nil, err
	}
	return &response, nil
}

func buildDimensionResults(definitions []EvalRubricDimension, judged map[string]judgeDimensionResponse, output string, run store.AgentRun, session store.AgentSession) ([]EvalDimensionResult, float64, []string, error) {
	results := make([]EvalDimensionResult, 0, len(definitions))
	feedback := []string{}
	weighted := 0.0
	for _, definition := range definitions {
		judgment, ok := judged[definition.Key]
		if !ok || judgment.Score < 0 || judgment.Score > 100 || math.IsNaN(judgment.Score) || math.IsInf(judgment.Score, 0) {
			return nil, 0, nil, fmt.Errorf("judge dimension %s missing or invalid", definition.Key)
		}
		evidence := make([]EvalEvidence, 0, len(judgment.Evidence))
		for _, quote := range judgment.Evidence {
			if quote == "" {
				continue
			}
			start := strings.Index(output, quote)
			if start < 0 {
				return nil, 0, nil, fmt.Errorf("judge evidence is not an exact output quote")
			}
			evidence = append(evidence, EvalEvidence{SourceType: "agent_output", RunID: run.ID, SessionID: session.ID, Start: start, End: start + len(quote), Quote: quote})
		}
		if len(evidence) == 0 {
			return nil, 0, nil, fmt.Errorf("judge dimension %s has no verifiable evidence", definition.Key)
		}
		result := EvalDimensionResult{Key: definition.Key, Name: definition.Name, Weight: definition.Weight, Score: judgment.Score, Quantile: evalScoreQuantile(judgment.Score), Reason: judgment.Reason, Evidence: evidence}
		results = append(results, result)
		weighted += judgment.Score * definition.Weight / 100
		if judgment.Score < evalDefaultPassThreshold {
			feedback = append(feedback, fmt.Sprintf("%s (%.1f): %s；修订时参考证据：%s", definition.Key, judgment.Score, judgment.Reason, judgment.Evidence[0]))
		}
	}
	return results, math.Round(weighted*100) / 100, feedback, nil
}

func evalScoreQuantile(score float64) string {
	switch {
	case score >= 90:
		return "excellent"
	case score >= 70:
		return "pass"
	case score >= 40:
		return "weak"
	default:
		return "critical"
	}
}

type EvalAssertionResult struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Passed  bool   `json:"passed"`
	Message string `json:"message,omitempty"`
}

func evaluateAssertions(assertions []EvalAssertion, item store.EvalItem, output string, llmResults map[string]bool) ([]EvalAssertionResult, []string, error) {
	results := make([]EvalAssertionResult, 0, len(assertions))
	feedback := []string{}
	for _, assertion := range assertions {
		passed := false
		message := ""
		switch assertion.Type {
		case "rule":
			passed = strings.Contains(output, assertion.Expression)
		case "regex":
			matched, err := regexp.MatchString(assertion.Expression, output)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid regex assertion %s", assertion.Name)
			}
			passed = matched
		case "json":
			var expected, actual any
			if json.Unmarshal([]byte(assertion.Expression), &expected) != nil || json.Unmarshal([]byte(output), &actual) != nil {
				passed = false
			} else {
				expectedJSON, _ := json.Marshal(expected)
				actualJSON, _ := json.Marshal(actual)
				passed = string(expectedJSON) == string(actualJSON)
			}
		case "code":
			program, err := expr.Compile(assertion.Expression, expr.Env(map[string]any{"output": "", "expected": "", "context": ""}), expr.AsBool())
			if err != nil {
				return nil, nil, fmt.Errorf("invalid code assertion %s: %w", assertion.Name, err)
			}
			value, err := expr.Run(program, map[string]any{"output": output, "expected": item.Expected, "context": item.Context})
			if err != nil {
				return nil, nil, fmt.Errorf("code assertion %s failed", assertion.Name)
			}
			passed, _ = value.(bool)
		case "llm":
			value, ok := llmResults[assertion.Name]
			if !ok {
				message = "judge omitted llm assertion"
			}
			passed = value
		}
		result := EvalAssertionResult{Name: assertion.Name, Type: assertion.Type, Passed: passed, Message: message}
		results = append(results, result)
		if !passed {
			feedback = append(feedback, fmt.Sprintf("断言 %s 失败：%s", assertion.Name, assertion.Expression))
		}
	}
	return results, feedback, nil
}

func (s *EvaluationService) GetRun(actor *Identity, runID int64) (*EvalRunView, error) {
	var run store.EvalRun
	if err := s.db.First(&run, runID).Error; err != nil {
		return nil, evalNotFound(err)
	}
	set, err := s.loadSet(run.EvalSetID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeProjectResource(actor, set.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var results []store.EvalResult
	if err := s.db.Where("eval_run_id = ?", runID).Order("id").Find(&results).Error; err != nil {
		return nil, err
	}
	views := make([]EvalResultView, 0, len(results))
	for _, result := range results {
		var dimensions []EvalDimensionResult
		_ = json.Unmarshal([]byte(result.DimensionsJSON), &dimensions)
		views = append(views, EvalResultView{Result: result, Dimensions: dimensions})
	}
	return &EvalRunView{Run: run, Results: views}, nil
}

func (s *EvaluationService) ListRuns(actor *Identity, setID int64) ([]store.EvalRun, error) {
	set, err := s.loadSet(setID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeProjectResource(actor, set.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var runs []store.EvalRun
	return runs, s.db.Where("eval_set_id = ?", setID).Order("created_at DESC").Find(&runs).Error
}

func (s *EvaluationService) DB() *gorm.DB { return s.db }
