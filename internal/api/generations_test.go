package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M2-3 接口级测试（Mock Provider 全链路，验收核心）：
//   - 发起 → 计划行落库（prompt 断言含 PRD 文本，围栏 JSON 宽松解析）
//   - 勾选计划行 → generate-cases → 草稿落库（prompt 断言含计划行与模块样本用例——最小 RAG）
//   - 采纳草稿 → 正式用例创建（编号 TC-00x + v1 版本快照）→ adopted_case_id 回填
//   - 全部草稿决策完毕 → 会话 adopted；regenerate plan 废弃旧产物重新生成
//   - Provider 错误注入 → 会话 failed + error 落库（regenerate 重试恢复）
//   - 权限矩阵：developer 发起 403 / 非成员 404 / 缺 scope PAT 403 / viewer 读 200
//   - 飞书来源：未配置凭据 400 / 拉取失败 502 / 拉取成功落快照

// 测试用 Mock 响应（计划带 ```json 围栏 + 前后杂散文本，覆盖宽松解析；用例为纯净 JSON）。
const (
	testPlanFenced = "好的，以下是测试计划：\n```json\n" +
		`[{"module_name":"登录","scope":"覆盖登录表单校验与账号锁定","priority":"P0","notes":"锁定阈值对齐安全策略"},` +
		`{"module_name":"支付","scope":"覆盖支付下单与退款","priority":"P1","notes":"关注金额边界"}]` +
		"\n```\n请查收。"
	testCasesJSON = `[{"plan_item_id":1,"title":"输错密码三次后账号锁定","precondition":"已注册账号且未锁定","priority":"P0",` +
		`"steps":[{"no":1,"step":"连续三次输入错误密码","expected":"账号锁定 15 分钟并提示"}],"tags":["登录","安全"]},` +
		`{"plan_item_id":1,"title":"正确密码登录成功","precondition":"已注册账号","priority":"P1",` +
		`"steps":[{"step":"输入正确用户名密码","expected":"登录成功跳转首页"}],"tags":["登录"]}]`
	testPRD = "Litmus 测试 PRD：一、登录模块支持账号密码登录，连续输错三次锁定 15 分钟。二、支付模块支持下单与退款。"
)

// genFixture 生成链路测试夹具：注入 Mock 响应/错误与飞书拉取桩的项目环境。
func genFixture(t *testing.T, responses []string, errs []error, fetch service.FeishuFetcher) (
	engine *gin.Engine, db *gorm.DB, mock *ai.Mock, pm, tster, dev, viewer,
	outsider *http.Cookie, project ProjectInfo) {
	t.Helper()
	engine, db, mock = newGenerationServer(t, responses, errs, fetch)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "gpm", "生成项目经理")
	createUserAs(t, engine, admin, "gtst", "生成测试工程师")
	createUserAs(t, engine, admin, "gdev", "生成开发")
	createUserAs(t, engine, admin, "gvw", "生成只读")
	createUserAs(t, engine, admin, "gout", "生成局外人")

	pm = login(t, engine, "gpm", userPassword)
	tster = login(t, engine, "gtst", userPassword)
	dev = login(t, engine, "gdev", userPassword)
	viewer = login(t, engine, "gvw", userPassword)
	outsider = login(t, engine, "gout", userPassword)

	project = createProjectAs(t, engine, admin, "生成会话项目")
	return
}

