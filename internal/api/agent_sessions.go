package api

import "github.com/gin-gonic/gin"

func (s *Server) ListAgentSessions(c *gin.Context, projectID Id, params ListAgentSessionsParams) {
	agentAPIInactive(c)
}

func (s *Server) CreateAgentSession(c *gin.Context, projectID Id) {
	agentAPIInactive(c)
}

func (s *Server) GetAgentSession(c *gin.Context, sessionID Id) {
	agentAPIInactive(c)
}

func (s *Server) CreateAgentRun(c *gin.Context, sessionID Id) {
	agentAPIInactive(c)
}

func (s *Server) CancelAgentRun(c *gin.Context, sessionID Id) {
	agentAPIInactive(c)
}

func (s *Server) ListPendingActions(c *gin.Context, sessionID Id) {
	agentAPIInactive(c)
}

func (s *Server) DecidePendingAction(c *gin.Context, actionID Id) {
	agentAPIInactive(c)
}

func (s *Server) ListCaseDrafts(c *gin.Context, sessionID Id) {
	agentAPIInactive(c)
}

func (s *Server) DecideCaseDraft(c *gin.Context, actionID Id) {
	agentAPIInactive(c)
}

func (s *Server) ListSessionFiles(c *gin.Context, sessionID Id) {
	agentAPIInactive(c)
}

func (s *Server) UploadSessionFile(c *gin.Context, sessionID Id) {
	agentAPIInactive(c)
}

func (s *Server) DownloadSessionFile(c *gin.Context, fileID Id) {
	agentAPIInactive(c)
}
