package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M5-2 接口级测试（验收核心）：看板三 section 数值核对——模块×用例数（含零用例模块、
// 按 path 排序）、计划通过率（结果分桶 + pass_rate 四舍五入两位 + 创建倒序 + 未执行项
// 不入结果桶）、缺陷分布三维（状态/严重级/影响端按数组展开）；权限（读=任意成员、
// 非成员 404、PAT scope 沿用 projects:read）与审计 dashboard.get 留痕。

// dashboardFixture 同 plansFixture（含 db 供审计断言）：pm/tster/viewer/outsider + 项目。
func dashboardFixture(t *testing.T) (engine *gin.Engine, db *gorm.DB, pm, tster, viewer, outsider *http.Cookie, project ProjectInfo) {
	t.Helper()
	engine, db = newTestServer(t)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "pm", "项目经理")
	createUserAs(t, engine, admin, "tst", "测试工程师")
	createUserAs(t, engine, admin, "vw", "只读")
	createUserAs(t, engine, admin, "out", "局外人")

	pm = login(t, engine, "pm", userPassword)
	tster = login(t, engine, "tst", userPassword)
	viewer = login(t, engine, "vw", userPassword)
	outsider = login(t, engine, "out", userPassword)

	project = createProjectAs(t, engine, admin, "看板项目")
	return
}

