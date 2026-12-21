package api

import "github.com/gin-gonic/gin"

func (s *Server) ListAgentEvents(c *gin.Context, sessionID Id, params ListAgentEventsParams) {
	agentAPIInactive(c)
}

func (s *Server) StreamAgentEvents(c *gin.Context, sessionID Id, params StreamAgentEventsParams) {
	agentAPIInactive(c)
}
