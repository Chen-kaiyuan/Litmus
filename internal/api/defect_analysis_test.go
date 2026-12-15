package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M4-2 接口级测试（验收核心，Mock Provider）：
//   - 手动触发：mock MD（整体围栏包裹）→ 201 落表 + 剥围栏 + 详情 latest_analysis + 历史列表；
//     再次触发 → 历史 2 条
//   - prompt 断言（Mock.Calls()）：含缺陷 title/描述与关联用例标题及步骤
//   - 权限与降级：未配置 provider 400、developer/viewer 403、非成员 404
//   - 转正式自动预生成：配置 mock 后 convert → 分析自动落表；mock 错误注入 → convert 仍 201
//     （失败不阻断，不落表）；provider 未配置 → 跳过不落表
//   - 生成失败 500 带错误摘要（不落表）；审计 ai.analysis

// testAnalysisMD Mock 的缺陷分析响应（固定四段；整体包进 ```markdown 围栏，覆盖剥围栏容忍）。
const testAnalysisMD = "```markdown\n" +
	"## 根因假设\n1. 验证码服务在高并发下超时未返回新图。\n2. 前端未在失败时重置验证码状态。\n\n" +
	"## 复现步骤补全\n1. 连续输错密码三次触发锁定。\n2. 解锁后再次请求验证码。\n\n" +
	"## 影响面\nAndroid 端登录链路全量用户受影响。\n\n" +
	"## 回归建议\n回归 P01-TC-001 及新增验证码刷新回归用例。\n```"

// analysisFixture 缺陷分析链路测试夹具（genFixture 同款，mock 响应用于缺陷分析）。
func analysisFixture(t *testing.T, responses []string, errs []error) (
	engine *gin.Engine, db *gorm.DB, mock *ai.Mock, pm, tster, dev, viewer,
	outsider *http.Cookie, project ProjectInfo) {
	t.Helper()
	engine, db, mock = newGenerationServer(t, responses, errs, nil)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "apm", "分析项目经理")
	createUserAs(t, engine, admin, "atst", "分析测试工程师")
	createUserAs(t, engine, admin, "adev", "分析开发")
	createUserAs(t, engine, admin, "avw", "分析只读")
	createUserAs(t, engine, admin, "aout", "分析局外人")

	pm = login(t, engine, "apm", userPassword)
	tster = login(t, engine, "atst", userPassword)
	dev = login(t, engine, "adev", userPassword)
	viewer = login(t, engine, "avw", userPassword)
	outsider = login(t, engine, "aout", userPassword)

	project = createProjectAs(t, engine, admin, "缺陷分析项目")
	return
}

// analyzeDefectRaw 触发缺陷分析（自定义调用者）返回原始响应。
func analyzeDefectRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, defectID store.ID) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/ai-analysis", "", cookieHeader(who))
}

// listDefectAnalysesRaw 拉取分析历史列表并断言 200。
func listDefectAnalysesRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, defectID store.ID) []DefectAIAnalysisInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String()+"/ai-analyses", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("分析历史状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var items []DefectAIAnalysisInfo
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatalf("解析分析历史失败: %v, 响应 %s", err, w.Body.String())
	}
	return items
}

