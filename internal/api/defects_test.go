package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M4-1 接口级测试（验收核心）：缺陷 CRUD 全链路与过滤、状态机（合法链走到 closed +
// 非法迁移 409）、草稿转正式（discovered 链接自动建立 + 草稿 converted 回填 + 二次转 409）、
// 权限矩阵（developer 仅创建+评论，其余写 403；viewer 只读；非成员 404；PAT scope defects）、
// 影响端枚举（非法 400 + manager 扩展枚举后新值可用）、双向关联（重复 409、regression 增删、
// 用例删除级联清理）。

// createDefectRaw 以指定用户建缺陷（自定义 body）返回原始响应。
func createDefectRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID.String()+"/defects", body, cookieHeader(who))
}

// createDefectAs 以指定用户建缺陷（最简合法 body）并断言 201，返回详情。
func createDefectAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, title string) DefectDetail {
	t.Helper()
	body := fmt.Sprintf(`{"title":"%s","description":"复现：打开登录页","severity":"S1","priority":"P1","tags":["登录"],"impact_ends":["Android"]}`, title)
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

// getDefectAs 拉取缺陷详情并断言 200。
func getDefectAs(t *testing.T, engine *gin.Engine, who *http.Cookie, defectID store.ID) DefectDetail {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String(), "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("缺陷详情状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var d DefectDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析缺陷详情失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// patchDefectRaw PATCH 缺陷（自定义 body）返回原始响应。
func patchDefectRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, defectID store.ID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPatch, "/api/v1/defects/"+defectID.String(), body, cookieHeader(who))
}

