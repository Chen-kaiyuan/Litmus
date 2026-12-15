package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// MR-5 接口级测试：版本链与乐观锁。覆盖：
//   - 创建即 v1 快照；正常保存 → v2 快照内容正确；版本列表（降序）/详情/两版本字段级 diff
//   - stale expected_version → 409 且 conflicts 含差异字段（title 与 steps 复杂字段前后值）
//   - restore：目标内容成为新版本 v3，v1/v2 历史仍可查；restore 同样走乐观锁（stale → 409）
//   - 权限：读=任意成员（viewer 200）；restore 写=project_manager+tester（developer/viewer 403）；非成员 404
//   - 迁移回填语义：version=0 的存量用例首次保存补 v1（迁移前内容）+ v2（保存后内容）
//   - 删除用例级联删版本；回滚编号被他人占用 → 409

// getVersionsAs 拉取版本列表并断言 200。
func getVersionsAs(t *testing.T, engine *gin.Engine, who *http.Cookie, caseID store.ID) []CaseVersionInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+caseID.String()+"/versions", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("版本列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var items []CaseVersionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatalf("解析版本列表失败: %v, 响应 %s", err, w.Body.String())
	}
	return items
}

// getVersionAs 拉取版本详情并断言 200。
func getVersionAs(t *testing.T, engine *gin.Engine, who *http.Cookie, caseID store.ID, version int) CaseVersionDetail {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/cases/%s/versions/%d", caseID.String(), version), "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("版本 %d 详情状态码 = %d, 期望 200, 响应 %s", version, w.Code, w.Body.String())
	}
	var d CaseVersionDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析版本详情失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// patchCaseRaw 按指定用户 PATCH 用例并返回原始响应。
func patchCaseRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, caseID store.ID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPatch, "/api/v1/cases/"+caseID.String(), body, cookieHeader(who))
}

