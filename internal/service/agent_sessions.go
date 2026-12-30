package service

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type CreateAgentSessionInput struct {
	AgentID         int64
	EnvID           *int64
	TestEnvID       *int64
	ClientRequestID string
	PRDSource       string
	PRDRef          string
	PRDContent      string
	DesignRef       string
}

// AgentSessionEnvironmentEntry 是环境快照的公开安全元数据，不包含变量值或密文。
type AgentSessionEnvironmentEntry struct {
	Key         string `json:"key"`
	IsSensitive bool   `json:"is_sensitive"`
	Remark      string `json:"remark"`
}

// AgentSessionSkillEntry 固定创建时的 Skill 与不可变版本 ID；不复制正文或秘密。
type AgentSessionSkillEntry struct {
	SkillID        int64  `json:"skill_id"`
	SkillVersionID int64  `json:"skill_version_id"`
	Name           string `json:"name"`
	Version        int    `json:"version"`
}

// AgentSessionView 是真实 Session 或只读 Legacy 列表项的安全公开视图。
type AgentSessionView struct {
	ID                 int64                          `json:"id"`
	Source             string                         `json:"source"`
	ProjectID          int64                          `json:"project_id"`
	AgentID            int64                          `json:"agent_id"`
	AgentVersionID     int64                          `json:"agent_version_id"`
	AgentVersion       int                            `json:"agent_version"`
	AgentName          string                         `json:"agent_name"`
	Title              string                         `json:"title"`
	Model              string                         `json:"model"`
	MessageCount       int64                          `json:"message_count"`
	SkillSnapshot      []AgentSessionSkillEntry       `json:"skill_snapshot"`
	EnvID              *int64                         `json:"env_id"`
	TestEnvID          *int64                         `json:"test_env_id"`
	EnvName            string                         `json:"env_name"`
	EnvSnapshot        []AgentSessionEnvironmentEntry `json:"env_snapshot"`
	EnvironmentSHA256  string                         `json:"env_snapshot_sha256"`
	PRDSource          string                         `json:"prd_source"`
	PRDRef             string                         `json:"prd_ref"`
	DesignRef          string                         `json:"design_ref"`
	ContextSnapshotted bool                           `json:"context_snapshotted"`
	ContextSHA256      string                         `json:"context_snapshot_sha256"`
	Status             string                         `json:"status"`
	ActiveRunID        *int64                         `json:"active_run_id"`
	LastRunID          *int64                         `json:"last_run_id"`
	LastSeq            int64                          `json:"last_seq"`
	CreatedBy          int64                          `json:"created_by"`
	CreatedAt          time.Time                      `json:"created_at"`
	UpdatedAt          time.Time                      `json:"updated_at"`
	LegacyID           *int64                         `json:"legacy_id,omitempty"`
	LegacyKind         string                         `json:"legacy_kind,omitempty"`
	ReadOnly           bool                           `json:"read_only"`
}

type AgentSessionService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewAgentSessionService(db *gorm.DB) *AgentSessionService {
	return &AgentSessionService{db: db, now: time.Now}
}

type agentSessionEnvironmentEntry struct {
	Key         string `json:"key"`
	ValueCipher string `json:"value_cipher"`
	IsSensitive bool   `json:"is_sensitive"`
	Remark      string `json:"remark"`
}

type agentSessionEnvironmentSnapshot struct {
	EnvID   int64                          `json:"env_id"`
	EnvName string                         `json:"env_name"`
	Entries []agentSessionEnvironmentEntry `json:"entries"`
}

type agentSessionInputSnapshot struct {
	TestEnvID  *int64 `json:"test_env_id,omitempty"`
	PRDSource  string `json:"prd_source"`
	PRDRef     string `json:"prd_ref"`
	PRDContent string `json:"prd_content"`
	DesignRef  string `json:"design_ref"`
}

func (s *AgentSessionService) timestamp() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

const agentSessionMaxTransactionAttempts = 3

var errAgentSessionSnapshotConflict = errors.New("agent session snapshot conflict: retry with a new transaction")

type sqlStateError interface {
	SQLState() string
}

func agentSessionTransactionRetryable(err error) bool {
	if errors.Is(err, errAgentSessionSnapshotConflict) {
		return true
	}
	var stateErr sqlStateError
	return errors.As(err, &stateErr) && stateErr.SQLState() == "40001"
}

