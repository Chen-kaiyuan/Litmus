package api

import (
	"math"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 度量看板接口（M5-2）：权限在 service 层判定（DashboardService.GetDashboard——读=任意
// 项目成员，PAT scope 沿用 projects:read），handler 只做参数解析、聚合结果组装与错误映射。
// pass_rate 在组装层计算：passed/total 四舍五入两位小数，total=0 时 null（防御分支，
// 计划创建校验保证 total≥1，正常数据不可达）。

// GetProjectDashboard GET /api/v1/projects/{projectId}/dashboard：看板三 section 聚合。
func (s *Server) GetProjectDashboard(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	d, err := s.Dashboards.GetDashboard(middleware.GetIdentity(c), projectID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, dashboardResponseOf(d))
}

// GetOverview GET /api/v1/dashboard/overview：工作台全局概览（登录即可；按用户可见
// 项目聚合；受限身份对应计数置零且待办清空——见 service.GetOverview）。
func (s *Server) GetOverview(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	ov, err := s.Dashboards.GetOverview(middleware.GetIdentity(c))
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, overviewResponseOf(ov))
}

// overviewResponseOf 概览聚合结果 → API 模型（计数用 JSON number，待办行带项目名/短码）。
func overviewResponseOf(ov *service.Overview) OverviewResponse {
	todo := make([]OverviewTodoItem, 0, len(ov.MyTodo))
	for _, it := range ov.MyTodo {
		todo = append(todo, OverviewTodoItem{
			Id:          store.ID(it.Defect.ID),
			ProjectId:   store.ID(it.Defect.ProjectID),
			ProjectName: it.ProjectName,
			ProjectCode: it.ProjectCode,
			Title:       it.Defect.Title,
			Severity:    DefectSeverity(it.Defect.Severity),
			Status:      DefectStatus(it.Defect.Status),
			UpdatedAt:   it.Defect.UpdatedAt,
		})
	}
	return OverviewResponse{
		ProjectsCount:    int(ov.ProjectsCount),
		CasesCount:       int(ov.CasesCount),
		DefectsCount:     int(ov.DefectsCount),
		DefectsOpenCount: int(ov.DefectsOpenCount),
		PlansCount:       int(ov.PlansCount),
		MyTodo:           todo,
	}
}

// dashboardResponseOf 看板聚合结果 → API 模型（三 section；数值用 JSON number）。
func dashboardResponseOf(d *service.Dashboard) DashboardResponse {
	counts := make([]DashboardModuleCaseCount, 0, len(d.ModuleCaseCounts))
	for _, mc := range d.ModuleCaseCounts {
		counts = append(counts, DashboardModuleCaseCount{
			ModuleId: store.ID(mc.Module.ID), Name: mc.Module.Name, Path: mc.Module.Path,
			CaseCount: int(mc.CaseCount),
		})
	}
	trends := make([]DashboardPlanTrend, 0, len(d.PlanTrends))
	for _, pt := range d.PlanTrends {
		trends = append(trends, DashboardPlanTrend{
			PlanId: store.ID(pt.Plan.ID), Name: pt.Plan.Name, Status: TestPlanStatus(pt.Plan.Status),
			Total: int(pt.Total), Passed: int(pt.Passed), Failed: int(pt.Failed),
			Blocked: int(pt.Blocked), Skipped: int(pt.Skipped),
			PassRate: passRateOf(pt.Passed, pt.Total),
		})
	}
	dist := DashboardDefectDistribution{ByImpactEnd: make(map[string]int, len(d.DefectDistribution.ByImpactEnd))}
	dist.ByStatus.Open = int(d.DefectDistribution.ByStatus[service.DefectStatusOpen])
	dist.ByStatus.Confirmed = int(d.DefectDistribution.ByStatus[service.DefectStatusConfirmed])
	dist.ByStatus.Resolved = int(d.DefectDistribution.ByStatus[service.DefectStatusResolved])
	dist.ByStatus.Verified = int(d.DefectDistribution.ByStatus[service.DefectStatusVerified])
	dist.ByStatus.Rejected = int(d.DefectDistribution.ByStatus[service.DefectStatusRejected])
	dist.ByStatus.Closed = int(d.DefectDistribution.ByStatus[service.DefectStatusClosed])
	dist.BySeverity.S0 = int(d.DefectDistribution.BySeverity["S0"])
	dist.BySeverity.S1 = int(d.DefectDistribution.BySeverity["S1"])
	dist.BySeverity.S2 = int(d.DefectDistribution.BySeverity["S2"])
	dist.BySeverity.S3 = int(d.DefectDistribution.BySeverity["S3"])
	for end, n := range d.DefectDistribution.ByImpactEnd {
		if n > 0 {
			dist.ByImpactEnd[end] = int(n)
		}
	}
	return DashboardResponse{
		ModuleCaseCounts:   counts,
		PlanTrends:         trends,
		DefectDistribution: dist,
	}
}

// passRateOf 通过率 passed/total 四舍五入两位小数；total=0 返回 nil（null）。
func passRateOf(passed, total int64) *float32 {
	if total == 0 {
		return nil
	}
	v := float32(math.Round(float64(passed)/float64(total)*100) / 100)
	return &v
}
