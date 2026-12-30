package store

import (
	"time"

	"gorm.io/gorm"
)

// Agent 项目内的 Agent 定义，当前版本号由 latest_version 记录。
type Agent struct {
	ID            int64     `gorm:"primaryKey" json:"id"`
	ProjectID     int64     `json:"project_id"`
	Kind          string    `gorm:"default:case_designer" json:"kind"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	LatestVersion int       `json:"latest_version"`
	Enabled       bool      `gorm:"default:true" json:"enabled"`
	CreatedBy     int64     `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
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
	ID                     int64     `gorm:"primaryKey" json:"id"`
	AgentID                int64     `json:"agent_id"`
	Version                int       `json:"version"`
	SystemPrompt           string    `json:"system_prompt"`
	ModelID                int64     `json:"model_id"`
	ModelSnapshot          string    `json:"model_snapshot"`
	ToolPolicies           string    `json:"tool_policies"`
	MaxSteps               int       `json:"max_steps"`
	MaxInputTokens         int       `json:"max_input_tokens"`
	MaxOutputTokens        int       `json:"max_output_tokens"`
	ApprovalTimeoutSeconds int       `gorm:"default:900" json:"approval_timeout_seconds"`
	Note                   string    `json:"note"`
	ConfigSnapshot         string    `json:"config_snapshot"`
	SkillSnapshot          string    `json:"skill_snapshot"`
	SkillIDs               []int64   `gorm:"-" json:"skill_ids"`
	IterationTaskID        *int64    `json:"iteration_task_id"`
	IterationRoundID       *int64    `json:"iteration_round_id"`
	IterationScore         *float64  `json:"iteration_score"`
	CreatedBy              int64     `json:"created_by"`
	CreatedAt              time.Time `json:"created_at"`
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
	TestEnvID           *int64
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

// TestEnv 是执行环境；与全局变量容器 Env（envs）是不同资源。
type TestEnv struct {
	ID           int64     `gorm:"primaryKey" json:"id"`
	ProjectID    int64     `gorm:"index" json:"project_id"`
	Name         string    `json:"name"`
	EnvType      string    `json:"type"`
	Host         string    `json:"host"`
	Port         int       `json:"port"`
	Username     string    `json:"username"`
	Status       string    `json:"status"`
	ExecutorType string    `json:"executor_type"`
	VaultRef     string    `json:"vault_ref"`
	Network      ScopeList `gorm:"serializer:json" json:"network"`
	OnlineStatus string    `json:"online_status"`
	Archived     bool      `json:"archived"`
	CreatedBy    int64     `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

func (TestEnv) TableName() string { return "test_envs" }

func (e *TestEnv) BeforeCreate(tx *gorm.DB) error {
	if e.ID == 0 {
		e.ID = NewID()
	}
	if e.Network == nil {
		e.Network = ScopeList{}
	}
	return nil
}
