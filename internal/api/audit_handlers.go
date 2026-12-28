package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

func auditQueryFromParams(params ListAuditEventsParams) service.AuditQuery {
	in := service.AuditQuery{Limit: 50}
	if params.Source != nil {
		in.Source = string(*params.Source)
	}
	if params.Status != nil {
		in.Status = *params.Status
	}
	if params.Q != nil {
		in.Search = *params.Q
	}
	if params.From != nil {
		in.From = params.From
	}
	if params.To != nil {
		in.To = params.To
	}
	if params.Limit != nil {
		in.Limit = *params.Limit
	}
	if params.Offset != nil {
		in.Offset = *params.Offset
	}
	return in
}
func (s *Server) GetAuditOverview(c *gin.Context, projectID int64, params GetAuditOverviewParams) {
	in := service.AuditQuery{Limit: 50}
	if params.From != nil {
		in.From = params.From
	}
	if params.To != nil {
		in.To = params.To
	}
	result, err := s.Audit.Overview(actorV21(c), projectID, in)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
func (s *Server) ListAuditEvents(c *gin.Context, projectID int64, params ListAuditEventsParams) {
	result, err := s.Audit.Events(actorV21(c), projectID, auditQueryFromParams(params))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