func (s *AgentSessionService) transaction(fn func(*gorm.DB) error) error {
	if s.db.Dialector.Name() != "postgres" {
		return s.db.Transaction(fn)
	}
	for attempt := 0; attempt < agentSessionMaxTransactionAttempts; attempt++ {
		err := s.db.Transaction(fn, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
		if err == nil || !agentSessionTransactionRetryable(err) {
			return err
		}
	}
	return fmt.Errorf("%w: Agent Session 并发事务重试耗尽，请重试", ErrConflict)
}

func normalizeAgentSessionInput(in CreateAgentSessionInput) (CreateAgentSessionInput, error) {
	if in.AgentID <= 0 || len([]rune(in.ClientRequestID)) < 8 || len([]rune(in.ClientRequestID)) > 128 {
		return in, fmt.Errorf("%w: agent_id 或 client_request_id 非法", ErrInvalidArgument)
	}
	if len([]rune(in.PRDRef)) > 2048 || len([]rune(in.PRDContent)) > 204800 || len([]rune(in.DesignRef)) > 2048 {
		return in, fmt.Errorf("%w: PRD/Design 输入长度超限", ErrInvalidArgument)
	}
	switch in.PRDSource {
	case "none":
		in.PRDRef = ""
		in.PRDContent = ""
	case "text":
		if strings.TrimSpace(in.PRDContent) == "" {
			return in, fmt.Errorf("%w: text PRD 必须提供 prd_content", ErrInvalidArgument)
		}
	case "url", "feishu":
		if strings.TrimSpace(in.PRDRef) == "" {
			return in, fmt.Errorf("%w: %s PRD 必须提供 prd_ref", ErrInvalidArgument, in.PRDSource)
		}
	default:
		return in, fmt.Errorf("%w: prd_source 非法", ErrInvalidArgument)
	}
	return in, nil
}

func buildExistingAgentSessionView(tx *gorm.DB, row *store.AgentSession, in CreateAgentSessionInput, inputJSON string) (*AgentSessionView, error) {
	sameEnv := row.EnvID == nil && in.EnvID == nil
	if row.EnvID != nil && in.EnvID != nil {
		sameEnv = *row.EnvID == *in.EnvID
	}
	if row.AgentID != in.AgentID || !sameEnv || row.InputJSON != inputJSON {
		return nil, fmt.Errorf("%w: client_request_id 已用于不同的 Session 输入", ErrConflict)
	}
	return buildAgentSessionView(tx, row)
}

func loadAgentSessionByRequest(tx *gorm.DB, projectID, userID int64, requestID string) (*store.AgentSession, error) {
	var row store.AgentSession
	err := tx.Where("project_id = ? AND created_by = ? AND client_request_id = ?", projectID, userID, requestID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询幂等 Agent Session: %w", err)
	}
	return &row, nil
}

func buildAgentSessionEnvironment(tx *gorm.DB, projectID int64, envID *int64) (string, string, error) {
	if envID == nil {
		return "{}", "", nil
	}
	var env store.Env
	err := tx.Table("envs").Select("envs.id", "envs.name").
		Joins("JOIN env_projects ON env_projects.env_id = envs.id").
		Where("envs.id = ? AND env_projects.project_id = ?", *envID, projectID).Take(&env).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("查询 Agent Session 环境: %w", err)
	}
	var vars []store.EnvVar
	if err := tx.Select("id", "key", "value_cipher", "is_sensitive", "remark").
		Where("env_id = ?", env.ID).Find(&vars).Error; err != nil {
		return "", "", fmt.Errorf("读取环境钉版变量: %w", err)
	}
	// Go 字符串比较按 UTF-8 字节排序，不受数据库 collation 影响。
	sort.Slice(vars, func(i, j int) bool {
		if vars[i].Key == vars[j].Key {
			return vars[i].ID < vars[j].ID
		}
		return vars[i].Key < vars[j].Key
	})
	snapshot := agentSessionEnvironmentSnapshot{
		EnvID: env.ID, EnvName: env.Name, Entries: make([]agentSessionEnvironmentEntry, 0, len(vars)),
	}
	for _, variable := range vars {
		snapshot.Entries = append(snapshot.Entries, agentSessionEnvironmentEntry{
			Key: variable.Key, ValueCipher: variable.ValueCipher,
			IsSensitive: variable.IsSensitive, Remark: variable.Remark,
		})
	}
	canonical, err := json.Marshal(snapshot)
	if err != nil {
		return "", "", fmt.Errorf("规范化环境快照: %w", err)
	}
	digest := sha256.Sum256(canonical)
	return string(canonical), hex.EncodeToString(digest[:]), nil
}

