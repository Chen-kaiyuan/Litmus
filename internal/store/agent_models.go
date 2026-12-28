package store

import (
	"time"

	"gorm.io/gorm"
)

// Agent 项目内的 Agent 定义，当前版本号由 latest_version 记录。
type Agent struct {
	ID            int64 `gorm:"primaryKey"`
	ProjectID     int64
	Kind          string `gorm:"default:case_designer"`
	Name          string
	Description   string
	LatestVersion int
	CreatedBy     int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (a *Agent) BeforeCreate(tx *gorm.DB) error {
	if a.ID == 0 {
		a.ID = NewID()
	}
	return nil
}

// AgentVersion Agent 的不可变版本配置与模型、工具策略快照。
type AgentVersion struct {
	ID                     int64 `gorm:"primaryKey"`
	AgentID                int64
	Version                int
	SystemPrompt           string
	ModelID                int64
	ModelSnapshot          string
	ToolPolicies           string
	MaxSteps               int
	MaxInputTokens         int
	MaxOutputTokens        int
	ApprovalTimeoutSeconds int `gorm:"default:900"`
	CreatedBy              int64
	CreatedAt              time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (v *AgentVersion) BeforeCreate(tx *gorm.DB) error {
	if v.ID == 0 {
		v.ID = NewID()
	}
	return nil
}

// AgentSession 一次 Agent 会话；可空外键与时间使用指针。
type AgentSession struct {
	ID                  int64 `gorm:"primaryKey"`
	ProjectID           int64
	AgentID             int64
	AgentVersionID      int64
	EnvID               *int64
	EnvironmentSnapshot string
	EnvironmentSHA256   string `gorm:"column:environment_sha256"`
	InputJSON           string `gorm:"column:input_json"`
	ContextSnapshotJSON string `gorm:"column:context_snapshot_json"`
	ContextSHA256       string `gorm:"column:context_sha256"`
	SkillSnapshotJSON   string `gorm:"column:skill_snapshot_json"`
	Status              string
	LatestRunID         *int64
	LastSeq             int64 `gorm:"column:last_seq"`
	ClientRequestID     string
	CreatedBy           int64
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (s *AgentSession) BeforeCreate(tx *gorm.DB) error {
	if s.ID == 0 {
		s.ID = NewID()
	}
	return nil
}

// AgentRun 一次会话执行。PrincipalJSON 仅保存无秘密 PrincipalRef JSON
// （user_id/source/session_id/pat_id），不得保存 Cookie、PAT/API Key 明文、scopes 或权限快照。
// CredentialSHA256 仅为审计摘要，不能用于恢复凭据。
type AgentRun struct {
	ID                   int64 `gorm:"primaryKey"`
	SessionID            int64
	Attempt              int
	Status               string
	InputJSON            string `gorm:"column:input_json"`
	PrincipalJSON        string `gorm:"column:principal_json"`
	ModelRuntimeSnapshot string
	CredentialSHA256     string `gorm:"column:credential_sha256"`
	DryRun               bool
	LeaseOwner           string
	LeaseExpiresAt       *time.Time
	HeartbeatAt          *time.Time
	FencingToken         int64 `gorm:"default:1"`
	CancelRequested      bool
	ErrorCode            string
	ErrorMessage         string
	InputTokens          int64
	OutputTokens         int64
	ClientRequestID      string
	CreatedBy            int64
	CreatedAt            time.Time
	UpdatedAt            time.Time
	CompletedAt          *time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (r *AgentRun) BeforeCreate(tx *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}

// AgentEvent 会话内按 seq 严格唯一的事件。
type AgentEvent struct {
	ID          int64 `gorm:"primaryKey"`
	SessionID   int64
	Seq         int64
	RunID       *int64
	Type        string
	PayloadJSON string `gorm:"column:payload_json"`
	CreatedAt   time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (e *AgentEvent) BeforeCreate(tx *gorm.DB) error {
	if e.ID == 0 {
		e.ID = NewID()
	}
	return nil
}

// PendingAction 待审批工具调用。DecisionPrincipalJSON 与 PrincipalJSON 遵守同一无秘密引用契约。
type PendingAction struct {
	ID                    int64 `gorm:"primaryKey"`
	RunID                 int64
	ToolCallID            string
	Revision              int
	ToolName              string
	ArgsJSON              string `gorm:"column:args_json"`
	ArgsSHA256            string `gorm:"column:args_sha256"`
	Status                string
	RequestSnapshotJSON   string  `gorm:"column:request_snapshot_json"`
	DecisionPrincipalJSON *string `gorm:"column:decision_principal_json"`
	DecidedBy             *int64
	DecisionReason        string
	CreatedAt             time.Time
	ExpiresAt             *time.Time
	DecidedAt             *time.Time
	CompletedAt           *time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (p *PendingAction) BeforeCreate(tx *gorm.DB) error {
	if p.ID == 0 {
		p.ID = NewID()
	}
	return nil
}

// AgentSessionFile 会话文件或运行产物的存储元数据。
type AgentSessionFile struct {
	ID          int64 `gorm:"primaryKey"`
	SessionID   int64
	RunID       *int64
	Kind        string
	FileName    string
	Size        int64
	ContentType string
	SHA256      string `gorm:"column:sha256"`
	StoragePath string
	UploadedBy  int64
	CreatedAt   time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (f *AgentSessionFile) BeforeCreate(tx *gorm.DB) error {
	if f.ID == 0 {
		f.ID = NewID()
	}
	return nil
}
