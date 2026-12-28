package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// IterationService evaluates candidate prompts/configurations without mutating production Agents.
type IterationService struct {
	db       *gorm.DB
	resolver JudgeResolver
}

func NewIterationService(db *gorm.DB, resolver JudgeResolver) *IterationService {
	return &IterationService{db: db, resolver: resolver}
}

type CreateIterationTaskInput struct {
	ProjectID          int64      `json:"project_id"`
	AgentID            int64      `json:"agent_id"`
	AgentVersion       int        `json:"agent_version"`
	EvalSetID          int64      `json:"eval_set_id"`
	EvalSetVersion     int        `json:"eval_set_version"`
	BaselineEvalRunID  int64      `json:"baseline_eval_run_id"`
	JudgeModelID       int64      `json:"judge_model_id"`
	Name               string     `json:"name"`
	OptimizationTarget string     `json:"optimization_target"`
	InputArtifacts     string     `json:"input_artifacts"`
	Strategy           string     `json:"strategy"`
	LowScoreThreshold  float64    `json:"low_score_threshold"`
	MaxRounds          int        `json:"max_rounds"`
	TokenBudget        int        `json:"token_budget"`
	ScheduleStart      *time.Time `json:"schedule_start"`
	ScheduleEnd        *time.Time `json:"schedule_end"`
}

type IterationTaskView struct {
	Task   store.IterationTask    `json:"task"`
	Rounds []store.IterationRound `json:"rounds"`
}

type RunIterationRoundInput struct {
	CandidatePrompt string           `json:"candidate_prompt"`
	CandidateConfig map[string]any   `json:"candidate_config"`
	Outputs         map[int64]string `json:"outputs,omitempty"`
}

type IterationDimensionComparison struct {
	Key       string   `json:"key"`
	Name      string   `json:"name"`
	Baseline  *float64 `json:"baseline"`
	Candidate *float64 `json:"candidate"`
	Delta     *float64 `json:"delta"`
	Regressed bool     `json:"regressed"`
}

type IterationDiagnosis struct {
	Dimension string `json:"dimension"`
	Reason    string `json:"reason"`
}

type IterationRoundView struct {
	Round               store.IterationRound           `json:"round"`
	Results             []store.IterationResult        `json:"results"`
	DimensionComparison []IterationDimensionComparison `json:"dimension_comparison"`
	Diagnosis           []IterationDiagnosis           `json:"diagnosis"`
	Report              map[string]any                 `json:"report"`
}

type iterationCandidateConfig struct {
	ModelID         int64                 `json:"model_id"`
	ToolPolicies    map[string]ToolPolicy `json:"tool_policies,omitempty"`
	MaxSteps        int                   `json:"max_steps,omitempty"`
	MaxInputTokens  int                   `json:"max_input_tokens,omitempty"`
	MaxOutputTokens int                   `json:"max_output_tokens,omitempty"`
	ContextTokens   int                   `json:"context_tokens,omitempty"`
}

