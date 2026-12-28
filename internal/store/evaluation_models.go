package store

import (
	"time"

	"gorm.io/gorm"
)

type EvalSet struct {
	ID             int64     `gorm:"primaryKey" json:"id"`
	ProjectID      int64     `json:"project_id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Source         string    `json:"source"`
	AgentID        *int64    `json:"agent_id"`
	CurrentVersion int       `json:"current_version"`
	ItemCount      int       `gorm:"-" json:"item_count"`
	RubricJSON     string    `json:"rubric_json"`
	CreatedBy      int64     `json:"created_by"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (r *EvalSet) BeforeCreate(_ *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}

type EvalSetVersion struct {
	ID                 int64     `gorm:"primaryKey" json:"id"`
	EvalSetID          int64     `json:"eval_set_id"`
	Version            int       `json:"version"`
	ItemCount          int       `json:"item_count"`
	SourceSnapshotJSON string    `json:"source_snapshot_json"`
	RubricJSON         string    `json:"rubric_json"`
	CreatedBy          int64     `json:"created_by"`
	CreatedAt          time.Time `json:"created_at"`
}

func (r *EvalSetVersion) BeforeCreate(_ *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}

type EvalItem struct {
	ID                  int64     `gorm:"primaryKey" json:"id"`
	EvalSetID           int64     `json:"eval_set_id"`
	Version             int       `json:"version"`
	Ordinal             int       `json:"ordinal"`
	Query               string    `json:"query"`
	Expected            string    `json:"expected"`
	Context             string    `json:"context"`
	TagsJSON            string    `json:"tags_json"`
	SourceType          string    `json:"source_type"`
	SourceRef           string    `json:"source_ref"`
	SourceSessionID     *int64    `json:"source_session_id"`
	SourceRunID         *int64    `json:"source_run_id"`
	SourceArtifactsJSON string    `json:"source_artifacts_json"`
	Fingerprint         string    `json:"fingerprint"`
	CreatedAt           time.Time `json:"created_at"`
}

func (r *EvalItem) BeforeCreate(_ *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}

type EvalRun struct {
	ID                 int64      `gorm:"primaryKey" json:"id"`
	ProjectID          int64      `json:"project_id"`
	EvalSetID          int64      `json:"eval_set_id"`
	EvalSetVersionID   int64      `json:"eval_set_version_id"`
	AgentID            int64      `json:"agent_id"`
	AgentVersionID     int64      `json:"agent_version_id"`
	JudgeModelID       int64      `json:"judge_model_id"`
	JudgeModelName     string     `json:"judge_model_name"`
	Status             string     `json:"status"`
	TotalCount         int        `json:"total_count"`
	ScoredCount        int        `json:"scored_count"`
	PassedCount        int        `json:"passed_count"`
	SystemErrorCount   int        `json:"system_error_count"`
	Score              *float64   `json:"score"`
	PassRate           *float64   `json:"pass_rate"`
	NextAgentID        *int64     `json:"next_agent_id"`
	NextAgentUnlocked  bool       `json:"next_agent_unlocked"`
	ComparisonOfRunID  *int64     `json:"comparison_of_run_id"`
	ContextPackageJSON string     `json:"context_package_json"`
	CreatedBy          int64      `json:"created_by"`
	CreatedAt          time.Time  `json:"created_at"`
	CompletedAt        *time.Time `json:"completed_at"`
}

func (r *EvalRun) BeforeCreate(_ *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}

type EvalResult struct {
	ID                   int64     `gorm:"primaryKey" json:"id"`
	EvalRunID            int64     `json:"eval_run_id"`
	EvalItemID           int64     `json:"eval_item_id"`
	AgentRunID           *int64    `json:"agent_run_id"`
	Status               string    `json:"status"`
	Score                *float64  `json:"score"`
	Passed               *bool     `json:"passed"`
	Reason               string    `json:"reason"`
	OutputText           string    `json:"output_text"`
	TraceJSON            string    `json:"trace_json"`
	DimensionsJSON       string    `json:"dimensions_json"`
	EvidenceJSON         string    `json:"evidence_json"`
	RevisionFeedback     string    `json:"revision_feedback"`
	AssertionResultsJSON string    `json:"assertion_results_json"`
	JudgeModelID         *int64    `json:"judge_model_id"`
	JudgeModelName       string    `json:"judge_model_name"`
	EvaluationPrompt     string    `json:"evaluation_prompt"`
	CreatedAt            time.Time `json:"created_at"`
}

func (r *EvalResult) BeforeCreate(_ *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}