func buildAgentSessionSkillSnapshot(tx *gorm.DB, projectID, agentID int64) (string, error) {
	entries := make([]AgentSessionSkillEntry, 0)
	err := tx.Table("agent_skill_mounts").
		Select("agent_skill_mounts.skill_id, skill_versions.id AS skill_version_id, skills.name, skill_versions.version").
		Joins("JOIN skills ON skills.id = agent_skill_mounts.skill_id AND skills.project_id = agent_skill_mounts.project_id").
		Joins("JOIN skill_versions ON skill_versions.skill_id = skills.id AND skill_versions.version = skills.current_version").
		Where("agent_skill_mounts.project_id = ? AND agent_skill_mounts.agent_id = ?", projectID, agentID).
		Order("agent_skill_mounts.skill_id ASC").Scan(&entries).Error
	if err != nil {
		return "", fmt.Errorf("读取 Agent Skill 挂载快照: %w", err)
	}
	canonical, err := json.Marshal(entries)
	if err != nil {
		return "", fmt.Errorf("规范化 Skill 快照: %w", err)
	}
	return string(canonical), nil
}

func buildAgentSessionView(tx *gorm.DB, row *store.AgentSession) (*AgentSessionView, error) {
	var version store.AgentVersion
	if err := tx.Select("id", "version", "model_id").Where("id = ? AND agent_id = ?", row.AgentVersionID, row.AgentID).Take(&version).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("读取 Session 钉版版本: %w", err)
	}
	view := &AgentSessionView{
		ID: row.ID, Source: "agent", ProjectID: row.ProjectID, AgentID: row.AgentID,
		AgentVersionID: row.AgentVersionID, AgentVersion: version.Version, EnvID: row.EnvID, TestEnvID: row.TestEnvID,
		EnvSnapshot: make([]AgentSessionEnvironmentEntry, 0), EnvironmentSHA256: row.EnvironmentSHA256,
		SkillSnapshot:      make([]AgentSessionSkillEntry, 0),
		ContextSnapshotted: row.ContextSHA256 != "", ContextSHA256: row.ContextSHA256,
		Status: row.Status, LastRunID: row.LatestRunID, LastSeq: row.LastSeq,
		CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	var agent store.Agent
	if err := tx.Select("name").First(&agent, row.AgentID).Error; err != nil {
		return nil, fmt.Errorf("读取 Session Agent 摘要: %w", err)
	}
	view.AgentName = agent.Name
	view.Title = agent.Name + " 会话"
	var model store.AIModel
	if err := tx.Select("display_name", "model_id").First(&model, version.ModelID).Error; err != nil {
		return nil, fmt.Errorf("读取 Session 模型摘要: %w", err)
	}
	view.Model = model.DisplayName
	if view.Model == "" {
		view.Model = model.ModelID
	}
	if err := tx.Model(&store.AgentEvent{}).Where("session_id = ? AND type IN ?", row.ID, []string{"user.input", "assistant.message", "user.message", "agent.message"}).Count(&view.MessageCount).Error; err != nil {
		return nil, fmt.Errorf("统计 Session 消息数: %w", err)
	}
	var firstUser store.AgentEvent
	if err := tx.Select("payload_json").Where("session_id = ? AND type IN ?", row.ID, []string{"user.input", "user.message"}).Order("seq ASC").First(&firstUser).Error; err == nil {
		var payload struct {
			Content string `json:"content"`
		}
		if json.Unmarshal([]byte(firstUser.PayloadJSON), &payload) == nil && strings.TrimSpace(payload.Content) != "" {
			title := []rune(strings.TrimSpace(payload.Content))
			if len(title) > 80 {
				title = append(title[:80], '…')
			}
			view.Title = string(title)
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("读取 Session 标题: %w", err)
	}
	if row.LatestRunID != nil && containsAgentRunStatus(agentRunActiveStatuses, row.Status) {
		var run store.AgentRun
		err := tx.Select("status").Where("id = ? AND session_id = ?", *row.LatestRunID, row.ID).Take(&run).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("读取 Session 当前 Run: %w", err)
		}
		if err == nil && containsAgentRunStatus(agentRunActiveStatuses, run.Status) {
			view.ActiveRunID = row.LatestRunID
		}
	}
	if row.SkillSnapshotJSON != "" {
		if err := json.Unmarshal([]byte(row.SkillSnapshotJSON), &view.SkillSnapshot); err != nil {
			return nil, fmt.Errorf("解析 Session Skill 快照: %w", err)
		}
	}
	if row.EnvID != nil {
		var snapshot agentSessionEnvironmentSnapshot
		if err := json.Unmarshal([]byte(row.EnvironmentSnapshot), &snapshot); err != nil {
			return nil, fmt.Errorf("解析 Session 环境快照: %w", err)
		}
		view.EnvName = snapshot.EnvName
		view.EnvSnapshot = make([]AgentSessionEnvironmentEntry, 0, len(snapshot.Entries))
		for _, entry := range snapshot.Entries {
			view.EnvSnapshot = append(view.EnvSnapshot, AgentSessionEnvironmentEntry{
				Key: entry.Key, IsSensitive: entry.IsSensitive, Remark: entry.Remark,
			})
		}
	}
	var input agentSessionInputSnapshot
	if err := json.Unmarshal([]byte(row.InputJSON), &input); err != nil {
		return nil, fmt.Errorf("解析 Session 输入: %w", err)
	}
	view.PRDSource = input.PRDSource
	view.PRDRef = input.PRDRef
	view.DesignRef = input.DesignRef
	return view, nil
}

