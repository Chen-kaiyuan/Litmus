package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func sessionInstructionInfoOf(item store.AgentSessionInstruction) SessionInstructionInfo {
	return SessionInstructionInfo{
		Id: store.ID(item.ID), SessionId: store.ID(item.SessionID), RunId: store.ID(item.RunID),
		ClientRequestId: item.ClientRequestID, Input: item.Input, Status: SessionInstructionInfoStatus(item.Status),
		CreatedBy: store.ID(item.CreatedBy), CreatedAt: item.CreatedAt,
		InjectedAt: item.InjectedAt, DeliveredAt: item.DeliveredAt, CancelledAt: item.CancelledAt,
	}
}

func (s *Server) QueueSessionInstruction(c *gin.Context, sessionId Id) {
	if s.Instructions == nil {
		s.internalError(c, errors.New("session instruction service not configured"))
		return
	}
	var body QueueSessionInstructionJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		respondAgentError(c, s, service.ErrInvalidArgument)
		return
	}
	item, err := s.Instructions.Queue(middleware.GetIdentity(c), int64(sessionId), service.QueueAgentInstructionInput{Input: body.Input, ClientRequestID: body.ClientRequestId})
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, sessionInstructionInfoOf(*item))
}

func (s *Server) ListSessionInstructions(c *gin.Context, sessionId Id, params ListSessionInstructionsParams) {
	if s.Instructions == nil {
		s.internalError(c, errors.New("session instruction service not configured"))
		return
	}
	limit, offset := 50, 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	if params.Offset != nil {
		offset = *params.Offset
	}
	page, err := s.Instructions.List(middleware.GetIdentity(c), int64(sessionId), limit, offset)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	items := make([]SessionInstructionInfo, len(page.Items))
	for index, item := range page.Items {
		items[index] = sessionInstructionInfoOf(item)
	}
	c.JSON(http.StatusOK, SessionInstructionListResponse{Items: items, Total: int(page.Total), Limit: page.Limit, Offset: page.Offset})
}
