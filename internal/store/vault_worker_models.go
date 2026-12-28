package store

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// VaultSecret stores only ciphertext; plaintext and token material never enter JSON.
type VaultSecret struct {
	ID                   int64      `gorm:"primaryKey" json:"id"`
	ProjectID            int64      `json:"project_id"`
	Name                 string     `json:"name"`
	Type                 string     `gorm:"column:secret_type" json:"type"`
	HeaderName           string     `json:"header_name"`
	Scope                string     `json:"scope"`
	Description          string     `json:"description"`
	AllowedPatternsJSON  string     `json:"allowed_patterns_json"`
	Ciphertext           string     `json:"-"`
	Version              int        `json:"version"`
	Status               string     `json:"status"`
	RotationIntervalDays int        `json:"rotation_interval_days"`
	CreatedBy            int64      `json:"created_by"`
	LastRotatedAt        *time.Time `json:"last_rotated_at"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

func (v *VaultSecret) BeforeCreate(_ *gorm.DB) error {
	if v.ID == 0 {
		v.ID = NewID()
	}
	return nil
}

type VaultSecretGrant struct {
	ID        int64     `gorm:"primaryKey" json:"id"`
	SecretID  int64     `json:"secret_id"`
	UserID    int64     `json:"user_id"`
	CreatedBy int64     `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

func (g *VaultSecretGrant) BeforeCreate(_ *gorm.DB) error {
	if g.ID == 0 {
		g.ID = NewID()
	}
	return nil
}

type Worker struct {
	ID                    int64      `gorm:"primaryKey" json:"id"`
	ProjectID             int64      `json:"project_id"`
	Name                  string     `json:"name"`
	Hostname              string     `json:"hostname"`
	Version               string     `json:"version"`
	EnvironmentInfoJSON   string     `json:"-"`
	CapabilitiesJSON      string     `json:"-"`
	CallbackURL           string     `json:"callback_url"`
	LabelsJSON            string     `json:"-"`
	AgentIDsJSON          string     `json:"-"`
	RegistrationTokenHash string     `json:"-"`
	Enabled               bool       `json:"enabled"`
	Status                string     `json:"status"`
	RunningTasks          int        `json:"running_tasks"`
	WaitingTasks          int        `json:"waiting_tasks"`
	LastHeartbeatAt       *time.Time `json:"last_heartbeat_at"`
	UpgradeStatus         string     `json:"upgrade_status"`
	UpgradeTargetVersion  string     `json:"upgrade_target_version"`
	CreatedBy             int64      `json:"created_by"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

func (w *Worker) BeforeCreate(_ *gorm.DB) error {
	if w.ID == 0 {
		w.ID = NewID()
	}
	return nil
}

type SecurityAuditLog struct {
	ID           int64          `gorm:"primaryKey" json:"id"`
	ProjectID    int64          `json:"project_id"`
	ActorUserID  *int64         `json:"actor_user_id"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type"`
	ResourceID   *int64         `json:"resource_id"`
	TargetHost   string         `json:"target_host"`
	RequestID    string         `json:"request_id"`
	DetailsJSON  string         `json:"-"`
	Details      map[string]any `gorm:"-" json:"details"`
	CreatedAt    time.Time      `json:"created_at"`
}

func (a *SecurityAuditLog) BeforeCreate(_ *gorm.DB) error {
	if a.ID == 0 {
		a.ID = NewID()
	}
	return nil
}

func (a *SecurityAuditLog) AfterFind(_ *gorm.DB) error {
	a.Details = map[string]any{}
	if a.DetailsJSON != "" {
		if err := json.Unmarshal([]byte(a.DetailsJSON), &a.Details); err != nil {
			return err
		}
	}
	return nil
}