func (s *IterationService) CreateTask(actor *Identity, in CreateIterationTaskInput) (*store.IterationTask, error) {
	if err := s.authorize(actor, in.ProjectID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.OptimizationTarget) == "" {
		return nil, fmt.Errorf("%w: name and optimization_target are required", ErrInvalidArgument)
	}
	if in.MaxRounds == 0 {
		in.MaxRounds = 3
	}
	if in.TokenBudget == 0 {
		in.TokenBudget = 100000
	}
	if in.LowScoreThreshold == 0 {
		in.LowScoreThreshold = evalDefaultPassThreshold
	}
	if in.MaxRounds < 1 || in.MaxRounds > 10 || in.TokenBudget < 1 || in.LowScoreThreshold < 0 || in.LowScoreThreshold > 100 {
		return nil, fmt.Errorf("%w: invalid rounds, token budget or low-score threshold", ErrInvalidArgument)
	}
	if in.Strategy == "" {
		in.Strategy = "prompt"
	}
	if in.Strategy != "prompt" && in.Strategy != "mixed" {
		return nil, fmt.Errorf("%w: unsupported strategy", ErrInvalidArgument)
	}
	if in.ScheduleStart != nil && in.ScheduleEnd != nil && !in.ScheduleEnd.After(*in.ScheduleStart) {
		return nil, fmt.Errorf("%w: schedule_end must be after schedule_start", ErrInvalidArgument)
	}
	var agent store.Agent
	if err := s.db.Where("id = ? AND project_id = ?", in.AgentID, in.ProjectID).First(&agent).Error; err != nil {
		return nil, evalNotFound(err)
	}
	var version store.AgentVersion
	if err := s.db.Where("agent_id = ? AND version = ?", agent.ID, in.AgentVersion).First(&version).Error; err != nil {
		return nil, evalNotFound(err)
	}
	var set store.EvalSet
	if err := s.db.Where("id = ? AND project_id = ?", in.EvalSetID, in.ProjectID).First(&set).Error; err != nil {
		return nil, evalNotFound(err)
	}
	var setVersion store.EvalSetVersion
	if err := s.db.Where("eval_set_id = ? AND version = ?", set.ID, in.EvalSetVersion).First(&setVersion).Error; err != nil {
		return nil, evalNotFound(err)
	}
	var baseline store.EvalRun
	if err := s.db.First(&baseline, in.BaselineEvalRunID).Error; err != nil {
		return nil, evalNotFound(err)
	}
	if baseline.ProjectID != in.ProjectID || baseline.EvalSetID != set.ID || baseline.EvalSetVersionID != setVersion.ID || baseline.AgentID != agent.ID || baseline.AgentVersionID != version.ID {
		return nil, fmt.Errorf("%w: baseline run does not belong to the selected agent/version/eval set", ErrInvalidArgument)
	}
	if baseline.Status != "succeeded" || baseline.Score == nil {
		return nil, fmt.Errorf("%w: baseline must be a succeeded, scored evaluation", ErrInvalidArgument)
	}
	if in.JudgeModelID == 0 {
		in.JudgeModelID = baseline.JudgeModelID
	}
	if in.JudgeModelID != baseline.JudgeModelID {
		return nil, fmt.Errorf("%w: candidate comparison must reuse the baseline judge", ErrInvalidArgument)
	}
	if version.ModelID == in.JudgeModelID {
		return nil, fmt.Errorf("%w: judge must be independent of the candidate model", ErrInvalidArgument)
	}
	digest := sha256.Sum256([]byte(in.InputArtifacts))
	task := store.IterationTask{
		ProjectID: in.ProjectID, AgentID: agent.ID, BaselineVersionID: version.ID,
		EvalSetID: set.ID, EvalSetVersionID: setVersion.ID, BaselineEvalRunID: baseline.ID,
		JudgeModelID: in.JudgeModelID, Name: strings.TrimSpace(in.Name), OptimizationTarget: strings.TrimSpace(in.OptimizationTarget),
		InputArtifacts: in.InputArtifacts, InputArtifactSHA256: hex.EncodeToString(digest[:]), RubricSnapshotJSON: setVersion.RubricJSON,
		Strategy: in.Strategy, LowScoreThreshold: in.LowScoreThreshold, MaxRounds: in.MaxRounds, TokenBudget: in.TokenBudget,
		ScheduleStart: in.ScheduleStart, ScheduleEnd: in.ScheduleEnd, Status: "ready", CreatedBy: actor.UserID,
	}
	if task.RubricSnapshotJSON == "" {
		task.RubricSnapshotJSON = setVersion.RubricJSON
	}
	if _, err := parseIterationRubric(task.RubricSnapshotJSON); err != nil {
		return nil, err
	}
	if err := s.db.Create(&task).Error; err != nil {
		return nil, err
	}
	return &task, nil
}

func (s *IterationService) authorize(actor *Identity, projectID int64) error {
	return authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeWrite)
}

func (s *IterationService) loadTask(id int64) (*store.IterationTask, error) {
	var task store.IterationTask
	if err := s.db.First(&task, id).Error; err != nil {
		return nil, evalNotFound(err)
	}
	return &task, nil
}