// createDraftFromFailedItem 建模块/用例/计划并提交失败结果后一键转草稿，
// 返回草稿与关联用例（modName 需调用方保证项目内唯一）。
func createDraftFromFailedItem(t *testing.T, engine *gin.Engine, who *http.Cookie, project ProjectInfo, modName, title string) (DefectDraftInfo, CaseInfo) {
	t.Helper()
	mod := createModuleAs(t, engine, who, project.Id, modName, nil)
	c := createCaseAs(t, engine, who, project.Id, mod.Id, title)
	plan := createPlanAs(t, engine, who, project.Id, "失败计划", c.Id)
	item := store.ID(plan.Items[0].Id)
	_ = submitAndCheck(t, engine, who, store.ID(plan.Id), item,
		`{"steps":[{"no":1,"result":"failed","actual":"未提示锁定"}]}`)
	w := defectDraftRaw(t, engine, who, store.ID(plan.Id), item, "")
	if w.Code != http.StatusCreated {
		t.Fatalf("生成草稿状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var draft DefectDraftInfo
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatalf("解析草稿响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return draft, c
}

// TestDefectCRUDAndStateMachine 缺陷 CRUD 全链路：创建（含 discovered_case_id 自动建链）→
// 列表过滤分页 → 详情 → PATCH 全字段（含 assignee 三态）→ 合法状态链走到 closed
// （中间验非法迁移 409 与重开链）→ 删除级联 + 审计留痕。
func TestDefectCRUDAndStateMachine(t *testing.T) {
	engine, db, pm, tster, _, viewer, _, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "账号锁定")
	tstID := userIDByName(t, engine, "tst")
	pmID := userIDByName(t, engine, "pm")

	// 创建（tester，带 discovered_case_id + 全字段）→ 201 open；discovered 链接自动建立
	body := fmt.Sprintf(`{"title":"登录页验证码不刷新","description":"复现：连续输错密码后验证码不刷新",`+
		`"severity":"S1","priority":"P1","milestone":"v1.2.0","tags":["登录","高优"],`+
		`"impact_ends":["Android","Web"],"assignee_id":"%s","discovered_case_id":"%s"}`,
		tstID.String(), c1.Id)
	w := createDefectRaw(t, engine, tster, project.Id, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建缺陷状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var d DefectDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析创建缺陷响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if d.Status != DefectStatusOpen || d.Severity != "S1" || d.Priority != "P1" ||
		d.Milestone != "v1.2.0" || d.Title != "登录页验证码不刷新" {
		t.Fatalf("创建后基础字段异常: %+v", d)
	}
	if len(d.Tags) != 2 || d.Tags[0] != "登录" || len(d.ImpactEnds) != 2 || d.ImpactEnds[1] != "Web" {
		t.Fatalf("创建后 tags/impact_ends 异常: %v %v", d.Tags, d.ImpactEnds)
	}
	if d.AssigneeId == nil || d.AssigneeId.String() != tstID.String() {
		t.Fatalf("创建后 assignee 异常: %v", d.AssigneeId)
	}
	if d.GitlabIssueIid != nil {
		t.Fatalf("gitlab_issue_iid 本期应恒 null: %v", d.GitlabIssueIid)
	}
	if len(d.CaseLinks) != 1 || d.CaseLinks[0].LinkType != "discovered" ||
		d.CaseLinks[0].CaseId.String() != c1.Id.String() || d.CaseLinks[0].CaseNo != c1.CaseNo ||
		d.CaseLinks[0].CaseTitle != "账号锁定" {
		t.Fatalf("discovered 链接自动建立异常: %+v", d.CaseLinks)
	}
	if d.CreatedBy != tstID {
		t.Fatalf("创建人异常: %s, 期望 %s", d.CreatedBy.String(), tstID.String())
	}

	// 创建校验：非法枚举/非法影响端/跨项目用例/非成员指派 → 400
	if w := createDefectRaw(t, engine, tster, project.Id, `{"title":"x","severity":"S9","priority":"P1"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 severity 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := createDefectRaw(t, engine, tster, project.Id, `{"title":"x","severity":"S1","priority":"PX"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 priority 状态码 = %d, 期望 400", w.Code)
	}
	if w := createDefectRaw(t, engine, tster, project.Id, `{"title":"x","severity":"S1","priority":"P1","impact_ends":["鸿蒙"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("非法影响端状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := createDefectRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"title":"x","severity":"S1","priority":"P1","discovered_case_id":"%s"}`, store.ID(999))); w.Code != http.StatusBadRequest {
		t.Fatalf("不存在用例 discovered_case_id 状态码 = %d, 期望 400", w.Code)
	}
	if w := createDefectRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"title":"x","severity":"S1","priority":"P1","assignee_id":"%s"}`, store.ID(7537090000000000000))); w.Code != http.StatusBadRequest {
		t.Fatalf("不存在用户指派状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	// 局外人也可被指派（指派=全量用户，不再限项目成员）
	w = createDefectRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"title":"指派局外人","severity":"S1","priority":"P1","assignee_id":"%s"}`, userIDByName(t, engine, "out")))
	if w.Code != http.StatusCreated {
		t.Fatalf("指派局外人状态码 = %d, 期望 201（指派=全量用户）, 响应 %s", w.Code, w.Body.String())
	}

	// 列表 + 过滤 + 分页（再建两条不同状态/指派的缺陷）
	d2 := createDefectAs(t, engine, tster, project.Id, "支付超时")
	d3 := createDefectAs(t, engine, pm, project.Id, "搜索无结果")
	defectID := store.ID(d.Id)

	// viewer 读列表 200
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defects", "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("缺陷列表状态码 = %d, 期望 200", w.Code)
	}
	var list DefectListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析缺陷列表失败: %v, 响应 %s", err, w.Body.String())
	}
	if list.Total != 4 || len(list.Items) != 4 || list.Items[0].Id != d3.Id {
		t.Fatalf("缺陷列表基础异常: total=%d len=%d 首条=%s（期望创建倒序）", list.Total, len(list.Items), list.Items[0].Id)
	}
	// 过滤：status=open 4 条全 open；keyword=支付 只剩 1；assignee 过滤 + limit/offset
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defects?status=open", "", cookieHeader(tster))
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if list.Total != 4 {
		t.Fatalf("status=open 过滤总数 = %d, 期望 4", list.Total)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defects?keyword=支付", "", cookieHeader(tster))
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if list.Total != 1 || list.Items[0].Id != d2.Id {
		t.Fatalf("keyword 过滤异常: total=%d items=%+v", list.Total, list.Items)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defects?severity=S2&keyword=支付", "", cookieHeader(tster))
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if list.Total != 0 {
		t.Fatalf("组合过滤总数 = %d, 期望 0", list.Total)
	}
	w = doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/projects/%s/defects?assignee_id=%s&limit=1&offset=1", project.Id, tstID), "", cookieHeader(tster))
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if list.Total != 1 || len(list.Items) != 0 {
		t.Fatalf("assignee 过滤+分页异常: total=%d len=%d（limit=1/offset=1 应翻到空页但 total=1）", list.Total, len(list.Items))
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defects?limit=1", "", cookieHeader(tster))
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if list.Total != 4 || len(list.Items) != 1 || list.Items[0].Id != d3.Id {
		t.Fatalf("limit=1 分页异常: total=%d len=%d 首条=%s", list.Total, len(list.Items), list.Items[0].Id)
	}

	// PATCH 全字段：title/description/severity/priority/milestone/tags/impact_ends + assignee 换人
	w = patchDefectRaw(t, engine, tster, defectID, fmt.Sprintf(`{"title":"登录页验证码不刷新（已确认）",`+
		`"severity":"S0","priority":"P0","milestone":"v1.3.0","tags":["安全"],`+
		`"impact_ends":["后端"],"assignee_id":"%s"}`, pmID))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH 缺陷状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patched DefectDetail
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.Title != "登录页验证码不刷新（已确认）" || patched.Severity != "S0" || patched.Priority != "P0" ||
		patched.Milestone != "v1.3.0" || len(patched.Tags) != 1 || patched.Tags[0] != "安全" ||
		len(patched.ImpactEnds) != 1 || patched.ImpactEnds[0] != "后端" {
		t.Fatalf("PATCH 后字段异常: %+v", patched)
	}
	if patched.AssigneeId == nil || patched.AssigneeId.String() != pmID.String() {
		t.Fatalf("PATCH 后 assignee 异常: %v", patched.AssigneeId)
	}
	// assignee 显式 null → 清空
	w = patchDefectRaw(t, engine, tster, defectID, `{"assignee_id":null}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH 清空 assignee 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.AssigneeId != nil {
		t.Fatalf("PATCH null 后 assignee 应清空: %v", patched.AssigneeId)
	}
	// 空 body → 400；非法影响端 → 400
	if w := patchDefectRaw(t, engine, tster, defectID, `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("空 PATCH 状态码 = %d, 期望 400", w.Code)
	}
	if w := patchDefectRaw(t, engine, tster, defectID, `{"impact_ends":["不存在端"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("PATCH 非法影响端状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 状态机：open 直跳 closed → 409；非法状态值 → 400
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"closed"}`); w.Code != http.StatusConflict {
		t.Fatalf("open→closed 直跳状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"cancelled"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("非法状态枚举状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	// 合法链：open→confirmed→resolved→verified→closed（resolved 时验 reopened 与非法 verified→open）
	for _, step := range []string{"confirmed", "resolved", "verified", "closed"} {
		if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"`+step+`"}`); w.Code != http.StatusOK {
			t.Fatalf("状态迁移 %s 状态码 = %d, 期望 200, 响应 %s", step, w.Code, w.Body.String())
		}
		if d := getDefectAs(t, engine, viewer, defectID); d.Status != DefectStatus(step) {
			t.Fatalf("迁移后状态 = %q, 期望 %q", d.Status, step)
		}
		// resolved 后的非法直跳（resolved→closed 不在迁移表）与终态再迁移
		if step == "resolved" {
			if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"closed"}`); w.Code != http.StatusConflict {
				t.Fatalf("resolved→closed 状态码 = %d, 期望 409", w.Code)
			}
			if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"open"}`); w.Code != http.StatusOK {
				t.Fatalf("resolved→open（重开）状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
			}
			if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"resolved"}`); w.Code != http.StatusOK {
				t.Fatalf("重开后 resolved 状态码 = %d, 期望 200", w.Code)
			}
		}
	}
	// 终态 closed：任何迁移均 409
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"open"}`); w.Code != http.StatusConflict {
		t.Fatalf("closed→open 状态码 = %d, 期望 409", w.Code)
	}
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"closed"}`); w.Code != http.StatusConflict {
		t.Fatalf("closed→closed（同值）状态码 = %d, 期望 409", w.Code)
	}

	// 详情：包含关联用例与评论时间线（先评论一条）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		`{"content":"已定位到验证码服务超时"}`, cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建评论状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	d = getDefectAs(t, engine, viewer, defectID)
	if len(d.CaseLinks) != 1 || d.CaseLinks[0].LinkType != "discovered" {
		t.Fatalf("详情关联用例异常: %+v", d.CaseLinks)
	}
	if len(d.Comments) != 1 || d.Comments[0].Content != "已定位到验证码服务超时" ||
		d.Comments[0].Source != "web" || d.Comments[0].AuthorId == nil || *d.Comments[0].AuthorId != tstID ||
		d.Comments[0].AuthorName != "测试工程师" {
		t.Fatalf("详情评论异常: %+v", d.Comments)
	}

	// 删除级联：tester 204（身份门 defects:delete 默认放行）→ 链接/评论/分析行清零
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/defects/"+defectID.String(), "", cookieHeader(tster)); w.Code != http.StatusNoContent {
		t.Fatalf("tester 删缺陷状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	var links, comments, analyses int64
	db.Model(&store.DefectCaseLink{}).Where("defect_id = ?", int64(defectID)).Count(&links)
	db.Model(&store.DefectComment{}).Where("defect_id = ?", int64(defectID)).Count(&comments)
	db.Model(&store.DefectAIAnalysis{}).Where("defect_id = ?", int64(defectID)).Count(&analyses)
	if links != 0 || comments != 0 || analyses != 0 {
		t.Fatalf("删除后应级联清空: links=%d comments=%d analyses=%d", links, comments, analyses)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String(), "", cookieHeader(tster)); w.Code != http.StatusNotFound {
		t.Fatalf("删除后详情状态码 = %d, 期望 404", w.Code)
	}

	// 审计留痕：defect.create/update/delete/comment.create
	for _, action := range []string{"defect.create", "defect.update", "defect.delete", "defect.comment.create"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}

	// ID 一律字符串化（响应顶层与嵌套 links/comments）
	body2 := mustBody(t, engine, viewer, http.MethodGet, "/api/v1/defects/"+store.ID(d2.Id).String(), "")
	assertIDString(t, body2, "id")
	assertIDString(t, body2, "project_id")
	assertIDString(t, body2, "created_by")
}

