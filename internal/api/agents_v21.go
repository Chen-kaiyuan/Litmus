package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func actorV21(c *gin.Context) *service.Identity { return middleware.GetIdentity(c) }

func writeServiceError(c *gin.Context, err error) {
	if !respondServiceError(c, err) {
		s := &Server{}
		s.internalError(c, err)
	}
}

func agentV21AgentMap(agent store.Agent) gin.H {
	return gin.H{
		"id": strconv.FormatInt(agent.ID, 10), "project_id": strconv.FormatInt(agent.ProjectID, 10),
		"name": agent.Name, "kind": agent.Kind, "description": agent.Description,
		"current_version": agent.LatestVersion, "enabled": agent.Enabled,
		"created_by": strconv.FormatInt(agent.CreatedBy, 10), "created_at": agent.CreatedAt, "updated_at": agent.UpdatedAt,
	}
}

func agentV21VersionMap(version store.AgentVersion) gin.H {
	var config struct {
		ContextTokens int                      `json:"context_tokens"`
		RAG           service.AgentRAGConfig   `json:"rag"`
		MCP           []service.AgentMCPConfig `json:"mcp"`
	}
	_ = json.Unmarshal([]byte(version.ConfigSnapshot), &config)
	var model struct {
		Temperature float64 `json:"temperature"`
	}
	_ = json.Unmarshal([]byte(version.ModelSnapshot), &model)
	var policies map[string]string
	_ = json.Unmarshal([]byte(version.ToolPolicies), &policies)
	var skillSnapshot []struct {
		SkillID int64 `json:"skill_id"`
	}
	_ = json.Unmarshal([]byte(version.SkillSnapshot), &skillSnapshot)
	skillIDs := make([]int64, 0, len(skillSnapshot))
	for _, item := range skillSnapshot {
		skillIDs = append(skillIDs, item.SkillID)
	}
	return gin.H{
		"id": strconv.FormatInt(version.ID, 10), "agent_id": strconv.FormatInt(version.AgentID, 10),
		"version": version.Version, "note": version.Note, "system_prompt": version.SystemPrompt,
		"model_id": strconv.FormatInt(version.ModelID, 10), "temperature": model.Temperature,
		"context_tokens": config.ContextTokens, "tool_policies": policies,
		"max_steps": version.MaxSteps, "max_input_tokens": version.MaxInputTokens, "max_output_tokens": version.MaxOutputTokens,
		"approval_timeout_seconds": version.ApprovalTimeoutSeconds, "skill_ids": skillIDs,
		"rag": config.RAG, "mcp": config.MCP, "created_by": strconv.FormatInt(version.CreatedBy, 10), "created_at": version.CreatedAt,
	}
}

func agentV21OverviewMap(item service.AgentOverview) gin.H {
	out := agentV21AgentMap(item.Agent)
	out["model_name"] = item.ModelName
	out["score"] = item.Score
	out["runs_total"] = item.RunsTotal
	out["runs_7d"] = item.Runs7d
	out["trend"] = item.Trend
	out["tool_count"] = item.ToolCount
	out["skill_count"] = item.SkillCount
	return out
}

func agentV21RAG(rag *AgentV21RAG) service.AgentRAGConfig {
	if rag == nil {
		return service.AgentRAGConfig{}
	}
	return service.AgentRAGConfig{DocumentIDs: int64Slice(rag.DocumentIds), TopK: intValue(rag.TopK), Enabled: len(int64Slice(rag.DocumentIds)) > 0}
}

func agentV21MCP(items *[]AgentV21MCP) []service.AgentMCPConfig {
	if items == nil {
		return nil
	}
	out := make([]service.AgentMCPConfig, 0, len(*items))
	for _, item := range *items {
		out = append(out, service.AgentMCPConfig{Name: item.Name, Endpoint: item.Endpoint, SecretRef: stringValue(item.SecretRef)})
	}
	return out
}