func (s *IterationService) ListTasks(actor *Identity, projectID, agentID int64, status string) ([]store.IterationTask, error) {
	if err := s.authorize(actor, projectID); err != nil {
		return nil, err
	}
	query := s.db.Where("project_id = ?", projectID).Order("created_at DESC")
	if agentID != 0 {
		query = query.Where("agent_id = ?", agentID)
	}
	if status != "" {
		query = query.Where("status = ?", status)
	}
	var tasks []store.IterationTask
	if err := query.Find(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

func (s *IterationService) GetTask(actor *Identity, id int64) (*IterationTaskView, error) {
	task, err := s.loadTask(id)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(actor, task.ProjectID); err != nil {
		return nil, err
	}
	var rounds []store.IterationRound
	if err := s.db.Where("iteration_task_id = ?", id).Order("round_no").Find(&rounds).Error; err != nil {
		return nil, err
	}
	return &IterationTaskView{Task: *task, Rounds: rounds}, nil
}

func (s *IterationService) CheckDrift(actor *Identity, id int64, currentArtifacts string) (*store.IterationTask, error) {
	task, err := s.loadTask(id)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(actor, task.ProjectID); err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(currentArtifacts))
	drift := hex.EncodeToString(digest[:]) != task.InputArtifactSHA256
	message := ""
	if drift {
		message = "input artifact digest changed; create a new baseline before further sandbox rounds"
	}
	if err := s.db.Model(&store.IterationTask{}).Where("id = ?", id).Updates(map[string]any{"drift_detected": drift, "drift_message": message, "updated_at": time.Now()}).Error; err != nil {
		return nil, err
	}
	return s.loadTask(id)
}

func (s *IterationService) RunRound(ctx context.Context, actor *Identity, taskID int64, in RunIterationRoundInput) (*IterationRoundView, error) {
	task, err := s.loadTask(taskID)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(actor, task.ProjectID); err != nil {
		return nil, err
	}
	if task.AppliedAgentVersionID != nil || task.DriftDetected {
		return nil, fmt.Errorf("%w: applied or drifted iteration is read-only", ErrConflict)
	}
	now := time.Now()
	if task.ScheduleStart != nil && now.Before(*task.ScheduleStart) || task.ScheduleEnd != nil && now.After(*task.ScheduleEnd) {
		return nil, fmt.Errorf("%w: outside configured run window", ErrConflict)
	}
	var roundCount int64
	if err := s.db.Model(&store.IterationRound{}).Where("iteration_task_id = ?", task.ID).Count(&roundCount).Error; err != nil {
		return nil, err
	}
	if roundCount >= int64(task.MaxRounds) || task.TokensUsed >= task.TokenBudget {
		return nil, fmt.Errorf("%w: iteration budget exhausted", ErrConflict)
	}
	if s.resolver == nil {
		return nil, fmt.Errorf("iteration model resolver unavailable")
	}
	rubric, err := parseIterationRubric(task.RubricSnapshotJSON)
	if err != nil {
		return nil, err
	}
	var baselineVersion store.AgentVersion
	if err := s.db.First(&baselineVersion, task.BaselineVersionID).Error; err != nil {
		return nil, evalNotFound(err)
	}
	var baselineRun store.EvalRun
	if err := s.db.First(&baselineRun, task.BaselineEvalRunID).Error; err != nil {
		return nil, evalNotFound(err)
	}
	var baselineResults []store.EvalResult
	if err := s.db.Where("eval_run_id = ?", baselineRun.ID).Find(&baselineResults).Error; err != nil {
		return nil, err
	}
	var items []store.EvalItem
	if err := s.db.Where("eval_set_id = ? AND version = (SELECT version FROM eval_set_versions WHERE id = ?)", task.EvalSetID, task.EvalSetVersionID).Order("ordinal").Find(&items).Error; err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: evaluation set version is empty", ErrInvalidArgument)
	}
	diagnosis := iterationDiagnosis(baselineResults, task.LowScoreThreshold)
	candidatePrompt := strings.TrimSpace(in.CandidatePrompt)
	if candidatePrompt == "" {
		candidatePrompt = baselineVersion.SystemPrompt + "\n\nOptimization target: " + task.OptimizationTarget
		for _, result := range baselineResults {
			if result.RevisionFeedback != "" {
				candidatePrompt += "\n" + result.RevisionFeedback
			}
		}
	}
	candidateConfig := in.CandidateConfig
	if candidateConfig == nil {
		candidateConfig = map[string]any{}
	}
	if _, ok := candidateConfig["model_id"]; !ok {
		candidateConfig["model_id"] = baselineVersion.ModelID
	}
	configRaw, _ := json.Marshal(candidateConfig)
	var parsedConfig iterationCandidateConfig
	if err := json.Unmarshal(configRaw, &parsedConfig); err != nil || parsedConfig.ModelID == 0 {
		return nil, fmt.Errorf("%w: invalid candidate model_id", ErrInvalidArgument)
	}
	if parsedConfig.ModelID == task.JudgeModelID {
		return nil, fmt.Errorf("%w: judge must be independent of candidate", ErrInvalidArgument)
	}
	candidateProvider, _, err := s.resolver(parsedConfig.ModelID)
	if err != nil {
		return nil, err
	}
	judgeProvider, judgeName, err := s.resolver(task.JudgeModelID)
	if err != nil {
		return nil, err
	}
	results := make([]store.IterationResult, 0, len(items))
	var scoreTotal float64
	scoredCount := 0
	systemErrors := 0
	usedBudget := 0
	candidateDimensions := map[string][]float64{}
	for _, item := range items {
		result := store.IterationResult{EvalItemID: item.ID, Status: "system_error", DimensionsJSON: "[]", EvidenceJSON: "[]", AssertionResultsJSON: "[]", JudgeModelName: judgeName}
		userPrompt := item.Query
		if item.Context != "" {
			userPrompt += "\n\nContext:\n" + item.Context
		}
		output, supplied := in.Outputs[item.ID]
		if !supplied {
			output, err = candidateProvider.ChatCompletion(ctx, []ai.Message{{Role: "system", Content: candidatePrompt}, {Role: "user", Content: userPrompt}})
		}
		usedBudget += utf8.RuneCountInString(candidatePrompt + userPrompt + output)
		if err != nil || strings.TrimSpace(output) == "" {
			if err != nil {
				result.Reason = err.Error()
			} else {
				result.Reason = "candidate returned empty output"
			}
			systemErrors++
			results = append(results, result)
			continue
		}
		result.OutputText = output
		dimensions, assertions, score, evaluationPrompt, feedback, judgeErr := judgeIterationOutput(ctx, judgeProvider, rubric, item, output)
		result.EvaluationPrompt = evaluationPrompt
		usedBudget += utf8.RuneCountInString(evaluationPrompt)
		if judgeErr != nil {
			result.Reason = judgeErr.Error()
			systemErrors++
			results = append(results, result)
			continue
		}
		passed := score >= evalDefaultPassThreshold
		for _, assertion := range assertions {
			if !assertion.Passed {
				passed = false
			}
		}
		result.Status, result.Score, result.Passed, result.Reason = "succeeded", &score, &passed, feedback
		result.RevisionFeedback = feedback
		result.DimensionsJSON = string(iterationJSON(dimensions))
		result.AssertionResultsJSON = string(iterationJSON(assertions))
		evidence := []EvalEvidence{}
		for _, dimension := range dimensions {
			candidateDimensions[dimension.Key] = append(candidateDimensions[dimension.Key], dimension.Score)
			evidence = append(evidence, dimension.Evidence...)
		}
		result.EvidenceJSON = string(iterationJSON(evidence))
		scoreTotal += score
		scoredCount++
		results = append(results, result)
	}
	var candidateScore *float64
	if scoredCount > 0 {
		value := scoreTotal / float64(scoredCount)
		candidateScore = &value
	}
	comparison := compareIterationDimensions(rubric, baselineResults, candidateDimensions)
	regressed := false
	for _, dimension := range comparison {
		regressed = regressed || dimension.Regressed
	}
	accepted := candidateScore != nil && baselineRun.Score != nil && *candidateScore >= *baselineRun.Score && scoredCount == len(items) && !regressed
	status := "rejected"
	if accepted {
		status = "accepted"
	}
	report := map[string]any{
		"status": status, "baseline_score": baselineRun.Score, "candidate_score": candidateScore,
		"scored_count": scoredCount, "system_error_count": systemErrors,
		"reason":           iterationRoundReason(accepted, scoredCount, len(items), regressed),
		"token_accounting": "rune_upper_bound", "token_budget_units": usedBudget,
	}
	round := store.IterationRound{IterationTaskID: task.ID, RoundNo: int(roundCount) + 1, Status: status, CandidatePrompt: candidatePrompt, CandidateConfigJSON: string(configRaw), BaselineScore: baselineRun.Score, CandidateScore: candidateScore, DimensionComparisonJSON: string(iterationJSON(comparison)), DiagnosisJSON: string(iterationJSON(diagnosis)), ReportJSON: string(iterationJSON(report)), TokensUsed: usedBudget, CreatedBy: actor.UserID, CompletedAt: &now}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&round).Error; err != nil {
			return err
		}
		for index := range results {
			results[index].IterationRoundID = round.ID
			if err := tx.Create(&results[index]).Error; err != nil {
				return err
			}
		}
		updates := map[string]any{"tokens_used": task.TokensUsed + usedBudget, "status": "ready", "updated_at": now}
		if accepted {
			updates["status"] = "optimized"
			if task.BestRoundID == nil {
				updates["best_round_id"] = round.ID
			} else {
				var best store.IterationRound
				if err := tx.First(&best, *task.BestRoundID).Error; err != nil {
					return err
				}
				if best.CandidateScore == nil || candidateScore != nil && *candidateScore > *best.CandidateScore {
					updates["best_round_id"] = round.ID
				}
			}
		}
		return tx.Model(&store.IterationTask{}).Where("id = ?", task.ID).Updates(updates).Error
	}); err != nil {
		return nil, err
	}
	for index := range results {
		results[index].CreatedAt = now
	}
	return &IterationRoundView{Round: round, Results: results, DimensionComparison: comparison, Diagnosis: diagnosis, Report: report}, nil
}