// TestDefectManualAnalysis 手动触发全链路（验收核心）：mock 围栏 MD → 201 落表（剥围栏）→
// 详情 latest_analysis 返回全文 → 历史列表 1 条 → 再次触发历史 2 条；prompt 断言含缺陷
// title 与关联用例标题及步骤；权限（developer/viewer 403、非成员 404）；审计 ai.analysis。
func TestDefectManualAnalysis(t *testing.T) {
	engine, db, mock, pm, tster, dev, viewer, outsider, project := analysisFixture(t, []string{testAnalysisMD}, nil)

	// 建关联用例与缺陷（带 discovered_case_id 自动建链——分析 prompt 的关联用例来源）
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "连续输错密码账号锁定")
	defectID := store.ID(createDefectAs(t, engine, tster, project.Id, "登录页验证码不刷新").Id)
	w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/case-links",
		`{"case_id":"`+c1.Id.String()+`","link_type":"discovered"}`, cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("建立 discovered 关联状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// 触发前：详情 latest_analysis 为 null、历史为空
	d := getDefectAs(t, engine, viewer, defectID)
	if d.LatestAnalysis != nil {
		t.Fatalf("触发前 latest_analysis 应为 null: %+v", d.LatestAnalysis)
	}
	if items := listDefectAnalysesRaw(t, engine, viewer, defectID); len(items) != 0 {
		t.Fatalf("触发前历史应为空: %+v", items)
	}

	// 手动触发（tester）→ 201：content_md 剥围栏后为四段 MD 全文
	w = analyzeDefectRaw(t, engine, tster, defectID)
	if w.Code != http.StatusCreated {
		t.Fatalf("触发缺陷分析状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var a1 DefectAIAnalysisInfo
	if err := json.Unmarshal(w.Body.Bytes(), &a1); err != nil {
		t.Fatalf("解析分析响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if strings.Contains(a1.ContentMd, "```") {
		t.Fatalf("分析内容应剥掉围栏:\n%s", a1.ContentMd)
	}
	for _, want := range []string{"## 根因假设", "## 复现步骤补全", "## 影响面", "## 回归建议", "验证码服务在高并发下超时"} {
		if !strings.Contains(a1.ContentMd, want) {
			t.Fatalf("分析内容缺少 %q:\n%s", want, a1.ContentMd)
		}
	}
	if a1.DefectId != defectID || a1.ProviderType != "mock" || a1.Model != "mock" || a1.CreatedBy == 0 {
		t.Fatalf("分析元数据异常: %+v", a1)
	}
	var rows int64
	db.Model(&store.DefectAIAnalysis{}).Where("defect_id = ?", int64(defectID)).Count(&rows)
	if rows != 1 {
		t.Fatalf("落库分析行数 = %d, 期望 1", rows)
	}

	// prompt 断言：发给 Provider 的消息含缺陷全文与关联用例当前内容（标题/编号/步骤）
	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("Provider 调用次数 = %d, 期望 1", len(calls))
	}
	for _, want := range []string{
		"登录页验证码不刷新", "复现：打开登录页", "S1", "P1", "open", "Android",
		"discovered", c1.CaseNo, "连续输错密码账号锁定", "步骤一", "预期一",
	} {
		if !messagesContain(calls[0], want) {
			t.Fatalf("分析 prompt 未包含 %q:\n%s", want, calls[0][1].Content)
		}
	}

	// 详情返回 latest_analysis 全文；历史列表 1 条
	d = getDefectAs(t, engine, viewer, defectID)
	if d.LatestAnalysis == nil || d.LatestAnalysis.ContentMd != a1.ContentMd || d.LatestAnalysis.Id != a1.Id {
		t.Fatalf("详情 latest_analysis 异常: %+v", d.LatestAnalysis)
	}
	items := listDefectAnalysesRaw(t, engine, viewer, defectID)
	if len(items) != 1 || items[0].Id != a1.Id {
		t.Fatalf("历史列表应 1 条且为同一条: %+v", items)
	}

	// 再次触发（pm）→ 201 历史变 2 条；latest_analysis 为最新一条
	w = analyzeDefectRaw(t, engine, pm, defectID)
	if w.Code != http.StatusCreated {
		t.Fatalf("再次触发状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	items = listDefectAnalysesRaw(t, engine, tster, defectID)
	if len(items) != 2 {
		t.Fatalf("再次触发后历史 = %d 条, 期望 2", len(items))
	}
	if items[0].Id == items[1].Id {
		t.Fatalf("两条历史不应同 ID: %+v", items)
	}
	d = getDefectAs(t, engine, viewer, defectID)
	if d.LatestAnalysis == nil || d.LatestAnalysis.Id != items[0].Id {
		t.Fatalf("latest_analysis 应为最新一条 %s: %+v", items[0].Id, d.LatestAnalysis)
	}

	// 权限（项目成员制退役）：dev/viewer/非成员触发 → 201/200（身份门默认放行，read 全员可见）；
	// 不存在缺陷 404；非法 ID 400
	if w := analyzeDefectRaw(t, engine, dev, defectID); w.Code != http.StatusCreated {
		t.Fatalf("developer 触发状态码 = %d, 期望 201（身份门默认放行）, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String()+"/ai-analyses", "", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("非成员读历史状态码 = %d, 期望 200（read 全员可见）", w.Code)
	}
	if w := analyzeDefectRaw(t, engine, tster, 999); w.Code != http.StatusNotFound {
		t.Fatalf("不存在缺陷触发状态码 = %d, 期望 404", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/not-a-number/ai-analysis", "", cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法缺陷 ID 状态码 = %d, 期望 400", w.Code)
	}

	// PAT：缺 defects:write scope → 403（读历史 defects:read 可用）
	readPat := createPatAs(t, engine, pm, []string{"defects:read"})
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/ai-analysis", "",
		map[string]string{"Authorization": "Bearer " + readPat}); w.Code != http.StatusForbidden {
		t.Fatalf("defects:read PAT 触发状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/defects/"+defectID.String()+"/ai-analyses", "",
		map[string]string{"Authorization": "Bearer " + readPat}); w.Code != http.StatusOK {
		t.Fatalf("defects:read PAT 读历史状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 审计留痕：ai.analysis / ai.analysis.list
	for _, action := range []string{"ai.analysis", "ai.analysis.list"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}

	// ID 一律字符串化（历史为数组响应，直接对原文断言带引号字符串）
	body := mustBody(t, engine, viewer, http.MethodGet, "/api/v1/defects/"+defectID.String()+"/ai-analyses", "")
	for _, want := range []string{
		`"id":"` + items[0].Id.String() + `"`,
		`"defect_id":"` + defectID.String() + `"`,
		`"created_by":"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("历史列表 ID 应字符串化（缺 %s）: %s", want, body)
		}
	}
}

// TestDefectAnalysisProviderNotConfigured Provider 未配置（显式注入 nil）→ 手动触发 400
// 明确提示；转正式自动预生成跳过（不落表、convert 正常 201）。
func TestDefectAnalysisProviderNotConfigured(t *testing.T) {
	engine, db, _ := newServerCore(t, ai.NewMock(nil), nil,
		config.SecurityConfig{EncryptionKey: testEnvKeyB64()}, nil)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "ntst", "未配置测试")
	tster := login(t, engine, "ntst", userPassword)
	project := createProjectAs(t, engine, admin, "未配置项目")

	defectID := store.ID(createDefectAs(t, engine, tster, project.Id, "未配置分析缺陷").Id)
	w := analyzeDefectRaw(t, engine, tster, defectID)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("未配置 Provider 触发状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "AI Provider 未配置") {
		t.Fatalf("未配置提示应明确: %s", w.Body.String())
	}
	var rows int64
	db.Model(&store.DefectAIAnalysis{}).Count(&rows)
	if rows != 0 {
		t.Fatalf("未配置 Provider 不应落分析: %d", rows)
	}

	// 转正式：provider 未配置 → 跳过预生成，convert 正常 201 且无分析
	mod := createModuleAs(t, engine, admin, project.Id, "未配置模块", nil)
	c := createCaseAs(t, engine, tster, project.Id, mod.Id, "未配置用例")
	plan := createPlanAs(t, engine, tster, project.Id, "未配置计划", c.Id)
	itemID := store.ID(plan.Items[0].Id)
	_ = submitAndCheck(t, engine, tster, store.ID(plan.Id), itemID,
		`{"steps":[{"no":1,"result":"failed","actual":"失败"}]}`)
	w = defectDraftRaw(t, engine, tster, store.ID(plan.Id), itemID, "")
	var draft DefectDraftInfo
	_ = json.Unmarshal(w.Body.Bytes(), &draft)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+store.ID(draft.Id).String()+"/convert", "", cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("未配置 Provider 转正式状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var d DefectDetail
	_ = json.Unmarshal(w.Body.Bytes(), &d)
	if d.LatestAnalysis != nil {
		t.Fatalf("未配置 Provider 转正式不应有分析: %+v", d.LatestAnalysis)
	}
	db.Model(&store.DefectAIAnalysis{}).Count(&rows)
	if rows != 0 {
		t.Fatalf("未配置 Provider 转正式不应落分析: %d", rows)
	}
}

// TestDefectConvertAutoPregeneration 转正式自动预生成（验收核心）：配置 mock 后 convert →
// 分析自动落表（响应 latest_analysis 非空）；mock 错误注入 → convert 仍 201（失败不阻断、
// 不落表）。
func TestDefectConvertAutoPregeneration(t *testing.T) {
	t.Run("预生成成功", func(t *testing.T) {
		engine, db, _, _, tster, _, _, _, project := analysisFixture(t, []string{testAnalysisMD}, nil)
		draft, _ := createDraftFromFailedItem(t, engine, tster, project, "支付", "支付失败")

		w := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+store.ID(draft.Id).String()+"/convert", "", cookieHeader(tster))
		if w.Code != http.StatusCreated {
			t.Fatalf("转正式状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
		}
		var d DefectDetail
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatalf("解析转正式响应失败: %v, 响应 %s", err, w.Body.String())
		}
		// 自动预生成落表：响应 latest_analysis 即预生成内容（剥围栏后的四段 MD）
		if d.LatestAnalysis == nil || !strings.Contains(d.LatestAnalysis.ContentMd, "## 根因假设") {
			t.Fatalf("转正式应自动预生成分析: %+v", d.LatestAnalysis)
		}
		defectID := store.ID(d.Id)
		var rows int64
		db.Model(&store.DefectAIAnalysis{}).Where("defect_id = ?", int64(defectID)).Count(&rows)
		if rows != 1 {
			t.Fatalf("自动预生成落库行数 = %d, 期望 1", rows)
		}
		items := listDefectAnalysesRaw(t, engine, tster, defectID)
		if len(items) != 1 || items[0].ContentMd != d.LatestAnalysis.ContentMd {
			t.Fatalf("自动预生成历史异常: %+v", items)
		}
	})
	t.Run("预生成失败不阻断", func(t *testing.T) {
		engine, db, _, _, tster, _, _, _, project := analysisFixture(t,
			[]string{testAnalysisMD}, []error{errors.New("mock 注入的模型故障")})
		draft, _ := createDraftFromFailedItem(t, engine, tster, project, "登录", "登录失败")

		w := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+store.ID(draft.Id).String()+"/convert", "", cookieHeader(tster))
		if w.Code != http.StatusCreated {
			t.Fatalf("分析失败时转正式状态码 = %d, 期望 201（失败不阻断）, 响应 %s", w.Code, w.Body.String())
		}
		var d DefectDetail
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		if d.LatestAnalysis != nil {
			t.Fatalf("失败的分析不应落表: %+v", d.LatestAnalysis)
		}
		var rows int64
		db.Model(&store.DefectAIAnalysis{}).Where("defect_id = ?", int64(store.ID(d.Id))).Count(&rows)
		if rows != 0 {
			t.Fatalf("失败的分析不应落表: %d", rows)
		}
		// 草稿仍标记 converted（事务语义不受预生成失败影响——重复转 409）
		w = doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+store.ID(draft.Id).String()+"/convert", "", cookieHeader(tster))
		if w.Code != http.StatusConflict {
			t.Fatalf("重复转正式状态码 = %d, 期望 409（首次已成功）, 响应 %s", w.Code, w.Body.String())
		}
	})
}

// TestDefectAnalysisProviderFailure 手动触发时 Provider 失败 → 500 带错误摘要（不落表）。
func TestDefectAnalysisProviderFailure(t *testing.T) {
	engine, db, _, _, tster, _, _, _, project := analysisFixture(t,
		[]string{testAnalysisMD}, []error{errors.New("mock 注入的生成故障")})
	defectID := store.ID(createDefectAs(t, engine, tster, project.Id, "生成失败缺陷").Id)

	w := analyzeDefectRaw(t, engine, tster, defectID)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("Provider 失败状态码 = %d, 期望 500, 响应 %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "mock 注入的生成故障") {
		t.Fatalf("500 应带错误摘要: %s", w.Body.String())
	}
	var rows int64
	db.Model(&store.DefectAIAnalysis{}).Where("defect_id = ?", int64(defectID)).Count(&rows)
	if rows != 0 {
		t.Fatalf("失败的分析不应落表: %d", rows)
	}
}
