package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 测试计划接口（M3-1）：权限在 service 层判定（PlanService.authorizePlan，业务数据矩阵——
// 读=任意项目成员；写/删=project_manager+tester），handler 只做参数解析与错误映射。
// 快照语义（创建时固化，用例后续修改不影响）与状态流转（draft→in_progress→completed）见 service。

// planInfoOf 计划基本信息 + 进度统计 → API 模型。
func planInfoOf(p *store.TestPlan, itemsTotal, itemsDone int64) TestPlanInfo {
	return TestPlanInfo{
		Id: store.ID(p.ID), ProjectId: store.ID(p.ProjectID), Name: p.Name, Description: p.Description,
		Status: TestPlanStatus(p.Status), CreatedBy: store.ID(p.CreatedBy),
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		ItemsTotal: int(itemsTotal), ItemsDone: int(itemsDone),
	}
}

// planItemDetailOf 计划项详情（快照 + 当前结果 + 步骤结果）→ API 模型。
func planItemDetailOf(it service.PlanItemDetail) PlanItemDetail {
	out := PlanItemDetail{
		Id: store.ID(it.Item.ID), PlanId: store.ID(it.Item.PlanID), CaseId: store.ID(it.Item.CaseID),
		Snapshot: it.Snapshot, Steps: make([]PlanStepResult, 0, len(it.Steps)),
	}
	if it.Item.Result != nil {
		r := StepResultValue(*it.Item.Result)
		out.Result = &r
	}
	if it.Item.Note != nil {
		out.Note = it.Item.Note
	}
	if it.Item.ExecutedBy != nil {
		v := store.ID(*it.Item.ExecutedBy)
		out.ExecutedBy = &v
	}
	if it.Item.ExecutedAt != nil {
		out.ExecutedAt = it.Item.ExecutedAt
	}
	for _, st := range it.Steps {
		out.Steps = append(out.Steps, PlanStepResult{
			No: st.No, Result: StepResultValue(st.Result), Actual: st.Actual, CreatedAt: st.CreatedAt,
		})
	}
	return out
}

// planDetailOf 计划详情 → API 模型（进度统计由 items 现算：done = result 非空项数）。
func planDetailOf(d *service.PlanDetail) TestPlanDetail {
	var done int64
	for i := range d.Items {
		if d.Items[i].Item.Result != nil {
			done++
		}
	}
	info := planInfoOf(&d.Plan, int64(len(d.Items)), done)
	return TestPlanDetail{
		Id: info.Id, ProjectId: info.ProjectId, Name: info.Name, Description: info.Description,
		Status: info.Status, CreatedBy: info.CreatedBy, CreatedAt: info.CreatedAt, UpdatedAt: info.UpdatedAt,
		ItemsTotal: info.ItemsTotal, ItemsDone: info.ItemsDone,
		Items: func() []PlanItemDetail {
			out := make([]PlanItemDetail, 0, len(d.Items))
			for i := range d.Items {
				out = append(out, planItemDetailOf(d.Items[i]))
			}
			return out
		}(),
	}
}

// parsePlanID 解析路径中的计划 ID（非法 400）。
func parsePlanID(c *gin.Context) (int64, bool) {
	planID, err := store.ParseID(c.Param("planId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "计划 ID 格式非法"})
		return 0, false
	}
	return planID, true
}

// respondPlanError 计划接口统一错误映射（业务错误骨架）。
func respondPlanError(c *gin.Context, s *Server, err error) {
	if !respondServiceError(c, err) {
		s.internalError(c, err)
	}
}

// CreateTestPlan POST /api/v1/projects/{projectId}/plans：创建计划（逐用例固化快照）。
func (s *Server) CreateTestPlan(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req CreateTestPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.PlanInput{CaseIDs: make([]int64, 0, len(req.CaseIds))}
	in.Name = req.Name // 空名由 service 校验拒绝（400）
	if req.Description != nil {
		in.Description = *req.Description
	}
	for _, id := range req.CaseIds {
		in.CaseIDs = append(in.CaseIDs, int64(id))
	}
	detail, err := s.Plans.CreatePlan(middleware.GetIdentity(c), projectID, in)
	if err != nil {
		respondPlanError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, planDetailOf(detail))
}

// ListTestPlans GET /api/v1/projects/{projectId}/plans：计划列表（含进度统计）。
func (s *Server) ListTestPlans(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	summaries, err := s.Plans.ListPlans(middleware.GetIdentity(c), projectID)
	if err != nil {
		respondPlanError(c, s, err)
		return
	}
	out := make([]TestPlanInfo, 0, len(summaries))
	for i := range summaries {
		out = append(out, planInfoOf(&summaries[i].Plan, summaries[i].ItemsTotal, summaries[i].ItemsDone))
	}
	c.JSON(http.StatusOK, out)
}

// GetTestPlan GET /api/v1/plans/{planId}：计划详情（items + 快照 + 步骤结果）。
func (s *Server) GetTestPlan(c *gin.Context, planId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	planID, ok := parsePlanID(c)
	if !ok {
		return
	}
	detail, err := s.Plans.GetPlan(middleware.GetIdentity(c), planID)
	if err != nil {
		respondPlanError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, planDetailOf(detail))
}

// UpdateTestPlan PATCH /api/v1/plans/{planId}：改计划名/描述（随时可改）。
func (s *Server) UpdateTestPlan(c *gin.Context, planId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	planID, ok := parsePlanID(c)
	if !ok {
		return
	}
	var req UpdateTestPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	p := service.PlanPatch{Name: req.Name, Description: req.Description}
	if p.Name == nil && p.Description == nil {
		c.JSON(http.StatusBadRequest, Error{Message: "未提供任何要修改的字段"})
		return
	}
	detail, err := s.Plans.UpdatePlan(middleware.GetIdentity(c), planID, p)
	if err != nil {
		respondPlanError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, planDetailOf(detail))
}

// DeleteTestPlan DELETE /api/v1/plans/{planId}：删除计划（级联删 items 与步骤结果）。
func (s *Server) DeleteTestPlan(c *gin.Context, planId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	planID, ok := parsePlanID(c)
	if !ok {
		return
	}
	if err := s.Plans.DeletePlan(middleware.GetIdentity(c), planID); err != nil {
		respondPlanError(c, s, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// SubmitPlanItemResult POST /api/v1/plans/{planId}/items/{itemId}/result：提交执行结果
// （逐步骤落库、按 failed>blocked>skipped>passed 汇总、驱动计划状态流转；重复提交覆盖重算）。
func (s *Server) SubmitPlanItemResult(c *gin.Context, planId string, itemId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	planID, ok := parsePlanID(c)
	if !ok {
		return
	}
	itemID, err := store.ParseID(itemId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "计划项 ID 格式非法"})
		return
	}
	var req SubmitPlanItemResultRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.SubmitResultInput{Note: req.Note, Steps: make([]service.StepResultInput, 0, len(req.Steps))}
	for _, st := range req.Steps {
		in.Steps = append(in.Steps, service.StepResultInput{No: st.No, Result: string(st.Result), Actual: st.Actual})
	}
	detail, err := s.Plans.SubmitItemResult(middleware.GetIdentity(c), planID, itemID, in)
	if err != nil {
		respondPlanError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, planDetailOf(detail))
}
