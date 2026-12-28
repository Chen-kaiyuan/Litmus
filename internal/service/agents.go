package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

var agentToolNames = map[string]struct{}{
	"read_prd": {}, "figma_context": {}, "search_knowledge": {}, "list_modules": {},
	"list_cases": {}, "get_case": {}, "propose_plan": {}, "create_case": {},
}

var agentKinds = map[string]struct{}{
	"case_designer": {}, "code_reviewer": {}, "runner": {}, "triage": {}, "reconciliation_watcher": {}, "custom": {},
}

type agentModelSnapshot struct {
	APIFormat     string  `json:"api_format"`
	BaseURL       string  `json:"base_url"`
	DisplayName   string  `json:"display_name"`
	ModelID       string  `json:"model_id"`
	Temperature   float64 `json:"temperature"`
	VisionEnabled bool    `json:"vision_enabled"`
}

type agentProjectState struct {
	ID                  int64 `gorm:"column:id"`
	CaseDesignerEnabled bool  `gorm:"column:case_designer_enabled"`
}

func (s *AgentService) timestamp() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func authorizeAgentWrite(actor *Identity) error {
	if actor == nil || actor.UserID <= 0 {
		return ErrForbidden
	}
	switch actor.Source {
	case SourceWeb:
		// Web Session 只受当前身份权限约束，不应用 PAT scopes。
	case SourceAPI:
		if len(actor.Scopes) == 0 || !CheckScope(actor.Scopes, ResCases, ScopeWrite) {
			return ErrForbidden
		}
	default:
		return ErrForbidden
	}
	if !identityAllows(actor, ResCases, ScopeWrite) {
		return ErrIdentityForbidden
	}
	return nil
}

func normalizeAgentVersionInput(in AgentVersionInput) (AgentVersionInput, error) {
	if in.SystemPrompt == "" || len([]rune(in.SystemPrompt)) > 65536 {
		return in, fmt.Errorf("%w: system_prompt 长度必须在 1–65536 之间", ErrInvalidArgument)
	}
	if in.MaxSteps < 1 || in.MaxSteps > 100 {
		return in, fmt.Errorf("%w: max_steps 必须在 1–100 之间", ErrInvalidArgument)
	}
	if in.MaxInputTokens < 1 || in.MaxInputTokens > 1000000 {
		return in, fmt.Errorf("%w: max_input_tokens 必须在 1–1000000 之间", ErrInvalidArgument)
	}
	if in.MaxOutputTokens < 1 || in.MaxOutputTokens > 1000000 {
		return in, fmt.Errorf("%w: max_output_tokens 必须在 1–1000000 之间", ErrInvalidArgument)
	}
	if in.ApprovalTimeoutSeconds == 0 {
		in.ApprovalTimeoutSeconds = 900
	} else if in.ApprovalTimeoutSeconds < 60 || in.ApprovalTimeoutSeconds > 86400 {
		return in, fmt.Errorf("%w: approval_timeout_seconds 必须在 60–86400 之间", ErrInvalidArgument)
	}
	if len([]rune(in.Note)) > 2048 {
		return in, fmt.Errorf("%w: note 不能超过 2048 字符", ErrInvalidArgument)
	}
	if in.ContextTokens == 0 {
		in.ContextTokens = 96000
	} else if in.ContextTokens < 1024 || in.ContextTokens > 1000000 {
		return in, fmt.Errorf("%w: context_tokens 必须在 1024–1000000 之间", ErrInvalidArgument)
	}
	if in.Temperature != nil && (*in.Temperature < 0 || *in.Temperature > 2) {
		return in, fmt.Errorf("%w: temperature 必须在 0–2 之间", ErrInvalidArgument)
	}
	if in.RAG.TopK == 0 {
		in.RAG.TopK = 8
	}
	if in.RAG.TopK < 1 || in.RAG.TopK > 50 || len(in.RAG.KnowledgeGroupIDs) > 100 || len(in.RAG.DocumentIDs) > 100 {
		return in, fmt.Errorf("%w: RAG top_k 或知识分组数量非法", ErrInvalidArgument)
	}
	for _, id := range in.RAG.KnowledgeGroupIDs {
		if id <= 0 {
			return in, fmt.Errorf("%w: 知识分组 ID 非法", ErrInvalidArgument)
		}
	}
	for _, id := range in.RAG.DocumentIDs {
		if id <= 0 {
			return in, fmt.Errorf("%w: 知识文档 ID 非法", ErrInvalidArgument)
		}
	}
	if len(in.MCP) > 16 {
		return in, fmt.Errorf("%w: MCP 服务不能超过 16 个", ErrInvalidArgument)
	}
	for _, server := range in.MCP {
		if strings.TrimSpace(server.Name) == "" || len([]rune(server.Name)) > 128 || len([]rune(server.SecretRef)) > 512 {
			return in, fmt.Errorf("%w: MCP 名称或 Vault 引用非法", ErrInvalidArgument)
		}
		u, err := url.Parse(server.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return in, fmt.Errorf("%w: MCP endpoint 必须是无 userinfo 的 HTTP(S) URL", ErrInvalidArgument)
		}
	}
	policies := map[string]ToolPolicy{
		"read_prd": PolicyAllow, "figma_context": PolicyAllow, "search_knowledge": PolicyAllow,
		"list_modules": PolicyAllow, "list_cases": PolicyAllow, "get_case": PolicyAllow,
		"propose_plan": PolicyAsk, "create_case": PolicyAsk,
	}
	for name, policy := range in.ToolPolicies {
		policies[name] = policy
	}
	in.ToolPolicies = policies
	for name, policy := range in.ToolPolicies {
		if _, ok := agentToolNames[name]; !ok {
			return in, fmt.Errorf("%w: 工具名 %q 非法", ErrInvalidArgument, name)
		}
		switch name {
		case "read_prd", "figma_context", "search_knowledge", "list_modules", "list_cases", "get_case":
			if policy != PolicyAllow && policy != PolicyDeny {
				return in, fmt.Errorf("%w: 只读工具 %q 只允许 allow 或 deny", ErrInvalidArgument, name)
			}
		case "propose_plan", "create_case":
			if policy != PolicyAsk && policy != PolicyDeny {
				return in, fmt.Errorf("%w: 写工具 %q 只允许 ask 或 deny，必须经过人工审批", ErrInvalidArgument, name)
			}
		default:
			return in, fmt.Errorf("%w: 工具 %q 的策略非法", ErrInvalidArgument, name)
		}
	}
	return in, nil
}

