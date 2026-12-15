// 度量看板（M5-2）：GET /projects/{id}/dashboard 三 section 纯读聚合（无新表，见
// docs/design-decisions.md §10 与 docs/m5-plan.md §3）。三类指标语义：
//   - module_case_counts：模块树平铺 × 直挂用例数（含零用例模块，按 path 排序；
//     计数为直接挂载，不含子模块——覆盖分布按模块粒度独立呈现）
//   - plan_trends：项目全部计划 × 各结果计数（passed/failed/blocked/skipped，
//     未执行项不计入任何结果桶，只进 total；按创建时间倒序）
//   - defect_distribution：缺陷按状态（六态）/严重级（S0~S3）/影响端计数
//     （impact_ends 为 JSON 数组列，跨库无通用展开函数，取列后内存逐端累计）
//
// 权限：读=所有登录用户（项目成员制退役，read 不设身份门）；纯读资源不新增 PAT scope——
// 沿用 projects:read（m5-plan §4），PAT 缺 scope 时 403。
package service

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// DashboardService 度量看板服务（纯读聚合）。
type DashboardService struct {
	db *gorm.DB
}

// NewDashboardService 构造度量看板服务。
func NewDashboardService(db *gorm.DB) *DashboardService { return &DashboardService{db: db} }

// ModuleCaseCount 模块×用例数行（Module 为模块元数据，CaseCount 为直挂用例数）。
type ModuleCaseCount struct {
	Module    store.Module
	CaseCount int64
}

// PlanTrend 计划通过率行（PassRate 由 API 层按 passed/total 计算，service 层只出原始计数）。
type PlanTrend struct {
	Plan    store.TestPlan
	Total   int64
	Passed  int64
	Failed  int64
	Blocked int64
	Skipped int64
}

// DefectDistribution 缺陷分布三维计数（ByStatus/BySeverity 为全量枚举含 0；
// ByImpactEnd 仅含计数>0 的端——影响端为项目自定义枚举，无固定键集）。
type DefectDistribution struct {
	ByStatus    map[string]int64
	BySeverity  map[string]int64
	ByImpactEnd map[string]int64
}

// Dashboard 看板聚合结果（三 section）。
type Dashboard struct {
	ModuleCaseCounts   []ModuleCaseCount
	PlanTrends         []PlanTrend
	DefectDistribution DefectDistribution
}

// Overview 工作台全局概览（首页，M7-1）：按用户可见项目聚合的四类计数 + 我的待办。
// 计数与待办均按可见项目集收敛；受限身份对应字段由 GetOverview 置零/清空。
type Overview struct {
	ProjectsCount    int64
	CasesCount       int64
	DefectsCount     int64
	DefectsOpenCount int64
	PlansCount       int64
	MyTodo           []OverviewTodoItem
}

// OverviewTodoItem 我的待办缺陷行（Defect 为缺陷本体，ProjectName/ProjectCode 为
// 所属项目展示字段，JOIN projects 取得；行点击直达缺陷详情）。
type OverviewTodoItem struct {
	Defect      store.Defect
	ProjectName string
	ProjectCode string
}

// defectOpenStatuses 缺陷未终态集合（open/confirmed/resolved；verified/rejected/closed
// 为终态——见 defects.go 状态机，resolved→verified 为收口迁移）。概览的待办与
// defects_open_count 只统计未终态。
var defectOpenStatuses = []string{
	DefectStatusOpen, DefectStatusConfirmed, DefectStatusResolved,
}

// myTodoRow 我的待办 JOIN 行（defects d JOIN projects p 的平铺投影）。
type myTodoRow struct {
	store.Defect
	ProjectName string `gorm:"column:project_name"`
	ProjectCode string `gorm:"column:project_code"`
}

// moduleCountRow 模块用例计数行（module_case_counts 聚合）。
type moduleCountRow struct {
	ModuleID int64 `gorm:"column:module_id"`
	Cnt      int64 `gorm:"column:cnt"`
}

// planCountRow 计划结果计数行（plan_trends 聚合；total 含未执行项，各结果桶不含）。
type planCountRow struct {
	PlanID  int64 `gorm:"column:plan_id"`
	Total   int64 `gorm:"column:total"`
	Passed  int64 `gorm:"column:passed"`
	Failed  int64 `gorm:"column:failed"`
	Blocked int64 `gorm:"column:blocked"`
	Skipped int64 `gorm:"column:skipped"`
}

// defectCountRow 缺陷计数行（by_status / by_severity 聚合）。
type defectCountRow struct {
	Value string `gorm:"column:value"`
	Cnt   int64  `gorm:"column:cnt"`
}

