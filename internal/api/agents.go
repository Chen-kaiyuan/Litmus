package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func agentAPIInactive(c *gin.Context) {
	c.JSON(http.StatusNotImplemented, Error{Message: "agent_api_not_active"})
}

func (s *Server) ListAgents(c *gin.Context, projectID Id) {
	agentAPIInactive(c)
}

func (s *Server) CreateAgent(c *gin.Context, projectID Id) {
	agentAPIInactive(c)
}

func (s *Server) GetAgent(c *gin.Context, agentID Id) {
	agentAPIInactive(c)
}

func (s *Server) ListAgentVersions(c *gin.Context, agentID Id) {
	agentAPIInactive(c)
}

func (s *Server) PublishAgentVersion(c *gin.Context, agentID Id) {
	agentAPIInactive(c)
}