func loadAgentProject(tx *gorm.DB, projectID int64) (*agentProjectState, error) {
	var project agentProjectState
	err := tx.Table("projects").Select("id", "case_designer_enabled").Where("id = ?", projectID).Take(&project).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询 Agent 项目: %w", err)
	}
	return &project, nil
}

func buildAgentVersion(tx *gorm.DB, projectID, agentID int64, version int, createdBy int64, in AgentVersionInput, now time.Time) (*store.AgentVersion, error) {
	// 只读取快照需要的非敏感列，API Key 密文不会进入版本构造过程。
	var model store.AIModel
	query := tx.Model(&store.AIModel{}).
		Select("id", "api_format", "model_id", "display_name", "base_url", "temperature", "vision_enabled").
		Where("id = ?", in.ModelID)
	// PostgreSQL 的 KEY SHARE 与 DeleteAIModel 的 FOR UPDATE 互斥：删除先提交时
	// 此处看到记录不存在，快照先持锁时删除随后会观察到 AgentVersion 引用。
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "KEY SHARE"})
	}
	err := query.First(&model).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("%w: AI 模型不存在", ErrInvalidArgument)
	}
	if err != nil {
		return nil, fmt.Errorf("查询 Agent 模型: %w", err)
	}
	baseURL, err := url.Parse(model.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: 模型 Base URL 无法安全解析", ErrInvalidArgument)
	}
	if baseURL.User != nil {
		return nil, fmt.Errorf("%w: 模型 Base URL 不得包含 userinfo", ErrInvalidArgument)
	}
	modelSnapshot := agentModelSnapshot{
		APIFormat: model.APIFormat, BaseURL: model.BaseURL, DisplayName: model.DisplayName,
		ModelID: model.ModelID, Temperature: model.Temperature, VisionEnabled: model.VisionEnabled,
	}
	if in.Temperature != nil {
		modelSnapshot.Temperature = *in.Temperature
	}
	snapshot, err := json.Marshal(modelSnapshot)
	if err != nil {
		return nil, fmt.Errorf("生成模型快照: %w", err)
	}
	policies := in.ToolPolicies
	if policies == nil {
		policies = map[string]ToolPolicy{}
	}
	// encoding/json 对 string key map 按键排序，保证规范化字节稳定。
	canonicalPolicies, err := json.Marshal(policies)
	if err != nil {
		return nil, fmt.Errorf("规范化工具策略: %w", err)
	}
	skillSnapshot, err := buildAgentSkillSnapshot(tx, projectID, in.SkillIDs)
	if err != nil {
		return nil, err
	}
	for _, documentID := range in.RAG.DocumentIDs {
		var count int64
		if err := tx.Model(&store.KnowledgeDoc{}).Where("id = ? AND project_id = ?", documentID, projectID).Count(&count).Error; err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, fmt.Errorf("%w: 知识文档不存在或跨项目", ErrInvalidArgument)
		}
	}
	configSnapshot, err := json.Marshal(map[string]any{
		"system_prompt": in.SystemPrompt, "model": json.RawMessage(snapshot),
		"tool_policies": json.RawMessage(canonicalPolicies), "max_steps": in.MaxSteps,
		"max_input_tokens": in.MaxInputTokens, "max_output_tokens": in.MaxOutputTokens,
		"approval_timeout_seconds": in.ApprovalTimeoutSeconds, "context_tokens": in.ContextTokens,
		"rag": in.RAG, "mcp": in.MCP, "skills": json.RawMessage(skillSnapshot),
	})
	if err != nil {
		return nil, fmt.Errorf("生成配置快照: %w", err)
	}
	return &store.AgentVersion{
		ID: store.NewID(), AgentID: agentID, Version: version, SystemPrompt: in.SystemPrompt,
		ModelID: model.ID, ModelSnapshot: string(snapshot), ToolPolicies: string(canonicalPolicies),
		MaxSteps: in.MaxSteps, MaxInputTokens: in.MaxInputTokens, MaxOutputTokens: in.MaxOutputTokens,
		ApprovalTimeoutSeconds: in.ApprovalTimeoutSeconds, Note: in.Note,
		ConfigSnapshot: string(configSnapshot), SkillSnapshot: string(skillSnapshot), SkillIDs: in.SkillIDs,
		CreatedBy: createdBy, CreatedAt: now,
	}, nil
}