// startGeneration 发起 text 来源的生成会话并断言 201。
func startGeneration(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, prd string) GenerationDetail {
	t.Helper()
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID.String()+"/generations",
		fmt.Sprintf(`{"source":"text","content":%q}`, prd), cookieHeader(who))
	if w.Code != http.StatusCreated {
		t.Fatalf("发起生成状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var d GenerationDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析生成会话响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// patchPlanItem 勾选计划行并断言 200。
func patchPlanItem(t *testing.T, engine *gin.Engine, who *http.Cookie, sessionID store.ID, itemID store.ID, adopted bool) PlanItemInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+sessionID.String()+"/plan-items/"+itemID.String(),
		fmt.Sprintf(`{"adopted":%t}`, adopted), cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("勾选计划行状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var item PlanItemInfo
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
		t.Fatalf("解析计划行响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return item
}

// getGenerationDetail 拉取会话详情并断言 200。
func getGenerationDetail(t *testing.T, engine *gin.Engine, who *http.Cookie, sessionID store.ID) GenerationDetail {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/generations/"+sessionID.String(), "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("会话详情状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var d GenerationDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析会话详情失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// TestGenerationFullFlow Mock 全链路（验收核心）：发起 → 计划围栏 JSON 宽松解析落库 →
// prompt 断言（PRD 文本 / 计划行 / 模块样本用例）→ 勾选 → 草稿 → 采纳建正式用例
// （P01-TC-002 + v1 快照 + adopted_case_id 回填）→ 拒绝 → 会话 adopted →
// regenerate plan 废弃旧产物重新生成 → 决策不可逆 409 → 状态守卫 409。
func TestGenerationFullFlow(t *testing.T) {
	engine, db, mock, _, tster, _, viewer, _, project := genFixture(t,
		[]string{testPlanFenced, testCasesJSON}, nil, nil)

	// 风格对齐样本：登录模块下 tester 建 1 条既有用例（编号 P01-TC-001）
	loginMod := createModuleAs(t, engine, tster, project.Id, "登录", nil)
	sample := createCaseAs(t, engine, tster, project.Id, loginMod.Id, "样本-密码错误提示")
	if sample.CaseNo != "P01-TC-001" {
		t.Fatalf("样本用例编号 = %q, 期望 P01-TC-001", sample.CaseNo)
	}

	// 1. 发起生成（text 来源）→ plan_review + 计划行落库（围栏 JSON 宽松解析）
	detail := startGeneration(t, engine, tster, project.Id, testPRD)
	if detail.Status != GenerationStatusPlanReview {
		t.Fatalf("发起后状态 = %q, 期望 plan_review, error %v", detail.Status, detail.Error)
	}
	if detail.ProviderType != "mock" || detail.Model != "mock" {
		t.Fatalf("provider_type/model = %q/%q, 期望 mock/mock", detail.ProviderType, detail.Model)
	}
	if len(detail.PlanItems) != 2 {
		t.Fatalf("计划行数量 = %d, 期望 2（宽松解析应剥围栏）, 响应字段: %+v", len(detail.PlanItems), detail.PlanItems)
	}
	if detail.PlanItems[0].ModuleName != "登录" || detail.PlanItems[0].Priority != CasePriorityP0 ||
		detail.PlanItems[0].Adopted != nil {
		t.Fatalf("计划行字段异常: %+v", detail.PlanItems[0])
	}
	assertIDString(t, mustBody(t, engine, tster, http.MethodGet,
		"/api/v1/generations/"+detail.Id.String(), ""), "id")
	assertIDString(t, mustBody(t, engine, tster, http.MethodGet,
		"/api/v1/generations/"+detail.Id.String(), ""), "project_id")

	// prompt 断言：发给 Provider 的消息包含 PRD 全文
	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("Provider 调用次数 = %d, 期望 1", len(calls))
	}
	if !messagesContain(calls[0], testPRD) {
		t.Fatalf("计划 prompt 未包含 PRD 文本: %+v", calls[0])
	}

	// 2. 未勾选时 generate-cases → 400（没有已采纳的计划行）
	w := doJSON(t, engine, http.MethodPost, "/api/v1/generations/"+detail.Id.String()+"/generate-cases", "", cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("未勾选生成用例状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 3. 部分采纳计划行：item1 采纳、item2 拒绝
	item1 := patchPlanItem(t, engine, tster, detail.Id, detail.PlanItems[0].Id, true)
	if item1.Adopted == nil || !*item1.Adopted {
		t.Fatalf("勾选后 adopted 异常: %+v", item1)
	}
	patchPlanItem(t, engine, tster, detail.Id, detail.PlanItems[1].Id, false)

	// 4. generate-cases → 草稿落库（prompt 断言：计划行 + 模块样本用例）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/generations/"+detail.Id.String()+"/generate-cases", "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("生成用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var genDetail GenerationDetail
	if err := json.Unmarshal(w.Body.Bytes(), &genDetail); err != nil {
		t.Fatalf("解析生成用例响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if genDetail.Status != GenerationStatusCasesReview {
		t.Fatalf("生成用例后状态 = %q, 期望 cases_review, error %v", genDetail.Status, genDetail.Error)
	}
	if len(genDetail.CaseDrafts) != 2 {
		t.Fatalf("草稿数量 = %d, 期望 2", len(genDetail.CaseDrafts))
	}
	if genDetail.CaseDrafts[0].PlanItemId != detail.PlanItems[0].Id {
		t.Fatalf("草稿关联计划行异常: 期望 %s, 实际 %s", detail.PlanItems[0].Id, genDetail.CaseDrafts[0].PlanItemId)
	}
	if genDetail.CaseDrafts[0].Title != "输错密码三次后账号锁定" || len(genDetail.CaseDrafts[0].Steps) != 1 {
		t.Fatalf("草稿字段异常: %+v", genDetail.CaseDrafts[0])
	}
	calls = mock.Calls()
	if len(calls) != 2 {
		t.Fatalf("Provider 调用次数 = %d, 期望 2", len(calls))
	}
	if !messagesContain(calls[1], "登录") || !messagesContain(calls[1], "覆盖登录表单校验与账号锁定") {
		t.Fatalf("用例 prompt 未包含计划行内容: %+v", calls[1])
	}
	if !messagesContain(calls[1], "样本-密码错误提示") {
		t.Fatalf("用例 prompt 未包含模块样本用例（风格对齐）: %+v", calls[1])
	}

	// 采纳缺 module_id → 400
	w = doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+detail.Id.String()+"/case-drafts/"+genDetail.CaseDrafts[0].Id.String(),
		`{"adopted":true}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("采纳缺 module_id 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 5. 采纳草稿 → 正式用例创建（P01-TC-002 + v1 快照）→ adopted_case_id 回填
	w = doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+detail.Id.String()+"/case-drafts/"+genDetail.CaseDrafts[0].Id.String(),
		fmt.Sprintf(`{"adopted":true,"module_id":"%s"}`, loginMod.Id), cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("采纳草稿状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var adopted CaseDraftInfo
	if err := json.Unmarshal(w.Body.Bytes(), &adopted); err != nil {
		t.Fatalf("解析采纳草稿响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if adopted.Adopted == nil || !*adopted.Adopted || adopted.AdoptedCaseId == nil || adopted.CaseNo == nil {
		t.Fatalf("采纳草稿回填异常: %+v", adopted)
	}
	if *adopted.CaseNo != "P01-TC-002" {
		t.Fatalf("采纳创建的用例编号 = %q, 期望 P01-TC-002", *adopted.CaseNo)
	}

	// 用例库确认新用例（编号 + version=1 + v1 版本快照存在）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+adopted.AdoptedCaseId.String(), "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("查询采纳创建的用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var tc CaseInfo
	if err := json.Unmarshal(w.Body.Bytes(), &tc); err != nil {
		t.Fatalf("解析用例详情失败: %v, 响应 %s", err, w.Body.String())
	}
	if tc.CaseNo != "P01-TC-002" || tc.Version != 1 || tc.ModuleId != loginMod.Id ||
		tc.Title != "输错密码三次后账号锁定" || len(tc.Steps) != 1 {
		t.Fatalf("采纳创建的用例字段异常: %+v", tc)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+adopted.AdoptedCaseId.String()+"/versions", "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("版本列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var versions []CaseVersionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &versions); err != nil {
		t.Fatalf("解析版本列表失败: %v", err)
	}
	if len(versions) != 1 || versions[0].Version != 1 {
		t.Fatalf("版本链异常（期望存在 v1 快照）: %+v", versions)
	}

	// 6. 决策不可逆：重复处理已采纳草稿 → 409
	w = doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+detail.Id.String()+"/case-drafts/"+genDetail.CaseDrafts[0].Id.String(),
		`{"adopted":false}`, cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("重复处理草稿状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	// cases_review 下再次 generate-cases → 409（状态守卫）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/generations/"+detail.Id.String()+"/generate-cases", "", cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("cases_review 重复生成用例状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 7. regenerate plan → 旧计划行与草稿废弃、新计划行生成（status 回 plan_review）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/generations/"+detail.Id.String()+"/regenerate",
		`{"target":"plan"}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("重生成计划状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var regen GenerationDetail
	if err := json.Unmarshal(w.Body.Bytes(), &regen); err != nil {
		t.Fatalf("解析重生成响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if regen.Status != GenerationStatusPlanReview {
		t.Fatalf("重生成计划后状态 = %q, 期望 plan_review, error %v", regen.Status, regen.Error)
	}
	if len(regen.PlanItems) != 2 || len(regen.CaseDrafts) != 0 {
		t.Fatalf("重生成计划后计划行/草稿数量异常: %d/%d", len(regen.PlanItems), len(regen.CaseDrafts))
	}
	for _, old := range detail.PlanItems {
		for _, fresh := range regen.PlanItems {
			if old.Id == fresh.Id {
				t.Fatalf("旧计划行 %s 未被废弃清除", old.Id)
			}
		}
	}

	// 8. 全部草稿决策完毕 → 会话 adopted
	patchPlanItem(t, engine, tster, detail.Id, regen.PlanItems[0].Id, true)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/generations/"+detail.Id.String()+"/generate-cases", "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("二次生成用例状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var second GenerationDetail
	_ = json.Unmarshal(w.Body.Bytes(), &second)
	w = doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+detail.Id.String()+"/case-drafts/"+second.CaseDrafts[0].Id.String(),
		fmt.Sprintf(`{"adopted":true,"module_id":"%s"}`, loginMod.Id), cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("二次采纳状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+detail.Id.String()+"/case-drafts/"+second.CaseDrafts[1].Id.String(),
		`{"adopted":false}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("二次拒绝状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	final := getGenerationDetail(t, engine, tster, detail.Id)
	if final.Status != GenerationStatusAdopted {
		t.Fatalf("全部决策后状态 = %q, 期望 adopted", final.Status)
	}

	// adopted 归档后：regenerate / 勾选 / 处理草稿均 409
	w = doJSON(t, engine, http.MethodPost, "/api/v1/generations/"+detail.Id.String()+"/regenerate",
		`{"target":"plan"}`, cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("归档后重生成状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+detail.Id.String()+"/plan-items/"+final.PlanItems[0].Id.String(),
		`{"adopted":true}`, cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("归档后勾选计划行状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 审计留痕：生成会话关键动作均入 audit_logs
	for _, action := range []string{"generation.create", "plan_item.update", "cases.generate", "draft.adopt", "draft.reject", "generation.regenerate_plan"} {
		var count int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&count)
		if count == 0 {
			t.Fatalf("审计记录缺少动作 %q", action)
		}
	}

	// viewer 读会话详情 200（读 = 任意项目成员）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/generations/"+detail.Id.String(), "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 读会话详情状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
}

// messagesContain 判断一组消息中是否有任一消息包含指定文本。
func messagesContain(messages []ai.Message, text string) bool {
	for _, m := range messages {
		if strings.Contains(m.Content, text) {
			return true
		}
	}
	return false
}

// TestGenerationProviderError Provider 错误注入 → 会话 failed + error 落库；
// regenerate 重试后 errors 耗尽回落 responses 队列 → 恢复 plan_review。
func TestGenerationProviderError(t *testing.T) {
	engine, _, _, _, tster, _, _, _, project := genFixture(t,
		[]string{testPlanFenced}, []error{errors.New("mock provider 注入的模型故障")}, nil)

	detail := startGeneration(t, engine, tster, project.Id, testPRD)
	if detail.Status != GenerationStatusFailed {
		t.Fatalf("Provider 失败后会话状态 = %q, 期望 failed", detail.Status)
	}
	if detail.Error == nil || !strings.Contains(*detail.Error, "mock provider 注入的模型故障") {
		t.Fatalf("failed 会话 error 落库异常: %v", detail.Error)
	}
	if len(detail.PlanItems) != 0 {
		t.Fatalf("失败会话不应有计划行, 实际 %d 条", len(detail.PlanItems))
	}

	// failed 会话 regenerate plan 重试 → 恢复 plan_review（mock errors 已耗尽，回落 responses）
	w := doJSON(t, engine, http.MethodPost, "/api/v1/generations/"+detail.Id.String()+"/regenerate",
		`{"target":"plan"}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("失败后重试状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var regen GenerationDetail
	if err := json.Unmarshal(w.Body.Bytes(), &regen); err != nil {
		t.Fatalf("解析重试响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if regen.Status != GenerationStatusPlanReview || len(regen.PlanItems) != 2 {
		t.Fatalf("重试后状态/计划行异常: status=%q items=%d error=%v", regen.Status, len(regen.PlanItems), regen.Error)
	}
}

// TestGenerationParseFailure 模型输出无数组（解析失败）→ 会话 failed + error 落库。
func TestGenerationParseFailure(t *testing.T) {
	engine, _, _, _, tster, _, _, _, project := genFixture(t, []string{"抱歉，我无法以 JSON 形式输出该需求。"}, nil, nil)

	detail := startGeneration(t, engine, tster, project.Id, testPRD)
	if detail.Status != GenerationStatusFailed {
		t.Fatalf("解析失败后会话状态 = %q, 期望 failed", detail.Status)
	}
	if detail.Error == nil || !strings.Contains(*detail.Error, "JSON") {
		t.Fatalf("解析失败 error 落库异常: %v", detail.Error)
	}
}

// TestGenerationPermissionMatrix 生成会话权限矩阵：任意登录用户可发起/读（身份门，默认全开）/
// 缺 scope PAT 403 / generations:write PAT 可发起 / viewer 读 200。
func TestGenerationPermissionMatrix(t *testing.T) {
	// 单一计划响应（mock 耗尽后循环）：本测试多次发起，均只需计划生成成功
	engine, _, _, pm, tster, dev, viewer, outsider, project := genFixture(t, []string{testPlanFenced}, nil, nil)

	// developer 发起 → 201（generations:write 身份门，默认全开）
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		fmt.Sprintf(`{"source":"text","content":%q}`, testPRD), cookieHeader(dev))
	if w.Code != http.StatusCreated {
		t.Fatalf("developer 发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	// viewer 发起 → 201
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		fmt.Sprintf(`{"source":"text","content":%q}`, testPRD), cookieHeader(viewer))
	if w.Code != http.StatusCreated {
		t.Fatalf("viewer 发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	// 非成员发起 → 201；读列表 → 200（read 全员可见）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		fmt.Sprintf(`{"source":"text","content":%q}`, testPRD), cookieHeader(outsider))
	if w.Code != http.StatusCreated {
		t.Fatalf("非成员发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/generations", "", cookieHeader(outsider))
	if w.Code != http.StatusOK {
		t.Fatalf("非成员读列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 缺 scope 的 PAT（只给 cases:read）→ 发起 403 / 读列表 403（scope 先于角色判定）
	scopedPat := createPatAs(t, engine, pm, []string{"cases:read"})
	patHeader := map[string]string{"Authorization": "Bearer " + scopedPat}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		fmt.Sprintf(`{"source":"text","content":%q}`, testPRD), patHeader)
	if w.Code != http.StatusForbidden {
		t.Fatalf("缺 scope PAT 发起状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/generations", "", patHeader)
	if w.Code != http.StatusForbidden {
		t.Fatalf("缺 scope PAT 读列表状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	// generations:write PAT（pm 的）→ 发起 201
	genPat := createPatAs(t, engine, pm, []string{"generations:write"})
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		fmt.Sprintf(`{"source":"text","content":%q}`, testPRD),
		map[string]string{"Authorization": "Bearer " + genPat})
	if w.Code != http.StatusCreated {
		t.Fatalf("generations:write PAT 发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// tester 发起 → 201（测试工程师是生成作者）；viewer 读列表 200
	detail := startGeneration(t, engine, tster, project.Id, testPRD)
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/generations", "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 读列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var list []GenerationInfo
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析列表失败: %v", err)
	}
	if len(list) != 5 || list[0].Id != detail.Id {
		t.Fatalf("会话列表异常（倒序，dev/viewer/非成员/PAT/tester 各 1 次）: len=%d first=%s", len(list), list[0].Id)
	}

	// viewer 勾选计划行 → 200（写门全开；两行勾满后会话转 drafting）
	w = doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+detail.Id.String()+"/plan-items/"+detail.PlanItems[0].Id.String(),
		`{"adopted":true}`, cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 勾选状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch,
		"/api/v1/generations/"+detail.Id.String()+"/plan-items/"+detail.PlanItems[1].Id.String(),
		`{"adopted":true}`, cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 勾选第二行状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 不存在会话 → 404；非法会话 ID → 400
	w = doJSON(t, engine, http.MethodGet, "/api/v1/generations/999", "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在会话状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/generations/not-a-number", "", cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法会话 ID 状态码 = %d, 期望 400", w.Code)
	}
}

// TestGenerationFeishuSource 飞书来源：ref 必填、未配置凭据 400、拉取失败 502、
// 拉取成功落快照（prompt 断言含文档正文、prd_ref 落库）。
func TestGenerationFeishuSource(t *testing.T) {
	fetchOK := func(_ context.Context, ref string) (string, error) {
		return "飞书 PRD 正文：会员积分体系，含积分获取、消耗与过期规则。", nil
	}
	fetchErr := func(_ context.Context, ref string) (string, error) {
		return "", errors.New("wiki 节点不存在")
	}

	t.Run("未配置凭据_400", func(t *testing.T) {
		engine, _, _, _, tster, _, _, _, project := genFixture(t, []string{testPlanFenced}, nil, nil)
		w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
			`{"source":"feishu","ref":"https://x.feishu.cn/wiki/tok1"}`, cookieHeader(tster))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("未配置凭据状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "飞书凭据未配置") {
			t.Fatalf("未配置凭据错误提示异常: %s", w.Body.String())
		}
	})
	t.Run("缺ref_400", func(t *testing.T) {
		engine, _, _, _, tster, _, _, _, project := genFixture(t, []string{testPlanFenced}, nil, fetchOK)
		w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
			`{"source":"feishu"}`, cookieHeader(tster))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("缺 ref 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
		}
	})
	t.Run("拉取失败_502", func(t *testing.T) {
		engine, _, _, _, tster, _, _, _, project := genFixture(t, []string{testPlanFenced}, nil, fetchErr)
		w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
			`{"source":"feishu","ref":"tok-bad"}`, cookieHeader(tster))
		if w.Code != http.StatusBadGateway {
			t.Fatalf("拉取失败状态码 = %d, 期望 502, 响应 %s", w.Code, w.Body.String())
		}
	})
	t.Run("拉取成功_落快照", func(t *testing.T) {
		engine, _, mock, _, tster, _, _, _, project := genFixture(t, []string{testPlanFenced}, nil, fetchOK)
		w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
			`{"source":"feishu","ref":"https://x.feishu.cn/wiki/tok1"}`, cookieHeader(tster))
		if w.Code != http.StatusCreated {
			t.Fatalf("飞书发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
		}
		var d GenerationDetail
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
		if d.PrdRef == nil || *d.PrdRef != "https://x.feishu.cn/wiki/tok1" {
			t.Fatalf("prd_ref 落库异常: %v", d.PrdRef)
		}
		if d.Status != GenerationStatusPlanReview {
			t.Fatalf("飞书发起后状态 = %q, 期望 plan_review", d.Status)
		}
		calls := mock.Calls()
		if len(calls) != 1 || !messagesContain(calls[0], "会员积分体系") {
			t.Fatalf("飞书发起后 prompt 未包含文档正文: %+v", calls)
		}
	})
}

// TestGenerationTextSourceValidation text/upload 来源校验：content 必填 400、超 200KB 400、
// upload 带文件名 ref 落库。
func TestGenerationTextSourceValidation(t *testing.T) {
	engine, _, _, _, tster, _, _, _, project := genFixture(t, []string{testPlanFenced}, nil, nil)

	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		`{"source":"text"}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("text 缺 content 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		`{"source":"nope","content":"x"}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 source 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	big := strings.Repeat("a", 200*1024+1)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		fmt.Sprintf(`{"source":"text","content":%q}`, big), cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("超 200KB 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// upload 来源带文件名：ref 落库
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations",
		fmt.Sprintf(`{"source":"upload","ref":"需求文档.md","content":%q}`, testPRD), cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("upload 发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var d GenerationDetail
	_ = json.Unmarshal(w.Body.Bytes(), &d)
	if d.PrdRef == nil || *d.PrdRef != "需求文档.md" {
		t.Fatalf("upload ref 落库异常: %v", d.PrdRef)
	}
}

// generationAPIDesignFetcherFake 是可编程的 Figma 设计抓取器，避免 REST 测试依赖外部 MCP。
type generationAPIDesignFetcherFake struct {
	snapshot *figma.Snapshot
	err      error
	refs     []figma.DesignRef
}

func (f *generationAPIDesignFetcherFake) Ping(context.Context) error { return f.err }

func (f *generationAPIDesignFetcherFake) FetchSnapshot(_ context.Context, ref figma.DesignRef) (*figma.Snapshot, error) {
	f.refs = append(f.refs, ref)
	if f.err != nil {
		return nil, f.err
	}
	if f.snapshot == nil {
		return nil, fmt.Errorf("%w: 设计上下文为空", figma.ErrInvalidDesign)
	}
	snapshot := *f.snapshot
	snapshot.Ref = ref
	return &snapshot, nil
}

func newGenerationAPIDesignServer(t *testing.T, fetcher figma.DesignFetcher) (*gin.Engine, *ai.Mock, *http.Cookie, ProjectInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := openTestDB(t)
	snowflakeID := store.NewID()
	for _, model := range []store.AIModel{
		{ID: 9, APIFormat: "visual-mock", ModelID: "vision-model", BaseURL: "https://vision.example.com", VisionEnabled: true, Enabled: true},
		{ID: 10, APIFormat: "text-mock", ModelID: "text-model", BaseURL: "https://text.example.com", Enabled: true},
		{ID: snowflakeID, APIFormat: "visual-mock", ModelID: "snowflake-model", BaseURL: "https://snowflake.example.com", VisionEnabled: true, Enabled: true},
	} {
		if err := db.Create(&model).Error; err != nil {
			t.Fatalf("创建模型引用失败: %v", err)
		}
	}
	provider := ai.NewMock([]string{testPlanFenced})
	holders := service.NewIntegrationHolders()
	holders.AI.Set(service.AIRuntime{
		Provider: provider, Type: "visual-mock", Model: "default-vision", DefaultVision: true,
		Models: map[int64]service.AIModelRuntime{
			9:           {ID: 9, Provider: provider, Type: "visual-mock", Model: "vision-model", Vision: true, Enabled: true},
			10:          {ID: 10, Provider: provider, Type: "text-mock", Model: "text-model", Vision: false, Enabled: true},
			snowflakeID: {ID: snowflakeID, Provider: provider, Type: "visual-mock", Model: "snowflake-model", Vision: true, Enabled: true},
		},
	})
	holders.Figma.Set(fetcher)
	auth := service.New(db)
	generation := service.NewGenerationService(db, holders.AI, holders.FeishuFetch,
		service.NewCaseService(db), service.NewKnowledgeService(db), holders.Figma)
	engine := gin.New()
	engine.Use(middleware.Audit(db), gin.Recovery())
	RegisterHandlersWithOptions(engine, &Server{
		Auth: auth, Users: service.NewUserService(db), Projects: service.NewProjectService(db), Generations: generation,
		Settings: service.NewSettingsService(db, config.SecurityConfig{}, config.Default(), holders),
	}, GinServerOptions{Middlewares: []MiddlewareFunc{MiddlewareFunc(middleware.Auth(auth))}})
	admin := loginAdmin(t, engine)
	project := createProjectAs(t, engine, admin, "设计生成项目")
	return engine, provider, admin, project
}

func postGenerationAPI(t *testing.T, engine *gin.Engine, admin *http.Cookie, project ProjectInfo, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("编码请求失败: %v", err)
	}
	return doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/generations", string(raw), cookieHeader(admin))
}

func generationAPIDesignSnapshot() *figma.Snapshot {
	return &figma.Snapshot{
		Content:        "# Login screen\nPrimary button submits the form",
		Screenshot:     []byte{0, 1, 2, 255},
		ScreenshotMIME: "image/png",
	}
}

func assertGenerationNoScreenshot(t *testing.T, value any) {
	t.Helper()
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			lower := strings.ToLower(key)
			if strings.Contains(lower, "screenshot") || strings.Contains(lower, "base64") {
				t.Fatalf("响应不得包含截图或 base64 字段 %q: %#v", key, value)
			}
			assertGenerationNoScreenshot(t, child)
		}
	case []any:
		for _, child := range value {
			assertGenerationNoScreenshot(t, child)
		}
	}
}

func generationAPIDesignObject(t *testing.T, detail map[string]any) map[string]any {
	t.Helper()
	design, ok := detail["design"].(map[string]any)
	if !ok {
		t.Fatalf("design 缺失或类型错误: %#v", detail["design"])
	}
	return design
}

func TestGenerationAPIDesignOnlyAndDetail(t *testing.T) {
	fetcher := &generationAPIDesignFetcherFake{snapshot: generationAPIDesignSnapshot()}
	engine, provider, admin, project := newGenerationAPIDesignServer(t, fetcher)
	designURL := "https://www.figma.com/design/abc/Login?node-id=1-2"
	w := postGenerationAPI(t, engine, admin, project, map[string]any{
		"source": "none", "design_ref": designURL, "model_id": "9",
		"ref": "ignored-prd-ref", "content": "ignored-prd-content",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var detail map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if detail["prd_source"] != "none" {
		t.Fatalf("prd_source=%#v, want none", detail["prd_source"])
	}
	if content, exists := detail["content"]; exists && content != "" {
		t.Fatalf("无 PRD 时 content 应为空或缺省: %#v", content)
	}
	if ref, exists := detail["prd_ref"]; exists && ref != nil && ref != "" {
		t.Fatalf("source=none 不得保存 PRD ref: %#v", ref)
	}
	design := generationAPIDesignObject(t, detail)
	if design["design_ref"] != designURL || design["file_key"] != "abc" || design["node_id"] != "1:2" {
		t.Fatalf("设计元数据错误: %#v", design)
	}
	if design["content"] != fetcher.snapshot.Content || design["mime"] != "image/png" {
		t.Fatalf("设计内容或 MIME 错误: %#v", design)
	}
	createdAt, ok := design["created_at"].(string)
	if !ok || createdAt == "" {
		t.Fatalf("created_at 缺失: %#v", design["created_at"])
	} else if _, err := time.Parse(time.RFC3339, createdAt); err != nil {
		t.Fatalf("created_at 格式错误: %q: %v", createdAt, err)
	}
	assertGenerationNoScreenshot(t, detail)
	if strings.Contains(w.Body.String(), "AAEC/w==") {
		t.Fatalf("响应泄露了 base64 截图: %s", w.Body.String())
	}

	calls := provider.Calls()
	if len(calls) != 1 {
		t.Fatalf("provider calls=%d, want 1", len(calls))
	}
	if detail["provider_type"] != "visual-mock" || detail["model"] != "vision-model" {
		t.Fatalf("model_id 未选择指定视觉模型: provider=%#v model=%#v", detail["provider_type"], detail["model"])
	}
	messages := calls[0]
	if !messagesContain(messages, fetcher.snapshot.Content) {
		t.Fatalf("设计内容未进入生成消息: %#v", messages)
	}
	if messagesContain(messages, "ignored-prd") {
		t.Fatalf("source=none 不得将 PRD 字段送入模型: %#v", messages)
	}
	last := messages[len(messages)-1]
	if len(last.Images) != 1 || string(last.Images[0].Data) != string(fetcher.snapshot.Screenshot) || last.Images[0].MIMEType != "image/png" {
		t.Fatalf("视觉模型未收到原始截图: %#v", last.Images)
	}

	sessionID, ok := detail["id"].(string)
	if !ok {
		t.Fatalf("会话 ID 类型错误: %#v", detail["id"])
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/generations/"+sessionID, "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析详情失败: %v", err)
	}
	if generationAPIDesignObject(t, got)["content"] != fetcher.snapshot.Content {
		t.Fatalf("详情未复用设计快照: %#v", got["design"])
	}
	assertGenerationNoScreenshot(t, got)
	if len(fetcher.refs) != 1 {
		t.Fatalf("详情读取不得重复抓取 Figma: calls=%d", len(fetcher.refs))
	}
}

func TestGenerationAPIDesignCombinedAndPRDOnly(t *testing.T) {
	t.Run("PRD 与设计同时生成", func(t *testing.T) {
		fetcher := &generationAPIDesignFetcherFake{snapshot: generationAPIDesignSnapshot()}
		engine, provider, admin, project := newGenerationAPIDesignServer(t, fetcher)
		w := postGenerationAPI(t, engine, admin, project, map[string]any{
			"source": "text", "content": testPRD,
			"design_ref": "https://www.figma.com/design/abc/Login?node-id=1-2", "model_id": "9",
		})
		if w.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var detail map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &detail)
		generationAPIDesignObject(t, detail)
		assertGenerationNoScreenshot(t, detail)
		calls := provider.Calls()
		if len(calls) != 1 || !messagesContain(calls[0], testPRD) || !messagesContain(calls[0], fetcher.snapshot.Content) {
			t.Fatalf("PRD 与设计内容未同时进入生成消息: %#v", calls)
		}
	})

	t.Run("无设计时省略 design 且 model_id 可选", func(t *testing.T) {
		fetcher := &generationAPIDesignFetcherFake{snapshot: generationAPIDesignSnapshot()}
		engine, _, admin, project := newGenerationAPIDesignServer(t, fetcher)
		w := postGenerationAPI(t, engine, admin, project, map[string]any{"source": "text", "content": testPRD})
		if w.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var detail map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &detail)
		if _, exists := detail["design"]; exists {
			t.Fatalf("无设计时 design 必须缺省: %#v", detail["design"])
		}
		assertGenerationNoScreenshot(t, detail)
		if len(fetcher.refs) != 0 {
			t.Fatalf("PRD-only 不得调用 Figma: %d", len(fetcher.refs))
		}
	})
}

func TestGenerationAPIDesignModelIDLosslessRoundTrip(t *testing.T) {
	fetcher := &generationAPIDesignFetcherFake{snapshot: generationAPIDesignSnapshot()}
	engine, provider, admin, project := newGenerationAPIDesignServer(t, fetcher)
	w := doJSON(t, engine, http.MethodGet, "/api/v1/generation-options", "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("GenerationOptions status=%d body=%s", w.Code, w.Body.String())
	}
	var options GenerationOptions
	if err := json.Unmarshal(w.Body.Bytes(), &options); err != nil {
		t.Fatalf("解析 GenerationOptions 失败: %v", err)
	}
	var selected *AIModelOption
	for i := range options.Models {
		if options.Models[i].ModelId == "snowflake-model" {
			selected = &options.Models[i]
			break
		}
	}
	if selected == nil {
		t.Fatalf("GenerationOptions 缺少雪花 ID 测试模型: %#v", options.Models)
	}
	modelID, err := store.ParseID(selected.Id.String())
	if err != nil || modelID <= 1<<53 {
		t.Fatalf("测试模型必须是超出 JS 安全整数范围的真实雪花 ID: id=%q err=%v", selected.Id.String(), err)
	}

	// 直接消费 options 响应中的字符串，不经过 float64 或任何数值转换。
	w = postGenerationAPI(t, engine, admin, project, map[string]any{
		"source": "none", "design_ref": "https://www.figma.com/design/abc/Login?node-id=1-2",
		"model_id": selected.Id.String(),
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateGeneration status=%d body=%s", w.Code, w.Body.String())
	}
	var detail GenerationDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("解析 CreateGeneration 响应失败: %v", err)
	}
	if detail.Model != selected.ModelId || detail.ProviderType != "visual-mock" {
		t.Fatalf("未无损选择 GenerationOptions 返回的模型: model=%q provider=%q, want %q", detail.Model, detail.ProviderType, selected.ModelId)
	}
	var created map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	assertGenerationModelID(t, created, selected.Id.String())

	w = doJSON(t, engine, http.MethodGet, "/api/v1/generations/"+detail.Id.String(), "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("详情 status=%d body=%s", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	assertGenerationModelID(t, got, selected.Id.String())

	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/generations", "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("列表 status=%d body=%s", w.Code, w.Body.String())
	}
	var listed []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 {
		t.Fatalf("列表长度=%d, want 1", len(listed))
	}
	assertGenerationModelID(t, listed[0], selected.Id.String())
	if calls := provider.Calls(); len(calls) != 1 {
		t.Fatalf("生成调用次数=%d, want 1", len(calls))
	}
}

func assertGenerationModelID(t *testing.T, body map[string]any, want string) {
	t.Helper()
	got, ok := body["model_id"].(string)
	if !ok || got != want {
		t.Fatalf("model_id=%#v (%T), want 字符串 %q", body["model_id"], body["model_id"], want)
	}
}

func TestGenerationAPIModelIDLegacyNull(t *testing.T) {
	engine, db, _ := newGenerationServer(t, nil, nil, nil)
	admin := loginAdmin(t, engine)
	project := createProjectAs(t, engine, admin, "legacy-model-project")
	var creator store.User
	if err := db.Where("username = ?", "admin").First(&creator).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	legacy := store.AIGenerationSession{
		ID: store.NewID(), ProjectID: int64(project.Id), CreatedBy: creator.ID,
		PRDSource: "text", PRDContent: testPRD, Status: "plan_review",
		ProviderType: "mock", Model: "mock", ModelID: nil, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	paths := []string{
		"/api/v1/generations/" + store.ID(legacy.ID).String(),
		"/api/v1/projects/" + project.Id.String() + "/generations",
	}
	for _, path := range paths {
		w := doJSON(t, engine, http.MethodGet, path, "", cookieHeader(admin))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, w.Code, w.Body.String())
		}
		var body map[string]any
		if strings.Contains(path, "/projects/") {
			var listed []map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || len(listed) != 1 {
				t.Fatalf("解析 legacy 列表失败: %v body=%s", err, w.Body.String())
			}
			body = listed[0]
		} else if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		value, exists := body["model_id"]
		if !exists || value != nil {
			t.Fatalf("legacy model_id 必须显式为 null: %#v", body)
		}
	}
}

func TestGenerationAPIFigmaErrorMapping(t *testing.T) {
	validURL := "https://www.figma.com/design/abc/Login?node-id=1-2"
	tests := []struct {
		name        string
		modelID     string
		designRef   string
		fetchErr    error
		nilFetcher  bool
		canary      string
		wantStatus  int
		wantMessage string
	}{
		{name: "非视觉模型", modelID: "10", designRef: validURL, wantStatus: 400, wantMessage: "视觉"},
		{name: "设计 URL 非法不泄露秘密", modelID: "9", designRef: "https://example.com/not-figma?api_key=invalid-url-canary-2d8e", canary: "invalid-url-canary-2d8e", wantStatus: 400, wantMessage: "Figma 设计 URL 或内容无法处理"},
		{name: "MCP 工具不兼容不泄露秘密", modelID: "9", designRef: validURL, fetchErr: fmt.Errorf("%w: api_key=incompatible-canary-4c1f", figma.ErrMCPIncompatible), canary: "incompatible-canary-4c1f", wantStatus: 400, wantMessage: "Figma MCP 工具不兼容"},
		{name: "设计文本过大不泄露秘密", modelID: "9", designRef: validURL, fetchErr: fmt.Errorf("%w: api_key=text-size-canary-5a7d", figma.ErrDesignTooLarge), canary: "text-size-canary-5a7d", wantStatus: 413, wantMessage: "Figma 设计文本或截图过大"},
		{name: "设计截图过大不泄露秘密", modelID: "9", designRef: validURL, fetchErr: fmt.Errorf("%w: api_key=image-size-canary-6e3b", figma.ErrDesignTooLarge), canary: "image-size-canary-6e3b", wantStatus: 413, wantMessage: "Figma 设计文本或截图过大"},
		{name: "MCP 上游失败不泄露秘密", modelID: "9", designRef: validURL, fetchErr: fmt.Errorf("%w: api_key=mcp-canary-7f3a", figma.ErrMCPUnavailable), canary: "mcp-canary-7f3a", wantStatus: 502, wantMessage: "Figma MCP 不可用或响应异常"},
		{name: "MCP 未配置", modelID: "9", designRef: validURL, nilFetcher: true, wantStatus: 502, wantMessage: "Figma MCP 不可用或响应异常"},
		{name: "设计内容错误不泄露秘密", modelID: "9", designRef: validURL, fetchErr: fmt.Errorf("%w: api_key=design-canary-9b2c", figma.ErrInvalidDesign), canary: "design-canary-9b2c", wantStatus: 400, wantMessage: "Figma 设计 URL 或内容无法处理"},
		{name: "模型不可用", modelID: "999", designRef: validURL, wantStatus: 400, wantMessage: "模型不可用"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var fetcher figma.DesignFetcher
			if !tt.nilFetcher {
				fetcher = &generationAPIDesignFetcherFake{snapshot: generationAPIDesignSnapshot(), err: tt.fetchErr}
			}
			engine, _, admin, project := newGenerationAPIDesignServer(t, fetcher)
			w := postGenerationAPI(t, engine, admin, project, map[string]any{
				"source": "none", "design_ref": tt.designRef, "model_id": tt.modelID,
			})
			if w.Code != tt.wantStatus {
				t.Fatalf("status=%d, want %d", w.Code, tt.wantStatus)
			}
			if !strings.Contains(w.Body.String(), tt.wantMessage) {
				t.Fatalf("响应缺少固定错误文案 %q", tt.wantMessage)
			}
			if tt.canary != "" && strings.Contains(w.Body.String(), tt.canary) {
				t.Fatalf("错误响应泄露了上游秘密 canary")
			}
			if strings.Contains(strings.ToLower(w.Body.String()), "token") || strings.Contains(strings.ToLower(w.Body.String()), "secret") {
				t.Fatalf("错误响应包含敏感信息标记")
			}
		})
	}
}

func TestGenerationAPIDesignRuntimeValidation(t *testing.T) {
	validURL := "https://www.figma.com/design/abc/Login?node-id=1-2"
	tests := []struct {
		name        string
		body        map[string]any
		wantMessage string
	}{
		{name: "none 至少要求设计", body: map[string]any{"source": "none", "model_id": "9"}, wantMessage: "design_ref"},
		{name: "model_id 非法", body: map[string]any{"source": "none", "design_ref": validURL, "model_id": "not-a-number"}},
		{name: "model_id 必须大于零", body: map[string]any{"source": "none", "design_ref": validURL, "model_id": "0"}, wantMessage: "model_id"},
		{name: "model_id 不得为负数", body: map[string]any{"source": "none", "design_ref": validURL, "model_id": "-1"}, wantMessage: "model_id"},
		{name: "text 仍要求 content", body: map[string]any{"source": "text", "design_ref": validURL, "model_id": "9"}, wantMessage: "content"},
		{name: "upload 仍要求 content", body: map[string]any{"source": "upload", "design_ref": validURL, "model_id": "9"}, wantMessage: "content"},
		{name: "feishu 仍要求 ref", body: map[string]any{"source": "feishu", "design_ref": validURL, "model_id": "9"}, wantMessage: "ref"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fetcher := &generationAPIDesignFetcherFake{snapshot: generationAPIDesignSnapshot()}
			engine, _, admin, project := newGenerationAPIDesignServer(t, fetcher)
			w := postGenerationAPI(t, engine, admin, project, tt.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s, want 400", w.Code, w.Body.String())
			}
			if tt.wantMessage != "" && !strings.Contains(w.Body.String(), tt.wantMessage) {
				t.Fatalf("响应缺少错误提示 %q: %s", tt.wantMessage, w.Body.String())
			}
		})
	}
}