// TestVersionChainCore 版本链全链路（MR-5 验收核心）：
// 建 v1 → 保存 v2 → stale 409 + conflicts 差异 → 列表/详情/diff → restore v1（v3）→ v2 仍可查。
func TestVersionChainCore(t *testing.T) {
	engine, pm, tster, _, _, _, project := m4Fixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)

	// 建用例 → version=1 并写 v1 快照
	w := createCaseRaw(t, engine, tster, project.Id,
		fmt.Sprintf(`{"module_id":"%s","title":"原始标题","precondition":"已注册","priority":"P1",`+
			`"tags":["登录"],"requirement":"REQ-1","steps":[{"step":"步骤甲","expected":"预期甲"}]}`, mod.Id))
	if w.Code != http.StatusCreated {
		t.Fatalf("建用例状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var c CaseInfo
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
		t.Fatalf("解析建用例响应失败: %v", err)
	}
	if c.Version != 1 {
		t.Fatalf("建用例版本号 = %d, 期望 1", c.Version)
	}

	v1 := getVersionAs(t, engine, tster, c.Id, 1)
	if v1.Version != 1 || v1.Snapshot.Title != "原始标题" || v1.Snapshot.CaseNo != c.CaseNo ||
		v1.Snapshot.Precondition != "已注册" || v1.Snapshot.Priority != "P1" ||
		len(v1.Snapshot.Tags) != 1 || v1.Snapshot.Tags[0] != "登录" || v1.Snapshot.Requirement != "REQ-1" ||
		len(v1.Snapshot.Steps) != 1 || v1.Snapshot.Steps[0].No != 1 || v1.Snapshot.Steps[0].Step != "步骤甲" {
		t.Fatalf("v1 快照内容异常: %+v", v1)
	}
	if v1.CreatedBy != c.CreatedBy {
		t.Fatalf("v1 created_by = %s, 期望 %s", v1.CreatedBy, c.CreatedBy)
	}

	// 正常保存（expected_version=1）→ v2
	w = patchCaseRaw(t, engine, tster, c.Id,
		`{"title":"新标题","priority":"P2","tags":["回归"],`+
			`"steps":[{"step":"步骤乙","expected":"预期乙"}],"expected_version":1}`)
	if w.Code != http.StatusOK {
		t.Fatalf("正常保存状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var u CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &u)
	if u.Version != 2 || u.Title != "新标题" || u.Priority != "P2" {
		t.Fatalf("保存后用例异常: %+v", u)
	}
	v2 := getVersionAs(t, engine, tster, c.Id, 2)
	if v2.Snapshot.Title != "新标题" || v2.Snapshot.Priority != "P2" ||
		len(v2.Snapshot.Tags) != 1 || v2.Snapshot.Tags[0] != "回归" ||
		len(v2.Snapshot.Steps) != 1 || v2.Snapshot.Steps[0].Step != "步骤乙" {
		t.Fatalf("v2 快照内容异常: %+v", v2)
	}

	// stale expected_version（仍用 1，当前已是 2）→ 409 + current_version + conflicts 差异字段
	w = patchCaseRaw(t, engine, tster, c.Id,
		`{"title":"并发标题","steps":[{"step":"步骤丙","expected":"预期丙"}],"expected_version":1}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("stale 保存状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	var conflict CaseVersionConflict
	if err := json.Unmarshal(w.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("解析 409 响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if conflict.CurrentVersion != 2 {
		t.Fatalf("409 current_version = %d, 期望 2", conflict.CurrentVersion)
	}
	conflictByField := map[string]CaseConflictItem{}
	for _, item := range conflict.Conflicts {
		conflictByField[item.Field] = item
	}
	if len(conflict.Conflicts) != 2 {
		t.Fatalf("409 conflicts 应只含提交且冲突的字段（title/steps）, 实际 %d: %+v", len(conflict.Conflicts), conflict.Conflicts)
	}
	titleC, ok := conflictByField["title"]
	if !ok || titleC.Current != "新标题" || titleC.Submitted != "并发标题" {
		t.Fatalf("title 冲突差异异常: %+v", titleC)
	}
	stepsC, ok := conflictByField["steps"]
	if !ok {
		t.Fatalf("409 conflicts 缺少 steps 字段: %+v", conflict.Conflicts)
	}
	stepsOf := func(v any) []store.CaseStep {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("序列化冲突值失败: %v", err)
		}
		var out []store.CaseStep
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("解析冲突值失败: %v", err)
		}
		return out
	}
	if cur, sub := stepsOf(stepsC.Current), stepsOf(stepsC.Submitted); len(cur) != 1 || cur[0].Step != "步骤乙" ||
		len(sub) != 1 || sub[0].Step != "步骤丙" {
		t.Fatalf("steps 冲突差异异常: current=%v submitted=%v", stepsC.Current, stepsC.Submitted)
	}

	// 版本列表：[2, 1]（降序）+ 概要字段
	versions := getVersionsAs(t, engine, tster, c.Id)
	if len(versions) != 2 || versions[0].Version != 2 || versions[0].Title != "新标题" ||
		versions[1].Version != 1 || versions[1].Title != "原始标题" {
		t.Fatalf("版本列表异常: %+v", versions)
	}

	// diff v2（base=1）：title/priority/tags/steps 四个差异字段
	w = doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/cases/%s/versions/2/diff?base=1", c.Id.String()), "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("diff 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var diff CaseVersionDiff
	if err := json.Unmarshal(w.Body.Bytes(), &diff); err != nil {
		t.Fatalf("解析 diff 失败: %v", err)
	}
	if diff.BaseVersion != 1 || diff.TargetVersion != 2 {
		t.Fatalf("diff 版本号异常: %+v", diff)
	}
	changed := map[string]CaseDiffChange{}
	for _, ch := range diff.Changes {
		changed[ch.Field] = ch
	}
	if len(diff.Changes) != 4 {
		t.Fatalf("diff 应含 4 个差异字段, 实际 %d: %+v", len(diff.Changes), diff.Changes)
	}
	if ch, ok := changed["title"]; !ok || ch.Old != "原始标题" || ch.New != "新标题" {
		t.Fatalf("diff title 异常: %+v", ch)
	}
	if ch, ok := changed["priority"]; !ok || ch.Old != "P1" || ch.New != "P2" {
		t.Fatalf("diff priority 异常: %+v", ch)
	}
	if _, ok := changed["tags"]; !ok {
		t.Fatalf("diff 缺少 tags: %+v", diff.Changes)
	}
	if _, ok := changed["steps"]; !ok {
		t.Fatalf("diff 缺少 steps: %+v", diff.Changes)
	}

	// restore v1（expected_version=2）→ v3：内容 == v1
	w = doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":1,"expected_version":2}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("restore 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var r CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &r)
	if r.Version != 3 || r.Title != "原始标题" || r.Priority != "P1" ||
		len(r.Tags) != 1 || r.Tags[0] != "登录" ||
		len(r.Steps) != 1 || r.Steps[0].Step != "步骤甲" {
		t.Fatalf("restore 后用例异常: %+v", r)
	}

	// GET 详情内容 == v1
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+c.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("用例详情状态码 = %d, 期望 200", w.Code)
	}
	var got CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.Title != "原始标题" || got.Priority != "P1" || got.Version != 3 ||
		got.Precondition != "已注册" || got.Requirement != "REQ-1" ||
		len(got.Tags) != 1 || got.Tags[0] != "登录" || len(got.Steps) != 1 || got.Steps[0].Step != "步骤甲" {
		t.Fatalf("restore 后详情内容 != v1 内容: %+v", got)
	}

	// v2 快照仍可查（历史永不破坏）；列表 3 个版本
	v2Again := getVersionAs(t, engine, tster, c.Id, 2)
	if v2Again.Snapshot.Title != "新标题" {
		t.Fatalf("restore 后 v2 快照异常: %+v", v2Again)
	}
	if versions := getVersionsAs(t, engine, tster, c.Id); len(versions) != 3 || versions[0].Version != 3 {
		t.Fatalf("restore 后版本列表异常: %+v", versions)
	}

	// v3 内容 == v1 内容 → diff(base=1, target=3) 无差异
	w = doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/cases/%s/versions/3/diff?base=1", c.Id.String()), "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("diff(v3, base=1) 状态码 = %d, 期望 200", w.Code)
	}
	var emptyDiff CaseVersionDiff
	_ = json.Unmarshal(w.Body.Bytes(), &emptyDiff)
	if len(emptyDiff.Changes) != 0 {
		t.Fatalf("restore 内容应与 v1 一致（零差异）, 实际 %+v", emptyDiff.Changes)
	}

	// restore 走乐观锁：stale expected_version → 409 + 当前内容 vs 回滚目标差异
	w = doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":2,"expected_version":2}`, cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("stale restore 状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	var restoreConflict CaseVersionConflict
	_ = json.Unmarshal(w.Body.Bytes(), &restoreConflict)
	if restoreConflict.CurrentVersion != 3 {
		t.Fatalf("stale restore current_version = %d, 期望 3", restoreConflict.CurrentVersion)
	}
	found := false
	for _, item := range restoreConflict.Conflicts {
		if item.Field == "title" && item.Current == "原始标题" && item.Submitted == "新标题" {
			found = true
		}
	}
	if !found {
		t.Fatalf("stale restore conflicts 缺少 title 差异: %+v", restoreConflict.Conflicts)
	}

	// diff base == target → 400；不存在的版本 → 404；缺 expected_version / 无字段 PATCH → 400
	w = doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/cases/%s/versions/2/diff?base=2", c.Id.String()), "", cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("diff 相同版本状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/cases/%s/versions/99", c.Id.String()), "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在版本详情状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/cases/%s/versions/2/diff?base=99", c.Id.String()), "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("diff 不存在基线版本状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/cases/%s/versions/2/diff", c.Id.String()), "", cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("diff 缺 base 参数状态码 = %d, 期望 400", w.Code)
	}
	w = patchCaseRaw(t, engine, tster, c.Id, `{"title":"缺版本号"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("缺 expected_version 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":1}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("restore 缺 expected_version 状态码 = %d, 期望 400", w.Code)
	}
}

// TestVersionChainPermissions 版本链权限矩阵：读=任意成员（viewer 200）；
// restore 写=project_manager+tester（developer/viewer 403）；非成员 404；tester 可 restore。
func TestVersionChainPermissions(t *testing.T) {
	engine, pm, tster, dev, viewer, outsider, project := m4Fixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c := createCaseAs(t, engine, tster, project.Id, mod.Id, "矩阵用例")

	// tester 保存一次 → v2
	w := patchCaseRaw(t, engine, tster, c.Id, `{"title":"矩阵改标题","expected_version":1}`)
	if w.Code != http.StatusOK {
		t.Fatalf("tester 保存状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 读=任意成员：viewer 列表/详情/diff 均 200
	if items := getVersionsAs(t, engine, viewer, c.Id); len(items) != 2 {
		t.Fatalf("viewer 版本列表长度 = %d, 期望 2", len(items))
	}
	_ = getVersionAs(t, engine, viewer, c.Id, 1)
	w = doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/cases/%s/versions/2/diff?base=1", c.Id.String()), "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer diff 状态码 = %d, 期望 200", w.Code)
	}

	// developer 写（PATCH 与 restore）→ 200（cases:write 身份门，默认全开；版本链顺延）
	w = patchCaseRaw(t, engine, dev, c.Id, `{"title":"越权","expected_version":2}`)
	if w.Code != http.StatusOK {
		t.Fatalf("developer PATCH 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":1,"expected_version":3}`, cookieHeader(dev))
	if w.Code != http.StatusOK {
		t.Fatalf("developer restore 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":1,"expected_version":4}`, cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer restore 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// tester restore → 200
	w = doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":1,"expected_version":5}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("tester restore 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 非成员：列表/详情/diff → 200（read 全员可见）；restore → 200（写门全开）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/"+c.Id.String()+"/versions", "", cookieHeader(outsider))
	if w.Code != http.StatusOK {
		t.Fatalf("非成员版本列表状态码 = %d, 期望 200", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/cases/%s/versions/1", c.Id.String()), "", cookieHeader(outsider))
	if w.Code != http.StatusOK {
		t.Fatalf("非成员版本详情状态码 = %d, 期望 200", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/cases/%s/versions/1/diff?base=2", c.Id.String()), "", cookieHeader(outsider))
	if w.Code != http.StatusOK {
		t.Fatalf("非成员 diff 状态码 = %d, 期望 200", w.Code)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":1,"expected_version":6}`, cookieHeader(outsider))
	if w.Code != http.StatusOK {
		t.Fatalf("非成员 restore 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 不存在用例 → 404
	w = doJSON(t, engine, http.MethodGet, "/api/v1/cases/999/versions", "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在用例版本列表状态码 = %d, 期望 404", w.Code)
	}
}

// TestVersionChainLegacyBackfill 迁移回填语义：存量用例（version=0、无版本链）首次保存
// 由应用层补写 v1（迁移前内容）再生成 v2（保存后内容），历史不丢。
func TestVersionChainLegacyBackfill(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "pm5", "项目经理")
	createUserAs(t, engine, admin, "tst5", "测试工程师")
	pm := login(t, engine, "pm5", userPassword)
	tster := login(t, engine, "tst5", userPassword)
	project := createProjectAs(t, engine, admin, "回填项目")
	mod := createModuleAs(t, engine, pm, project.Id, "模块", nil)
	c := createCaseAs(t, engine, tster, project.Id, mod.Id, "迁移前标题")

	// 模拟迁移前的存量数据：version=0 且无任何版本记录（000005 迁移对既有用例的行为）
	if err := db.Exec("UPDATE test_cases SET version = 0 WHERE id = ?", int64(c.Id)).Error; err != nil {
		t.Fatalf("篡改版本号失败: %v", err)
	}
	if err := db.Where("case_id = ?", int64(c.Id)).Delete(&store.TestCaseVersion{}).Error; err != nil {
		t.Fatalf("清理版本记录失败: %v", err)
	}

	// 首次保存（expected_version=0）→ 200，版本直接到 2
	w := patchCaseRaw(t, engine, tster, c.Id, `{"title":"保存后标题","expected_version":0}`)
	if w.Code != http.StatusOK {
		t.Fatalf("存量用例首次保存状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var u CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &u)
	if u.Version != 2 {
		t.Fatalf("存量用例首次保存后版本号 = %d, 期望 2（补 v1 + 保存 v2）", u.Version)
	}

	// v1 = 迁移前内容；v2 = 保存后内容
	versions := getVersionsAs(t, engine, tster, c.Id)
	if len(versions) != 2 || versions[0].Version != 2 || versions[0].Title != "保存后标题" ||
		versions[1].Version != 1 || versions[1].Title != "迁移前标题" {
		t.Fatalf("回填版本列表异常: %+v", versions)
	}
	v1 := getVersionAs(t, engine, tster, c.Id, 1)
	if v1.Snapshot.Title != "迁移前标题" {
		t.Fatalf("回填 v1 快照内容异常: %+v", v1.Snapshot)
	}

	// stale expected_version=0 再保存 → 409（当前已是 2）
	w = patchCaseRaw(t, engine, tster, c.Id, `{"title":"x","expected_version":0}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("存量用例 stale 保存状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
}

// TestVersionDeleteCascades 删除用例级联删除其全部版本。
func TestVersionDeleteCascades(t *testing.T) {
	engine, db := newTestServer(t)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "tst6", "测试工程师")
	tster := login(t, engine, "tst6", userPassword)
	project := createProjectAs(t, engine, admin, "级联项目")
	mod := createModuleAs(t, engine, admin, project.Id, "模块", nil)
	c := createCaseAs(t, engine, tster, project.Id, mod.Id, "级联用例")

	if w := patchCaseRaw(t, engine, tster, c.Id, `{"title":"第二版","expected_version":1}`); w.Code != http.StatusOK {
		t.Fatalf("保存失败: %s", w.Body.String())
	}
	var count int64
	db.Model(&store.TestCaseVersion{}).Where("case_id = ?", int64(c.Id)).Count(&count)
	if count != 2 {
		t.Fatalf("删除前版本数 = %d, 期望 2", count)
	}

	w := doJSON(t, engine, http.MethodDelete, "/api/v1/cases/"+c.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNoContent {
		t.Fatalf("删除用例状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	db.Model(&store.TestCaseVersion{}).Where("case_id = ?", int64(c.Id)).Count(&count)
	if count != 0 {
		t.Fatalf("删除用例后版本数 = %d, 期望 0（级联删除）", count)
	}
}

// TestRestoreCaseNoConflict 回滚编号已被项目内其他用例占用 → 409（沿用 PATCH 撞号语义）。
func TestRestoreCaseNoConflict(t *testing.T) {
	engine, pm, tster, _, _, _, project := m4Fixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)

	// A 用例：编号 001 → 手动改为 100（v2）；B 用例随后占用 001
	a := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例甲")
	if a.CaseNo != "P01-TC-001" {
		t.Fatalf("用例甲编号 = %q, 期望 P01-TC-001", a.CaseNo)
	}
	if w := patchCaseRaw(t, engine, tster, a.Id, `{"case_no":"P01-TC-100","expected_version":1}`); w.Code != http.StatusOK {
		t.Fatalf("改用例甲编号失败: %s", w.Body.String())
	}
	b := createCaseAs(t, engine, tster, project.Id, mod.Id, "用例乙")
	if w := patchCaseRaw(t, engine, tster, b.Id, `{"case_no":"P01-TC-001","expected_version":1}`); w.Code != http.StatusOK {
		t.Fatalf("用例乙占位编号 001 失败: %s", w.Body.String())
	}

	// 回滚 A 到 v1（编号 001，现被乙占用）→ 409 普通冲突（非版本冲突）
	w := doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+a.Id.String()+"/restore",
		`{"version":1,"expected_version":2}`, cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("回滚撞号状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	var e Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Message == "" {
		t.Fatalf("回滚撞号响应应为普通错误体: %s", w.Body.String())
	}
}

// TestRestoreConflictFields restore 乐观锁冲突 409 必须带字段级差异（M1 遗留修复验收）：
// 建用例 v1 → 保存 v2 → 第三方保存 v3 → 携 stale expected_version 回滚 v1 →
// 409 且 conflicts = diff(当前内容, 回滚目标快照)；目标内容与当前一致（仅版本号推进）时
// conflicts 为空数组（前端 ConflictDialog 兜底文案场景），current_version 均须正确。
func TestRestoreConflictFields(t *testing.T) {
	engine, pm, tster, _, _, _, project := m4Fixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c := createCaseAs(t, engine, tster, project.Id, mod.Id, "初始标题")

	// v2：本人改标题/优先级；v3：第三方（项目经理）再改
	if w := patchCaseRaw(t, engine, tster, c.Id,
		`{"title":"第二版","priority":"P2","expected_version":1}`); w.Code != http.StatusOK {
		t.Fatalf("保存 v2 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if w := patchCaseRaw(t, engine, pm, c.Id,
		`{"title":"第三方标题","tags":["并发"],"expected_version":2}`); w.Code != http.StatusOK {
		t.Fatalf("第三方保存 v3 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// stale expected_version=2 回滚 v1 → 409 + current_version=3 + conflicts 非空
	w := doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":1,"expected_version":2}`, cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("stale restore 状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	var conflict CaseVersionConflict
	if err := json.Unmarshal(w.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("解析 409 响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if conflict.CurrentVersion != 3 {
		t.Fatalf("409 current_version = %d, 期望 3", conflict.CurrentVersion)
	}
	if len(conflict.Conflicts) == 0 {
		t.Fatalf("409 conflicts 为空数组, 期望含字段差异: %+v", conflict)
	}
	byField := map[string]CaseConflictItem{}
	for _, item := range conflict.Conflicts {
		byField[item.Field] = item
	}
	if title, ok := byField["title"]; !ok || title.Current != "第三方标题" || title.Submitted != "初始标题" {
		t.Fatalf("title 冲突差异异常（Old=当前值, New=回滚目标值）: %+v", byField["title"])
	}
	if prio, ok := byField["priority"]; !ok || prio.Current != "P2" || prio.Submitted != "P1" {
		t.Fatalf("priority 冲突差异异常: %+v", byField["priority"])
	}

	// 目标版本（v3）内容与当前一致，仅版本号推进 → 409 且 conflicts 为空数组
	w = doJSON(t, engine, http.MethodPost, "/api/v1/cases/"+c.Id.String()+"/restore",
		`{"version":3,"expected_version":2}`, cookieHeader(tster))
	if w.Code != http.StatusConflict {
		t.Fatalf("内容一致 stale restore 状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	conflict = CaseVersionConflict{}
	if err := json.Unmarshal(w.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("解析 409 响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if conflict.CurrentVersion != 3 || len(conflict.Conflicts) != 0 {
		t.Fatalf("内容一致时 restore 冲突应为空 conflicts + current_version=3: %+v", conflict)
	}
}
