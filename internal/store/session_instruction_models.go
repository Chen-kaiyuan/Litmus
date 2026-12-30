package store

import (
	"time"

	"gorm.io/gorm"
)

// AgentSessionInstruction is a durable follow-up queued for the session's latest open Run.
// Status transitions are queued -> injected -> delivered, or queued/injected -> cancelled.
type AgentSessionInstruction struct {
	ID              int64      `gorm:"primaryKey" json:"id,string"`
	SessionID       int64      `gorm:"not null;index" json:"session_id,string"`
	RunID           int64      `gorm:"not null;index" json:"run_id,string"`
	ClientRequestID string     `gorm:"size:128;not null" json:"client_request_id"`
	Input           string     `gorm:"type:text;not null" json:"input"`
	Status          string     `gorm:"size:16;not null" json:"status"`
	CreatedBy       int64      `gorm:"not null" json:"created_by,string"`
	CreatedAt       time.Time  `json:"created_at"`
	InjectedAt      *time.Time `json:"injected_at"`
	DeliveredAt     *time.Time `json:"delivered_at"`
	CancelledAt     *time.Time `json:"cancelled_at"`
}

func (AgentSessionInstruction) TableName() string { return "agent_session_instructions" }
func (m *AgentSessionInstruction) BeforeCreate(_ *gorm.DB) error {
	if m.ID == 0 {
		m.ID = NewID()
	}
	return nil
}