// Create 固定创建时的 AgentVersion、模型非敏感配置和环境逐行快照；同项目同用户请求键返回原行。
func (s *AgentSessionService) Create(actor *Identity, in CreateAgentSessionInput) (*AgentSessionView, error) {
	if err := authorizeAgentWrite(actor); err != nil {
		return nil, err
	}
	in, err := normalizeAgentSessionInput(in)
	if err != nil {
		return nil, err
	}
	canonicalInput, err := json.Marshal(agentSessionInputSnapshot{
		TestEnvID: in.TestEnvID, PRDSource: in.PRDSource, PRDRef: in.PRDRef, PRDContent: in.PRDContent, DesignRef: in.DesignRef,
	})
	if err != nil {
		return nil, fmt.Errorf("规范化 Session 输入: %w", err)
	}
	inputJSON := string(canonicalInput)
	var result *AgentSessionView
	err = s.transaction(func(tx *gorm.DB) error {
		result = nil
		var agent store.Agent
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", in.AgentID).Take(&agent).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("查询 Session Agent: %w", err)
		}
		if _, err := loadAgentProject(tx, agent.ProjectID); err != nil {
			return err
		}
		existing, err := loadAgentSessionByRequest(tx, agent.ProjectID, actor.UserID, in.ClientRequestID)
		if err != nil {
			return err
		}
		if existing != nil {
			result, err = buildExistingAgentSessionView(tx, existing, in, inputJSON)
			return err
		}
		if !agent.Enabled {
			return fmt.Errorf("%w: Agent 已停用，仅历史会话可继续使用", ErrConflict)
		}
		// 通用会话可关联任意已启用 Agent，不再受 Case Designer 功能开关限制。
		if in.TestEnvID != nil {
			var env store.TestEnv
			if err := tx.Where("id = ? AND project_id = ?", *in.TestEnvID, agent.ProjectID).First(&env).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrNotFound
				}
				return err
			}
			if env.Archived {
				return fmt.Errorf("%w: 执行环境已归档，仅历史会话可继续使用", ErrConflict)
			}
		}
		var version store.AgentVersion
		err = tx.Where("agent_id = ? AND version = ?", agent.ID, agent.LatestVersion).Take(&version).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("读取 Agent 最新版本: %w", err)
		}
		var model store.AIModel
		err = tx.Select("id", "enabled").Where("id = ?", version.ModelID).Take(&model).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w: AI 模型不存在", ErrInvalidArgument)
		}
		if err != nil {
			return fmt.Errorf("读取 Agent 当前模型状态: %w", err)
		}
		if !model.Enabled {
			return fmt.Errorf("%w: Agent 模型已停用", ErrConflict)
		}
		if in.DesignRef != "" {
			var snapshot agentModelSnapshot
			if err := json.Unmarshal([]byte(version.ModelSnapshot), &snapshot); err != nil {
				return fmt.Errorf("解析 Agent 钉版模型快照: %w", err)
			}
			if !snapshot.VisionEnabled {
				return fmt.Errorf("%w: 钉版模型未启用视觉能力，不能使用 design_ref", ErrInvalidArgument)
			}
		}
		environmentSnapshot, environmentSHA, err := buildAgentSessionEnvironment(tx, agent.ProjectID, in.EnvID)
		if err != nil {
			return err
		}
		skillSnapshot, err := buildAgentSessionSkillSnapshot(tx, agent.ProjectID, agent.ID)
		if err != nil {
			return err
		}
		now := s.timestamp()
		row := store.AgentSession{
			ID: store.NewID(), ProjectID: agent.ProjectID, AgentID: agent.ID, AgentVersionID: version.ID,
			EnvID: in.EnvID, TestEnvID: in.TestEnvID, EnvironmentSnapshot: environmentSnapshot, EnvironmentSHA256: environmentSHA,
			InputJSON: string(inputJSON), ContextSnapshotJSON: "{}", Status: "idle",
			SkillSnapshotJSON: skillSnapshot,
			ClientRequestID:   in.ClientRequestID, CreatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
		}
		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "project_id"}, {Name: "created_by"}, {Name: "client_request_id"}},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			return fmt.Errorf("创建 Agent Session: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			existing, err := loadAgentSessionByRequest(tx, agent.ProjectID, actor.UserID, in.ClientRequestID)
			if err != nil {
				return err
			}
			if existing == nil {
				if tx.Dialector.Name() != "postgres" {
					return fmt.Errorf("%w: Agent Session 幂等请求冲突", ErrConflict)
				}
				// RR 快照可能仍看不到 ON CONFLICT 所命中的已提交行；回滚后以新快照完整重试。
				return errAgentSessionSnapshotConflict
			}
			result, err = buildExistingAgentSessionView(tx, existing, in, inputJSON)
			return err
		}
		result, err = buildAgentSessionView(tx, &row)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Get 仅读取真实 Agent Session，不映射 Legacy ID，也不重新检查模型启用状态或项目开关。
