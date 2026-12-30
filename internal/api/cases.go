package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 用例接口：权限在 service 层判定（CaseService.authorizeCase，业务数据矩阵——
// 读=任意项目成员；写/删=project_manager+tester），handler 只做参数解析与错误映射。

func caseInfoOf(tc *store.TestCase) CaseInfo {
	var source *CaseInfoSource
	if tc.Source != nil && *tc.Source != "" {
		value := CaseInfoSource(*tc.Source)
		source = &value
	}
	var sourceAgentID, agentSessionID, agentRunID *string
	if tc.SourceAgentID != nil {
		value := store.ID(*tc.SourceAgentID).String()
		sourceAgentID = &value
	}
	if tc.AgentSessionID != nil {
		value := store.ID(*tc.AgentSessionID).String()
		agentSessionID = &value
	}
	if tc.AgentRunID != nil {
		value := store.ID(*tc.AgentRunID).String()
		agentRunID = &value
	}
	return CaseInfo{
		Id: store.ID(tc.ID), ProjectId: store.ID(tc.ProjectID), ModuleId: store.ID(tc.ModuleID),
		CaseNo: tc.CaseNo, Title: tc.Title, Precondition: tc.Precondition,
		Priority: CasePriority(tc.Priority), Tags: []string(tc.Tags), Requirement: tc.Requirement,
		Steps:   tc.Steps, // []CaseStep 与 store.StepList 底层同型（CaseStep 即 store.CaseStep 别名）
		Version: tc.Version, Source: source, SourceAgentId: sourceAgentID,
		AgentSessionId: agentSessionID, AgentRunId: agentRunID,
		CreatedBy: store.ID(tc.CreatedBy), CreatedAt: tc.CreatedAt, UpdatedAt: tc.UpdatedAt,
	}
}

// CreateCase POST /api/v1/projects/{projectId}/cases：创建用例（自动生成编号）。
func (s *Server) CreateCase(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req CreateCaseRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.CaseInput{
		ModuleID: int64(req.ModuleId),
		Title:    req.Title,
		Priority: string(req.Priority),
		Steps:    req.Steps,
	}
	if req.Precondition != nil {
		in.Precondition = *req.Precondition
	}
	if req.Tags != nil {
		in.Tags = *req.Tags
	}
	if req.Requirement != nil {
		in.Requirement = *req.Requirement
	}
	tc, err := s.Cases.CreateCase(middleware.GetIdentity(c), projectID, in)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusCreated, caseInfoOf(tc))
}

// ListCases GET /api/v1/projects/{projectId}/cases：列表过滤与分页（items + total）。
func (s *Server) ListCases(c *gin.Context, projectId string, params ListCasesParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	q := service.ListCasesQuery{ProjectID: projectID}
	if params.ModuleId != nil {
		moduleID, err := store.ParseID(*params.ModuleId)
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "module_id 格式非法"})
			return
		}
		q.ModuleID = &moduleID
	}
	if params.Keyword != nil {
		q.Keyword = *params.Keyword
	}
	if params.Priority != nil {
		q.Priority = string(*params.Priority)
	}
	if params.Limit != nil {
		q.Limit = *params.Limit
	}
	if params.Offset != nil {
		q.Offset = *params.Offset
	}
	page, err := s.Cases.ListCases(middleware.GetIdentity(c), q)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]CaseInfo, 0, len(page.Items))
	for i := range page.Items {
		out = append(out, caseInfoOf(&page.Items[i]))
	}
	c.JSON(http.StatusOK, CaseListResponse{Items: out, Total: int(page.Total)})
}

// GetCase GET /api/v1/cases/{caseId}：用例详情。
func (s *Server) GetCase(c *gin.Context, caseId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	caseID, err := store.ParseID(caseId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用例 ID 格式非法"})
		return
	}
	tc, err := s.Cases.GetCase(middleware.GetIdentity(c), caseID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, caseInfoOf(tc))
}

// UpdateCase PATCH /api/v1/cases/{caseId}：全字段可改（含编号，撞号 409）；
// 乐观锁：expected_version 不一致 → 409 + current_version + 字段级差异数据。
func (s *Server) UpdateCase(c *gin.Context, caseId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	caseID, err := store.ParseID(caseId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用例 ID 格式非法"})
		return
	}
	var req UpdateCaseRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.ExpectedVersion == nil {
		c.JSON(http.StatusBadRequest, Error{Message: "缺少必填字段 expected_version"})
		return
	}
	p := service.CasePatch{
		CaseNo:       req.CaseNo,
		Title:        req.Title,
		Precondition: req.Precondition,
		Requirement:  req.Requirement,
		Tags:         req.Tags,
	}
	if req.ModuleId != nil {
		v := int64(*req.ModuleId)
		p.ModuleID = &v
	}
	if req.Priority != nil {
		v := string(*req.Priority)
		p.Priority = &v
	}
	if req.Steps != nil {
		v := []store.CaseStep(*req.Steps)
		p.Steps = &v
	}
	if p.ModuleID == nil && p.CaseNo == nil && p.Title == nil && p.Precondition == nil &&
		p.Priority == nil && p.Tags == nil && p.Requirement == nil && p.Steps == nil {
		c.JSON(http.StatusBadRequest, Error{Message: "未提供任何要修改的字段"})
		return
	}
	tc, err := s.Cases.UpdateCase(middleware.GetIdentity(c), caseID, *req.ExpectedVersion, p)
	if err != nil {
		if respondVersionConflict(c, err) {
			return
		}
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, caseInfoOf(tc))
}

// DeleteCase DELETE /api/v1/cases/{caseId}：删除用例。
func (s *Server) DeleteCase(c *gin.Context, caseId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	caseID, err := store.ParseID(caseId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用例 ID 格式非法"})
		return
	}
	if err := s.Cases.DeleteCase(middleware.GetIdentity(c), caseID); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}
