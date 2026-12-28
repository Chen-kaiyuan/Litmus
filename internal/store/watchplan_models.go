package store

import (
	"time"

	"gorm.io/gorm"
)

type WatchPlan struct {
	ID                   int64      `gorm:"primaryKey" json:"id,string"`
	ProjectID            int64      `gorm:"not null;index" json:"project_id,string"`
	AgentID              int64      `gorm:"not null;index" json:"agent_id,string"`
	TestEnvID            int64      `gorm:"not null" json:"test_env_id,string"`
	Name                 string     `gorm:"not null" json:"name"`
	TriggerType          string     `gorm:"not null" json:"trigger_type"`
	ScheduleType         string     `gorm:"not null;default:cron" json:"schedule_type"`
	CronExpression       string     `gorm:"not null;default:''" json:"cron_expression"`
	Timezone             string     `gorm:"not null;default:UTC" json:"timezone"`
	WindowStart          string     `gorm:"not null;default:''" json:"window_start"`
	WindowEnd            string     `gorm:"not null;default:''" json:"window_end"`
	WorkerLabelsJSON     string     `gorm:"not null;default:'[]'" json:"-"`
	QualityGate          bool       `gorm:"not null;default:false" json:"quality_gate"`
	Enabled              bool       `gorm:"not null;default:true" json:"enabled"`
	NextRunAt            *time.Time `json:"next_run_at"`
	LastRunAt            *time.Time `json:"last_run_at"`
	CreatedBy            int64      `gorm:"not null" json:"created_by,string"`
	CreatorPrincipalJSON string     `gorm:"not null" json:"-"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

func (WatchPlan) TableName() string { return "watch_plans" }
func (m *WatchPlan) BeforeCreate(_ *gorm.DB) error {
	if m.ID == 0 {
		m.ID = NewID()
	}
	return nil
}

type WatchRun struct {
	ID               int64      `gorm:"primaryKey" json:"id,string"`
	WatchPlanID      int64      `gorm:"not null;index" json:"watch_plan_id,string"`
	ProjectID        int64      `gorm:"not null;index" json:"project_id,string"`
	AgentID          int64      `gorm:"not null" json:"agent_id,string"`
	AgentSessionID   *int64     `json:"agent_session_id,string"`
	AgentRunID       *int64     `json:"agent_run_id,string"`
	WorkerID         *int64     `json:"worker_id,string"`
	TriggerType      string     `gorm:"not null" json:"trigger_type"`
	EventKey         string     `gorm:"not null" json:"event_key"`
	Status           string     `gorm:"not null" json:"status"`
	InputJSON        string     `gorm:"not null;default:'{}'" json:"-"`
	EvidenceJSON     string     `gorm:"not null;default:'[]'" json:"-"`
	ErrorMessage     string     `gorm:"not null;default:''" json:"error_message"`
	StableVersion    int        `gorm:"not null" json:"stable_version"`
	CandidateVersion int        `gorm:"not null;default:0" json:"candidate_version"`
	StartedAt        *time.Time `json:"started_at"`
	CompletedAt      *time.Time `json:"completed_at"`
	CreatedBy        int64      `gorm:"not null" json:"created_by,string"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

func (WatchRun) TableName() string { return "watch_runs" }
func (m *WatchRun) BeforeCreate(_ *gorm.DB) error {
	if m.ID == 0 {
		m.ID = NewID()
	}
	return nil
}