func (s *IterationService) GetRound(actor *Identity, roundID int64) (*IterationRoundView, error) {
	var round store.IterationRound
	if err := s.db.First(&round, roundID).Error; err != nil {
		return nil, evalNotFound(err)
	}
	task, err := s.loadTask(round.IterationTaskID)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(actor, task.ProjectID); err != nil {
		return nil, err
	}
	var results []store.IterationResult
	if err := s.db.Where("iteration_round_id = ?", round.ID).Order("id").Find(&results).Error; err != nil {
		return nil, err
	}
	var comparison []IterationDimensionComparison
	var diagnosis []IterationDiagnosis
	var report map[string]any
	_ = json.Unmarshal([]byte(round.DimensionComparisonJSON), &comparison)
	_ = json.Unmarshal([]byte(round.DiagnosisJSON), &diagnosis)
	_ = json.Unmarshal([]byte(round.ReportJSON), &report)
	return &IterationRoundView{Round: round, Results: results, DimensionComparison: comparison, Diagnosis: diagnosis, Report: report}, nil
}

func (s *IterationService) Apply(actor *Identity, taskID int64) (*store.AgentVersion, error) {
	task, err := s.loadTask(taskID)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(actor, task.ProjectID); err != nil {
		return nil, err
	}
	if task.AppliedAgentVersionID != nil || task.BestRoundID == nil {
		return nil, fmt.Errorf("%w: no unapplied accepted best round", ErrConflict)
	}
	var best store.IterationRound
	if err := s.db.First(&best, *task.BestRoundID).Error; err != nil {
		return nil, evalNotFound(err)
	}
	if best.Status != "accepted" || best.CandidateScore == nil {
		return nil, fmt.Errorf("%w: best round is not accepted and scored", ErrConflict)
	}
	var baseline store.AgentVersion
	if err := s.db.First(&baseline, task.BaselineVersionID).Error; err != nil {
		return nil, evalNotFound(err)
	}
	var candidate iterationCandidateConfig
	if err := json.Unmarshal([]byte(best.CandidateConfigJSON), &candidate); err != nil {
		return nil, fmt.Errorf("%w: invalid candidate config", ErrInvalidArgument)
	}
	if candidate.ModelID == 0 {
		candidate.ModelID = baseline.ModelID
	}
	if candidate.ModelID == task.JudgeModelID {
		return nil, fmt.Errorf("%w: candidate and judge must differ", ErrInvalidArgument)
	}
	now := time.Now()
	var published *store.AgentVersion
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var agent store.Agent
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND project_id = ?", task.AgentID, task.ProjectID).First(&agent).Error; err != nil {
			return err
		}
		var maxVersion int
		if err := tx.Model(&store.AgentVersion{}).Where("agent_id = ?", agent.ID).Select("COALESCE(MAX(version),0)").Scan(&maxVersion).Error; err != nil {
			return err
		}
		var snapshot struct {
			ContextTokens int              `json:"context_tokens"`
			RAG           AgentRAGConfig   `json:"rag"`
			MCP           []AgentMCPConfig `json:"mcp"`
		}
		if err := json.Unmarshal([]byte(baseline.ConfigSnapshot), &snapshot); err != nil {
			return fmt.Errorf("%w: invalid baseline config snapshot", ErrInvalidArgument)
		}
		policies := candidate.ToolPolicies
		if policies == nil {
			if err := json.Unmarshal([]byte(baseline.ToolPolicies), &policies); err != nil {
				return fmt.Errorf("%w: invalid baseline tool policies", ErrInvalidArgument)
			}
		}
		input := AgentVersionInput{
			SystemPrompt: best.CandidatePrompt, ModelID: candidate.ModelID, ToolPolicies: policies,
			MaxSteps: baseline.MaxSteps, MaxInputTokens: baseline.MaxInputTokens, MaxOutputTokens: baseline.MaxOutputTokens,
			ApprovalTimeoutSeconds: baseline.ApprovalTimeoutSeconds, ContextTokens: snapshot.ContextTokens,
			RAG: snapshot.RAG, MCP: snapshot.MCP, SkillIDs: iterationBaselineSkillIDs(baseline.SkillSnapshot),
			Note: fmt.Sprintf("iteration task %d round %d", task.ID, best.ID),
		}
		if candidate.MaxSteps > 0 {
			input.MaxSteps = candidate.MaxSteps
		}
		if candidate.MaxInputTokens > 0 {
			input.MaxInputTokens = candidate.MaxInputTokens
		}
		if candidate.MaxOutputTokens > 0 {
			input.MaxOutputTokens = candidate.MaxOutputTokens
		}
		if candidate.ContextTokens > 0 {
			input.ContextTokens = candidate.ContextTokens
		}
		version, err := buildAgentVersion(tx, task.ProjectID, agent.ID, maxVersion+1, actor.UserID, input, now)
		if err != nil {
			return err
		}
		version.IterationTaskID = &task.ID
		version.IterationRoundID = &best.ID
		version.IterationScore = best.CandidateScore
		if err := tx.Create(version).Error; err != nil {
			return err
		}
		if err := tx.Model(&store.Agent{}).Where("id = ?", agent.ID).Updates(map[string]any{"latest_version": version.Version, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&store.IterationTask{}).Where("id = ?", task.ID).Updates(map[string]any{"status": "applied", "applied_agent_version_id": version.ID, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&store.IterationRound{}).Where("id = ?", best.ID).Update("status", "applied").Error; err != nil {
			return err
		}
		published = version
		return nil
	}); err != nil {
		return nil, err
	}
	return published, nil
}

