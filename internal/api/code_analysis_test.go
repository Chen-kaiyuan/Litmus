package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M7 代码分析接口级测试（验收核心，Mock Provider + httptest 假 GitLab）：
//   - 发起：URL/IID 两种解析（fake 断言按路径查项目/MR 详情/diffs 的请求与 Bearer）；
//     维度快照命中种子字典；pending → 轮询 done → findings 落库（围栏 JSON 宽松解析 +
//     非法 severity 归一 P3）→ 详情/列表筛选（status/keyword/dimension）
//   - 重新分析：复制参数建新记录（历史保留）；删除权限（tester 403 / pm 204）
//   - 失败路径：AI 错误注入 → failed + error 落库；GitLab 500 → failed；未配置 400
//   - 权限：viewer 发起 403、developer 发起 201、非成员 404、PAT 缺 codes:write 403
//   - 报告冒烟：200 + text/html + 关键标记；?download=1 附件头；大 diff 截断标注
//   - 维度字典：admin CRUD/撞 key 409/校验 400/非 admin 403（TestAnalysisDims）

// 假 GitLab 的固定凭据与 MR 数据（与 fakeCodeGitlab 一一对应）。
const (
	fakeCodeGitlabToken = "glpat-code-test"
	fakeCodeMRPath      = "karl/litmus"
	fakeCodeMRProjectID = 42
	fakeCodeMRIID       = 51
)

// testReviewJSON Mock 的审查响应（整体包进 ```json 围栏，覆盖宽松解析；
// 三条 findings：P1 正常 / P0 排序在前 / P4 非法 severity 归一 P3）。
const testReviewJSON = "```json\n" +
	`{"summary":"本次登录重构整体风险可控，主要关注并发计数与敏感信息打印。","findings":[` +
	`{"severity":"P1","file":"internal/service/login.go","line":42,"category":"正确性","title":"并发下计数器自增丢失","description":"多 goroutine 并发自增无锁保护，计数可能丢失","suggestion":"改用 atomic.AddInt64 或加互斥锁"},` +
	`{"severity":"P0","file":"internal/api/auth.go","line":10,"category":"安全","title":"密码明文落日志","description":"登录失败日志打印了明文密码","suggestion":"删除该日志行，改为只记用户名"},` +
	`{"severity":"P4","file":"web/src/App.vue","line":1,"category":"规范","title":"命名风格不一致","description":"驼峰命名混用","suggestion":"统一命名风格"}` +
	`]}` +
	"\n```"

// fakeCodeGitlab 假 GitLab 服务（M7 代码分析三接口）：按路径查项目 / MR 详情 / MR diffs，
// 全量记录请求供断言（Path 记录转义后路径，按路径查项目的 %2F 编码可断言）；
// fail=true 全部 500；patches 可注入大 diff（截断测试）。
type fakeCodeGitlab struct {
	server  *httptest.Server
	mu      sync.Mutex
	reqs    []glRequest
	fail    bool
	patches []string // diffs 响应的 patch 文本列表（缺省单条小 diff）
}