func agentV21Policies[T ~string](input map[string]T) map[string]service.ToolPolicy {
	out := make(map[string]service.ToolPolicy, len(input))
	for name, policy := range input {
		out[name] = service.ToolPolicy(policy)
	}
	return out
}

func agentV21Request(body CreateAgentV21JSONBody) service.AgentVersionInput {
	return service.AgentVersionInput{
		SystemPrompt: body.SystemPrompt, ModelID: body.ModelId, Temperature: float64Ptr(body.Temperature),
		ContextTokens: intValue(body.ContextTokens), ToolPolicies: agentV21Policies(body.ToolPolicies),
		MaxSteps: intValue(body.MaxSteps), MaxInputTokens: intValue(body.MaxInputTokens), MaxOutputTokens: intValue(body.MaxOutputTokens),
		ApprovalTimeoutSeconds: intValue(body.ApprovalTimeoutSeconds), Note: stringValue(body.Note), SkillIDs: int64Slice(body.SkillIds),
		RAG: agentV21RAG(body.Rag), MCP: agentV21MCP(body.Mcp),
	}
}

func agentV21VersionRequest(body AgentV21VersionRequest) service.AgentVersionInput {
	return service.AgentVersionInput{
		SystemPrompt: body.SystemPrompt, ModelID: body.ModelId, Temperature: float64Ptr(body.Temperature),
		ContextTokens: intValue(body.ContextTokens), ToolPolicies: agentV21Policies(body.ToolPolicies),
		MaxSteps: intValue(body.MaxSteps), MaxInputTokens: intValue(body.MaxInputTokens), MaxOutputTokens: intValue(body.MaxOutputTokens),
		ApprovalTimeoutSeconds: intValue(body.ApprovalTimeoutSeconds), Note: stringValue(body.Note), SkillIDs: int64Slice(body.SkillIds),
		RAG: agentV21RAG(body.Rag), MCP: agentV21MCP(body.Mcp),
	}
}

func (s *Server) ListAgentV21(c *gin.Context, projectID PathProjectId, params ListAgentV21Params) {
	if !middleware.RequireIdentity(c) {
		return
	}
	items, err := s.Agents.ListAgentOverviews(actorV21(c), projectID, stringValue(params.Kind))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	out := make([]gin.H, 0, len(items))
	for _, item := range items {
		out = append(out, agentV21OverviewMap(item))
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

func (s *Server) CreateAgentV21(c *gin.Context, projectID PathProjectId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body CreateAgentV21JSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	kind := "custom"
	if body.Kind != nil {
		kind = string(*body.Kind)
	}
	agent, err := s.Agents.CreateAgent(actorV21(c), service.AgentInput{
		ProjectID: projectID, Name: body.Name, Kind: kind, Description: stringValue(body.Description), Version: agentV21Request(CreateAgentV21JSONBody(body)),
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	version, err := s.Agents.GetAgentVersion(actorV21(c), agent.ID, 1)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"agent": agentV21AgentMap(*agent), "version": agentV21VersionMap(*version)})
}

func (s *Server) GetAgentV21(c *gin.Context, agentID AgentId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	agent, err := s.Agents.GetAgent(actorV21(c), agentID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	version, err := s.Agents.GetAgentVersion(actorV21(c), agentID, agent.LatestVersion)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"agent": agentV21AgentMap(*agent), "version": agentV21VersionMap(*version)})
}

func (s *Server) ListAgentV21Versions(c *gin.Context, agentID AgentId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	versions, err := s.Agents.ListAgentVersions(actorV21(c), agentID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	out := make([]gin.H, 0, len(versions))
	for _, version := range versions {
		out = append(out, agentV21VersionMap(version))
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

func (s *Server) PublishAgentV21Version(c *gin.Context, agentID AgentId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body PublishAgentV21VersionJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	version, err := s.Agents.PublishVersion(actorV21(c), agentID, agentV21VersionRequest(AgentV21VersionRequest(body)))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, agentV21VersionMap(*version))
}

func (s *Server) RollbackAgentV21Version(c *gin.Context, agentID AgentId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body RollbackAgentV21VersionJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	version, err := s.Agents.RollbackAgentVersion(actorV21(c), agentID, body.Version, "")
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, agentV21VersionMap(*version))
}

func (s *Server) SetAgentV21Enabled(c *gin.Context, agentID AgentId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body SetAgentV21EnabledJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	err := s.Agents.SetAgentEnabled(actorV21(c), agentID, body.Enabled)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	agent, err := s.Agents.GetAgent(actorV21(c), agentID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, agentV21AgentMap(*agent))
}

func (s *Server) CloneAgentV21(c *gin.Context, agentID AgentId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body CloneAgentV21JSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	agent, err := s.Agents.CloneAgent(actorV21(c), agentID, body.Name)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, agentV21AgentMap(*agent))
}

func (s *Server) DiffAgentV21Versions(c *gin.Context, agentID AgentId, params DiffAgentV21VersionsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	diff, err := s.Agents.DiffAgentVersions(actorV21(c), agentID, params.From, params.To)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, AgentV21DiffResponse{
		AgentId: Id(diff.AgentID), FromVersion: diff.FromVersion,
		ToVersion: diff.ToVersion, ChangedFields: diff.ChangedFields, UnifiedDiff: diff.UnifiedDiff,
	})
}