// TestDefectDraftConvert 草稿转正式（M4-1 验收核心）：discovered 链接自动建立 +
// description=repro_steps MD（附件引用拼尾）+ 草稿 converted 回填 + 二次转 409 +
// 覆盖字段与校验。
func TestDefectDraftConvert(t *testing.T) {
	engine, db, pm, tster, dev, viewer, outsider, project := plansFixture(t)
	draft, c1 := createDraftFromFailedItem(t, engine, tster, project, "登录", "账号锁定")
	draftID := store.ID(draft.Id)
	tstID := userIDByName(t, engine, "tst")

	// 转正式前草稿 status=open；转换（tester，覆盖 severity/impact_ends/assignee）→ 201
	if draft.Status != "open" {
		t.Fatalf("新草稿状态 = %q, 期望 open", draft.Status)
	}
	w := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+draftID.String()+"/convert",
		fmt.Sprintf(`{"severity":"S1","impact_ends":["Android"],"assignee_id":"%s"}`, tstID), cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("转正式状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var d DefectDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析转正式响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if d.Title != "账号锁定" || d.Status != DefectStatusOpen || d.Severity != "S1" || d.Priority != "P2" {
		t.Fatalf("转正式字段异常（priority 应取缺省 P2）: %+v", d)
	}
	if d.AssigneeId == nil || d.AssigneeId.String() != tstID.String() {
		t.Fatalf("转正式指派异常: %v", d.AssigneeId)
	}
	if len(d.ImpactEnds) != 1 || d.ImpactEnds[0] != "Android" {
		t.Fatalf("转正式影响端异常: %v", d.ImpactEnds)
	}
	// description = repro_steps MD 全文 + 附件段（草稿未指定附件且 item 无附件 → 无附件段）
	for _, want := range []string{"## 复现步骤", "未提示锁定", "## 执行汇总", c1.CaseNo} {
		if !strings.Contains(d.Description, want) {
			t.Fatalf("转正式 description 缺少 %q:\n%s", want, d.Description)
		}
	}
	if strings.Contains(d.Description, "## 附件") {
		t.Fatalf("无附件草稿不应拼附件段:\n%s", d.Description)
	}
	// discovered 链接自动建立（来源计划项的用例）
	if len(d.CaseLinks) != 1 || d.CaseLinks[0].LinkType != "discovered" ||
		d.CaseLinks[0].CaseId.String() != c1.Id.String() || d.CaseLinks[0].CaseNo != c1.CaseNo {
		t.Fatalf("转正式 discovered 链接异常: %+v", d.CaseLinks)
	}

	// 草稿列表回读：status=converted + converted_defect_id 回填
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defect-drafts", "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("草稿列表状态码 = %d, 期望 200", w.Code)
	}
	var drafts []DefectDraftInfo
	_ = json.Unmarshal(w.Body.Bytes(), &drafts)
	var found bool
	for _, dr := range drafts {
		if dr.Id == draft.Id {
			found = true
			if dr.Status != "converted" || dr.ConvertedDefectId == nil || dr.ConvertedDefectId.String() != d.Id.String() {
				t.Fatalf("草稿 converted 回填异常: status=%q converted_defect_id=%v", dr.Status, dr.ConvertedDefectId)
			}
		}
	}
	if !found {
		t.Fatalf("草稿列表缺少草稿 %s", draftID.String())
	}

	// 二次转正式 → 409（提示语含已转正式）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+draftID.String()+"/convert", "", cookieHeader(tster))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "已转正式") {
		t.Fatalf("二次转正式状态码 = %d, 期望 409 且提示明确, 响应 %s", w.Code, w.Body.String())
	}

	// 转正式校验：非法影响端/非法 severity → 400；局外人指派 → 201（指派=全量用户）；
	// dev/viewer/outsider 转正式 → 201（身份门默认放行；各用独立草稿避免二次转换 409）
	draft2, _ := createDraftFromFailedItem(t, engine, tster, project, "登录乙", "二次转草稿")
	d2ID := store.ID(draft2.Id)
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+d2ID.String()+"/convert",
		`{"impact_ends":["鸿蒙"]}`, cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("转正式非法影响端状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+d2ID.String()+"/convert",
		`{"severity":"S9"}`, cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("转正式非法 severity 状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+d2ID.String()+"/convert",
		fmt.Sprintf(`{"assignee_id":"%s"}`, userIDByName(t, engine, "out")), cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("转正式局外人指派状态码 = %d, 期望 201（指派=全量用户）, 响应 %s", w.Code, w.Body.String())
	}
	for i, who := range []*http.Cookie{dev, viewer, outsider} {
		dr, _ := createDraftFromFailedItem(t, engine, tster, project, fmt.Sprintf("转正式丙%d", i), "人人可转")
		if w := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+store.ID(dr.Id).String()+"/convert", "", cookieHeader(who)); w.Code != http.StatusCreated {
			t.Fatalf("普通用户转正式状态码 = %d, 期望 201（身份门默认放行）, 响应 %s", w.Code, w.Body.String())
		}
	}

	// 不存在的草稿 → 404；非法 ID → 400
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/999/convert", "", cookieHeader(tster)); w.Code != http.StatusNotFound {
		t.Fatalf("不存在草稿转正式状态码 = %d, 期望 404", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/not-a-number/convert", "", cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法草稿 ID 状态码 = %d, 期望 400", w.Code)
	}

	// 附件引用拼尾：挂附件的失败项生成草稿（附件自动关联）→ 转正式 description 含附件段
	mod := createModuleAs(t, engine, pm, project.Id, "支付", nil)
	c3 := createCaseAs(t, engine, tster, project.Id, mod.Id, "支付失败")
	plan := createPlanAs(t, engine, tster, project.Id, "支付失败计划", c3.Id)
	itemID := store.ID(plan.Items[0].Id)
	_ = submitAndCheck(t, engine, tster, store.ID(plan.Id), itemID, `{"steps":[{"no":1,"result":"failed","actual":"网关超时"}]}`)
	att := uploadFileAs(t, engine, tster, "pay-error.log", []byte("gateway timeout"), &itemID)
	w = defectDraftRaw(t, engine, tster, store.ID(plan.Id), itemID, "")
	var draft3 DefectDraftInfo
	_ = json.Unmarshal(w.Body.Bytes(), &draft3)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+store.ID(draft3.Id).String()+"/convert", "", cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("带附件转正式状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var d3 DefectDetail
	_ = json.Unmarshal(w.Body.Bytes(), &d3)
	if !strings.Contains(d3.Description, "## 附件") ||
		!strings.Contains(d3.Description, fmt.Sprintf("[%s](/api/v1/attachments/%s)", att.FileName, att.Id)) {
		t.Fatalf("带附件转正式 description 应含附件引用:\n%s", d3.Description)
	}
	if d3.Severity != "S2" || d3.Priority != "P2" {
		t.Fatalf("缺省 severity/priority 应为 S2/P2: %+v", d3)
	}

	// 审计留痕：draft.convert
	var n int64
	db.Model(&store.AuditLog{}).Where("action = ?", "draft.convert").Count(&n)
	if n == 0 {
		t.Fatal("审计缺少动作 draft.convert")
	}
}

