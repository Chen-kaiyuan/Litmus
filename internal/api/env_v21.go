package api

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func testEnvMap(env store.TestEnv) gin.H {
	return gin.H{
		"id": strconv.FormatInt(env.ID, 10), "project_id": strconv.FormatInt(env.ProjectID, 10),
		"name": env.Name, "type": env.EnvType, "host": env.Host, "port": env.Port,
		"username": env.Username, "status": env.Status, "executor_type": env.ExecutorType,
		"vault_ref": env.VaultRef, "network": env.Network, "archived": env.Archived,
		"created_by": strconv.FormatInt(env.CreatedBy, 10), "created_at": env.CreatedAt,
	}
}

func testEnvInput(body TestEnvRequest) service.ExecutionEnvInput {
	input := service.ExecutionEnvInput{Name: body.Name, Host: body.Host}
	if body.Username != nil {
		input.Username = *body.Username
	}
	if body.Port != nil {
		input.Port = *body.Port
	}
	if body.VaultRef != nil {
		input.VaultRef = *body.VaultRef
	}
	if body.Network != nil {
		input.Network = *body.Network
	}
	if body.Type != nil {
		input.EnvType = *body.Type
	}
	if body.Status != nil {
		input.Status = string(*body.Status)
	}
	if body.ExecutorType != nil {
		input.ExecutorType = *body.ExecutorType
	}
	return input
}

func (s *Server) ListTestEnvs(c *gin.Context, projectID PathProjectId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	items, err := s.Agents.ListEnvs(actorV21(c), projectID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	out := make([]gin.H, 0, len(items))
	for _, env := range items {
		out = append(out, testEnvMap(env))
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

func (s *Server) CreateTestEnv(c *gin.Context, projectID PathProjectId) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body CreateTestEnvJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	input := testEnvInput(TestEnvRequest(body))
	input.ProjectID = projectID
	env, err := s.Agents.CreateEnv(actorV21(c), input)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, testEnvMap(*env))
}

func (s *Server) UpdateTestEnv(c *gin.Context, envID int64) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body UpdateTestEnvJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	env, err := s.Agents.UpdateEnv(actorV21(c), envID, testEnvInput(TestEnvRequest(body)))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, testEnvMap(*env))
}

func (s *Server) SetTestEnvArchived(c *gin.Context, envID int64) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var body SetTestEnvArchivedJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求 JSON 非法"})
		return
	}
	env, err := s.Agents.SetEnvArchived(actorV21(c), envID, body.Archived)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, testEnvMap(*env))
}

func (s *Server) GetTestEnvUsage(c *gin.Context, envID int64) {
	if !middleware.RequireIdentity(c) {
		return
	}
	usage, err := s.Agents.GetEnvUsage(actorV21(c), envID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	agentIDs := make([]string, len(usage.AgentIDs))
	for i, id := range usage.AgentIDs {
		agentIDs[i] = strconv.FormatInt(id, 10)
	}
	planIDs := make([]string, len(usage.PlanIDs))
	for i, id := range usage.PlanIDs {
		planIDs[i] = strconv.FormatInt(id, 10)
	}
	c.JSON(http.StatusOK, gin.H{"agent_ids": agentIDs, "plan_ids": planIDs, "can_archive": usage.CanArchive})
}
