package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func (s *AgentService) GetAgent(actor *Identity, agentID int64) (*store.Agent, error) {
	var agent store.Agent
	if err := s.db.First(&agent, agentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if _, err := loadAgentProject(s.db, agent.ProjectID); err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, agent.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	return &agent, nil
}

func (s *AgentService) GetAgentVersion(actor *Identity, agentID int64, version int) (*store.AgentVersion, error) {
	if _, err := s.GetAgent(actor, agentID); err != nil {
		return nil, err
	}
	var row store.AgentVersion
	if err := s.db.Where("agent_id = ? AND version = ?", agentID, version).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &row, nil
}

func (s *AgentService) ListAgentVersions(actor *Identity, agentID int64) ([]store.AgentVersion, error) {
	if _, err := s.GetAgent(actor, agentID); err != nil {
		return nil, err
	}
	var rows []store.AgentVersion
	if err := s.db.Where("agent_id = ?", agentID).Order("version DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func skillIDsFromSnapshot(raw string) []int64 {
	if raw == "" || raw == "[]" {
		return nil
	}
	var rows []struct {
		SkillID int64 `json:"skill_id"`
	}
	if json.Unmarshal([]byte(raw), &rows) != nil {
		return nil
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.SkillID)
	}
	return ids
}

func agentVersionInputFromSnapshot(row *store.AgentVersion) AgentVersionInput {
	in := AgentVersionInput{SystemPrompt: row.SystemPrompt, ModelID: row.ModelID,
		MaxSteps: row.MaxSteps, MaxInputTokens: row.MaxInputTokens, MaxOutputTokens: row.MaxOutputTokens,
		ApprovalTimeoutSeconds: row.ApprovalTimeoutSeconds, SkillIDs: skillIDsFromSnapshot(row.SkillSnapshot)}
	_ = json.Unmarshal([]byte(row.ToolPolicies), &in.ToolPolicies)
	var config struct {
		ContextTokens int              `json:"context_tokens"`
		RAG           AgentRAGConfig   `json:"rag"`
		MCP           []AgentMCPConfig `json:"mcp"`
	}
	if json.Unmarshal([]byte(row.ConfigSnapshot), &config) == nil {
		in.ContextTokens = config.ContextTokens
		in.RAG = config.RAG
		in.MCP = config.MCP
	}
	var model agentModelSnapshot
	if json.Unmarshal([]byte(row.ModelSnapshot), &model) == nil {
		in.Temperature = &model.Temperature
	}
	return in
}

func (s *AgentService) RollbackAgentVersion(actor *Identity, agentID int64, version int, note string) (*store.AgentVersion, error) {
	target, err := s.GetAgentVersion(actor, agentID, version)
	if err != nil {
		return nil, err
	}
	agent, err := s.GetAgent(actor, agentID)
	if err != nil {
		return nil, err
	}
	if agent.LatestVersion == version {
		return nil, fmt.Errorf("%w: 目标版本已是当前版本", ErrConflict)
	}
	in := agentVersionInputFromSnapshot(target)
	in.Note = strings.TrimSpace(note)
	if in.Note == "" {
		in.Note = fmt.Sprintf("Rollback to v%d", version)
	}
	return s.publishAgentVersion(actor, agentID, in, target)
}

func (s *AgentService) SetAgentEnabled(actor *Identity, agentID int64, enabled bool) error {
	if err := authorizeAgentWrite(actor); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var agent store.Agent
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&agent, agentID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if agent.Enabled == enabled {
			return fmt.Errorf("%w: Agent 已处于目标启停状态", ErrConflict)
		}
		if err := authorizeProjectResource(tx, actor, agent.ProjectID, ResCases, ScopeWrite); err != nil {
			return err
		}
		return tx.Model(&store.Agent{}).Where("id = ?", agentID).Updates(map[string]any{"enabled": enabled, "updated_at": s.timestamp()}).Error
	})
}

func (s *AgentService) CloneAgent(actor *Identity, agentID int64, name string) (*store.Agent, error) {
	source, err := s.GetAgent(actor, agentID)
	if err != nil {
		return nil, err
	}
	latest, err := s.GetAgentVersion(actor, agentID, source.LatestVersion)
	if err != nil {
		return nil, err
	}
	in := agentVersionInputFromSnapshot(latest)
	in.Note = fmt.Sprintf("Copied from %s v%d", source.Name, source.LatestVersion)
	return s.CreateAgent(actor, AgentInput{ProjectID: source.ProjectID, Kind: source.Kind, Name: name, Description: source.Description, Version: in})
}