func parseIterationRubric(raw string) (EvalRubric, error) {
	var rubric EvalRubric
	if err := json.Unmarshal([]byte(raw), &rubric); err != nil {
		return rubric, fmt.Errorf("%w: invalid rubric snapshot", ErrInvalidArgument)
	}
	return normalizeEvalRubric(rubric)
}

func iterationJSON(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func judgeIterationOutput(ctx context.Context, provider ai.Provider, rubric EvalRubric, item store.EvalItem, output string) ([]EvalDimensionResult, []EvalAssertionResult, float64, string, string, error) {
	prompt := buildJudgePrompt(item, rubric, output)
	raw, err := provider.ChatCompletion(ctx, []ai.Message{{Role: "system", Content: "You are an independent evaluator. Return only JSON. Never invent evidence quotes."}, {Role: "user", Content: prompt}})
	if err != nil {
		return nil, nil, 0, prompt, "", err
	}
	judged, err := parseJudgeResponse(raw)
	if err != nil {
		return nil, nil, 0, prompt, "", err
	}
	dimensions := make([]EvalDimensionResult, 0, len(rubric.Dimensions))
	feedback := []string{}
	weighted := 0.0
	for _, definition := range rubric.Dimensions {
		judgment, ok := judged.Dimensions[definition.Key]
		if !ok || judgment.Score < 0 || judgment.Score > 100 || math.IsNaN(judgment.Score) || math.IsInf(judgment.Score, 0) {
			return nil, nil, 0, prompt, "", fmt.Errorf("judge dimension %s missing or invalid", definition.Key)
		}
		evidence := make([]EvalEvidence, 0, len(judgment.Evidence))
		for _, quote := range judgment.Evidence {
			start := strings.Index(output, quote)
			if quote == "" || start < 0 {
				return nil, nil, 0, prompt, "", fmt.Errorf("judge evidence is not an exact sandbox output quote")
			}
			evidence = append(evidence, EvalEvidence{SourceType: "sandbox_output", Start: start, End: start + len(quote), Quote: quote})
		}
		if len(evidence) == 0 {
			return nil, nil, 0, prompt, "", fmt.Errorf("judge dimension %s has no verifiable evidence", definition.Key)
		}
		dimensions = append(dimensions, EvalDimensionResult{Key: definition.Key, Name: definition.Name, Weight: definition.Weight, Score: judgment.Score, Quantile: evalScoreQuantile(judgment.Score), Reason: judgment.Reason, Evidence: evidence})
		weighted += judgment.Score * definition.Weight / 100
		if judgment.Score < evalDefaultPassThreshold {
			feedback = append(feedback, fmt.Sprintf("%s (%.1f): %s；修订时参考证据：%s", definition.Key, judgment.Score, judgment.Reason, judgment.Evidence[0]))
		}
	}
	assertions, assertionFeedback, err := evaluateAssertions(rubric.Assertions, item, output, judged.Assertions)
	if err != nil {
		return nil, nil, 0, prompt, "", err
	}
	return dimensions, assertions, math.Round(weighted*100) / 100, prompt, strings.Join(append(feedback, assertionFeedback...), "\n"), nil
}

func iterationDiagnosis(results []store.EvalResult, threshold float64) []IterationDiagnosis {
	seen := map[string]bool{}
	diagnosis := []IterationDiagnosis{}
	for _, result := range results {
		var dimensions []EvalDimensionResult
		_ = json.Unmarshal([]byte(result.DimensionsJSON), &dimensions)
		for _, dimension := range dimensions {
			if dimension.Score < threshold && !seen[dimension.Key] {
				seen[dimension.Key] = true
				diagnosis = append(diagnosis, IterationDiagnosis{Dimension: dimension.Key, Reason: dimension.Reason})
			}
		}
		if result.Score == nil && !seen["system"] {
			seen["system"] = true
			diagnosis = append(diagnosis, IterationDiagnosis{Dimension: "system", Reason: result.Reason})
		}
	}
	return diagnosis
}

func compareIterationDimensions(rubric EvalRubric, baseline []store.EvalResult, candidate map[string][]float64) []IterationDimensionComparison {
	baselineValues := map[string][]float64{}
	for _, result := range baseline {
		var dimensions []EvalDimensionResult
		_ = json.Unmarshal([]byte(result.DimensionsJSON), &dimensions)
		for _, dimension := range dimensions {
			baselineValues[dimension.Key] = append(baselineValues[dimension.Key], dimension.Score)
		}
	}
	comparison := make([]IterationDimensionComparison, 0, len(rubric.Dimensions))
	for _, dimension := range rubric.Dimensions {
		entry := IterationDimensionComparison{Key: dimension.Key, Name: dimension.Name}
		if values := baselineValues[dimension.Key]; len(values) > 0 {
			entry.Baseline = iterationAverage(values)
		}
		if values := candidate[dimension.Key]; len(values) > 0 {
			entry.Candidate = iterationAverage(values)
		}
		if entry.Baseline != nil && entry.Candidate != nil {
			delta := *entry.Candidate - *entry.Baseline
			entry.Delta = &delta
			entry.Regressed = delta < -0.000001
		} else if entry.Baseline != nil {
			entry.Regressed = true
		}
		comparison = append(comparison, entry)
	}
	return comparison
}

func iterationAverage(values []float64) *float64 {
	total := 0.0
	for _, value := range values {
		total += value
	}
	value := math.Round(total/float64(len(values))*100) / 100
	return &value
}

func iterationRoundReason(accepted bool, scored, total int, regressed bool) string {
	if accepted {
		return "candidate matched or improved baseline without dimension regression"
	}
	if scored != total {
		return "candidate has unscored/system-error items; score remains null where judge failed"
	}
	if regressed {
		return "candidate regressed at least one rubric dimension"
	}
	return "candidate weighted score is below baseline"
}

func iterationBaselineSkillIDs(snapshot string) []int64 {
	var rows []struct {
		SkillID int64 `json:"skill_id"`
	}
	_ = json.Unmarshal([]byte(snapshot), &rows)
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.SkillID)
	}
	return ids
}
