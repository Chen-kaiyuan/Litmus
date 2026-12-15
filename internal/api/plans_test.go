package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M3-1 接口级测试（验收核心）：计划快照（创建时固化，改用例不影响）、状态流转
// （draft→in_progress→completed）、item 级结果汇总（failed>blocked>skipped>passed）、
// 步骤结果覆盖重算（幂等）、400 校验（空 case_ids/跨项目用例/未知步骤序号等）、
// 权限矩阵（写=manager+tester，读=任意成员，非成员 404，PAT scope plans）。

// plansFixture 同 m4Fixture 但额外返回 db（行级断言：级联删除/审计）。
// 身份权限制（MR-12 项目成员制退役）：项目由管理员创建；pm/tst/dev/vw/out 均为普通用户
//（job_role 未配置 = 默认全开），业务数据读写不再按成员区分，仅项目管理（建/改/删）admin 专属。
func plansFixture(t *testing.T) (engine *gin.Engine, db *gorm.DB, pm, tster, dev, viewer, outsider *http.Cookie, project ProjectInfo) {
	t.Helper()
	engine, db = newTestServer(t)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "pm", "项目经理")
	createUserAs(t, engine, admin, "tst", "测试工程师")
	createUserAs(t, engine, admin, "dev", "开发")
	createUserAs(t, engine, admin, "vw", "只读")
	createUserAs(t, engine, admin, "out", "局外人")

	pm = login(t, engine, "pm", userPassword)
	tster = login(t, engine, "tst", userPassword)
	dev = login(t, engine, "dev", userPassword)
	viewer = login(t, engine, "vw", userPassword)
	outsider = login(t, engine, "out", userPassword)

	project = createProjectAs(t, engine, admin, "计划项目")
	return
}

// createPlanRaw 以指定用户建计划（自定义 body）返回原始响应。
func createPlanRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID.String()+"/plans", body, cookieHeader(who))
}