func (s *Server) TestAgentV21MCP(c *gin.Context, agentID AgentId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body TestAgentV21MCPJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	if err := s.Agents.TestMCP(actorV21(c), agentID, body.Endpoint); err != nil {
		if errors.Is(err, service.ErrInvalidArgument) {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusUnprocessableEntity, Error{Message: "MCP 连接失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) TrialAgentV21(c *gin.Context, projectID PathProjectId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body TrialAgentV21JSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	// Trial 与真实创建共用字段校验/快照预算，但不持久化 Agent/Version。
	request := service.AgentVersionInput{
		SystemPrompt: body.SystemPrompt, ModelID: body.ModelId, Temperature: float64Ptr(body.Temperature),
		ContextTokens: intValue(body.ContextTokens), ToolPolicies: agentV21Policies(body.ToolPolicies),
		MaxSteps: intValue(body.MaxSteps), MaxInputTokens: intValue(body.MaxInputTokens), MaxOutputTokens: intValue(body.MaxOutputTokens),
		ApprovalTimeoutSeconds: intValue(body.ApprovalTimeoutSeconds), Note: stringValue(body.Note), SkillIDs: int64Slice(body.SkillIds),
		RAG: agentV21RAG(body.Rag), MCP: agentV21MCP(body.Mcp),
	}
	result, err := s.Agents.TrialRunAgent(actorV21(c), service.AgentInput{ProjectID: projectID, Name: body.Name, Kind: stringValue(body.Kind), Description: stringValue(body.Description), Version: request})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, AgentV21TrialResponse{
		Agent: agentV21AgentMap(result.Agent), Version: agentV21VersionMap(result.Version),
		DryRun: true, Budget: Sufficient,
		Warnings:             []string{"dry-run 仅校验草稿并估算用量，不调用模型、不写入数据库"},
		Usage:                AgentV21TrialUsage{EstimatedInputTokens: int64(result.Usage.EstimatedInputTokens), EstimatedOutputTokens: int64(result.Usage.EstimatedOutputTokens)},
		EstimatedInputTokens: int64(result.Usage.EstimatedInputTokens), EstimatedOutputTokens: int64(result.Usage.EstimatedOutputTokens),
	})
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func intValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func int64Slice(value *[]int64) []int64 {
	if value == nil {
		return nil
	}
	return *value
}

func float64Ptr(value *float32) *float64 {
	if value == nil {
		return nil
	}
	converted := float64(*value)
	return &converted
}