func buildAgentSkillSnapshot(tx *gorm.DB, projectID int64, ids []int64) ([]byte, error) {
	if ids == nil {
		return []byte("[]"), nil
	}
	if len(ids) > 100 {
		return nil, fmt.Errorf("%w: Skill 挂载不能超过 100 个", ErrInvalidArgument)
	}
	seen := map[int64]bool{}
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return nil, fmt.Errorf("%w: Skill ID 非法或重复", ErrInvalidArgument)
		}
		seen[id] = true
		var skill store.Skill
		if err := tx.Where("id = ? AND project_id = ?", id, projectID).First(&skill).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("%w: Skill 不存在或跨项目", ErrInvalidArgument)
			}
			return nil, err
		}
		var version store.SkillVersion
		if err := tx.Where("skill_id = ? AND version = ?", id, skill.CurrentVersion).First(&version).Error; err != nil {
			return nil, fmt.Errorf("%w: Skill 当前版本不存在", ErrInvalidArgument)
		}
		out = append(out, map[string]any{"skill_id": id, "version": version.Version, "name": skill.Name, "content_md": version.ContentMD, "files_json": version.FilesJSON})
	}
	raw, err := json.Marshal(out)
	return raw, err
}

func replaceAgentSkillMounts(tx *gorm.DB, projectID, agentID int64, ids []int64, actorID int64, now time.Time) error {
	if ids == nil {
		return nil
	}
	if err := tx.Where("agent_id = ? AND project_id = ?", agentID, projectID).Delete(&store.AgentSkillMount{}).Error; err != nil {
		return err
	}
	for _, skillID := range ids {
		if err := tx.Create(&store.AgentSkillMount{ID: store.NewID(), ProjectID: projectID, AgentID: agentID, SkillID: skillID, CreatedBy: actorID, CreatedAt: now}).Error; err != nil {
			return err
		}
	}
	return nil
}