// TestDefectPermissionMatrix 缺陷权限矩阵（项目成员制退役后）：read=所有登录用户；
// write/delete/comment=身份门（默认身份未配置=全开）→ 普通用户全写；PAT 缺 defects scope 403。
func TestDefectPermissionMatrix(t *testing.T) {
	engine, _, pm, tster, dev, viewer, outsider, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "矩阵用例")
	defectID := store.ID(createDefectAs(t, engine, tster, project.Id, "矩阵缺陷").Id)

	// developer：创建 201、评论 201、PATCH/关联/删除 → 200/201/204（身份门默认放行）
	if w := createDefectRaw(t, engine, dev, project.Id,
		fmt.Sprintf(`{"title":"dev 报的缺陷","severity":"S2","priority":"P2","discovered_case_id":"%s"}`, c1.Id)); w.Code != http.StatusCreated {
		t.Fatalf("developer 创建缺陷状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		`{"content":"开发跟进中"}`, cookieHeader(dev)); w.Code != http.StatusCreated {
		t.Fatalf("developer 评论状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	if w := patchDefectRaw(t, engine, dev, defectID, `{"severity":"S3"}`); w.Code != http.StatusOK {
		t.Fatalf("developer PATCH 缺陷状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"regression"}`, c1.Id), cookieHeader(dev)); w.Code != http.StatusCreated {
		t.Fatalf("developer 建关联状态码 = %d, 期望 201", w.Code)
	}
	// dev 删自己创建的缺陷 → 204（身份门 defects:delete 默认放行；不动主缺陷，后续步骤还要用）
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/defects/"+store.ID(createDefectAs(t, engine, dev, project.Id, "待删缺陷").Id).String(), "", cookieHeader(dev)); w.Code != http.StatusNoContent {
		t.Fatalf("developer 删缺陷状态码 = %d, 期望 204", w.Code)
	}

	// developer 读 200；viewer 读 200 / 创建与评论 → 201（默认放行）
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String(), "", cookieHeader(dev)); w.Code != http.StatusOK {
		t.Fatalf("developer 读缺陷状态码 = %d, 期望 200", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String(), "", cookieHeader(viewer)); w.Code != http.StatusOK {
		t.Fatalf("viewer 读缺陷状态码 = %d, 期望 200", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String()+"/comments", "", cookieHeader(viewer)); w.Code != http.StatusOK {
		t.Fatalf("viewer 读评论状态码 = %d, 期望 200", w.Code)
	}
	if w := createDefectRaw(t, engine, viewer, project.Id, `{"title":"x","severity":"S1","priority":"P1"}`); w.Code != http.StatusCreated {
		t.Fatalf("viewer 创建缺陷状态码 = %d, 期望 201（身份门默认放行）", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		`{"content":"只读身份也能评论"}`, cookieHeader(viewer)); w.Code != http.StatusCreated {
		t.Fatalf("viewer 评论状态码 = %d, 期望 201（身份门默认放行）", w.Code)
	}

	// tester：状态迁移/关联 → 200/201（dev 已建 regression，此处用 discovered 验证多类型共存）
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"confirmed"}`); w.Code != http.StatusOK {
		t.Fatalf("tester 状态迁移状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"discovered"}`, c1.Id), cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("tester 建关联状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// 非成员语义退役：创建/读/列表/评论 → 201/200（read 全员可见、write 默认放行）
	if w := createDefectRaw(t, engine, outsider, project.Id, `{"title":"x","severity":"S1","priority":"P1"}`); w.Code != http.StatusCreated {
		t.Fatalf("非成员创建缺陷状态码 = %d, 期望 201（身份门默认放行）", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String(), "", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("非成员读缺陷状态码 = %d, 期望 200（read 全员可见）", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defects", "", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("非成员缺陷列表状态码 = %d, 期望 200（read 全员可见）", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		`{"content":"x"}`, cookieHeader(outsider)); w.Code != http.StatusCreated {
		t.Fatalf("非成员评论状态码 = %d, 期望 201（身份门默认放行）", w.Code)
	}

	// PAT：只 defects:read → 读 200 / 创建 403 / PATCH 403；无关 scope → 读 403；默认全开 → 创建 201
	readPat := createPatAs(t, engine, pm, []string{"defects:read"})
	w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String(), "",
		map[string]string{"Authorization": "Bearer " + readPat})
	if w.Code != http.StatusOK {
		t.Fatalf("defects:read PAT 读缺陷状态码 = %d, 期望 200", w.Code)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/defects",
		`{"title":"pat 创建","severity":"S1","priority":"P1"}`, map[string]string{"Authorization": "Bearer " + readPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("defects:read PAT 创建缺陷状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/defects/"+defectID.String(), `{"severity":"S3"}`,
		map[string]string{"Authorization": "Bearer " + readPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("defects:read PAT PATCH 状态码 = %d, 期望 403", w.Code)
	}
	otherPat := createPatAs(t, engine, pm, []string{"cases:read"})
	w = doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String(), "",
		map[string]string{"Authorization": "Bearer " + otherPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cases:read PAT 读缺陷状态码 = %d, 期望 403", w.Code)
	}
	fullPat := createPatAs(t, engine, pm, nil)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/defects",
		`{"title":"全开 PAT 创建","severity":"S1","priority":"P1"}`, map[string]string{"Authorization": "Bearer " + fullPat})
	if w.Code != http.StatusCreated {
		t.Fatalf("默认全开 PAT 创建缺陷状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// 评论校验：空内容 400、超长 400
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		`{"content":""}`, cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("空评论状态码 = %d, 期望 400", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		fmt.Sprintf(`{"content":"%s"}`, strings.Repeat("长", 2049)), cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("超长评论状态码 = %d, 期望 400", w.Code)
	}
}

// TestDefectImpactEndsAndCaseLinks 影响端枚举管理与双向关联：admin 扩展项目枚举后
// 新值可用（被移除的旧值 400）；至少留一端；关联重复 409、regression 增删、
// 用例删除级联清理链接。
func TestDefectImpactEndsAndCaseLinks(t *testing.T) {
	engine, db, pm, tster, dev, _, _, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例一")
	c2 := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例二")
	defect := createDefectAs(t, engine, tster, project.Id, "关联验证缺陷")
	defectID := store.ID(defect.Id)

	// 影响端：项目枚举预置五端；admin 扩展为含「鸿蒙」的两端 → 新值可用、被移除端 400
	// （项目管理 admin 专属——项目由 admin 创建，pm 只是普通用户）
	if len(project.ImpactEnds) != 5 || project.ImpactEnds[0] != "Android" {
		t.Fatalf("新建项目影响端应预置五端: %v", project.ImpactEnds)
	}
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+project.Id.String(),
		`{"impact_ends":["Android","鸿蒙"]}`, cookieHeader(loginAdmin(t, engine)))
	if w.Code != http.StatusOK {
		t.Fatalf("admin 改项目影响端状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patchedProject ProjectInfo
	_ = json.Unmarshal(w.Body.Bytes(), &patchedProject)
	if len(patchedProject.ImpactEnds) != 2 || patchedProject.ImpactEnds[1] != "鸿蒙" {
		t.Fatalf("改后项目影响端异常: %v", patchedProject.ImpactEnds)
	}
	if w := createDefectRaw(t, engine, tster, project.Id,
		`{"title":"鸿蒙端缺陷","severity":"S2","priority":"P2","impact_ends":["鸿蒙"]}`); w.Code != http.StatusCreated {
		t.Fatalf("新枚举值创建缺陷状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	if w := createDefectRaw(t, engine, tster, project.Id,
		`{"title":"旧枚举缺陷","severity":"S2","priority":"P2","impact_ends":["Web"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("被移除枚举值创建状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	// 存量缺陷的旧值不受影响（枚举收窄不回改已落数据），但 PATCH 换新值必须用新枚举
	if d := getDefectAs(t, engine, pm, defectID); len(d.ImpactEnds) != 1 || d.ImpactEnds[0] != "Android" {
		t.Fatalf("存量缺陷影响端异常: %v", d.ImpactEnds)
	}
	if w := patchDefectRaw(t, engine, tster, defectID, `{"impact_ends":["后端"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("PATCH 用被移除枚举状态码 = %d, 期望 400", w.Code)
	}
	// 至少留一端：空枚举 400；项目管理 admin 专属 → 普通用户改项目 403「权限不足」
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+project.Id.String(),
		`{"impact_ends":[]}`, cookieHeader(loginAdmin(t, engine))); w.Code != http.StatusBadRequest {
		t.Fatalf("空影响端状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+project.Id.String(),
		`{"impact_ends":["iOS"]}`, cookieHeader(tster)); w.Code != http.StatusForbidden {
		t.Fatalf("tester 改项目影响端状态码 = %d, 期望 403（项目管理 admin 专属）", w.Code)
	}

	// 关联：discovered + regression 两类；同 case 两类型各一条均可
	w = doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"discovered"}`, c1.Id), cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("建 discovered 关联状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"regression"}`, c1.Id), cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("同 case 建 regression 关联状态码 = %d, 期望 201（不同类型不冲突）, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"regression"}`, c2.Id), cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("建第二条 regression 状态码 = %d, 期望 201", w.Code)
	}
	// 重复（defect+case+type）→ 409
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"regression"}`, c1.Id), cookieHeader(tster)); w.Code != http.StatusConflict {
		t.Fatalf("重复关联状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	// 非法 link_type / 跨项目用例 → 400
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"related"}`, c1.Id), cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 link_type 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	projB := createProjectAs(t, engine, loginAdmin(t, engine), "项目乙")
	modB := createModuleAs(t, engine, loginAdmin(t, engine), projB.Id, "模块乙", nil)
	caseB := createCaseAs(t, engine, loginAdmin(t, engine), projB.Id, modB.Id, "项目乙用例")
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		fmt.Sprintf(`{"case_id":"%s","link_type":"regression"}`, caseB.Id), cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("跨项目用例关联状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 详情含全部 3 条链接（含用例编号）；developer 建关联 403
	d := getDefectAs(t, engine, pm, defectID)
	if len(d.CaseLinks) != 3 {
		t.Fatalf("详情关联数 = %d, 期望 3: %+v", len(d.CaseLinks), d.CaseLinks)
	}
	if d.CaseLinks[0].CaseNo == "" || d.CaseLinks[0].CaseTitle == "" {
		t.Fatalf("关联应含用例编号/标题: %+v", d.CaseLinks[0])
	}

	// 删除一条 regression → 204；再删同条 → 404
	delID := store.ID(d.CaseLinks[2].Id) // c2 的 regression
	if w := doJSON(t, engine, http.MethodDelete,
		"/api/v1/defects/"+defectID.String()+"/case-links/"+delID.String(), "", cookieHeader(tster)); w.Code != http.StatusNoContent {
		t.Fatalf("删关联状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodDelete,
		"/api/v1/defects/"+defectID.String()+"/case-links/"+delID.String(), "", cookieHeader(tster)); w.Code != http.StatusNotFound {
		t.Fatalf("重复删关联状态码 = %d, 期望 404", w.Code)
	}

	// 用例删除级联清理链接：删 c1（带 discovered+regression 两条链接）→ 链接行清零
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/cases/"+c1.Id.String(), "", cookieHeader(tster)); w.Code != http.StatusNoContent {
		t.Fatalf("删用例状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	d = getDefectAs(t, engine, pm, defectID)
	if len(d.CaseLinks) != 0 {
		t.Fatalf("用例删除后关联应级联清理: %+v", d.CaseLinks)
	}
	var linkRows int64
	db.Model(&store.DefectCaseLink{}).Where("case_id = ?", int64(store.ID(c1.Id))).Count(&linkRows)
	if linkRows != 0 {
		t.Fatalf("用例删除后库内链接行 = %d, 期望 0", linkRows)
	}

	// 审计留痕：defect.link.create/link.delete/project.update
	for _, action := range []string{"defect.link.create", "defect.link.delete", "project.update"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
	_ = dev // dev 在 TestDefectPermissionMatrix 已覆盖 403 路径
}

// TestDefectListDefaultsAndErrors 列表默认分页与路径校验：limit 缺省 20、非法路径 ID 400、
// 不存在缺陷 404。
func TestDefectListDefaultsAndErrors(t *testing.T) {
	engine, _, pm, tster, _, _, _, project := plansFixture(t)
	for i := 0; i < 22; i++ {
		createDefectAs(t, engine, tster, project.Id, fmt.Sprintf("批量缺陷 %02d", i+1))
	}
	// limit 缺省 20：一次最多 20 条，offset=20 翻到第 21~22 条
	w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defects", "", cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("缺陷列表状态码 = %d, 期望 200", w.Code)
	}
	var list DefectListResponse
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if list.Total != 22 || len(list.Items) != 20 {
		t.Fatalf("默认分页异常: total=%d len=%d（期望 22/20）", list.Total, len(list.Items))
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defects?offset=20", "", cookieHeader(pm))
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list.Items) != 2 || list.Total != 22 {
		t.Fatalf("offset=20 翻页异常: total=%d len=%d（期望 22/2）", list.Total, len(list.Items))
	}
	// 非法路径 ID → 400；不存在缺陷 → 404
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/not-a-number", "", cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法缺陷 ID 状态码 = %d, 期望 400", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/999", "", cookieHeader(tster)); w.Code != http.StatusNotFound {
		t.Fatalf("不存在缺陷状态码 = %d, 期望 404", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/not-a-number/defects", "", cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法项目 ID 建缺陷状态码 = %d, 期望 400", w.Code)
	}
}
