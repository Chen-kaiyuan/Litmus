package api

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func agentInfoOf(agent *store.Agent, latestVersionID int64) AgentInfo {
	return AgentInfo{Id: store.ID(agent.ID), ProjectId: store.ID(agent.ProjectID), Name: agent.Name, Description: agent.Description,
		LatestVersion: agent.LatestVersion, LatestVersionId: store.ID(latestVersionID), CreatedBy: store.ID(agent.CreatedBy), CreatedAt: agent.CreatedAt, UpdatedAt: agent.UpdatedAt}
}

func (s *Server) agentView(agent *store.Agent) (AgentInfo, error) {
	versionID, err := s.CaseDesigner.AgentVersionID(agent.ID, agent.LatestVersion)
	if err != nil {
		return AgentInfo{}, err
	}
	return agentInfoOf(agent, versionID), nil
}

func modelRuntimeSnapshotOf(raw string) ModelRuntimeSnapshot {
	var snapshot ModelRuntimeSnapshot
	_ = json.Unmarshal([]byte(raw), &snapshot)
	return snapshot
}

func agentToolPolicyPtr(policy AgentToolPolicy) *AgentToolPolicy {
	return &policy
}

func agentVersionInfoOf(version *store.AgentVersion) AgentVersionInfo {
	policies := AgentToolPolicies{
		ReadPrd: agentToolPolicyPtr(AgentToolPolicyAllow), FigmaContext: agentToolPolicyPtr(AgentToolPolicyAllow), SearchKnowledge: agentToolPolicyPtr(AgentToolPolicyAllow),
		ListModules: agentToolPolicyPtr(AgentToolPolicyAllow), ListCases: agentToolPolicyPtr(AgentToolPolicyAllow), GetCase: agentToolPolicyPtr(AgentToolPolicyAllow),
		ProposePlan: agentToolPolicyPtr(AgentToolPolicyAsk), CreateCase: agentToolPolicyPtr(AgentToolPolicyAsk),
	}
	_ = json.Unmarshal([]byte(version.ToolPolicies), &policies)
	return AgentVersionInfo{Id: store.ID(version.ID), AgentId: store.ID(version.AgentID), Version: version.Version,
		SystemPrompt: version.SystemPrompt, ModelId: store.ID(version.ModelID), ModelSnapshot: modelRuntimeSnapshotOf(version.ModelSnapshot),
		ToolPolicies: policies, MaxSteps: version.MaxSteps, MaxInputTokens: version.MaxInputTokens, MaxOutputTokens: version.MaxOutputTokens,
		ApprovalTimeoutSeconds: version.ApprovalTimeoutSeconds, CreatedBy: store.ID(version.CreatedBy), CreatedAt: version.CreatedAt}
}

var agentToolPolicyKeys = map[string]bool{
	"read_prd": true, "figma_context": true, "search_knowledge": true,
	"list_modules": true, "list_cases": true, "get_case": true,
	"propose_plan": true, "create_case": true,
}

func parseAgentToolPolicies(raw []byte, createBody bool) (map[string]service.ToolPolicy, error) {
	current := json.RawMessage(raw)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(current, &fields); err != nil {
		return nil, err
	}
	if createBody {
		versionRaw, ok := fields["version"]
		if !ok {
			return nil, nil
		}
		if err := json.Unmarshal(versionRaw, &fields); err != nil {
			return nil, err
		}
	}
	policiesRaw, ok := fields["tool_policies"]
	if !ok || string(policiesRaw) == "null" {
		return map[string]service.ToolPolicy{}, nil
	}
	var rawPolicies map[string]json.RawMessage
	if err := json.Unmarshal(policiesRaw, &rawPolicies); err != nil {
		return nil, err
	}
	policies := make(map[string]service.ToolPolicy, len(rawPolicies))
	for key, valueRaw := range rawPolicies {
		if !agentToolPolicyKeys[key] {
			return nil, service.ErrInvalidArgument
		}
		var value string
		if err := json.Unmarshal(valueRaw, &value); err != nil {
			return nil, err
		}
		policies[key] = service.ToolPolicy(value)
	}
	return policies, nil
}

func agentVersionInputOf(in AgentVersionInput, policies map[string]service.ToolPolicy) service.AgentVersionInput {
	return service.AgentVersionInput{SystemPrompt: in.SystemPrompt, ModelID: int64(in.ModelId), ToolPolicies: policies,
		MaxSteps: in.MaxSteps, MaxInputTokens: in.MaxInputTokens, MaxOutputTokens: in.MaxOutputTokens, ApprovalTimeoutSeconds: derefInt(in.ApprovalTimeoutSeconds, 900)}
}

func agentString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefInt(value *int, fallback int) int {
	if value == nil {
		return fallback
	}
	return *value
}

func (s *Server) ListAgents(c *gin.Context, projectID Id) {
	agents, err := s.CaseDesigner.ListAgents(middleware.GetIdentity(c), int64(projectID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	items := make([]AgentInfo, 0, len(agents))
	for i := range agents {
		item, err := s.agentView(&agents[i])
		if err != nil {
			respondAgentError(c, s, err)
			return
		}
		items = append(items, item)
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) CreateAgent(c *gin.Context, projectID Id) {
	var req CreateAgentRequest
	body, err := c.GetRawData()
	if err != nil || json.Unmarshal(body, &req) != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "Agent 请求参数非法"})
		return
	}
	policies, err := parseAgentToolPolicies(body, true)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "tool_policies 仅支持白名单工具名"})
		return
	}
	agent, err := s.Agents.CreateAgent(middleware.GetIdentity(c), service.AgentInput{ProjectID: int64(projectID), Name: req.Name, Description: agentString(req.Description), Version: agentVersionInputOf(req.Version, policies)})
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	view, err := s.agentView(agent)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, view)
}

func (s *Server) GetAgent(c *gin.Context, agentID Id) {
	agent, err := s.CaseDesigner.GetAgent(middleware.GetIdentity(c), int64(agentID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	view, err := s.agentView(agent)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *Server) ListAgentVersions(c *gin.Context, agentID Id) {
	versions, err := s.CaseDesigner.ListAgentVersions(middleware.GetIdentity(c), int64(agentID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	items := make([]AgentVersionInfo, 0, len(versions))
	for i := range versions {
		items = append(items, agentVersionInfoOf(&versions[i]))
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) PublishAgentVersion(c *gin.Context, agentID Id) {
	var req AgentVersionInput
	body, err := c.GetRawData()
	if err != nil || json.Unmarshal(body, &req) != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "AgentVersion 请求参数非法"})
		return
	}
	policies, err := parseAgentToolPolicies(body, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "tool_policies 仅支持白名单工具名"})
		return
	}
	version, err := s.Agents.PublishVersion(middleware.GetIdentity(c), int64(agentID), agentVersionInputOf(req, policies))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, agentVersionInfoOf(version))
}

func respondAgentError(c *gin.Context, s *Server, err error) {
	if !respondServiceError(c, err) {
		s.internalError(c, err)
	}
}
