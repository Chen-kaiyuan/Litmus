package store

import (
	"time"

	"gorm.io/gorm"
)

// IterationTask pins every input needed for a reproducible sandbox comparison.
type IterationTask struct {
	ID                    int64      `gorm:"primaryKey" json:"id"`
	ProjectID             int64      `json:"project_id"`
	AgentID               int64      `json:"agent_id"`
	BaselineVersionID     int64      `json:"baseline_version_id"`
	EvalSetID             int64      `json:"eval_set_id"`
	EvalSetVersionID      int64      `json:"eval_set_version_id"`
	BaselineEvalRunID     int64      `json:"baseline_eval_run_id"`
	JudgeModelID          int64      `json:"judge_model_id"`
	Name                  string     `json:"name"`
	OptimizationTarget    string     `json:"optimization_target"`
	InputArtifacts        string     `json:"input_artifacts"`
	InputArtifactSHA256   string     `json:"input_artifact_sha256"`
	RubricSnapshotJSON    string     `json:"rubric_snapshot_json"`
	Strategy              string     `json:"strategy"`
	LowScoreThreshold     float64    `json:"low_score_threshold"`
	MaxRounds             int        `json:"max_rounds"`
	TokenBudget           int        `json:"token_budget"`
	TokensUsed            int        `json:"tokens_used"`
	ScheduleStart         *time.Time `json:"schedule_start"`
	ScheduleEnd           *time.Time `json:"schedule_end"`
	Status                string     `json:"status"`
	DriftDetected         bool       `json:"drift_detected"`
	DriftMessage          string     `json:"drift_message"`
	BestRoundID           *int64     `json:"best_round_id"`
	AppliedAgentVersionID *int64     `json:"applied_agent_version_id"`
	CreatedBy             int64      `json:"created_by"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

func (r *IterationTask) BeforeCreate(_ *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}

// IterationRound is the only mutable sandbox configuration; it is not an AgentVersion.
type IterationRound struct {
	ID                      int64      `gorm:"primaryKey" json:"id"`
	IterationTaskID         int64      `json:"iteration_task_id"`
	RoundNo                 int        `json:"round_no"`
	Status                  string     `json:"status"`
	CandidatePrompt         string     `json:"candidate_prompt"`
	CandidateConfigJSON     string     `json:"candidate_config_json"`
	BaselineScore           *float64   `json:"baseline_score"`
	CandidateScore          *float64   `json:"candidate_score"`
	DimensionComparisonJSON string     `json:"dimension_comparison_json"`
	DiagnosisJSON           string     `json:"diagnosis_json"`
	ReportJSON              string     `json:"report_json"`
	TokensUsed              int        `json:"tokens_used"`
	CreatedBy               int64      `json:"created_by"`
	CreatedAt               time.Time  `json:"created_at"`
	CompletedAt             *time.Time `json:"completed_at"`
}

func (r *IterationRound) BeforeCreate(_ *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}

// IterationResult stores real judge output for one sandbox item; scores stay nil on errors.
type IterationResult struct {
	ID                   int64     `gorm:"primaryKey" json:"id"`
	IterationRoundID     int64     `json:"iteration_round_id"`
	EvalItemID           int64     `json:"eval_item_id"`
	Status               string    `json:"status"`
	Score                *float64  `json:"score"`
	Passed               *bool     `json:"passed"`
	Reason               string    `json:"reason"`
	OutputText           string    `json:"output_text"`
	DimensionsJSON       string    `json:"dimensions_json"`
	EvidenceJSON         string    `json:"evidence_json"`
	RevisionFeedback     string    `json:"revision_feedback"`
	AssertionResultsJSON string    `json:"assertion_results_json"`
	EvaluationPrompt     string    `json:"evaluation_prompt"`
	JudgeModelName       string    `json:"judge_model_name"`
	CreatedAt            time.Time `json:"created_at"`
}

func (r *IterationResult) BeforeCreate(_ *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}
