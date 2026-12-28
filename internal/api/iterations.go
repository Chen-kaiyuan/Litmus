package api

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

func iterationPathID(c *gin.Context, raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, Error{Message: "id must be a positive integer"})
		return 0, false
	}
	return id, true
}

func (s *Server) ListIterationTasks(c *gin.Context, projectID PathProjectId, params ListIterationTasksParams) {
	var agentID int64
	if params.AgentId != nil {
		agentID = *params.AgentId
	}
	status := ""
	if params.Status != nil {
		status = *params.Status
	}
	tasks, err := s.Iterations.ListTasks(actorV21(c), projectID, agentID, status)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, tasks)
}

func (s *Server) CreateIterationTask(c *gin.Context, projectID PathProjectId) {
	var body CreateIterationTaskJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input, err := evalConvert[service.CreateIterationTaskInput](body)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input.ProjectID = projectID
	task, err := s.Iterations.CreateTask(actorV21(c), input)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, task)
}

func (s *Server) GetIterationTask(c *gin.Context, rawID IdPathParam) {
	id, ok := iterationPathID(c, rawID)
	if !ok {
		return
	}
	view, err := s.Iterations.GetTask(actorV21(c), id)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, view)
}

func (s *Server) RunIterationRound(c *gin.Context, rawID IdPathParam) {
	id, ok := iterationPathID(c, rawID)
	if !ok {
		return
	}
	var body RunIterationRoundJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input, err := evalConvert[service.RunIterationRoundInput](body)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input.Outputs = map[int64]string{}
	if body.Outputs != nil {
		for rawItemID, output := range *body.Outputs {
			itemID, parseErr := strconv.ParseInt(rawItemID, 10, 64)
			if parseErr != nil || itemID <= 0 {
				c.JSON(http.StatusBadRequest, Error{Message: "outputs keys must be eval item IDs"})
				return
			}
			input.Outputs[itemID] = output
		}
	}
	view, err := s.Iterations.RunRound(c.Request.Context(), actorV21(c), id, input)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, view)
}

func (s *Server) GetIterationRound(c *gin.Context, rawID IdPathParam, roundID int64) {
	taskID, ok := iterationPathID(c, rawID)
	if !ok {
		return
	}
	view, err := s.Iterations.GetRound(actorV21(c), roundID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if view.Round.IterationTaskID != taskID {
		writeServiceError(c, service.ErrNotFound)
		return
	}
	evalWriteJSON(c, http.StatusOK, view)
}

func (s *Server) CheckIterationDrift(c *gin.Context, rawID IdPathParam) {
	id, ok := iterationPathID(c, rawID)
	if !ok {
		return
	}
	var body CheckIterationDriftJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	task, err := s.Iterations.CheckDrift(actorV21(c), id, body.InputArtifacts)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, task)
}

func (s *Server) ApplyIterationRound(c *gin.Context, rawID IdPathParam, roundID int64) {
	id, ok := iterationPathID(c, rawID)
	if !ok {
		return
	}
	view, err := s.Iterations.GetTask(actorV21(c), id)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if view.Task.BestRoundID == nil || *view.Task.BestRoundID != roundID {
		writeServiceError(c, service.ErrConflict)
		return
	}
	version, err := s.Iterations.Apply(actorV21(c), id)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, version)
}