// getDashboardAs 拉取看板并断言 200。
func getDashboardAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID) DashboardResponse {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+projectID.String()+"/dashboard", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("看板状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var d DashboardResponse
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析看板响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// createDefectCustom 以指定用户建缺陷（自定义 severity/impact_ends）并断言 201。
func createDefectCustom(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, title, severity string, impactEnds string) DefectDetail {
	t.Helper()
	body := fmt.Sprintf(`{"title":"%s","description":"复现：打开页面","severity":"%s","priority":"P1","impact_ends":[%s]}`,
		title, severity, impactEnds)
	w := createDefectRaw(t, engine, who, projectID, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建缺陷 %s 状态码 = %d, 期望 201, 响应 %s", title, w.Code, w.Body.String())
	}
	var d DefectDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析创建缺陷响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// TestDashboardAggregation 看板三 section 聚合数值核对（M5-2 验收核心）。
func TestDashboardAggregation(t *testing.T) {
	engine, db, pm, tster, viewer, outsider, project := dashboardFixture(t)

	// --- 造数：模块 A（2 用例）/ B（1 用例）/ C（空模块，验证零用例模块也平铺返回） ---
	modA := createModuleAs(t, engine, pm, project.Id, "A模块", nil)
	modB := createModuleAs(t, engine, pm, project.Id, "B模块", nil)
	modC := createModuleAs(t, engine, pm, project.Id, "C模块", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, modA.Id, "用例一")
	c2 := createCaseAs(t, engine, tster, project.Id, modA.Id, "用例二")
	c3 := createCaseAs(t, engine, tster, project.Id, modB.Id, "用例三")

	// --- 计划一：勾选 3 用例，提交 2 passed + 1 failed（完成态） ---
	plan1 := createPlanAs(t, engine, tster, project.Id, "回归计划一", c1.Id, c2.Id, c3.Id)
	for i, result := range []string{"passed", "passed", "failed"} {
		w := submitResultRaw(t, engine, tster, plan1.Id, plan1.Items[i].Id,
			fmt.Sprintf(`{"steps":[{"no":1,"result":"%s"}]}`, result))
		if w.Code != http.StatusOK {
			t.Fatalf("提交计划项 %d 结果状态码 = %d, 期望 200, 响应 %s", i+1, w.Code, w.Body.String())
		}
	}
	// --- 计划二：勾选 1 用例不执行（验证未执行项只进 total、不入结果桶） ---
	plan2 := createPlanAs(t, engine, tster, project.Id, "冒烟计划二", c1.Id)

	// --- 缺陷：3 条，覆盖不同状态/严重级/影响端组合 ---
	d1 := createDefectCustom(t, engine, tster, project.Id, "崩溃缺陷", "S0", `"Android","iOS"`)
	w := patchDefectRaw(t, engine, tster, d1.Id, `{"status":"confirmed"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("缺陷 1 迁移 confirmed 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	d2 := createDefectCustom(t, engine, tster, project.Id, "接口缺陷", "S2", `"Android","Web"`)
	w = patchDefectRaw(t, engine, tster, d2.Id, `{"status":"resolved"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("缺陷 2 迁移 resolved 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	_ = createDefectCustom(t, engine, tster, project.Id, "文案缺陷", "S3", `"Web"`) // 保持 open

	// --- section 1：module_case_counts（按 path 排序，含零用例模块） ---
	dash := getDashboardAs(t, engine, pm, project.Id)
	if len(dash.ModuleCaseCounts) != 3 {
		t.Fatalf("module_case_counts 长度 = %d, 期望 3, 响应 %+v", len(dash.ModuleCaseCounts), dash.ModuleCaseCounts)
	}
	want := []struct {
		id    store.ID
		path  string
		count int
	}{
		{modA.Id, "A模块", 2},
		{modB.Id, "B模块", 1},
		{modC.Id, "C模块", 0},
	}
	for i, exp := range want {
		got := dash.ModuleCaseCounts[i]
		if got.ModuleId != exp.id || got.Path != exp.path || got.Name != exp.path || got.CaseCount != exp.count {
			t.Fatalf("module_case_counts[%d] = {id=%s path=%q count=%d}, 期望 {id=%s path=%q count=%d}",
				i, got.ModuleId, got.Path, got.CaseCount, exp.id, exp.path, exp.count)
		}
	}

	// --- section 2：plan_trends（创建倒序：计划二在前；数值核对） ---
	if len(dash.PlanTrends) != 2 {
		t.Fatalf("plan_trends 长度 = %d, 期望 2", len(dash.PlanTrends))
	}
	first, second := dash.PlanTrends[0], dash.PlanTrends[1]
	if first.PlanId != plan2.Id || first.Name != "冒烟计划二" || first.Status != PlanStatusDraft ||
		first.Total != 1 || first.Passed != 0 || first.Failed != 0 || first.Blocked != 0 || first.Skipped != 0 {
		t.Fatalf("plan_trends[0]（未执行计划）数值异常: %+v", first)
	}
	if first.PassRate == nil || *first.PassRate != 0 {
		t.Fatalf("plan_trends[0] pass_rate = %v, 期望 0（未执行但 total>0）", first.PassRate)
	}
	if second.PlanId != plan1.Id || second.Name != "回归计划一" || second.Status != PlanStatusCompleted ||
		second.Total != 3 || second.Passed != 2 || second.Failed != 1 || second.Blocked != 0 || second.Skipped != 0 {
		t.Fatalf("plan_trends[1]（已执行计划）数值异常: %+v", second)
	}
	if second.PassRate == nil || *second.PassRate != 0.67 {
		t.Fatalf("plan_trends[1] pass_rate = %v, 期望 0.67（2/3 四舍五入两位）", second.PassRate)
	}

	// --- section 3：defect_distribution 三维计数核对 ---
	dist := dash.DefectDistribution
	// by_status：confirmed=1 / resolved=1 / open=1，其余六态为 0
	if dist.ByStatus.Open != 1 || dist.ByStatus.Confirmed != 1 || dist.ByStatus.Resolved != 1 ||
		dist.ByStatus.Verified != 0 || dist.ByStatus.Rejected != 0 || dist.ByStatus.Closed != 0 {
		t.Fatalf("by_status 数值异常: %+v", dist.ByStatus)
	}
	// by_severity：S0=1 / S2=1 / S3=1，S1=0
	if dist.BySeverity.S0 != 1 || dist.BySeverity.S1 != 0 || dist.BySeverity.S2 != 1 || dist.BySeverity.S3 != 1 {
		t.Fatalf("by_severity 数值异常: %+v", dist.BySeverity)
	}
	// by_impact_end：Android=2（d1+d2）/ iOS=1（d1）/ Web=2（d2+d3），未出现的端不出现在 map
	if len(dist.ByImpactEnd) != 3 || dist.ByImpactEnd["Android"] != 2 ||
		dist.ByImpactEnd["iOS"] != 1 || dist.ByImpactEnd["Web"] != 2 {
		t.Fatalf("by_impact_end 数值异常: %+v", dist.ByImpactEnd)
	}

	// --- 权限矩阵：read 全员可见（项目成员制退役），viewer 与局外人均 200 ---
	if v := getDashboardAs(t, engine, viewer, project.Id); len(v.ModuleCaseCounts) != 3 {
		t.Fatalf("viewer 看板 module_case_counts 长度 = %d, 期望 3", len(v.ModuleCaseCounts))
	}
	if o := getDashboardAs(t, engine, outsider, project.Id); len(o.ModuleCaseCounts) != 3 {
		t.Fatalf("局外人看板 module_case_counts 长度 = %d, 期望 3（read 全员可见）", len(o.ModuleCaseCounts))
	}
	// 不存在的项目 → 404；非法项目 ID → 400
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/999/dashboard", "", cookieHeader(pm))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在项目看板状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/not-a-number/dashboard", "", cookieHeader(pm))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法项目 ID 状态码 = %d, 期望 400", w.Code)
	}

	// --- PAT scope 沿用 projects:read：缺 scope 403；只读 scope 200 ---
	noScope := createPatAs(t, engine, tster, []string{"cases:read"})
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/dashboard", "",
		map[string]string{"Authorization": "Bearer " + noScope})
	if w.Code != http.StatusForbidden {
		t.Fatalf("缺 projects:read 的 PAT 状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	projRead := createPatAs(t, engine, tster, []string{"projects:read"})
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/dashboard", "",
		map[string]string{"Authorization": "Bearer " + projRead})
	if w.Code != http.StatusOK {
		t.Fatalf("projects:read PAT 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patDash DashboardResponse
	if err := json.Unmarshal(w.Body.Bytes(), &patDash); err != nil {
		t.Fatalf("解析 PAT 看板响应失败: %v", err)
	}

	// --- 审计留痕：dashboard.get ---
	var n int64
	db.Model(&store.AuditLog{}).Where("action = ?", "dashboard.get").Count(&n)
	if n == 0 {
		t.Fatal("审计缺少动作 dashboard.get")
	}
}

// getOverviewAs 拉取工作台全局概览并断言 200。
func getOverviewAs(t *testing.T, engine *gin.Engine, who *http.Cookie) OverviewResponse {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/dashboard/overview", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("概览状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var ov OverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &ov); err != nil {
		t.Fatalf("解析概览响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return ov
}

// overviewTodoIds 提取待办行的缺陷 ID 集（顺序无关断言用）。
func overviewTodoIds(ov *OverviewResponse) map[store.ID]bool {
	ids := make(map[store.ID]bool, len(ov.MyTodo))
	for _, item := range ov.MyTodo {
		ids[item.Id] = true
	}
	return ids
}

// TestOverview 工作台全局概览（M7-1 验收核心）：可见性聚合（项目成员制退役后所有登录
// 用户=全部项目）、defects_open 只数未终态（verified/rejected/closed 不计）、
// my_todo 过滤（指派给我 + 未终态 + 带项目名/短码；终态与指派他人不进；admin 也只看
// 指派给自己的）、未登录 401、受限身份对应计数置零且待办清空（其余计数不受影响）。
func TestOverview(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)
	adminID := store.ID(adminUserID(t, db))

	// admin 建两项目（项目管理 admin 专属）；tst/out 均为普通用户（read 全员可见）
	createUserAs(t, engine, admin, "ovpm", "概览项目经理")
	tstID := createUserAs(t, engine, admin, "ovtst", "概览测试")
	createUserAs(t, engine, admin, "ovout", "概览局外人")
	pm := login(t, engine, "ovpm", userPassword)
	tst := login(t, engine, "ovtst", userPassword)
	out := login(t, engine, "ovout", userPassword)

	p1 := createProjectAs(t, engine, admin, "概览项目一")
	p2 := createProjectAs(t, engine, admin, "概览项目二")

	// 项目一：2 用例 + 1 计划 + 4 缺陷（open/confirmed/resolved/rejected——前 3 未终态）
	mod1 := createModuleAs(t, engine, pm, p1.Id, "模块一", nil)
	c1 := createCaseAs(t, engine, pm, p1.Id, mod1.Id, "用例一")
	c2 := createCaseAs(t, engine, pm, p1.Id, mod1.Id, "用例二")
	_ = createPlanAs(t, engine, pm, p1.Id, "概览计划一", c1.Id, c2.Id)
	d1 := createDefectCustom(t, engine, pm, p1.Id, "公开缺陷", "S1", `"Web"`)
	d2 := createDefectCustom(t, engine, pm, p1.Id, "确认缺陷", "S2", `"Web"`)
	d3 := createDefectCustom(t, engine, pm, p1.Id, "解决缺陷", "S2", `"Web"`)
	d4 := createDefectCustom(t, engine, pm, p1.Id, "拒绝缺陷", "S3", `"Web"`)
	patch := func(defectID store.ID, body string) {
		t.Helper()
		if w := patchDefectRaw(t, engine, pm, defectID, body); w.Code != http.StatusOK {
			t.Fatalf("修改缺陷 %s 状态码 = %d, 期望 200, 响应 %s", defectID, w.Code, w.Body.String())
		}
	}
	patch(d2.Id, `{"status":"confirmed"}`)
	patch(d3.Id, `{"status":"resolved"}`)
	patch(d4.Id, `{"status":"rejected"}`)
	patch(d1.Id, fmt.Sprintf(`{"assignee_id":"%s"}`, adminID.String()))
	patch(d4.Id, fmt.Sprintf(`{"assignee_id":"%s"}`, adminID.String()))
	patch(d2.Id, fmt.Sprintf(`{"assignee_id":"%s"}`, tstID.String()))
	patch(d3.Id, fmt.Sprintf(`{"assignee_id":"%s"}`, tstID.String()))

	// 项目二：1 用例 + 1 缺陷（open、不指派）
	mod2 := createModuleAs(t, engine, pm, p2.Id, "模块二", nil)
	_ = createCaseAs(t, engine, pm, p2.Id, mod2.Id, "用例三")
	_ = createDefectCustom(t, engine, pm, p2.Id, "项目二缺陷", "S2", `"Web"`)

	// --- admin 概览：两项目聚合（4 缺陷 + 1 缺陷；open 只数未终态 4）---
	ov := getOverviewAs(t, engine, admin)
	if ov.ProjectsCount != 2 || ov.CasesCount != 3 || ov.PlansCount != 1 ||
		ov.DefectsCount != 5 || ov.DefectsOpenCount != 4 {
		t.Fatalf("admin 概览计数异常: %+v, 期望 {2 3 1 5 4}", ov)
	}
	// admin 待办：只含指派给自己的 d1（open）；d4 已 rejected（终态）不进
	if ids := overviewTodoIds(&ov); len(ids) != 1 || !ids[d1.Id] {
		t.Fatalf("admin my_todo = %v, 期望仅含指派给 admin 的 d1", ov.MyTodo)
	}
	todo1 := ov.MyTodo[0]
	if todo1.ProjectId != p1.Id || todo1.ProjectName != "概览项目一" || todo1.ProjectCode != p1.Code ||
		todo1.Title != "公开缺陷" || todo1.Severity != "S1" || todo1.Status != "open" {
		t.Fatalf("admin my_todo[0] 行内容异常: %+v", todo1)
	}

	// --- 普通用户 tst：项目成员制退役后聚合集同为全量项目，计数与 admin 一致 ---
	ovTst := getOverviewAs(t, engine, tst)
	if ovTst.ProjectsCount != 2 || ovTst.CasesCount != 3 || ovTst.PlansCount != 1 ||
		ovTst.DefectsCount != 5 || ovTst.DefectsOpenCount != 4 {
		t.Fatalf("tst 概览计数异常: %+v, 期望 {2 3 1 5 4}", ovTst)
	}
	// tst 待办：d2/d3（指派给自己的未终态）；d1（指派 admin）不含
	if ids := overviewTodoIds(&ovTst); len(ids) != 2 || !ids[d2.Id] || !ids[d3.Id] {
		t.Fatalf("tst my_todo = %v, 期望含 d2/d3", ovTst.MyTodo)
	}

	// --- 无项目关联用户 out：计数与 admin 一致（read 全员可见），待办为空 ---
	ovOut := getOverviewAs(t, engine, out)
	if ovOut.ProjectsCount != 2 || ovOut.CasesCount != 3 || ovOut.PlansCount != 1 ||
		ovOut.DefectsCount != 5 || ovOut.DefectsOpenCount != 4 || len(ovOut.MyTodo) != 0 {
		t.Fatalf("无项目用户概览异常: %+v, 期望计数 {2 3 1 5 4} 且待办空", ovOut)
	}

	// --- 未登录 401 ---
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/dashboard/overview", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录概览状态码 = %d, 期望 401", w.Code)
	}

	// --- 受限身份（研发=cases:read，无 defects:read）：defects 置零、待办清空，
	// cases 计数不受影响（projects/plans 同样被各自身份门置零）---
	devID := findJobRoleID(t, engine, admin, "研发")
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/job-roles/"+devID.String(),
		`{"permissions":["cases:read"]}`, cookieHeader(admin)); w.Code != http.StatusOK {
		t.Fatalf("配置「研发」权限状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	setJobRoleAs(t, engine, admin, tstID, "研发")
	ovRestricted := getOverviewAs(t, engine, tst)
	if ovRestricted.CasesCount != 3 {
		t.Fatalf("受限身份 cases_count = %d, 期望 3（聚合全量项目）", ovRestricted.CasesCount)
	}
	if ovRestricted.DefectsCount != 0 || ovRestricted.DefectsOpenCount != 0 || len(ovRestricted.MyTodo) != 0 {
		t.Fatalf("受限身份缺陷计数/待办异常: %+v, 期望全零", ovRestricted)
	}
	if ovRestricted.ProjectsCount != 0 || ovRestricted.PlansCount != 0 {
		t.Fatalf("受限身份 projects/plans 计数异常: %+v, 期望 0", ovRestricted)
	}
}