// GetDashboard 项目看板三 section 聚合（权限：所有登录用户；项目不存在 404）。
func (s *DashboardService) GetDashboard(id *Identity, projectID int64) (*Dashboard, error) {
	if err := authorizeProjectResource(s.db, id, projectID, ResProjects, ScopeRead); err != nil {
		return nil, err
	}
	counts, err := s.moduleCaseCounts(projectID)
	if err != nil {
		return nil, err
	}
	trends, err := s.planTrends(projectID)
	if err != nil {
		return nil, err
	}
	dist, err := s.defectDistribution(projectID)
	if err != nil {
		return nil, err
	}
	return &Dashboard{
		ModuleCaseCounts: counts, PlanTrends: trends, DefectDistribution: *dist,
	}, nil
}

// GetOverview 工作台全局概览（登录即可；项目成员制退役后所有登录用户可见全部项目，
// 聚合集恒为全量项目——与 ListProjects 可见性语义一致）。聚合集为空时全零返回；四类
// 计数各一条 COUNT 收敛到聚合集，defects_open_count 只数未终态；my_todo 为指派给自己
// 的未终态缺陷（admin 也只看指派给自己的，不是全部缺陷）。
// 身份权限交集（复用 identityAllows，与各列表 403 行为一致——这里不拒绝而是置零）：
// 无 projects:read → projects_count 置 0；无 cases:read → cases_count 0；无
// defects:read → defects/defects_open 置 0 且 my_todo 清空；无 plans:read → plans_count 0。
func (s *DashboardService) GetOverview(actor *Identity) (*Overview, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	// 聚合项目集：项目成员制退役，read 全员可见——所有登录用户聚合全部项目
	var ids []int64
	if err := s.db.Table("projects").Select("projects.id").
		Order("projects.id").Pluck("projects.id", &ids).Error; err != nil {
		return nil, fmt.Errorf("查询可见项目: %w", err)
	}
	ov := &Overview{MyTodo: []OverviewTodoItem{}}
	if len(ids) == 0 {
		return ov, nil // 无可见项目：全零 + 空待办
	}
	if err := s.db.Model(&store.TestCase{}).Where("project_id IN ?", ids).Count(&ov.CasesCount).Error; err != nil {
		return nil, fmt.Errorf("统计用例数: %w", err)
	}
	if err := s.db.Model(&store.Defect{}).Where("project_id IN ?", ids).Count(&ov.DefectsCount).Error; err != nil {
		return nil, fmt.Errorf("统计缺陷数: %w", err)
	}
	if err := s.db.Model(&store.Defect{}).
		Where("project_id IN ? AND status IN ?", ids, defectOpenStatuses).
		Count(&ov.DefectsOpenCount).Error; err != nil {
		return nil, fmt.Errorf("统计未终态缺陷数: %w", err)
	}
	if err := s.db.Model(&store.TestPlan{}).Where("project_id IN ?", ids).Count(&ov.PlansCount).Error; err != nil {
		return nil, fmt.Errorf("统计测试计划数: %w", err)
	}
	// 我的待办：指派给自己的未终态缺陷，带项目名/短码，按更新倒序取前 10
	var rows []myTodoRow
	err := s.db.Table("defects d").
		Select("d.*, p.name AS project_name, p.code AS project_code").
		Joins("JOIN projects p ON d.project_id = p.id").
		Where("d.assignee_id = ? AND d.status IN ? AND d.project_id IN ?", actor.UserID, defectOpenStatuses, ids).
		Order("d.updated_at DESC").
		Limit(10).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("查询我的待办: %w", err)
	}
	for i := range rows {
		ov.MyTodo = append(ov.MyTodo, OverviewTodoItem{
			Defect: rows[i].Defect, ProjectName: rows[i].ProjectName, ProjectCode: rows[i].ProjectCode,
		})
	}
	ov.ProjectsCount = int64(len(ids))
	// 身份权限交集：受限身份对应计数置零（admin 不受限，identityAllows 直放）
	if !identityAllows(actor, ResProjects, ScopeRead) {
		ov.ProjectsCount = 0
	}
	if !identityAllows(actor, ResCases, ScopeRead) {
		ov.CasesCount = 0
	}
	if !identityAllows(actor, ResDefects, ScopeRead) {
		ov.DefectsCount, ov.DefectsOpenCount = 0, 0
		ov.MyTodo = []OverviewTodoItem{}
	}
	if !identityAllows(actor, ResPlans, ScopeRead) {
		ov.PlansCount = 0
	}
	return ov, nil
}