// createPlanAs 以指定用户建计划（勾选给定用例）并断言 201，返回详情。
func createPlanAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, name string, caseIDs ...store.ID) TestPlanDetail {
	t.Helper()
	ids := make([]string, 0, len(caseIDs))
	for _, id := range caseIDs {
		ids = append(ids, `"`+id.String()+`"`)
	}
	body := fmt.Sprintf(`{"name":"%s","description":"M3-1 验收计划","case_ids":[%s]}`, name, strings.Join(ids, ","))
	w := createPlanRaw(t, engine, who, projectID, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建计划 %s 状态码 = %d, 期望 201, 响应 %s", name, w.Code, w.Body.String())
	}
	var d TestPlanDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析创建计划响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// getPlanAs 拉取计划详情并断言 200。
func getPlanAs(t *testing.T, engine *gin.Engine, who *http.Cookie, planID store.ID) TestPlanDetail {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/plans/"+planID.String(), "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("计划详情状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var d TestPlanDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析计划详情失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// submitResultRaw 提交计划项执行结果（自定义 steps JSON）返回原始响应。
func submitResultRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, planID, itemID store.ID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPost,
		"/api/v1/plans/"+planID.String()+"/items/"+itemID.String()+"/result", body, cookieHeader(who))
}

// TestPlanSnapshotAndExecution 计划全链路（M3-1 验收核心）：建 3 用例计划→快照断言
// （改用例后快照不变）→逐步骤结果（item 汇总与状态流转）→幂等覆盖重算。
func TestPlanSnapshotAndExecution(t *testing.T) {
	engine, db, pm, tster, _, viewer, _, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)

	// 3 条多步骤用例（c1 带前置/标签/优先级，覆盖快照全字段）
	c1body := fmt.Sprintf(`{"module_id":"%s","title":"账号锁定","precondition":"已注册账号","priority":"P0",`+
		`"tags":["安全","登录"],"steps":[{"step":"连续输错密码 3 次","expected":"提示账号将锁定"},{"step":"第 4 次登录","expected":"锁定 15 分钟"}]}`, mod.Id)
	w := createCaseRaw(t, engine, tster, project.Id, c1body)
	if w.Code != http.StatusCreated {
		t.Fatalf("建用例 1 失败: %s", w.Body.String())
	}
	var c1, c2, c3 CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &c1)
	// c2/c3 同为 2 步骤用例（混合结果汇总断言需要多步骤）
	for _, tc := range []struct{ name, s1, s2 string }{
		{"密码找回", "点击忘记密码", "输入注册手机号"},
		{"验证码登录", "选择验证码登录", "输入收到的验证码"},
	} {
		body := fmt.Sprintf(`{"module_id":"%s","title":"%s","priority":"P1","steps":[{"step":"%s","expected":"预期一"},{"step":"%s","expected":"预期二"}]}`,
			mod.Id, tc.name, tc.s1, tc.s2)
		w := createCaseRaw(t, engine, tster, project.Id, body)
		if w.Code != http.StatusCreated {
			t.Fatalf("建用例 %s 失败: %s", tc.name, w.Body.String())
		}
		var c CaseInfo
		_ = json.Unmarshal(w.Body.Bytes(), &c)
		if tc.name == "密码找回" {
			c2 = c
		} else {
			c3 = c
		}
	}

	// 建计划勾选 3 条 → 201；初始 draft；3 个计划项均含固化快照
	plan := createPlanAs(t, engine, tster, project.Id, "登录回归计划", c1.Id, c2.Id, c3.Id)
	if plan.Status != PlanStatusDraft {
		t.Fatalf("新建计划状态 = %q, 期望 draft", plan.Status)
	}
	if len(plan.Items) != 3 || plan.ItemsTotal != 3 || plan.ItemsDone != 0 {
		t.Fatalf("计划项数异常: len=%d total=%d done=%d", len(plan.Items), plan.ItemsTotal, plan.ItemsDone)
	}
	if plan.Items[0].Result != nil || plan.Items[0].ExecutedBy != nil || plan.Items[0].ExecutedAt != nil {
		t.Fatalf("未执行项 result/executed 应为 null: %+v", plan.Items[0])
	}

	// 快照断言（创建时刻用例全量内容；items 按创建顺序对应 c1/c2/c3）
	s1 := plan.Items[0].Snapshot
	if s1.CaseNo != c1.CaseNo || s1.Title != "账号锁定" || s1.Precondition != "已注册账号" || s1.Priority != "P0" {
		t.Fatalf("快照基础字段异常: %+v", s1)
	}
	if len(s1.Tags) != 2 || s1.Tags[0] != "安全" {
		t.Fatalf("快照标签异常: %v", s1.Tags)
	}
	if len(s1.Steps) != 2 || s1.Steps[0].No != 1 || s1.Steps[1].No != 2 ||
		s1.Steps[0].Step != "连续输错密码 3 次" || s1.Steps[1].Expected != "锁定 15 分钟" {
		t.Fatalf("快照步骤异常: %+v", s1.Steps)
	}
	if plan.Items[1].Snapshot.Title != "密码找回" || len(plan.Items[1].Snapshot.Steps) != 2 {
		t.Fatalf("快照 c2 异常: %+v", plan.Items[1].Snapshot)
	}

	// 用例后续修改不影响已建快照：改 c2 标题后计划详情快照仍是旧标题
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+c2.Id.String(),
		`{"title":"密码找回（已改）","expected_version":1}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("改用例标题状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if d := getPlanAs(t, engine, viewer, store.ID(plan.Id)); d.Items[1].Snapshot.Title != "密码找回" {
		t.Fatalf("改用例后快照标题 = %q, 期望保持 密码找回（快照固化）", d.Items[1].Snapshot.Title)
	}

	// 逐计划项提交结果（tster 执行）：
	// item1 全 passed → passed；item2 一步 failed → failed；计划 draft → in_progress
	item1, item2, item3 := plan.Items[0], plan.Items[1], plan.Items[2]
	d := submitAndCheck(t, engine, tster, store.ID(plan.Id), store.ID(item1.Id),
		`{"steps":[{"no":1,"result":"passed"},{"no":2,"result":"passed","actual":"与预期一致"}]}`)
	if d.Status != PlanStatusInProgress {
		t.Fatalf("首条结果后计划状态 = %q, 期望 in_progress", d.Status)
	}
	if got := d.Items[0]; got.Result == nil || *got.Result != "passed" {
		t.Fatalf("item1 汇总结果 = %v, 期望 passed", got.Result)
	}
	if len(d.Items[0].Steps) != 2 || d.Items[0].Steps[1].Actual == nil || *d.Items[0].Steps[1].Actual != "与预期一致" {
		t.Fatalf("item1 步骤结果异常: %+v", d.Items[0].Steps)
	}
	if d.Items[0].ExecutedBy == nil || d.Items[0].ExecutedAt == nil {
		t.Fatalf("item1 应记录执行人与时间: %+v", d.Items[0])
	}
	tstID := userIDByName(t, engine, "tst")
	if *d.Items[0].ExecutedBy != tstID {
		t.Fatalf("item1 执行人 = %s, 期望 %s", d.Items[0].ExecutedBy.String(), tstID.String())
	}
	if d.ItemsDone != 1 {
		t.Fatalf("items_done = %d, 期望 1", d.ItemsDone)
	}

	d = submitAndCheck(t, engine, tster, store.ID(plan.Id), store.ID(item2.Id),
		`{"steps":[{"no":1,"result":"passed"},{"no":2,"result":"failed","actual":"未提示锁定"}],"note":"环境疑似异常"}`)
	if got := d.Items[1]; got.Result == nil || *got.Result != "failed" {
		t.Fatalf("item2 汇总结果 = %v, 期望 failed（任一 failed → failed）", got.Result)
	}
	if got := d.Items[1]; got.Note == nil || *got.Note != "环境疑似异常" {
		t.Fatalf("item2 note 异常: %v", got.Note)
	}
	if d.Status != PlanStatusInProgress {
		t.Fatalf("部分完成时计划状态 = %q, 期望仍为 in_progress", d.Status)
	}

	// item3（blocked+skipped 混合 → blocked）→ 全部有结果 → completed
	d = submitAndCheck(t, engine, tster, store.ID(plan.Id), store.ID(item3.Id),
		`{"steps":[{"no":1,"result":"blocked","actual":"环境不可用"},{"no":2,"result":"skipped"}]}`)
	if got := d.Items[2]; got.Result == nil || *got.Result != "blocked" {
		t.Fatalf("item3 汇总结果 = %v, 期望 blocked（blocked > skipped）", got.Result)
	}
	if d.Status != PlanStatusCompleted {
		t.Fatalf("全部项有结果后计划状态 = %q, 期望 completed", d.Status)
	}

	// 列表进度统计：items_total=3 / items_done=3，状态 completed
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/plans", "", cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("计划列表状态码 = %d, 期望 200", w.Code)
	}
	var list []TestPlanInfo
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].ItemsTotal != 3 || list[0].ItemsDone != 3 || list[0].Status != PlanStatusCompleted {
		t.Fatalf("计划列表统计异常: %+v", list)
	}

	// 幂等重提：item1 重提相同步骤 → 结果不变、步骤行仍 2 条；note 未提供时清空
	d = submitAndCheck(t, engine, tster, store.ID(plan.Id), store.ID(item1.Id),
		`{"steps":[{"no":1,"result":"passed"},{"no":2,"result":"passed"}]}`)
	if got := d.Items[0]; got.Result == nil || *got.Result != "passed" || len(got.Steps) != 2 {
		t.Fatalf("幂等重提后 item1 异常: result=%v steps=%d", got.Result, len(got.Steps))
	}
	if d.Status != PlanStatusCompleted {
		t.Fatalf("幂等重提后计划状态 = %q, 期望仍为 completed", d.Status)
	}
	var stepRows int64
	db.Model(&store.TestPlanStepResult{}).Where("plan_item_id = ?", int64(item1.Id)).Count(&stepRows)
	if stepRows != 2 {
		t.Fatalf("item1 步骤结果行数 = %d, 期望 2（覆盖重写不堆积）", stepRows)
	}
	// 覆盖重算：item2 去掉 failed 步骤重提 → 汇总变 passed；note 未提供 → 清空
	d = submitAndCheck(t, engine, tster, store.ID(plan.Id), store.ID(item2.Id),
		`{"steps":[{"no":1,"result":"passed"},{"no":2,"result":"passed"}]}`)
	if got := d.Items[1]; got.Result == nil || *got.Result != "passed" {
		t.Fatalf("item2 覆盖重算结果 = %v, 期望 passed", got.Result)
	}
	if got := d.Items[1]; got.Note != nil {
		t.Fatalf("item2 note 应已清空: %v", *got.Note)
	}
	// 覆盖重算（skipped 档）：item3 重提 [passed, skipped] → skipped（skipped > passed）
	d = submitAndCheck(t, engine, tster, store.ID(plan.Id), store.ID(item3.Id),
		`{"steps":[{"no":1,"result":"passed"},{"no":2,"result":"skipped"}]}`)
	if got := d.Items[2]; got.Result == nil || *got.Result != "skipped" {
		t.Fatalf("item3 重提汇总结果 = %v, 期望 skipped（skipped > passed）", got.Result)
	}

	// 写动作审计留痕：plan.create / plan.result.submit
	for _, action := range []string{"plan.create", "plan.result.submit"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}

	// ID 一律字符串化（响应顶层与嵌套 items）
	body := mustBody(t, engine, tster, http.MethodGet, "/api/v1/plans/"+plan.Id.String(), "")
	assertIDString(t, body, "id")
	assertIDString(t, body, "project_id")
	assertIDString(t, body, "created_by")
}

// submitAndCheck 提交执行结果并断言 200，返回更新后的计划详情。
func submitAndCheck(t *testing.T, engine *gin.Engine, who *http.Cookie, planID, itemID store.ID, body string) TestPlanDetail {
	t.Helper()
	w := submitResultRaw(t, engine, who, planID, itemID, body)
	if w.Code != http.StatusOK {
		t.Fatalf("提交结果状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var d TestPlanDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析提交结果响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// TestPlanValidation 创建与提交的参数校验：空 case_ids/跨项目用例/未知步骤序号/
// 重复序号/空 steps/空计划名/空 PATCH/计划项不属于该计划/删除级联。
func TestPlanValidation(t *testing.T) {
	engine, db, pm, tster, _, _, _, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例一")
	c2 := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例二")

	// 空 case_ids → 400；空 name → 400
	if w := createPlanRaw(t, engine, tster, project.Id, `{"name":"空用例列表","case_ids":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("空 case_ids 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := createPlanRaw(t, engine, tster, project.Id, fmt.Sprintf(`{"name":"","case_ids":["%s"]}`, c1.Id)); w.Code != http.StatusBadRequest {
		t.Fatalf("空计划名状态码 = %d, 期望 400", w.Code)
	}

	// 跨项目用例 → 400（admin 建第二项目，其用例不在本项目内）
	projB := createProjectAs(t, engine, loginAdmin(t, engine), "项目乙")
	modB := createModuleAs(t, engine, pm, projB.Id, "模块乙", nil)
	caseB := createCaseAs(t, engine, tster, projB.Id, modB.Id, "项目乙用例")
	if w := createPlanRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"name":"跨项目计划","case_ids":["%s","%s"]}`, c1.Id, caseB.Id)); w.Code != http.StatusBadRequest {
		t.Fatalf("跨项目用例状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 建两个计划：p1 正常流转，p2 用于"项不属于该计划"断言
	p1 := createPlanAs(t, engine, tster, project.Id, "校验计划一", c1.Id, c2.Id)
	p2 := createPlanAs(t, engine, tster, project.Id, "校验计划二", c1.Id)
	planID, plan2ID := store.ID(p1.Id), store.ID(p2.Id)
	item1 := store.ID(p1.Items[0].Id)
	itemOfP2 := store.ID(p2.Items[0].Id)

	// 未知步骤序号（快照仅 1 条步骤）→ 400；重复序号 → 400；空 steps → 400；非法枚举 → 400
	if w := submitResultRaw(t, engine, tster, planID, item1, `{"steps":[{"no":2,"result":"passed"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("未知步骤序号状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := submitResultRaw(t, engine, tster, planID, item1, `{"steps":[{"no":1,"result":"passed"},{"no":1,"result":"failed"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("重复步骤序号状态码 = %d, 期望 400", w.Code)
	}
	if w := submitResultRaw(t, engine, tster, planID, item1, `{"steps":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("空 steps 状态码 = %d, 期望 400", w.Code)
	}
	if w := submitResultRaw(t, engine, tster, planID, item1, `{"steps":[{"no":1,"result":"ok"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("非法结果枚举状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	// p2 的项挂在 p1 路径下提交 → 404（计划项不属于该计划）
	if w := submitResultRaw(t, engine, tster, planID, itemOfP2, `{"steps":[{"no":1,"result":"passed"}]}`); w.Code != http.StatusNotFound {
		t.Fatalf("跨计划提交状态码 = %d, 期望 404", w.Code)
	}

	// PATCH：空 body 400；改名 200（不限制状态，draft 亦可改）
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/plans/"+planID.String(), `{}`, cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("空 PATCH 计划状态码 = %d, 期望 400", w.Code)
	}
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/plans/"+planID.String(),
		`{"name":"改名后的计划","description":"新描述"}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH 计划状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patched TestPlanDetail
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.Name != "改名后的计划" || patched.Description != "新描述" || patched.Status != PlanStatusDraft {
		t.Fatalf("PATCH 后计划字段异常: %+v", patched)
	}

	// 提交一个结果后删除计划 → 204 级联（items 与步骤结果一并删除）
	_ = submitAndCheck(t, engine, tster, plan2ID, itemOfP2, `{"steps":[{"no":1,"result":"passed"}]}`)
	var items, stepRows int64
	db.Model(&store.TestPlanItem{}).Where("plan_id = ?", int64(plan2ID)).Count(&items)
	db.Model(&store.TestPlanStepResult{}).Where("plan_item_id = ?", int64(itemOfP2)).Count(&stepRows)
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/plans/"+plan2ID.String(), "", cookieHeader(tster)); w.Code != http.StatusNoContent {
		t.Fatalf("删除计划状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/plans/"+plan2ID.String(), "", cookieHeader(tster)); w.Code != http.StatusNotFound {
		t.Fatalf("删除后 GET 计划状态码 = %d, 期望 404", w.Code)
	}
	db.Model(&store.TestPlanItem{}).Where("plan_id = ?", int64(plan2ID)).Count(&items)
	db.Model(&store.TestPlanStepResult{}).Where("plan_item_id = ?", int64(itemOfP2)).Count(&stepRows)
	if items != 0 || stepRows != 0 {
		t.Fatalf("删除后应级联清空: items=%d step_rows=%d", items, stepRows)
	}

	// 非法路径 ID → 400；不存在的计划/项 → 404
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/plans/not-a-number", "", cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法计划 ID 状态码 = %d, 期望 400", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/plans/999", "", cookieHeader(tster)); w.Code != http.StatusNotFound {
		t.Fatalf("不存在计划状态码 = %d, 期望 404", w.Code)
	}
	if w := submitResultRaw(t, engine, tster, planID, store.ID(999), `{"steps":[{"no":1,"result":"passed"}]}`); w.Code != http.StatusNotFound {
		t.Fatalf("不存在计划项状态码 = %d, 期望 404", w.Code)
	}
}

// TestPlanPermissionMatrix 计划权限矩阵：写/删/提交结果=身份门（默认全开）；
// 读=全员（read）；PAT scope 三层校验（scope→身份→存在性）。
func TestPlanPermissionMatrix(t *testing.T) {
	engine, _, pm, tster, dev, viewer, outsider, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "矩阵用例")
	body := fmt.Sprintf(`{"name":"矩阵计划","case_ids":["%s"]}`, c1.Id)

	// tester 建计划 → 201（执行发起者）
	w := createPlanRaw(t, engine, tster, project.Id, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("tester 建计划状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var plan TestPlanDetail
	_ = json.Unmarshal(w.Body.Bytes(), &plan)
	planID := store.ID(plan.Id)
	itemID := store.ID(plan.Items[0].Id)
	resultBody := `{"steps":[{"no":1,"result":"passed"}]}`

	// developer 建计划/提交结果 → 201/200（身份写门，默认全开）
	if w := createPlanRaw(t, engine, dev, project.Id, body); w.Code != http.StatusCreated {
		t.Fatalf("developer 建计划状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	if w := submitResultRaw(t, engine, dev, planID, itemID, resultBody); w.Code != http.StatusOK {
		t.Fatalf("developer 提交结果状态码 = %d, 期望 200", w.Code)
	}

	// 非成员建计划/读计划 → 201/200（read 全员可见）
	if w := createPlanRaw(t, engine, outsider, project.Id, body); w.Code != http.StatusCreated {
		t.Fatalf("非成员建计划状态码 = %d, 期望 201", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/plans/"+planID.String(), "", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("非成员读计划状态码 = %d, 期望 200", w.Code)
	}

	// viewer 读计划/列表 → 200；提交结果 → 200；删独立新建计划 → 204
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/plans/"+planID.String(), "", cookieHeader(viewer)); w.Code != http.StatusOK {
		t.Fatalf("viewer 读计划状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/plans", "", cookieHeader(viewer)); w.Code != http.StatusOK {
		t.Fatalf("viewer 计划列表状态码 = %d, 期望 200", w.Code)
	}
	if w := submitResultRaw(t, engine, viewer, planID, itemID, resultBody); w.Code != http.StatusOK {
		t.Fatalf("viewer 提交结果状态码 = %d, 期望 200", w.Code)
	}
	viewerPlan := createPlanRaw(t, engine, viewer, project.Id, body)
	if viewerPlan.Code != http.StatusCreated {
		t.Fatalf("viewer 建待删计划状态码 = %d, 期望 201, 响应 %s", viewerPlan.Code, viewerPlan.Body.String())
	}
	var viewerPlanDetail TestPlanDetail
	_ = json.Unmarshal(viewerPlan.Body.Bytes(), &viewerPlanDetail)
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/plans/"+viewerPlanDetail.Id.String(), "", cookieHeader(viewer)); w.Code != http.StatusNoContent {
		t.Fatalf("viewer 删计划状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}

	// PAT scope：只 plans:read → 读 200 / 建 403 / 提交 403；无关 scope → 读 403；默认全开 → 201
	readPat := createPatAs(t, engine, pm, []string{"plans:read"})
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/plans/"+planID.String(), "",
		map[string]string{"Authorization": "Bearer " + readPat}); w.Code != http.StatusOK {
		t.Fatalf("plans:read PAT 读计划状态码 = %d, 期望 200", w.Code)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/plans", body,
		map[string]string{"Authorization": "Bearer " + readPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("plans:read PAT 建计划状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/plans/"+planID.String()+"/items/"+itemID.String()+"/result", resultBody,
		map[string]string{"Authorization": "Bearer " + readPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("plans:read PAT 提交结果状态码 = %d, 期望 403", w.Code)
	}
	otherPat := createPatAs(t, engine, pm, []string{"cases:read"})
	w = doJSON(t, engine, http.MethodGet, "/api/v1/plans/"+planID.String(), "",
		map[string]string{"Authorization": "Bearer " + otherPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cases:read PAT 读计划状态码 = %d, 期望 403", w.Code)
	}
	fullPat := createPatAs(t, engine, pm, nil)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/plans", body,
		map[string]string{"Authorization": "Bearer " + fullPat})
	if w.Code != http.StatusCreated {
		t.Fatalf("默认全开 PAT 建计划状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
}