// newFakeCodeGitlab 启动假 GitLab（用例结束自动关闭）。
func newFakeCodeGitlab(t *testing.T) *fakeCodeGitlab {
	t.Helper()
	f := &fakeCodeGitlab{patches: []string{
		"@@ -10,7 +10,9 @@\n func Login() {\n- count++\n+ mu.Lock()\n+ count++\n+ mu.Unlock()\n }",
	}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		if f.failing() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		// EscapedPath 保留 %2F：项目路径查询 /projects/kar%2Flitmus 与数字 ID 的
		// /projects/42/merge_requests/51[/diffs] 解码后不可区分，按原始转义判别
		escaped := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4/projects/")
		if strings.Contains(escaped, "%2F") {
			path, _ := url.PathUnescape(escaped)
			if path != fakeCodeMRPath {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprintf(w, `{"id": %d, "name": "litmus", "path_with_namespace": %q, "default_branch": "main"}`, fakeCodeMRProjectID, path)
			return
		}
		parts := strings.Split(escaped, "/") // [42] / [42, repository, commits|compare] / [42, merge_requests, 51, ...]
		if parts[0] != "42" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// 分支输入形态三接口（M7 扩展）：项目详情 default_branch / 分支头提交 / compare
		if len(parts) == 1 { // 项目详情（default_branch）
			fmt.Fprint(w, `{"id": 42, "default_branch": "main", "name": "litmus"}`)
			return
		}
		if len(parts) == 3 && parts[1] == "repository" {
			switch parts[2] {
			case "commits": // 分支头提交（ref_name 校验目标分支）
				if r.URL.Query().Get("ref_name") != "version/1.2.0" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				fmt.Fprint(w, `[{"title": "重构登录服务并修复并发计数", "author_name": "karl"}]`)
			case "compare": // compare（from/to 校验；diffs 复用 MR diffs 的 patch 注入）
				if r.URL.Query().Get("from") != "main" || r.URL.Query().Get("to") != "version/1.2.0" {
					fmt.Fprint(w, `{"compare_timeout": false, "diffs": []}`)
					return
				}
				fmt.Fprintf(w, `{"compare_timeout": false, "diffs": %s}`, f.diffsJSON())
			default:
				w.WriteHeader(http.StatusNotFound)
			}
			return
		}
		if len(parts) < 3 || parts[1] != "merge_requests" || parts[2] != "51" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch {
		case len(parts) == 3: // MR 详情
			fmt.Fprintf(w, `{"iid": %d, "title": "重构登录服务并修复并发计数", `+
				`"author": {"name": "karl"}, "source_branch": "feat/login-rework", `+
				`"target_branch": "main", "web_url": "https://gitlab.test/karl/litmus/-/merge_requests/51", `+
				`"state": "opened"}`, fakeCodeMRIID)
		case len(parts) == 4 && parts[3] == "diffs": // MR diffs（分页参数忽略，单页全量返回）
			w.Write(f.diffsJSON())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

// diffsJSON 拼接 diffs 响应（注入的 patch 列表各作为一个文件条目）。
func (f *fakeCodeGitlab) diffsJSON() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	b.WriteString("[")
	for i, p := range f.patches {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"old_path":"f%d.go","new_path":"f%d.go","diff":%q}`, i, i, p)
	}
	b.WriteString("]")
	return []byte(b.String())
}

// setPatches 注入 diffs 的 patch 列表（截断测试用大 diff）。
func (f *fakeCodeGitlab) setPatches(patches []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.patches = patches
}

// setFail 切换故障注入（全部接口 500）。
func (f *fakeCodeGitlab) setFail(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = fail
}

func (f *fakeCodeGitlab) failing() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fail
}

// record 记录请求（复用 gitlab_sync_test 的 glRequest；三个接口均为 GET 无 body）。
func (f *fakeCodeGitlab) record(r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, glRequest{
		Method: r.Method, Path: r.URL.EscapedPath(),
		Auth: r.Header.Get("Authorization"),
	})
}

// requests 返回请求记录快照。
func (f *fakeCodeGitlab) requests() []glRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]glRequest, len(f.reqs))
	copy(out, f.reqs)
	return out
}

// countPathEscaped 按方法+转义路径精确统计请求数。
func (f *fakeCodeGitlab) countPathEscaped(method, escapedPath string) int {
	n := 0
	for _, r := range f.requests() {
		if r.Method == method && r.Path == escapedPath {
			n++
		}
	}
	return n
}

// codeAnalysisFixture 代码分析测试装配：同一 db 两台 engine——第一台（带 Mock 无 GitLab）
// 建用户与项目（含 gitlab_project_id=42 映射），第二台注入指向假 GitLab 的分析服务跑
// 测试主体（会话 cookie 跨 engine 通用）。responses/errs 注入 Mock Provider。
func codeAnalysisFixture(t *testing.T, responses []string, errs []error) (
	engine *gin.Engine, db *gorm.DB, fake *fakeCodeGitlab, mock *ai.Mock,
	pm, tster, dev, viewer, outsider *http.Cookie, project ProjectInfo) {
	t.Helper()
	db = openTestDB(t)
	mock = ai.NewMock(responses, errs...)
	security := configSecurity()
	engine0, _, _ := assembleTestServer(t, db, mock, nil, security, mock, nil,
		service.NewNotifyService(db, nil), nil)

	admin := loginAdmin(t, engine0)
	_ = createUserAs(t, engine0, admin, "cpm", "代码分析经理")
	_ = createUserAs(t, engine0, admin, "ctst", "代码分析测试")
	_ = createUserAs(t, engine0, admin, "cdev", "代码分析开发")
	_ = createUserAs(t, engine0, admin, "cvw", "代码分析只读")
	_ = createUserAs(t, engine0, admin, "cout", "代码分析局外人")
	pm = login(t, engine0, "cpm", userPassword)
	tster = login(t, engine0, "ctst", userPassword)
	dev = login(t, engine0, "cdev", userPassword)
	viewer = login(t, engine0, "cvw", userPassword)
	outsider = login(t, engine0, "cout", userPassword)

	// 身份权限制（MR-12）：项目由 admin 创建；各用户均为普通用户（默认全开），
	// 业务数据读写不再按成员区分
	project = createProjectAs(t, engine0, admin, "代码分析项目")
	// IID 输入模式的项目映射（URL 模式不依赖此映射）
	if err := db.Model(&store.Project{}).Where("id = ?", int64(project.Id)).
		Update("gitlab_project_id", fakeCodeMRProjectID).Error; err != nil {
		t.Fatalf("写入项目 GitLab 映射失败: %v", err)
	}

	fake = newFakeCodeGitlab(t)
	engine, _, _ = assembleTestServer(t, db, mock, nil, security, mock, nil,
		service.NewNotifyService(db, nil), gitlab.NewClient(fake.server.URL, fakeCodeGitlabToken))
	return
}

// configSecurity 测试加密密钥（与 newGenerationServer 一致）。
func configSecurity() config.SecurityConfig {
	return config.SecurityConfig{EncryptionKey: testEnvKeyB64()}
}

// createAnalysisAs 发起分析（自定义调用者/引用/维度 JSON）返回原始响应。
func createAnalysisAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, mrRef, dimJSON string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"mr_ref":` + strconv.Quote(mrRef)
	if dimJSON != "" {
		body += `,"dimensions":` + dimJSON
	}
	body += `}`
	return doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID.String()+"/code/analyses",
		body, cookieHeader(who))
}

// waitForAnalysis 轮询等待分析进入终态（done/failed，最多 5s——Mock 与假 GitLab 均
// 同步返回，实际亚毫秒级完成）。
func waitForAnalysis(t *testing.T, db *gorm.DB, analysisID int64) store.CodeAnalysis {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var a store.CodeAnalysis
		if err := db.First(&a, analysisID).Error; err == nil {
			if a.Status == service.AnalysisStatusDone || a.Status == service.AnalysisStatusFailed {
				return a
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("分析 %d 未在 5s 内进入终态", analysisID)
	return store.CodeAnalysis{}
}

// listAnalysesAs 拉分析列表（带查询串）返回原始响应。
func listAnalysesAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, query string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+projectID.String()+"/code/analyses"+query, "", cookieHeader(who))
}

// decodeAnalysis 解析分析响应体（201/200 共用）。
func decodeAnalysis(t *testing.T, w *httptest.ResponseRecorder) CodeAnalysisInfo {
	t.Helper()
	var info CodeAnalysisInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatalf("解析分析响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return info
}

// TestCodeAnalysis 发起→异步执行→落库→列表全链路（验收核心）：URL 解析（按路径查项目
// 断言）→ 轮询 done → findings 宽松解析（围栏/非法 severity 归一）→ 详情与 prompt 断言 →
// IID 解析 → 重新分析历史保留 → 删除权限 → 列表筛选 → 权限矩阵与 PAT。
func TestCodeAnalysis(t *testing.T) {
	engine, db, fake, mock, pm, tster, dev, viewer, outsider, project := codeAnalysisFixture(t, []string{testReviewJSON}, nil)

	// 1. URL 发起（tester，带维度快照）→ 201 pending（gitlab_project_id 尚未回填）
	w := createAnalysisAs(t, engine, tster, project.Id,
		"https://gitlab.test/karl/litmus/-/merge_requests/51",
		`[{"key":"client","value":"android"}]`)
	if w.Code != http.StatusCreated {
		t.Fatalf("发起分析状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	info := decodeAnalysis(t, w)
	if string(info.Status) != "pending" || info.GitlabMrIid != fakeCodeMRIID {
		t.Fatalf("发起后应为 pending 且 iid=%d: %+v", fakeCodeMRIID, info)
	}
	if info.GitlabProjectId != nil {
		t.Fatalf("URL 发起的 pending 记录 gitlab_project_id 应为 null（异步解析）: %+v", info.GitlabProjectId)
	}
	if len(info.Dimensions) != 1 || info.Dimensions[0].Key != "client" ||
		info.Dimensions[0].Label != "客户端" || info.Dimensions[0].Value != "android" {
		t.Fatalf("维度快照异常: %+v", info.Dimensions)
	}
	analysisID := int64(info.Id)

	// 2. 轮询终态 → done：MR 元信息回填 + findings 三条（P0/P1/P3——P4 归一）
	done := waitForAnalysis(t, db, analysisID)
	if done.Status != service.AnalysisStatusDone {
		msg := ""
		if done.Error != nil {
			msg = *done.Error
		}
		t.Fatalf("分析应 done 而非 %s: error %s", done.Status, msg)
	}
	if done.GitlabProjectID == nil || *done.GitlabProjectID != fakeCodeMRProjectID {
		t.Fatalf("done 后应回填 gitlab_project_id=%d: %v", fakeCodeMRProjectID, done.GitlabProjectID)
	}
	if done.MRTitle != "重构登录服务并修复并发计数" || done.MRAuthor != "karl" ||
		done.SourceBranch != "feat/login-rework" || done.TargetBranch != "main" {
		t.Fatalf("MR 元信息回填异常: %+v", done)
	}
	if len(done.Findings) != 3 {
		t.Fatalf("findings 应 3 条: %+v", done.Findings)
	}
	sevs := map[string]bool{}
	for _, f := range done.Findings {
		sevs[f.Severity] = true
	}
	if !sevs["P0"] || !sevs["P1"] || !sevs["P3"] {
		t.Fatalf("findings 应覆盖 P0/P1/P3（P4 归一 P3）: %+v", done.Findings)
	}
	if done.DiffFiles != 1 || done.DiffLines == 0 || done.Truncated {
		t.Fatalf("diff 统计异常: files=%d lines=%d truncated=%v", done.DiffFiles, done.DiffLines, done.Truncated)
	}
	if done.ProviderType != "mock" || done.Model != "mock" || done.SummaryMD == "" {
		t.Fatalf("provider/summary 异常: %+v", done)
	}

	// 3. fake 请求断言：Bearer 鉴权、按路径查项目（URL 转义保留 %2F）、MR 详情、diffs
	if n := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/karl%2Flitmus"); n != 1 {
		t.Fatalf("按路径查项目请求数 = %d, 期望 1（%+v）", n, fake.requests())
	}
	if n := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/42/merge_requests/51"); n != 1 {
		t.Fatalf("MR 详情请求数 = %d, 期望 1", n)
	}
	if n := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/42/merge_requests/51/diffs"); n != 1 {
		t.Fatalf("MR diffs 请求数 = %d, 期望 1", n)
	}
	for _, r := range fake.requests() {
		if r.Auth != "Bearer "+fakeCodeGitlabToken {
			t.Fatalf("假 GitLab 请求鉴权头异常: %q", r.Auth)
		}
	}

	// 4. prompt 断言：发给 Provider 的消息含 MR 标题/维度/分支/diff 内容
	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("Provider 调用次数 = %d, 期望 1", len(calls))
	}
	for _, want := range []string{"重构登录服务并修复并发计数", "karl", "feat/login-rework", "客户端", "android", "mu.Lock()"} {
		if !messagesContain(calls[0], want) {
			t.Fatalf("审查 prompt 未包含 %q:\n%s", want, calls[0][1].Content)
		}
	}

	// 5. 详情接口（viewer 可读）与 ID 字符串化
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info.Id.String(), "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("详情状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{
		`"id":"` + info.Id.String() + `"`,
		`"project_id":"` + project.Id.String() + `"`,
		`"created_by":"`,
		`"gitlab_project_id":42`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("详情响应缺少 %s: %s", want, body)
		}
	}

	// 6. IID 发起（developer 允许写）→ 201 → done（走项目映射，不再按路径查项目）
	w = createAnalysisAs(t, engine, dev, project.Id, "51", "")
	if w.Code != http.StatusCreated {
		t.Fatalf("developer 发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	info2 := decodeAnalysis(t, w)
	if info2.GitlabProjectId == nil || *info2.GitlabProjectId != fakeCodeMRProjectID {
		t.Fatalf("IID 发起应带项目映射 gitlab_project_id=42: %+v", info2.GitlabProjectId)
	}
	if len(info2.Dimensions) != 0 {
		t.Fatalf("IID 发起未传维度应为空快照: %+v", info2.Dimensions)
	}
	waitForAnalysis(t, db, int64(info2.Id))
	if n := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/karl%2Flitmus"); n != 1 {
		t.Fatalf("IID 发起不应再按路径查项目（请求数应仍为 1）: %d", n)
	}

	// 7. 重新分析（pm）→ 201 新 pending → done → 历史 3 条（iid 相同、维度快照复制）
	w = doJSON(t, engine, http.MethodPost,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info.Id.String()+"/reanalyze",
		"", cookieHeader(pm))
	if w.Code != http.StatusCreated {
		t.Fatalf("重新分析状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	info3 := decodeAnalysis(t, w)
	if info3.Id == info.Id || info3.GitlabMrIid != fakeCodeMRIID || len(info3.Dimensions) != 1 ||
		info3.Dimensions[0].Value != "android" {
		t.Fatalf("重新分析应为新记录且复制 iid/维度: %+v", info3)
	}
	waitForAnalysis(t, db, int64(info3.Id))

	// 8. 列表与筛选：全部 3 条 / keyword=登录服务 3 条 / dimension=client 2 条 / status
	listW := listAnalysesAs(t, engine, viewer, project.Id, "")
	if listW.Code != http.StatusOK {
		t.Fatalf("列表状态码 = %d, 期望 200, 响应 %s", listW.Code, listW.Body.String())
	}
	var list CodeAnalysisListResponse
	if err := json.Unmarshal(listW.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析列表失败: %v, 响应 %s", err, listW.Body.String())
	}
	if list.Total != 3 || len(list.Items) != 3 {
		t.Fatalf("列表应 3 条: total=%d items=%d", list.Total, len(list.Items))
	}
	if w := listAnalysesAs(t, engine, viewer, project.Id, "?keyword=登录服务"); w.Code != http.StatusOK {
		t.Fatalf("keyword 筛选状态码 = %d", w.Code)
	} else {
		list = CodeAnalysisListResponse{}
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatalf("解析 keyword 筛选结果失败: %v, 响应 %s", err, w.Body.String())
		}
		if list.Total != 3 {
			t.Fatalf("keyword=登录服务 应命中 3 条（MR 标题回填）: %d, 响应 %s", list.Total, w.Body.String())
		}
	}
	if w := listAnalysesAs(t, engine, viewer, project.Id, "?dimension=client"); w.Code != http.StatusOK {
		t.Fatalf("dimension 筛选状态码 = %d", w.Code)
	} else {
		list = CodeAnalysisListResponse{}
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatalf("解析 dimension 筛选结果失败: %v, 响应 %s", err, w.Body.String())
		}
		if list.Total != 2 {
			t.Fatalf("dimension=client 应命中 2 条（URL 发起与其重新分析）: %d, 响应 %s", list.Total, w.Body.String())
		}
	}
	if w := listAnalysesAs(t, engine, viewer, project.Id, "?status=running"); w.Code != http.StatusOK {
		t.Fatalf("status 筛选状态码 = %d", w.Code)
	} else {
		list = CodeAnalysisListResponse{}
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatalf("解析 status 筛选结果失败: %v, 响应 %s", err, w.Body.String())
		}
		if list.Total != 0 {
			t.Fatalf("status=running 应 0 条: %d, 响应 %s", list.Total, w.Body.String())
		}
	}
	if w := listAnalysesAs(t, engine, viewer, project.Id, "?status=bogus"); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 status 应 400: %d", w.Code)
	}

	// 9. 删除：tester 204（身份删门）；重复删 404；删除后详情 404
	if w := doJSON(t, engine, http.MethodDelete,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info2.Id.String(),
		"", cookieHeader(tster)); w.Code != http.StatusNoContent {
		t.Fatalf("tester 删除状态码 = %d, 期望 204", w.Code)
	}
	if w := doJSON(t, engine, http.MethodDelete,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info2.Id.String(),
		"", cookieHeader(pm)); w.Code != http.StatusNotFound {
		t.Fatalf("重复删除状态码 = %d, 期望 404", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info2.Id.String(),
		"", cookieHeader(viewer)); w.Code != http.StatusNotFound {
		t.Fatalf("删除后详情状态码 = %d, 期望 404", w.Code)
	}

	// 10. 权限矩阵与输入校验：viewer/非成员均可发起与读（身份写门/read 全员可见）；
	// 不存在分析 404；非法 ID/mr_ref/维度 400
	if w := createAnalysisAs(t, engine, viewer, project.Id, "51", ""); w.Code != http.StatusCreated {
		t.Fatalf("viewer 发起状态码 = %d, 期望 201", w.Code)
	}
	if w := createAnalysisAs(t, engine, outsider, project.Id, "51", ""); w.Code != http.StatusCreated {
		t.Fatalf("非成员发起状态码 = %d, 期望 201", w.Code)
	}
	if w := listAnalysesAs(t, engine, outsider, project.Id, ""); w.Code != http.StatusOK {
		t.Fatalf("非成员列表状态码 = %d, 期望 200", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/999", "", cookieHeader(viewer)); w.Code != http.StatusNotFound {
		t.Fatalf("不存在分析详情状态码 = %d, 期望 404", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/not-a-number", "", cookieHeader(viewer)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法分析 ID 状态码 = %d, 期望 400", w.Code)
	}
	if w := createAnalysisAs(t, engine, tster, project.Id, "not-a-url", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 mr_ref 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := createAnalysisAs(t, engine, tster, project.Id, "51", `[{"key":"nope","value":"x"}]`); w.Code != http.StatusBadRequest {
		t.Fatalf("维度 key 不在字典应 400: %d, 响应 %s", w.Code, w.Body.String())
	}
	if w := createAnalysisAs(t, engine, tster, project.Id, "51", `[{"key":"client","value":"windows"}]`); w.Code != http.StatusBadRequest {
		t.Fatalf("维度取值不在枚举应 400: %d, 响应 %s", w.Code, w.Body.String())
	}
	if w := createAnalysisAs(t, engine, tster, project.Id, "51", `[{"key":"client"},{"key":"client"}]`); w.Code != http.StatusBadRequest {
		t.Fatalf("维度重复应 400: %d, 响应 %s", w.Code, w.Body.String())
	}

	// 11. PAT：缺 codes:write 403；codes:read 可列表
	writePat := createPatAs(t, engine, pm, []string{"codes:read"})
	if w := doJSON(t, engine, http.MethodPost,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses", `{"mr_ref":"51"}`,
		map[string]string{"Authorization": "Bearer " + writePat}); w.Code != http.StatusForbidden {
		t.Fatalf("codes:read PAT 发起状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses", "",
		map[string]string{"Authorization": "Bearer " + writePat}); w.Code != http.StatusOK {
		t.Fatalf("codes:read PAT 列表状态码 = %d, 期望 200", w.Code)
	}

	// 12. 审计留痕：code.analysis.create / list / get / delete / reanalyze
	for _, action := range []string{"code.analysis.create", "code.analysis.list", "code.analysis.get",
		"code.analysis.delete", "code.analysis.reanalyze"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
}

// TestCodeAnalysisBranch 分支 URL 发起冒烟（M7 扩展）：201 + mr_iid=0 + branch 落库 →
// HTTPS 分支通道（项目详情/commits/compare）→ done（元信息回填、iid 保持 0、branch 保留）
// → 列表返回 branch 字段 → 详情响应含 branch；对照组：分支不存在 → failed（GitLab 404）。
func TestCodeAnalysisBranch(t *testing.T) {
	engine, db, fake, _, _, tster, _, viewer, _, project := codeAnalysisFixture(t, []string{testReviewJSON}, nil)

	// 分支 URL 发起（commits 形态 + 多级分支名）→ 201 pending（iid=0 + branch 已落库）
	w := createAnalysisAs(t, engine, tster, project.Id,
		"https://gitlab.test/karl/litmus/-/commits/version/1.2.0?ref_type=heads", "")
	if w.Code != http.StatusCreated {
		t.Fatalf("分支发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	info := decodeAnalysis(t, w)
	if string(info.Status) != "pending" || info.GitlabMrIid != 0 || info.Branch != "version/1.2.0" {
		t.Fatalf("发起后应为 pending 且 iid=0/branch=version/1.2.0: %+v", info)
	}
	if info.GitlabProjectId != nil {
		t.Fatalf("分支 URL 发起的 pending 记录 gitlab_project_id 应为 null（异步解析）: %+v", info.GitlabProjectId)
	}

	// 轮询终态 → done：HTTPS 分支通道（按路径定位 → default_branch + commits + compare）
	done := waitForAnalysis(t, db, int64(info.Id))
	if done.Status != service.AnalysisStatusDone {
		msg := ""
		if done.Error != nil {
			msg = *done.Error
		}
		t.Fatalf("分支分析应 done 而非 %s: %s", done.Status, msg)
	}
	if done.GitlabMRIID != 0 || done.Branch != "version/1.2.0" {
		t.Fatalf("done 后分支标记应保留: iid=%d branch=%q", done.GitlabMRIID, done.Branch)
	}
	if done.GitlabProjectID == nil || *done.GitlabProjectID != fakeCodeMRProjectID {
		t.Fatalf("done 后应回填 gitlab_project_id=%d: %v", fakeCodeMRProjectID, done.GitlabProjectID)
	}
	if done.MRTitle != "重构登录服务并修复并发计数" || done.MRAuthor != "karl" ||
		done.SourceBranch != "version/1.2.0" || done.TargetBranch != "main" {
		t.Fatalf("分支元信息回填异常: %+v", done)
	}
	if done.DiffFiles != 1 || done.DiffLines == 0 || done.Truncated {
		t.Fatalf("diff 统计异常: files=%d lines=%d truncated=%v", done.DiffFiles, done.DiffLines, done.Truncated)
	}

	// fake 请求断言：分支通道三接口均被调用（Bearer 断言沿用 countPathEscaped）
	if n := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/42"); n != 1 {
		t.Fatalf("项目详情（default_branch）请求数 = %d, 期望 1", n)
	}
	if n := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/42/repository/commits"); n != 1 {
		t.Fatalf("分支头提交请求数 = %d, 期望 1", n)
	}
	if n := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/42/repository/compare"); n != 1 {
		t.Fatalf("compare 请求数 = %d, 期望 1", n)
	}

	// 列表（viewer 可读）：items 含 branch 字段且 iid=0
	listW := listAnalysesAs(t, engine, viewer, project.Id, "")
	if listW.Code != http.StatusOK {
		t.Fatalf("列表状态码 = %d, 期望 200", listW.Code)
	}
	if !strings.Contains(listW.Body.String(), `"branch":"version/1.2.0"`) ||
		!strings.Contains(listW.Body.String(), `"gitlab_mr_iid":0`) {
		t.Fatalf("列表响应应含分支标记字段: %s", listW.Body.String())
	}

	// 详情响应含 branch 字段
	body := mustBody(t, engine, viewer, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info.Id.String(), "")
	if !strings.Contains(body, `"branch":"version/1.2.0"`) {
		t.Fatalf("详情响应应含 branch 字段: %s", body)
	}

	// 对照：分支不存在（fake 对未知 ref 404）→ failed 且 error 提及 GitLab
	w = createAnalysisAs(t, engine, tster, project.Id,
		"https://gitlab.test/karl/litmus/-/tree/no-such-branch", "")
	if w.Code != http.StatusCreated {
		t.Fatalf("不存在分支发起状态码 = %d, 期望 201", w.Code)
	}
	info2 := decodeAnalysis(t, w)
	failed := waitForAnalysis(t, db, int64(info2.Id))
	if failed.Status != service.AnalysisStatusFailed || failed.Error == nil ||
		!strings.Contains(*failed.Error, "GitLab") {
		t.Fatalf("不存在分支应 failed 且 error 提及 GitLab: status=%s error=%v", failed.Status, failed.Error)
	}

	// 显式基线分支（base_branch 透传冒烟）：发起带 base_branch → pending 响应含
	// base_branch → done 后 target=基线分支（显式基线不查 default_branch——项目详情
	// 请求数不新增）；对照：MR URL + base_branch → 400（仅分支 URL 生效）
	defBranchCalls := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/42")
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/code/analyses",
		`{"mr_ref":"https://gitlab.test/karl/litmus/-/tree/version/1.2.0","base_branch":"version/1.1.8"}`,
		cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("显式基线发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"base_branch":"version/1.1.8"`) {
		t.Fatalf("发起响应应回显 base_branch: %s", w.Body.String())
	}
	info3 := decodeAnalysis(t, w)
	done3 := waitForAnalysis(t, db, int64(info3.Id))
	if done3.Status != service.AnalysisStatusDone || done3.TargetBranch != "version/1.1.8" {
		t.Fatalf("显式基线应 done 且 target=基线分支: status=%s target=%q error=%v",
			done3.Status, done3.TargetBranch, done3.Error)
	}
	if n := fake.countPathEscaped(http.MethodGet, "/api/v4/projects/42"); n != defBranchCalls {
		t.Fatalf("显式基线不应新增 default_branch 查询（项目详情请求数 %d → %d）", defBranchCalls, n)
	}

	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/code/analyses",
		`{"mr_ref":"https://gitlab.test/karl/litmus/-/merge_requests/51","base_branch":"version/1.1.8"}`,
		cookieHeader(tster))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "仅支持分支 URL") {
		t.Fatalf("MR URL + base_branch 应 400（仅分支 URL 生效）: code=%d body=%s", w.Code, w.Body.String())
	}
}

// TestCodeAnalysisFailures 失败路径：AI 错误注入 → failed + error 落库（详情透出）；
// GitLab 500 → failed；项目未映射 400；AI/GitLab 未配置 400（不建记录）。
func TestCodeAnalysisFailures(t *testing.T) {
	t.Run("AI 生成失败", func(t *testing.T) {
		engine, db, _, _, _, tster, _, _, _, project := codeAnalysisFixture(t,
			[]string{testReviewJSON}, []error{fmt.Errorf("mock 注入的模型故障")})
		w := createAnalysisAs(t, engine, tster, project.Id,
			"https://gitlab.test/karl/litmus/-/merge_requests/51", "")
		if w.Code != http.StatusCreated {
			t.Fatalf("发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
		}
		info := decodeAnalysis(t, w)
		failed := waitForAnalysis(t, db, int64(info.Id))
		if failed.Status != service.AnalysisStatusFailed {
			t.Fatalf("AI 失败应置 failed 而非 %s", failed.Status)
		}
		if failed.Error == nil || !strings.Contains(*failed.Error, "mock 注入的模型故障") {
			t.Fatalf("failed 记录应含错误摘要: %v", failed.Error)
		}
		if len(failed.Findings) != 0 {
			t.Fatalf("失败不应落 findings: %+v", failed.Findings)
		}
		body := mustBody(t, engine, tster, http.MethodGet,
			"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info.Id.String(), "")
		if !strings.Contains(body, "mock 注入的模型故障") {
			t.Fatalf("详情应含失败原因: %s", body)
		}
	})
	t.Run("GitLab 故障", func(t *testing.T) {
		engine, db, fake, _, _, tster, _, _, _, project := codeAnalysisFixture(t, []string{testReviewJSON}, nil)
		fake.setFail(true)
		w := createAnalysisAs(t, engine, tster, project.Id,
			"https://gitlab.test/karl/litmus/-/merge_requests/51", "")
		if w.Code != http.StatusCreated {
			t.Fatalf("发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
		}
		info := decodeAnalysis(t, w)
		failed := waitForAnalysis(t, db, int64(info.Id))
		if failed.Status != service.AnalysisStatusFailed || failed.Error == nil ||
			!strings.Contains(*failed.Error, "GitLab") {
			t.Fatalf("GitLab 故障应置 failed 且 error 提及 GitLab: status=%s error=%v", failed.Status, failed.Error)
		}
	})
	t.Run("项目未映射", func(t *testing.T) {
		engine, db, _, _, _, tster, _, _, _, project := codeAnalysisFixture(t, []string{testReviewJSON}, nil)
		// 解除项目映射后纯 IID 输入应 400
		if err := db.Model(&store.Project{}).
			Where("id = ?", int64(project.Id)).Update("gitlab_project_id", nil).Error; err != nil {
			t.Fatalf("解除映射失败: %v", err)
		}
		if w := createAnalysisAs(t, engine, tster, project.Id, "51", ""); w.Code != http.StatusBadRequest {
			t.Fatalf("未映射项目 IID 发起状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
		}
	})
	t.Run("Provider 未配置", func(t *testing.T) {
		engine, db, _ := newServerCore(t, nil, nil, configSecurity(), nil)
		admin := loginAdmin(t, engine)
		createUserAs(t, engine, admin, "uptst", "未配置测试")
		tster := login(t, engine, "uptst", userPassword)
		project := createProjectAs(t, engine, admin, "未配置分析项目")
		w := createAnalysisAs(t, engine, tster, project.Id, "51", "")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("未配置 Provider 发起状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "AI Provider 未配置") {
			t.Fatalf("未配置提示应明确: %s", w.Body.String())
		}
		var rows int64
		db.Model(&store.CodeAnalysis{}).Count(&rows)
		if rows != 0 {
			t.Fatalf("未配置不应建记录: %d", rows)
		}
	})
	t.Run("GitLab 未配置", func(t *testing.T) {
		// newGenerationServer 的 codeGitlab 恒 nil（AI mock 已配置）：AI 在、GitLab 缺 → 400
		engine, db, _ := newGenerationServer(t, []string{testReviewJSON}, nil, nil)
		admin := loginAdmin(t, engine)
		createUserAs(t, engine, admin, "gntst", "无GitLab测试")
		tster := login(t, engine, "gntst", userPassword)
		project := createProjectAs(t, engine, admin, "无GitLab项目")
		w := createAnalysisAs(t, engine, tster, project.Id, "51", "")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("GitLab 未配置发起状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "GitLab") {
			t.Fatalf("未配置提示应提及 GitLab: %s", w.Body.String())
		}
		var rows int64
		db.Model(&store.CodeAnalysis{}).Count(&rows)
		if rows != 0 {
			t.Fatalf("GitLab 未配置不应建记录: %d", rows)
		}
	})
}

// TestCodeAnalysisReport 报告冒烟：done 报告 200 + text/html + 关键标记（标题/维度/
// 概览统计/findings 按文件分组/P0 徽标）；download 附件头；大 diff 截断标注；非成员 404。
func TestCodeAnalysisReport(t *testing.T) {
	engine, db, fake, _, pm, tster, _, viewer, outsider, project := codeAnalysisFixture(t, []string{testReviewJSON}, nil)

	// 发起（URL + 维度）→ done
	w := createAnalysisAs(t, engine, tster, project.Id,
		"https://gitlab.test/karl/litmus/-/merge_requests/51", `[{"key":"client","value":"android"}]`)
	if w.Code != http.StatusCreated {
		t.Fatalf("发起状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	info := decodeAnalysis(t, w)
	done := waitForAnalysis(t, db, int64(info.Id))
	if done.Status != service.AnalysisStatusDone {
		t.Fatalf("分析应 done: %s %v", done.Status, done.Error)
	}

	// 报告冒烟：200 + text/html + 关键标记
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info.Id.String()+"/report",
		"", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("报告状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("报告 Content-Type 异常: %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != "" {
		t.Fatalf("非下载模式不应有 Content-Disposition: %q", cd)
	}
	htmlBody := w.Body.String()
	for _, want := range []string{
		"AI 代码分析报告", "重构登录服务并修复并发计数", "客户端", "android",
		"概览统计", "问题清单", "并发下计数器自增丢失", "密码明文落日志",
		"internal/service/login.go", "internal/api/auth.go", "P0", "P1", "P3",
		"修复建议", "Litmus AI 代码分析",
	} {
		if !strings.Contains(htmlBody, want) {
			t.Fatalf("报告缺少关键标记 %q:\n%s", want, htmlBody)
		}
	}
	// 按严重级排序：P0（auth.go）所在文件组应在 P1（login.go）之前
	if strings.Index(htmlBody, "internal/api/auth.go") > strings.Index(htmlBody, "internal/service/login.go") {
		t.Fatalf("报告 findings 应按严重级排序（P0 文件组在前）:\n%s", htmlBody)
	}

	// 下载模式：Content-Disposition attachment + 文件名
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info.Id.String()+"/report?download=1",
		"", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("下载报告状态码 = %d, 期望 200", w.Code)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") ||
		!strings.Contains(cd, fmt.Sprintf("code-analysis-%d.html", int64(info.Id))) {
		t.Fatalf("下载头异常: %q", cd)
	}

	// 权限：非成员可读报告（read 全员可见）
	if w := doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info.Id.String()+"/report",
		"", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("非成员报告状态码 = %d, 期望 200", w.Code)
	}

	// pending 状态可渲染（进行中横幅）：重新分析后立刻拉报告
	w = doJSON(t, engine, http.MethodPost,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info.Id.String()+"/reanalyze",
		"", cookieHeader(pm))
	if w.Code != http.StatusCreated {
		t.Fatalf("重新分析状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	info2 := decodeAnalysis(t, w)
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info2.Id.String()+"/report",
		"", cookieHeader(viewer))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "AI 代码分析报告") {
		t.Fatalf("pending/running 状态应可渲染报告（进行中/失败横幅）: %d %s", w.Code, w.Body.String())
	}

	// 大 diff 全量审查（分块模式）：行数不再封顶 → 3500 行小 patch 不截断，
	// 报告无截断警示
	fake.setPatches([]string{strings.Repeat("+padding line\n", 3500)})
	w = createAnalysisAs(t, engine, tster, project.Id,
		"https://gitlab.test/karl/litmus/-/merge_requests/51", "")
	if w.Code != http.StatusCreated {
		t.Fatalf("大 diff 发起状态码 = %d, 期望 201", w.Code)
	}
	info3 := decodeAnalysis(t, w)
	done3 := waitForAnalysis(t, db, int64(info3.Id))
	if done3.Status != service.AnalysisStatusDone {
		t.Fatalf("大 diff 分析应 done: %s %v", done3.Status, done3.Error)
	}
	if done3.Truncated {
		t.Fatalf("行数不封顶，3500 行小 patch 不应置 truncated: %+v", done3)
	}
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info3.Id.String()+"/report",
		"", cookieHeader(viewer))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "超出安全上限被截断") {
		t.Fatalf("全量审查报告不应含截断警示: %d %s", w.Code, w.Body.String())
	}

	// 单文件超 500KB 安全上限：fetch 侧内部截断 → truncated=true → 报告含截断警示
	fake.setPatches([]string{"+" + strings.Repeat("x", 600<<10)})
	w = createAnalysisAs(t, engine, tster, project.Id,
		"https://gitlab.test/karl/litmus/-/merge_requests/51", "")
	if w.Code != http.StatusCreated {
		t.Fatalf("超大文件发起状态码 = %d, 期望 201", w.Code)
	}
	info4 := decodeAnalysis(t, w)
	done4 := waitForAnalysis(t, db, int64(info4.Id))
	if done4.Status != service.AnalysisStatusDone || !done4.Truncated {
		t.Fatalf("单文件超 500KB 应 done 且置 truncated: status=%s truncated=%v error=%v",
			done4.Status, done4.Truncated, done4.Error)
	}
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/code/analyses/"+info4.Id.String()+"/report",
		"", cookieHeader(viewer))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "部分变更内容超出安全上限被截断") {
		t.Fatalf("截断报告应含新截断警示文案: %d %s", w.Code, w.Body.String())
	}
}

// TestAnalysisDims 维度字典 CRUD 全链路：种子（client/version）→ 新增 201/撞 key 409/
// key 非法 400/枚举空或重复 400 → PUT 改 label+options 200/四字段均缺 400/改 key 撞名 409/
// 不存在 404 → DELETE 204/重复 404 → 非 admin 全 403。
func TestAnalysisDims(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)

	// 种子：client/version 两项（openTestDB 里 EnsureAnalysisDims）
	w := doJSON(t, engine, http.MethodGet, "/api/v1/code/dimensions", "", cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("维度列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var dims []CodeDimensionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &dims); err != nil {
		t.Fatalf("解析维度列表失败: %v, 响应 %s", err, w.Body.String())
	}
	if len(dims) != 2 || dims[0].Key != "client" || dims[0].Label != "客户端" || dims[1].Key != "version" {
		t.Fatalf("种子维度异常: %+v", dims)
	}
	if len(dims[0].Options) != 3 || dims[0].Options[0].Value != "android" || dims[0].Options[2].Value != "RD" {
		t.Fatalf("client 枚举异常: %+v", dims[0].Options)
	}

	// 新增：201 / 撞 key 409 / key 非法 400 / 枚举为空 400 / 枚举重复 400
	w = doJSON(t, engine, http.MethodPost, "/api/v1/code/dimensions",
		`{"key":"module","label":"模块","sort":3,"options":[{"value":"登录","sort":1},{"value":"支付","sort":2}]}`,
		cookieHeader(admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("新增维度状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var dim CodeDimensionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &dim); err != nil {
		t.Fatalf("解析新增响应失败: %v", err)
	}
	if dim.Key != "module" || len(dim.Options) != 2 || dim.CreatedBy == nil {
		t.Fatalf("新增维度字段异常: %+v", dim)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/code/dimensions",
		`{"key":"module","label":"重复","options":[{"value":"x"}]}`, cookieHeader(admin)); w.Code != http.StatusConflict {
		t.Fatalf("撞 key 状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/code/dimensions",
		`{"key":"Bad-Key","label":"非法","options":[{"value":"x"}]}`, cookieHeader(admin)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 key 状态码 = %d, 期望 400", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/code/dimensions",
		`{"key":"empty_opts","label":"空枚举","options":[]}`, cookieHeader(admin)); w.Code != http.StatusBadRequest {
		t.Fatalf("空枚举状态码 = %d, 期望 400", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/code/dimensions",
		`{"key":"dup_opts","label":"重复枚举","options":[{"value":"x"},{"value":"x"}]}`, cookieHeader(admin)); w.Code != http.StatusBadRequest {
		t.Fatalf("重复枚举状态码 = %d, 期望 400", w.Code)
	}

	// 修改：label+options 整体替换 200；四字段均缺 400；改 key 撞名 409；不存在 404
	w = doJSON(t, engine, http.MethodPut, "/api/v1/code/dimensions/"+dim.Id.String(),
		`{"label":"功能模块","options":[{"value":"登录"},{"value":"支付"},{"value":"我的"}]}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("修改维度状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var updated CodeDimensionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatalf("解析修改响应失败: %v", err)
	}
	if updated.Label != "功能模块" || len(updated.Options) != 3 {
		t.Fatalf("修改后字段异常: %+v", updated)
	}
	if w := doJSON(t, engine, http.MethodPut, "/api/v1/code/dimensions/"+dim.Id.String(),
		`{}`, cookieHeader(admin)); w.Code != http.StatusBadRequest {
		t.Fatalf("四字段均缺状态码 = %d, 期望 400", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPut, "/api/v1/code/dimensions/"+dim.Id.String(),
		`{"key":"client"}`, cookieHeader(admin)); w.Code != http.StatusConflict {
		t.Fatalf("改 key 撞名状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodPut, "/api/v1/code/dimensions/999",
		`{"label":"x"}`, cookieHeader(admin)); w.Code != http.StatusNotFound {
		t.Fatalf("修改不存在维度状态码 = %d, 期望 404", w.Code)
	}

	// 删除：204；重复删除 404；列表回到种子 2 项
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/code/dimensions/"+dim.Id.String(),
		"", cookieHeader(admin)); w.Code != http.StatusNoContent {
		t.Fatalf("删除维度状态码 = %d, 期望 204", w.Code)
	}
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/code/dimensions/"+dim.Id.String(),
		"", cookieHeader(admin)); w.Code != http.StatusNotFound {
		t.Fatalf("重复删除状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/code/dimensions", "", cookieHeader(admin))
	dims = nil
	if err := json.Unmarshal(w.Body.Bytes(), &dims); err != nil {
		t.Fatalf("解析删除后列表失败: %v", err)
	}
	if len(dims) != 2 {
		t.Fatalf("删除后列表应回到种子 2 项: %+v", dims)
	}

	// admin 门：普通用户（无身份）列表可读（发起页维度下拉数据源），新增/修改/删除 403
	_ = createUserAs(t, engine, admin, "dimuser", "维度普通用户")
	plain := login(t, engine, "dimuser", userPassword)
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/code/dimensions", "", cookieHeader(plain)); w.Code != http.StatusOK {
		t.Fatalf("非 admin GET /code/dimensions 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPost, "/api/v1/code/dimensions", `{"key":"x1","label":"x","options":[{"value":"x"}]}`},
		{http.MethodPut, "/api/v1/code/dimensions/1", `{"label":"x"}`},
		{http.MethodDelete, "/api/v1/code/dimensions/1", ""},
	} {
		if w := doJSON(t, engine, tc.method, tc.path, tc.body, cookieHeader(plain)); w.Code != http.StatusForbidden {
			t.Fatalf("非 admin %s %s 状态码 = %d, 期望 403, 响应 %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