func (s *AgentSessionService) Get(actor *Identity, sessionID int64) (*AgentSessionView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	var row store.AgentSession
	err := s.db.Where("id = ?", sessionID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询 Agent Session: %w", err)
	}
	if err := authorizeProjectResource(s.db, actor, row.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	return buildAgentSessionView(s.db, &row)
}

func legacyGenerationStatus(status string) string {
	switch status {
	case GenStatusAdopted:
		return "completed"
	case GenStatusFailed:
		return "failed"
	case GenStatusGenerating:
		return "running"
	case GenStatusPlanReview, GenStatusCasesReview:
		return "waiting_approval"
	default:
		return "queued"
	}
}

func legacyCodeAnalysisStatus(status string) string {
	switch status {
	case AnalysisStatusDone:
		return "completed"
	case AnalysisStatusFailed:
		return "failed"
	case AnalysisStatusRunning:
		return "running"
	default:
		return "queued"
	}
}

func legacyAgentSessionView(id, projectID, createdBy int64, createdAt, updatedAt time.Time, kind, status string) AgentSessionView {
	legacyID := id
	return AgentSessionView{
		ID: id, Source: "legacy", ProjectID: projectID, EnvSnapshot: make([]AgentSessionEnvironmentEntry, 0),
		SkillSnapshot: make([]AgentSessionSkillEntry, 0),
		Status:        status, LegacyID: &legacyID, LegacyKind: kind, ReadOnly: true,
		CreatedBy: createdBy, CreatedAt: createdAt, UpdatedAt: updatedAt,
	}
}

// List 合并真实 Session 与 V1 只读投影；不会创建、更新或回填任何 Legacy/Agent 行。
func (s *AgentSessionService) List(actor *Identity, projectID int64, includeLegacy bool) ([]AgentSessionView, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	items := make([]AgentSessionView, 0)
	var sessions []store.AgentSession
	if err := s.db.Where("project_id = ?", projectID).Find(&sessions).Error; err != nil {
		return nil, fmt.Errorf("查询 Agent Session 列表: %w", err)
	}
	for i := range sessions {
		view, err := buildAgentSessionView(s.db, &sessions[i])
		if err != nil {
			return nil, err
		}
		items = append(items, *view)
	}
	if includeLegacy {
		var generations []store.AIGenerationSession
		if err := s.db.Where("project_id = ?", projectID).Find(&generations).Error; err != nil {
			return nil, fmt.Errorf("查询 Legacy 生成列表: %w", err)
		}
		for _, row := range generations {
			items = append(items, legacyAgentSessionView(
				row.ID, row.ProjectID, row.CreatedBy, row.CreatedAt, row.UpdatedAt,
				"generation", legacyGenerationStatus(row.Status),
			))
		}
		var analyses []store.CodeAnalysis
		if err := s.db.Where("project_id = ?", projectID).Find(&analyses).Error; err != nil {
			return nil, fmt.Errorf("查询 Legacy 代码分析列表: %w", err)
		}
		for _, row := range analyses {
			items = append(items, legacyAgentSessionView(
				row.ID, row.ProjectID, row.CreatedBy, row.CreatedAt, row.UpdatedAt,
				"code_analysis", legacyCodeAnalysisStatus(row.Status),
			))
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].ID > items[j].ID
		}
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	return items, nil
}
