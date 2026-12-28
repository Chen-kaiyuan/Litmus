package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

func evalConvert[T any](input any) (T, error) {
	var output T
	data, err := json.Marshal(input)
	if err != nil {
		return output, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var raw any
	if err := decoder.Decode(&raw); err != nil {
		return output, err
	}
	normalizeEvalRequestIDs(raw, "")
	data, err = json.Marshal(raw)
	if err != nil {
		return output, err
	}
	decoder = json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	err = decoder.Decode(&output)
	return output, err
}

func normalizeEvalRequestIDs(value any, parent string) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if key == "id" || strings.HasSuffix(key, "_id") || strings.HasSuffix(key, "_ids") || parent == "bindings" {
				if text, ok := child.(string); ok {
					if text == "" {
						delete(typed, key)
						continue
					}
					if _, err := strconv.ParseUint(text, 10, 64); err == nil {
						typed[key] = json.Number(text)
						continue
					}
				}
			}
			normalizeEvalRequestIDs(child, key)
		}
	case []any:
		for index, child := range typed {
			if text, ok := child.(string); ok && (strings.HasSuffix(parent, "_ids") || parent == "bindings") {
				if _, err := strconv.ParseUint(text, 10, 64); err == nil {
					typed[index] = json.Number(text)
					continue
				}
			}
			normalizeEvalRequestIDs(child, parent)
		}
	}
}

func evalID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, Error{Message: "id must be a positive integer"})
		return 0, false
	}
	return id, true
}

func evalStringIDs(values []string) ([]int64, error) {
	ids := make([]int64, 0, len(values))
	for _, value := range values {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id <= 0 {
			return nil, strconv.ErrSyntax
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func evalWriteJSON(c *gin.Context, status int, input any) {
	data, err := json.Marshal(input)
	if err != nil {
		c.JSON(http.StatusInternalServerError, Error{Message: "failed to encode evaluation response"})
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var payload any
	if err := decoder.Decode(&payload); err != nil {
		c.JSON(http.StatusInternalServerError, Error{Message: "failed to encode evaluation response"})
		return
	}
	var stringify func(any)
	stringify = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				if number, ok := child.(json.Number); ok && (key == "id" || key == "created_by" || key == "actor_user_id" || strings.HasSuffix(key, "_id")) {
					typed[key] = number.String()
					continue
				}
				if values, ok := child.([]any); ok && strings.HasSuffix(key, "_ids") {
					for index, item := range values {
						if number, ok := item.(json.Number); ok {
							values[index] = number.String()
						}
					}
				}
				stringify(child)
			}
		case []any:
			for _, child := range typed {
				stringify(child)
			}
		}
	}
	stringify(payload)
	c.JSON(status, payload)
}

func (s *Server) PreviewEvaluation(c *gin.Context) {
	var body PreviewEvaluationJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input, err := evalConvert[service.EvalPreviewInput](body)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	preview, err := s.Evaluations.Preview(actorV21(c), input)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, preview)
}

func (s *Server) ImportEvaluationRuns(c *gin.Context) {
	var body ImportEvaluationRunsJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input, err := evalConvert[service.CreateEvalSetInput](body)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	filter, err := evalConvert[service.EvalRunFilter](body.Filter)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	if filter.Task == "" && body.Filter.Query != nil {
		filter.Task = *body.Filter.Query
	}
	if filter.Result == "" && body.Filter.Status != nil {
		filter.Result = *body.Filter.Status
	}
	if filter.Limit == 0 && body.Filter.Limit != nil {
		filter.Limit = *body.Filter.Limit
	}
	if filter.Limit == 0 && body.Filter.SampleSize != nil {
		filter.Limit = *body.Filter.SampleSize
	}
	set, err := s.Evaluations.ImportRuns(actorV21(c), input, filter)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, set)
}

func (s *Server) CreateEvaluationFromCases(c *gin.Context) {
	var body CreateEvaluationFromCasesJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input, err := evalConvert[service.CreateEvalSetInput](body)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	caseIDs, err := evalStringIDs(body.CaseIds)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "case_ids must contain positive integer strings"})
		return
	}
	set, err := s.Evaluations.ImportCases(actorV21(c), input, caseIDs)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, set)
}

func (s *Server) ListEvaluationSets(c *gin.Context, projectID string, params ListEvaluationSetsParams) {
	id, err := strconv.ParseInt(projectID, 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, Error{Message: "invalid projectId"})
		return
	}
	sets, err := s.Evaluations.ListSets(actorV21(c), id, stringValue(params.Search), stringValue(params.Source))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, sets)
}

func (s *Server) CreateEvaluationSet(c *gin.Context, projectID string) {
	id, err := strconv.ParseInt(projectID, 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, Error{Message: "invalid projectId"})
		return
	}
	var body CreateEvaluationSetJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input, err := evalConvert[service.CreateEvalSetInput](body)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input.ProjectID = id
	set, err := s.Evaluations.CreateSet(actorV21(c), input)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, set)
}

func (s *Server) GetEvaluationSet(c *gin.Context, id string, params GetEvaluationSetParams) {
	setID, ok := evalID(c)
	if !ok {
		return
	}
	version := 0
	if params.Version != nil {
		version = *params.Version
	}
	view, err := s.Evaluations.GetSet(actorV21(c), setID, version)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, view)
}

func (s *Server) UpdateEvaluationSet(c *gin.Context, id string) {
	setID, ok := evalID(c)
	if !ok {
		return
	}
	var body UpdateEvaluationSetJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input, err := evalConvert[service.UpdateEvalSetInput](body)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	set, err := s.Evaluations.UpdateSet(actorV21(c), setID, input)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, set)
}

func (s *Server) PublishEvaluationSetVersion(c *gin.Context, id string) {
	setID, ok := evalID(c)
	if !ok {
		return
	}
	version, err := s.Evaluations.PublishSetVersion(actorV21(c), setID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, version)
}

func (s *Server) ListEvaluationSetVersions(c *gin.Context, id string) {
	setID, ok := evalID(c)
	if !ok {
		return
	}
	versions, err := s.Evaluations.ListSetVersions(actorV21(c), setID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, versions)
}

func (s *Server) RunEvaluation(c *gin.Context, id string) {
	setID, ok := evalID(c)
	if !ok {
		return
	}
	var body RunEvaluationJSONRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	input, err := evalConvert[service.RunEvaluationInput](body)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	run, err := s.Evaluations.RunEvaluation(c.Request.Context(), actorV21(c), setID, input)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, run)
}

func (s *Server) ListEvaluationRuns(c *gin.Context, id string) {
	setID, ok := evalID(c)
	if !ok {
		return
	}
	runs, err := s.Evaluations.ListRuns(actorV21(c), setID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, runs)
}

func (s *Server) GetEvaluationRun(c *gin.Context, id string) {
	runID, ok := evalID(c)
	if !ok {
		return
	}
	run, err := s.Evaluations.GetRun(actorV21(c), runID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, run)
}