// moduleCaseCounts 模块×用例数：模块全量（按 path 排序，含零用例模块）LEFT 语义经
// 内存合并实现（两跳查询均按 project_id 收敛，跨库一致且免全列 GROUP BY）。
func (s *DashboardService) moduleCaseCounts(projectID int64) ([]ModuleCaseCount, error) {
	var modules []store.Module
	if err := s.db.Where("project_id = ?", projectID).Order("path").Find(&modules).Error; err != nil {
		return nil, fmt.Errorf("查询模块列表: %w", err)
	}
	var rows []moduleCountRow
	if len(modules) > 0 {
		if err := s.db.Model(&store.TestCase{}).
			Select("module_id, COUNT(*) AS cnt").
			Where("project_id = ?", projectID).
			Group("module_id").Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("统计模块用例数: %w", err)
		}
	}
	byModule := make(map[int64]int64, len(rows))
	for _, r := range rows {
		byModule[r.ModuleID] = r.Cnt
	}
	out := make([]ModuleCaseCount, 0, len(modules))
	for i := range modules {
		out = append(out, ModuleCaseCount{Module: modules[i], CaseCount: byModule[modules[i].ID]})
	}
	return out, nil
}

// planTrends 计划通过率列表：计划全量（按创建时间倒序，id 作并列稳定器）+ 计划项结果
// 分桶计数（COUNT(CASE WHEN) 标准 SQL，SQLite/PG 通用；未执行项 result 为 NULL 不入桶）。
func (s *DashboardService) planTrends(projectID int64) ([]PlanTrend, error) {
	var plans []store.TestPlan
	if err := s.db.Where("project_id = ?", projectID).
		Order("created_at DESC, id DESC").Find(&plans).Error; err != nil {
		return nil, fmt.Errorf("查询计划列表: %w", err)
	}
	stats := map[int64]planCountRow{}
	if len(plans) > 0 {
		ids := make([]int64, 0, len(plans))
		for _, p := range plans {
			ids = append(ids, p.ID)
		}
		var rows []planCountRow
		err := s.db.Model(&store.TestPlanItem{}).
			Select("plan_id, COUNT(*) AS total, "+
				"COUNT(CASE WHEN result = 'passed' THEN 1 END) AS passed, "+
				"COUNT(CASE WHEN result = 'failed' THEN 1 END) AS failed, "+
				"COUNT(CASE WHEN result = 'blocked' THEN 1 END) AS blocked, "+
				"COUNT(CASE WHEN result = 'skipped' THEN 1 END) AS skipped").
			Where("plan_id IN ?", ids).
			Group("plan_id").Scan(&rows).Error
		if err != nil {
			return nil, fmt.Errorf("统计计划结果: %w", err)
		}
		for _, r := range rows {
			stats[r.PlanID] = r
		}
	}
	out := make([]PlanTrend, 0, len(plans))
	for i := range plans {
		st := stats[plans[i].ID]
		out = append(out, PlanTrend{
			Plan: plans[i], Total: st.Total,
			Passed: st.Passed, Failed: st.Failed, Blocked: st.Blocked, Skipped: st.Skipped,
		})
	}
	return out, nil
}

// defectDistribution 缺陷分布：状态/严重级两维 GROUP BY 计数（全量枚举补 0）；
// 影响端为 JSON 数组列（无跨库通用展开），只取该列后内存逐端累计（仅保留计数>0 的端）。
func (s *DashboardService) defectDistribution(projectID int64) (*DefectDistribution, error) {
	byStatus := map[string]int64{
		DefectStatusOpen: 0, DefectStatusConfirmed: 0, DefectStatusResolved: 0,
		DefectStatusVerified: 0, DefectStatusRejected: 0, DefectStatusClosed: 0,
	}
	bySeverity := map[string]int64{"S0": 0, "S1": 0, "S2": 0, "S3": 0}
	for _, dim := range []struct {
		column string
		into   map[string]int64
	}{{"status", byStatus}, {"severity", bySeverity}} {
		var rows []defectCountRow
		err := s.db.Model(&store.Defect{}).
			Select(dim.column+" AS value, COUNT(*) AS cnt").
			Where("project_id = ?", projectID).
			Group(dim.column).Scan(&rows).Error
		if err != nil {
			return nil, fmt.Errorf("统计缺陷%s分布: %w", dim.column, err)
		}
		for _, r := range rows {
			dim.into[r.Value] = r.Cnt
		}
	}
	byImpactEnd := map[string]int64{}
	var endsRows []struct {
		ImpactEnds store.ImpactEndList `gorm:"column:impact_ends"`
	}
	if err := s.db.Model(&store.Defect{}).
		Select("impact_ends").
		Where("project_id = ?", projectID).
		Scan(&endsRows).Error; err != nil {
		return nil, fmt.Errorf("查询缺陷影响端: %w", err)
	}
	for _, r := range endsRows {
		for _, e := range r.ImpactEnds {
			byImpactEnd[e]++
		}
	}
	return &DefectDistribution{ByStatus: byStatus, BySeverity: bySeverity, ByImpactEnd: byImpactEnd}, nil
}