// CreateAgent 校验项目开关与当前 cases:write 权限，并在一个事务内创建 Agent 和 v1。
func (s *AgentService) CreateAgent(actor *Identity, in AgentInput) (*store.Agent, error) {
	if err := authorizeAgentWrite(actor); err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, in.ProjectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 128 || len([]rune(in.Description)) > 2048 {
		return nil, fmt.Errorf("%w: Agent 名称或描述长度非法", ErrInvalidArgument)
	}
	versionInput, err := normalizeAgentVersionInput(in.Version)
	if err != nil {
		return nil, err
	}
	now := s.timestamp()
	kind := in.Kind
	if kind == "" {
		kind = "case_designer"
	}
	if _, ok := agentKinds[kind]; !ok {
		return nil, fmt.Errorf("%w: Agent 分类非法", ErrInvalidArgument)
	}
	agent := store.Agent{
		ID: store.NewID(), ProjectID: in.ProjectID, Kind: kind, Name: in.Name,
		Description: in.Description, LatestVersion: 1, Enabled: true, CreatedBy: actor.UserID,
		CreatedAt: now, UpdatedAt: now,
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		project, err := loadAgentProject(tx, in.ProjectID)
		if err != nil {
			return err
		}
		if !project.CaseDesignerEnabled {
			return fmt.Errorf("%w: 项目未启用 Case Designer", ErrConflict)
		}
		v1, err := buildAgentVersion(tx, agent.ProjectID, agent.ID, 1, actor.UserID, versionInput, now)
		if err != nil {
			return err
		}
		if err := tx.Create(&agent).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: 项目内 Agent 名称 %q 已存在", ErrConflict, agent.Name)
			}
			return fmt.Errorf("创建 Agent: %w", err)
		}
		if err := tx.Create(v1).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: Agent v1 已存在", ErrConflict)
			}
			return fmt.Errorf("创建 Agent v1: %w", err)
		}
		if err := replaceAgentSkillMounts(tx, agent.ProjectID, agent.ID, versionInput.SkillIDs, actor.UserID, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &agent, nil
}

// PublishVersion 锁定 Agent 后按 latest_version+1 插入新行；冲突统一返回 ErrConflict。
func (s *AgentService) PublishVersion(actor *Identity, agentID int64, in AgentVersionInput) (*store.AgentVersion, error) {
	return s.publishAgentVersion(actor, agentID, in, nil)
}

func (s *AgentService) publishAgentVersion(actor *Identity, agentID int64, in AgentVersionInput, historical *store.AgentVersion) (*store.AgentVersion, error) {
	if err := authorizeAgentWrite(actor); err != nil {
		return nil, err
	}
	in, err := normalizeAgentVersionInput(in)
	if err != nil {
		return nil, err
	}
	var published *store.AgentVersion
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var agent store.Agent
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&agent, agentID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("查询 Agent: %w", err)
		}
		if _, err := loadAgentProject(tx, agent.ProjectID); err != nil {
			return err
		}
		if err := authorizeProjectResource(tx, actor, agent.ProjectID, ResCases, ScopeWrite); err != nil {
			return err
		}
		now := s.timestamp()
		next, err := buildAgentVersion(tx, agent.ProjectID, agent.ID, agent.LatestVersion+1, actor.UserID, in, now)
		if err != nil {
			return err
		}
		if historical != nil {
			next.SystemPrompt = historical.SystemPrompt
			next.ModelID = historical.ModelID
			next.ModelSnapshot = historical.ModelSnapshot
			next.ToolPolicies = historical.ToolPolicies
			next.MaxSteps = historical.MaxSteps
			next.MaxInputTokens = historical.MaxInputTokens
			next.MaxOutputTokens = historical.MaxOutputTokens
			next.ApprovalTimeoutSeconds = historical.ApprovalTimeoutSeconds
			next.ConfigSnapshot = historical.ConfigSnapshot
			next.SkillSnapshot = historical.SkillSnapshot
		}
		if err := tx.Create(next).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: Agent 版本号 %d 冲突", ErrConflict, next.Version)
			}
			return fmt.Errorf("发布 Agent 版本: %w", err)
		}
		res := tx.Model(&store.Agent{}).
			Where("id = ? AND latest_version = ?", agent.ID, agent.LatestVersion).
			Updates(map[string]any{"latest_version": next.Version, "updated_at": now})
		if res.Error != nil {
			return fmt.Errorf("更新 Agent 最新版本: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: Agent 最新版本已变化", ErrConflict)
		}
		if err := replaceAgentSkillMounts(tx, agent.ProjectID, agent.ID, in.SkillIDs, actor.UserID, now); err != nil {
			return err
		}
		published = next
		return nil
	})
	if err != nil {
		if strings.Contains(err.Error(), "database is locked") || strings.Contains(err.Error(), "SQLITE_BUSY") {
			return nil, fmt.Errorf("%w: Agent 并发发布冲突", ErrConflict)
		}
		return nil, err
	}
	return published, nil
}