func (s *AgentService) TrialRunAgent(actor *Identity, in AgentInput) (*AgentTrialResult, error) {
	if err := authorizeProjectResource(s.db, actor, in.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	project, err := loadAgentProject(s.db, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if !project.CaseDesignerEnabled {
		return nil, fmt.Errorf("%w: 项目未启用 Case Designer", ErrConflict)
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 128 {
		return nil, fmt.Errorf("%w: Agent 名称非法", ErrInvalidArgument)
	}
	if in.Kind == "" {
		in.Kind = "case_designer"
	}
	if _, ok := agentKinds[in.Kind]; !ok {
		return nil, fmt.Errorf("%w: Agent 分类非法", ErrInvalidArgument)
	}
	normalized, err := normalizeAgentVersionInput(in.Version)
	if err != nil {
		return nil, err
	}
	now := s.timestamp()
	agent := store.Agent{ID: store.NewID(), ProjectID: in.ProjectID, Kind: in.Kind, Name: in.Name, Description: in.Description,
		LatestVersion: 1, Enabled: true, CreatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now}
	version, err := buildAgentVersion(s.db, in.ProjectID, agent.ID, 1, actor.UserID, normalized, now)
	if err != nil {
		return nil, err
	}
	estimated := (len([]rune(in.Description+normalized.SystemPrompt)) + 3) / 4
	return &AgentTrialResult{Agent: agent, Version: *version, Usage: AgentUsageEstimate{EstimatedInputTokens: estimated, EstimatedOutputTokens: normalized.MaxOutputTokens}}, nil
}

// AgentTrendPoint 是真实运行记录按 UTC 日聚合的趋势点。
type AgentTrendPoint struct {
	Date string `json:"date"`
	Runs int64  `json:"runs"`
}

type AgentOverview struct {
	Agent      store.Agent       `json:"agent"`
	Score      *float64          `json:"score"`
	RunsTotal  int64             `json:"runs_total"`
	Runs7d     int64             `json:"runs_7d"`
	Trend      []AgentTrendPoint `json:"trend"`
	ToolCount  int               `json:"tool_count"`
	SkillCount int               `json:"skill_count"`
	ModelName  string            `json:"model_name"`
}

func (s *AgentService) ListAgentOverviews(actor *Identity, projectID int64, kind string) ([]AgentOverview, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	if _, err := loadAgentProject(s.db, projectID); err != nil {
		return nil, err
	}
	query := s.db.Where("project_id = ?", projectID)
	if kind != "" {
		query = query.Where("kind = ?", kind)
	}
	var agents []store.Agent
	if err := query.Order("id DESC").Find(&agents).Error; err != nil {
		return nil, err
	}
	out := make([]AgentOverview, 0, len(agents))
	for _, agent := range agents {
		item := AgentOverview{Agent: agent, Trend: make([]AgentTrendPoint, 0)}
		s.db.Model(&store.AgentRun{}).Joins("JOIN agent_sessions ON agent_sessions.id = agent_runs.session_id").Where("agent_sessions.agent_id = ?", agent.ID).Count(&item.RunsTotal)
		today := s.timestamp().UTC().Truncate(24 * time.Hour)
		start := today.AddDate(0, 0, -6)
		s.db.Model(&store.AgentRun{}).Joins("JOIN agent_sessions ON agent_sessions.id = agent_runs.session_id").Where("agent_sessions.agent_id = ? AND agent_runs.created_at >= ?", agent.ID, start).Count(&item.Runs7d)
		dateExpr := "DATE(agent_runs.created_at)"
		if s.db.Dialector.Name() == "postgres" {
			dateExpr = "TO_CHAR(agent_runs.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')"
		}
		var daily []AgentTrendPoint
		if err := s.db.Model(&store.AgentRun{}).Joins("JOIN agent_sessions ON agent_sessions.id = agent_runs.session_id").
			Select(dateExpr+" AS date, COUNT(*) AS runs").
			Where("agent_sessions.agent_id = ? AND agent_runs.created_at >= ?", agent.ID, start).
			Group(dateExpr).Order(dateExpr).Scan(&daily).Error; err != nil {
			return nil, err
		}
		counts := map[string]int64{}
		for _, point := range daily {
			counts[point.Date] = point.Runs
		}
		for day := 0; day < 7; day++ {
			date := start.AddDate(0, 0, day).Format("2006-01-02")
			item.Trend = append(item.Trend, AgentTrendPoint{Date: date, Runs: counts[date]})
		}
		var latest store.AgentVersion
		if err := s.db.Where("agent_id = ? AND version = ?", agent.ID, agent.LatestVersion).First(&latest).Error; err == nil {
			var model agentModelSnapshot
			if json.Unmarshal([]byte(latest.ModelSnapshot), &model) == nil {
				item.ModelName = model.DisplayName
			}
			var policies map[string]ToolPolicy
			if json.Unmarshal([]byte(latest.ToolPolicies), &policies) == nil {
				for _, policy := range policies {
					if policy != PolicyDeny {
						item.ToolCount++
					}
				}
			}
		}
		var skills int64
		s.db.Model(&store.AgentSkillMount{}).Where("agent_id = ?", agent.ID).Count(&skills)
		item.SkillCount = int(skills)
		out = append(out, item)
	}
	return out, nil
}

type AgentVersionDiff struct {
	AgentID       int64    `json:"agent_id"`
	FromVersion   int      `json:"from_version"`
	ToVersion     int      `json:"to_version"`
	ChangedFields []string `json:"changed_fields"`
	UnifiedDiff   string   `json:"unified_diff"`
}

func agentVersionConfig(version *store.AgentVersion) map[string]any {
	if version.ConfigSnapshot != "" {
		var config map[string]any
		if json.Unmarshal([]byte(version.ConfigSnapshot), &config) == nil && config != nil {
			return config
		}
	}
	raw := func(value string) any {
		var decoded any
		if json.Unmarshal([]byte(value), &decoded) != nil {
			return nil
		}
		return decoded
	}
	return map[string]any{
		"system_prompt": version.SystemPrompt, "model": raw(version.ModelSnapshot),
		"tool_policies": raw(version.ToolPolicies), "max_steps": version.MaxSteps,
		"max_input_tokens": version.MaxInputTokens, "max_output_tokens": version.MaxOutputTokens,
		"approval_timeout_seconds": version.ApprovalTimeoutSeconds, "context_tokens": 0,
		"rag": AgentRAGConfig{DocumentIDs: []int64{}, TopK: 4}, "mcp": []AgentMCPConfig{},
		"skills": raw(version.SkillSnapshot),
	}
}

func normalizedAgentVersionConfig(version *store.AgentVersion) string {
	encoded, _ := json.MarshalIndent(agentVersionConfig(version), "", "  ")
	return string(encoded)
}

func unifiedAgentVersionDiff(from, to *store.AgentVersion) string {
	fromText := normalizedAgentVersionConfig(from)
	toText := normalizedAgentVersionConfig(to)
	if fromText == toText {
		return ""
	}
	lines := diffSkillLines(fromText, toText)
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/agent-version-%d.json\n+++ b/agent-version-%d.json\n", from.Version, to.Version)
	fmt.Fprintf(&out, "@@ -1,%d +1,%d @@\n", len(strings.Split(fromText, "\n")), len(strings.Split(toText, "\n")))
	for _, line := range lines {
		prefix := " "
		if line.Type == "add" {
			prefix = "+"
		} else if line.Type == "remove" {
			prefix = "-"
		}
		out.WriteString(prefix + line.Text + "\n")
	}
	return out.String()
}

func (s *AgentService) DiffAgentVersions(actor *Identity, agentID int64, fromVersion, toVersion int) (*AgentVersionDiff, error) {
	if fromVersion <= 0 || toVersion <= 0 {
		return nil, fmt.Errorf("%w: diff versions must be positive", ErrInvalidArgument)
	}
	from, err := s.GetAgentVersion(actor, agentID, fromVersion)
	if err != nil {
		return nil, err
	}
	to, err := s.GetAgentVersion(actor, agentID, toVersion)
	if err != nil {
		return nil, err
	}
	fromConfig := agentVersionConfig(from)
	toConfig := agentVersionConfig(to)
	changed := make([]string, 0)
	for field := range fromConfig {
		if !reflect.DeepEqual(fromConfig[field], toConfig[field]) {
			changed = append(changed, field)
		}
	}
	sort.Strings(changed)
	return &AgentVersionDiff{AgentID: agentID, FromVersion: fromVersion, ToVersion: toVersion, ChangedFields: changed, UnifiedDiff: unifiedAgentVersionDiff(from, to)}, nil
}

var agentMCPHTTPClient = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

// TestMCP 只探测提交的 endpoint，不读取 Vault 秘密，也不把响应体透出到 API。
func (s *AgentService) TestMCP(actor *Identity, agentID int64, endpoint string) error {
	_, err := s.GetAgent(actor, agentID)
	if err != nil {
		return err
	}
	if len(endpoint) > 2048 {
		return fmt.Errorf("%w: MCP endpoint 过长", ErrInvalidArgument)
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("%w: MCP endpoint 非法", ErrInvalidArgument)
	}
	resp, err := agentMCPHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("MCP 连接失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return fmt.Errorf("MCP 返回状态 %d", resp.StatusCode)
	}
	return nil
}
