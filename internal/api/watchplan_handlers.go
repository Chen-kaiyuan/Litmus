package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

func watchPlanInput(projectID PathProjectId, body WatchPlanInput) service.WatchPlanInput {
	in := service.WatchPlanInput{ProjectID: projectID, AgentID: mustWatchID(body.AgentId), TestEnvID: mustWatchID(body.TestEnvId), Name: body.Name, TriggerType: string(body.TriggerType), ScheduleType: string(body.ScheduleType), Timezone: body.Timezone, Enabled: body.Enabled}
	if body.CronExpression != nil {
		in.CronExpression = *body.CronExpression
	}
	if body.WindowStart != nil {
		in.WindowStart = *body.WindowStart
	}
	if body.WindowEnd != nil {
		in.WindowEnd = *body.WindowEnd
	}
	if body.QualityGate != nil {
		in.QualityGate = *body.QualityGate
	}
	if body.WorkerLabels != nil {
		in.WorkerLabels = *body.WorkerLabels
	}
	return in
}
func mustWatchID(value string) int64 { id, _ := strconv.ParseInt(value, 10, 64); return id }
func watchEvidence(value *map[string]any) json.RawMessage {
	if value == nil {
		return nil
	}
	encoded, _ := json.Marshal(value)
	return encoded
}
func (s *Server) ListWatchPlans(c *gin.Context, projectID PathProjectId, params ListWatchPlansParams) {
	agentID, status := int64(0), ""
	if params.AgentId != nil {
		agentID = mustWatchID(*params.AgentId)
	}
	if params.Status != nil {
		status = *params.Status
	}
	items, err := s.Watchplans.List(actorV21(c), int64(projectID))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	filtered := make([]service.WatchPlanView, 0, len(items))
	for _, item := range items {
		if agentID > 0 && item.AgentID != agentID {
			continue
		}
		if status == "enabled" && !item.Enabled || status == "disabled" && item.Enabled {
			continue
		}
		filtered = append(filtered, item)
	}
	evalWriteJSON(c, http.StatusOK, filtered)
}
func (s *Server) CreateWatchPlan(c *gin.Context, projectID PathProjectId) {
	var body WatchPlanInput
	if err := c.ShouldBindJSON(&body); err != nil {
		writeServiceError(c, fmt.Errorf("%w: %v", service.ErrInvalidArgument, err))
		return
	}
	item, err := s.Watchplans.Create(actorV21(c), watchPlanInput(int64(projectID), body))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, item)
}
func (s *Server) UpdateWatchPlan(c *gin.Context, id IdPathParam) {
	var body WatchPlanInput
	if err := c.ShouldBindJSON(&body); err != nil {
		writeServiceError(c, fmt.Errorf("%w: %v", service.ErrInvalidArgument, err))
		return
	}
	item, err := s.Watchplans.Update(actorV21(c), mustWatchID(string(id)), watchPlanInput(0, body))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, item)
}
func (s *Server) DeleteWatchPlan(c *gin.Context, id IdPathParam) {
	if err := s.Watchplans.Delete(actorV21(c), mustWatchID(string(id))); err != nil {
		writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
func (s *Server) SetWatchPlanEnabled(c *gin.Context, id IdPathParam) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeServiceError(c, fmt.Errorf("%w: %v", service.ErrInvalidArgument, err))
		return
	}
	if err := s.Watchplans.SetEnabled(actorV21(c), mustWatchID(string(id)), body.Enabled); err != nil {
		writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
func (s *Server) TriggerWatchPlan(c *gin.Context, id IdPathParam) {
	var body WatchTriggerInput
	if err := c.ShouldBindJSON(&body); err != nil {
		writeServiceError(c, fmt.Errorf("%w: %v", service.ErrInvalidArgument, err))
		return
	}
	in := service.WatchTriggerInput{TriggerType: string(body.TriggerType), Input: watchEvidence(body.Input)}
	if body.EventKey != nil {
		in.EventKey = *body.EventKey
	}
	item, err := s.Watchplans.Trigger(actorV21(c), mustWatchID(string(id)), in)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusAccepted, item)
}
func (s *Server) StartNextWatchRun(c *gin.Context, id IdPathParam) {
	if err := s.Watchplans.StartNext(actorV21(c), mustWatchID(string(id))); err != nil {
		writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
func (s *Server) ListWatchRuns(c *gin.Context, id IdPathParam, params ListWatchRunsParams) {
	status, limit := "", 50
	if params.Status != nil {
		status = *params.Status
	}
	if params.Limit != nil {
		limit = *params.Limit
	}
	items, err := s.Watchplans.ListRuns(actorV21(c), mustWatchID(string(id)))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	filtered := make([]service.WatchRunView, 0, len(items))
	for _, item := range items {
		if status != "" && item.Status != status {
			continue
		}
		filtered = append(filtered, item)
		if len(filtered) >= limit {
			break
		}
	}
	evalWriteJSON(c, http.StatusOK, filtered)
}
func (s *Server) GetWatchRun(c *gin.Context, id IdPathParam) {
	item, err := s.Watchplans.GetRun(actorV21(c), mustWatchID(string(id)))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, item)
}
func (s *Server) CompleteWatchRun(c *gin.Context, id IdPathParam) {
	var body WatchCompleteInput
	if err := c.ShouldBindJSON(&body); err != nil {
		writeServiceError(c, fmt.Errorf("%w: %v", service.ErrInvalidArgument, err))
		return
	}
	in := service.WatchCompleteInput{Success: body.Success, Evidence: watchEvidence(body.Evidence)}
	if body.ErrorMessage != nil {
		in.ErrorMessage = *body.ErrorMessage
	}
	item, err := s.Watchplans.Complete(actorV21(c), mustWatchID(string(id)), in)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, item)
}
func (s *Server) AdvanceWatchRun(c *gin.Context, id IdPathParam) {
	var body WatchAdvanceInput
	if err := c.ShouldBindJSON(&body); err != nil {
		writeServiceError(c, fmt.Errorf("%w: %v", service.ErrInvalidArgument, err))
		return
	}
	in := service.WatchAdvanceInput{Phase: string(body.Phase), Success: body.Success, Evidence: watchEvidence(body.Evidence)}
	if body.ErrorMessage != nil {
		in.ErrorMessage = *body.ErrorMessage
	}
	if body.CandidateVersion != nil {
		in.CandidateVersion = *body.CandidateVersion
	}
	item, err := s.Watchplans.Advance(actorV21(c), mustWatchID(string(id)), in)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, item)
}
func (s *Server) CancelWatchRun(c *gin.Context, id IdPathParam) {
	if err := s.Watchplans.Cancel(actorV21(c), mustWatchID(string(id))); err != nil {
		writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
func (s *Server) AppendWatchRunEvidence(c *gin.Context, id IdPathParam) {
	var body WatchEvidenceInput
	if err := c.ShouldBindJSON(&body); err != nil {
		writeServiceError(c, fmt.Errorf("%w: %v", service.ErrInvalidArgument, err))
		return
	}
	if err := s.Watchplans.AppendEvidence(actorV21(c), mustWatchID(string(id)), watchEvidence(&body.Evidence)); err != nil {
		writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
