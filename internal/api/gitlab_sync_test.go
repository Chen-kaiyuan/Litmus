package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M4-3 接口级测试（验收核心）：httptest 假 GitLab 全覆盖出向（建缺陷→issue、状态链→
// close/reopen 与中间态补记、评论→note、草稿转正式→issue）、入向 webhook（issue created 建缺陷、
// note 回流、close/reopen 状态迁移、错误 secret 401）、幂等（iid/note_id/[litmus-sync] 前缀）、
// 后写优先冲突（更晚事件覆盖、更早事件跳过）、降级（未配置不出向+webhook 401）与
// 出向失败不阻断业务。绝不真实调外部 GitLab（假服务即 BaseURL）。

// 假 GitLab 的固定项目 ID 与凭据（与 fakeGitlab/fixture 一一对应）。
const (
	fakeGitlabProjectID = 42
	fakeGitlabToken     = "glpat-test-token"
	fakeWebhookSecret   = "whsec-test"
)

// glRequest 假 GitLab 记录的一次请求（body 为原始 JSON 文本，断言时再解析）。
type glRequest struct {
	Method string
	Path   string
	Auth   string
	Body   string
}

// fakeGitlab 假 GitLab 服务：实现 M4-3 出向用到的三个接口（建 issue/改状态/发 note），
// 全量记录请求供断言；fail=true 时全部返回 500（出向失败降级用）。
type fakeGitlab struct {
	server   *httptest.Server
	mu       sync.Mutex
	reqs     []glRequest
	fail     bool
	nextIID  int64
	nextNote int64
}

// newFakeGitlab 启动假 GitLab（用例结束自动关闭）。M6 多项目：按路径中的项目 ID 通用服务
// /api/v4/projects/{id}/issues（建）与 /issues/{iid}（改状态）/notes（评论），任意项目 ID 均受理。
func newFakeGitlab(t *testing.T) *fakeGitlab {
	t.Helper()
	f := &fakeGitlab{nextIID: 100, nextNote: 500}
	respond := func(w http.ResponseWriter, respondFn func()) {
		if f.failing() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		respondFn()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		respond(w, func() {
			// 路径形态：/api/v4/projects/{id}/issues、.../issues/{iid}（PUT 改状态）、
			// .../issues/{iid}/notes（POST 评论）
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v4/projects/"), "/")
			if len(parts) < 2 || parts[1] != "issues" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if len(parts) == 2 { // POST .../issues（建 issue）
				w.WriteHeader(http.StatusCreated)
				fmt.Fprintf(w, `{"iid": %d}`, f.allocIID())
				return
			}
			if len(parts) == 3 && r.Method == http.MethodPut { // PUT .../issues/{iid}
				w.WriteHeader(http.StatusOK)
				fmt.Fprintf(w, `{"iid": %s, "state": "updated"}`, parts[2])
				return
			}
			w.WriteHeader(http.StatusCreated) // POST .../issues/{iid}/notes
			fmt.Fprintf(w, `{"id": %d}`, f.allocNote())
		})
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

// record 记录请求（含故障注入标志快照，由 respond 消费）。
func (f *fakeGitlab) record(r *http.Request) {
	var body string
	if r.Body != nil {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		body = string(b)
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, glRequest{
		Method: r.Method, Path: r.URL.Path,
		Auth: r.Header.Get("Authorization"), Body: body,
	})
	f.mu.Unlock()
}

func (f *fakeGitlab) failing() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fail
}

func (f *fakeGitlab) allocIID() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextIID++
	return f.nextIID
}

func (f *fakeGitlab) allocNote() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextNote++
	return f.nextNote
}

// requests 返回请求记录快照。
func (f *fakeGitlab) requests() []glRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]glRequest, len(f.reqs))
	copy(out, f.reqs)
	return out
}

// countBy 统计满足条件的请求数（method+路径后缀匹配）。
func (f *fakeGitlab) countBy(method, pathSuffix string) int {
	n := 0
	for _, r := range f.requests() {
		if r.Method == method && strings.HasSuffix(r.Path, pathSuffix) {
			n++
		}
	}
	return n
}

// findFirst 返回首个满足条件的请求（不存在返回零值与 false）。
func (f *fakeGitlab) findFirst(method, pathSuffix string) (glRequest, bool) {
	for _, r := range f.requests() {
		if r.Method == method && strings.HasSuffix(r.Path, pathSuffix) {
			return r, true
		}
	}
	return glRequest{}, false
}

// findLast 返回最后一个满足条件的请求（不存在返回零值与 false）。
func (f *fakeGitlab) findLast(method, pathSuffix string) (glRequest, bool) {
	reqs := f.requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].Method == method && strings.HasSuffix(reqs[i].Path, pathSuffix) {
			return reqs[i], true
		}
	}
	return glRequest{}, false
}

// countPath 按方法+完整路径精确统计请求数（多项目场景区分各仓库）。
func (f *fakeGitlab) countPath(method, path string) int {
	n := 0
	for _, r := range f.requests() {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

// bodyMap 解析请求 body 为 map（断言用；解析失败时 t.Fatal）。
func bodyMap(t *testing.T, r glRequest) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(r.Body), &m); err != nil {
		t.Fatalf("解析假 GitLab 请求 body 失败: %v, 原文 %s", err, r.Body)
	}
	return m
}

// gitlabSyncFixture GitLab 同步测试装配：同一 db 上两台 engine——第一台（无同步）建用户/项目，
// 第二台注入指向假 GitLab 的同步服务跑测试主体（会话 cookie 跨 engine 通用，均查同一 db）。
func gitlabSyncFixture(t *testing.T) (engine *gin.Engine, db *gorm.DB, fake *fakeGitlab, pm, tster *http.Cookie, project ProjectInfo) {
	t.Helper()
	db = openTestDB(t)
	engine0, _, _ := assembleTestServer(t, db, nil, nil, config.SecurityConfig{}, nil, nil, service.NewNotifyService(db, nil), nil)

	admin := loginAdmin(t, engine0)
	createUserAs(t, engine0, admin, "pm", "项目经理")
	createUserAs(t, engine0, admin, "tst", "测试工程师")
	pm = login(t, engine0, "pm", userPassword)
	tster = login(t, engine0, "tst", userPassword)
	project = createProjectAs(t, engine0, admin, "GitLab 同步项目")

	fake = newFakeGitlab(t)
	// 多项目映射（M6）：出向客户端走 Holder（base_url+token 构造，不绑定项目），
	// litmus 项目行写入 gitlab_project_id=42 建立映射
	if err := db.Model(&store.Project{}).Where("id = ?", int64(project.Id)).
		Update("gitlab_project_id", int64(fakeGitlabProjectID)).Error; err != nil {
		t.Fatalf("写入项目 GitLab 映射失败: %v", err)
	}
	syncSvc := service.NewGitlabSyncService(db,
		service.NewHolder(gitlab.NewClient(fake.server.URL, fakeGitlabToken)), fakeWebhookSecret)
	engine, db, _ = assembleTestServer(t, db, nil, nil, config.SecurityConfig{}, nil, syncSvc, service.NewNotifyService(db, nil), nil)
	return engine, db, fake, pm, tster, project
}

// postWebhook 向 webhook 端点投递事件（X-Gitlab-Token 头）返回原始响应。
func postWebhook(t *testing.T, engine *gin.Engine, token, payload string) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, engine, http.MethodPost, "/api/v1/webhooks/gitlab", payload,
		map[string]string{"X-Gitlab-Token": token})
}

// issueEventJSON 构造 issue 事件载荷（action 顶层与 object_attributes.action 同置）。
func issueEventJSON(action string, iid int64, title, description, updatedAt string) string {
	return fmt.Sprintf(`{"object_kind":"issue","action":%q,"project":{"id":42},`+
		`"object_attributes":{"iid":%d,"title":%q,"description":%q,"state":"opened","action":%q,"updated_at":%q},`+
		`"user":{"name":"外部用户","username":"ext"}}`, action, iid, title, description, action, updatedAt)
}

// noteEventJSON 构造 issue note 事件载荷。
func noteEventJSON(iid, noteID int64, body string) string {
	return fmt.Sprintf(`{"object_kind":"note","project":{"id":42},`+
		`"issue":{"iid":%d,"title":"外部缺陷"},`+
		`"object_attributes":{"id":%d,"note":%q,"noteable_type":"Issue"},`+
		`"user":{"name":"外部用户","username":"ext"}}`, iid, noteID, body)
}

// findDefectByIID 按回填的 gitlab_issue_iid 查缺陷（入向断言用）。
func findDefectByIID(t *testing.T, db *gorm.DB, iid int64) (store.Defect, bool) {
	t.Helper()
	var d store.Defect
	err := db.Where("gitlab_issue_iid = ?", iid).First(&d).Error
	if err != nil {
		return d, false
	}
	return d, true
}

// TestGitlabOutboundSync 出向全链路：建缺陷（含草稿转正式）→ issue 请求断言（token/labels/
// description 标记）→ iid 回填；状态链 open→confirmed→resolved→verified→closed → 同侧仅补记
// note、异侧发 state_event；平台评论 → note（[litmus-sync] 前缀）；审计留痕。
func TestGitlabOutboundSync(t *testing.T) {
	engine, db, fake, pm, tster, project := gitlabSyncFixture(t)

	// 建缺陷 → issue 创建请求断言 + iid 回填（响应与库行均可见）
	d := createDefectAs(t, engine, tster, project.Id, "登录页验证码不刷新")
	if d.GitlabIssueIid == nil || *d.GitlabIssueIid != 101 {
		t.Fatalf("创建后应回填 gitlab_issue_iid=101: %v", d.GitlabIssueIid)
	}
	req, ok := fake.findFirst(http.MethodPost, "/issues")
	if !ok {
		t.Fatalf("未收到建 issue 请求（请求数 %d）", len(fake.requests()))
	}
	if req.Auth != "Bearer "+fakeGitlabToken {
		t.Fatalf("建 issue 请求 Authorization = %q, 期望 Bearer %s", req.Auth, fakeGitlabToken)
	}
	body := bodyMap(t, req)
	if body["title"] != "登录页验证码不刷新" {
		t.Fatalf("issue title = %v", body["title"])
	}
	labels, _ := body["labels"].([]any)
	if len(labels) != 3 || labels[0] != "S1" || labels[1] != "P1" || labels[2] != "Android" {
		t.Fatalf("issue labels = %v, 期望 [S1 P1 Android]（severity/priority/影响端）", labels)
	}
	desc, _ := body["description"].(string)
	if !strings.Contains(desc, "复现：打开登录页") || !strings.Contains(desc, "litmus-sync:defect-") {
		t.Fatalf("issue description 缺少正文或 litmus-sync 标记: %q", desc)
	}

	defectID := store.ID(d.Id)
	// 状态链：open→confirmed（同侧）→ resolved（同侧）→ verified（异侧 close）→ closed（同侧）
	for i, status := range []string{"confirmed", "resolved", "verified", "closed"} {
		if w := patchDefectRaw(t, engine, tster, defectID, fmt.Sprintf(`{"status":"%s"}`, status)); w.Code != http.StatusOK {
			t.Fatalf("状态迁移至 %s 状态码 = %d, 响应 %s", status, w.Code, w.Body.String())
		}
		_ = i
	}
	// state_event 仅在异侧迁移（resolved→verified）时发送，且为 close
	puts := fake.countBy(http.MethodPut, "/issues/101")
	if puts != 1 {
		t.Fatalf("PUT state_event 请求数 = %d, 期望 1（仅异侧迁移 resolved→verified）", puts)
	}
	if putReq, ok := fake.findFirst(http.MethodPut, "/issues/101"); ok {
		if m := bodyMap(t, putReq); m["state_event"] != "close" {
			t.Fatalf("state_event = %v, 期望 close", m["state_event"])
		}
	}
	// 每次状态变化均补一条 note（4 次状态变化）
	if notes := fake.countBy(http.MethodPost, "/issues/101/notes"); notes != 4 {
		t.Fatalf("状态补记 note 数 = %d, 期望 4（每次状态变化补记）", notes)
	}

	// 平台评论 → note（[litmus-sync] 前缀 + 作者 + 内容）
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		`{"content":"已定位到验证码接口"}`, cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("发评论状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	if noteReq, ok := fake.findLast(http.MethodPost, "/issues/101/notes"); !ok {
		t.Fatal("未收到评论 note 请求")
	} else if m := bodyMap(t, noteReq); !strings.HasPrefix(m["body"].(string), "[litmus-sync]") ||
		!strings.Contains(m["body"].(string), "已定位到验证码接口") {
		t.Fatalf("评论 note body 异常: %v", m["body"])
	}

	// 草稿转正式 → 同步建 issue（第二条建 issue 请求 + iid 回填）
	draft, _ := createDraftFromFailedItem(t, engine, pm, project, "草稿模块", "购物车结算失败")
	cw := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+draft.Id.String()+"/convert",
		"", cookieHeader(pm))
	if cw.Code != http.StatusCreated {
		t.Fatalf("草稿转正式状态码 = %d, 响应 %s", cw.Code, cw.Body.String())
	}
	var converted DefectDetail
	if err := json.Unmarshal(cw.Body.Bytes(), &converted); err != nil {
		t.Fatalf("解析转正式响应失败: %v", err)
	}
	if converted.GitlabIssueIid == nil || *converted.GitlabIssueIid != 102 {
		t.Fatalf("转正式后应回填 gitlab_issue_iid=102: %v", converted.GitlabIssueIid)
	}
	if issues := fake.countBy(http.MethodPost, "/issues"); issues != 2 {
		t.Fatalf("建 issue 请求数 = %d, 期望 2（直接创建 + 草稿转正式）", issues)
	}

	// 审计：出向动作留痕（issue.create 成功 200；state.update 成功）
	for _, action := range []string{"gitlab.sync.issue.create", "gitlab.sync.state.update", "gitlab.sync.note.create"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
}

// TestGitlabOutboundFailureNotBlocking 出向失败（假 GitLab 500）：建缺陷仍 201、iid 不回填，
// 失败审计落库（status_code=500）。
func TestGitlabOutboundFailureNotBlocking(t *testing.T) {
	engine, db, fake, _, tster, project := gitlabSyncFixture(t)
	fake.mu.Lock()
	fake.fail = true
	fake.mu.Unlock()

	d := createDefectAs(t, engine, tster, project.Id, "支付超时")
	if d.GitlabIssueIid != nil {
		t.Fatalf("出向失败时不应回填 iid: %v", d.GitlabIssueIid)
	}
	// 业务照常：状态迁移与评论不因 GitLab 5xx 失败
	defectID := store.ID(d.Id)
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"confirmed"}`); w.Code != http.StatusOK {
		t.Fatalf("出向失败下状态迁移状态码 = %d, 期望 200", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		`{"content":"失败下评论"}`, cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("出向失败下发评论状态码 = %d, 期望 201", w.Code)
	}
	var n int64
	db.Model(&store.AuditLog{}).
		Where("action = ? AND status_code = ?", "gitlab.sync.issue.create", http.StatusInternalServerError).
		Count(&n)
	if n != 1 {
		t.Fatalf("出向建 issue 失败审计 = %d, 期望 1（status_code 500）", n)
	}
}

// TestGitlabInboundWebhook 入向：secret 校验（错误/缺失 401）；issue created 建本地缺陷
//（title/description/tags 标记/iid 回填）；note 回流（source=gitlab）；重复 note_id 幂等；
// [litmus-sync] 前缀 note 不回流；close/reopen 状态迁移；非映射项目事件忽略。
func TestGitlabInboundWebhook(t *testing.T) {
	engine, db, _, _, _, project := gitlabSyncFixture(t)
	// 事件时间相对 now 动态生成（后写优先要求事件时间不早于本地 updated_at，硬编码会在次日过期）
	ts := func(offset time.Duration) string { return time.Now().Add(offset).UTC().Format(time.RFC3339) }

	// secret 校验：错误 token 401；未配置场景（GitlabSync nil）见 TestGitlabDegraded
	if w := postWebhook(t, engine, "wrong-secret", `{"object_kind":"issue"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("错误 secret 状态码 = %d, 期望 401", w.Code)
	}

	// issue created（外部创建）→ 本地建缺陷 + 回填 iid
	payload := issueEventJSON("open", 201, "外部提交的缺陷", "外部描述：登录失败", ts(time.Minute))
	if w := postWebhook(t, engine, fakeWebhookSecret, payload); w.Code != http.StatusOK {
		t.Fatalf("issue created 事件状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	d, ok := findDefectByIID(t, db, 201)
	if !ok {
		t.Fatal("issue created 未建本地缺陷")
	}
	var projRow store.Project
	if err := db.First(&projRow, int64(project.Id)).Error; err != nil {
		t.Fatalf("查项目行失败: %v", err)
	}
	if d.Title != "外部提交的缺陷" || d.Description != "外部描述：登录失败" ||
		d.Status != "open" || d.Severity != "S2" || d.Priority != "P2" ||
		len(d.Tags) != 1 || d.Tags[0] != "gitlab" || d.CreatedBy != projRow.CreatedBy {
		t.Fatalf("入向建缺陷字段异常（created_by 应为项目创建者）: %+v", d)
	}

	// 幂等：同 iid 重复投递 → 不再建
	if w := postWebhook(t, engine, fakeWebhookSecret, payload); w.Code != http.StatusOK {
		t.Fatalf("重复 issue created 状态码 = %d, 期望 200（幂等）", w.Code)
	}
	var count int64
	db.Model(&store.Defect{}).Where("gitlab_issue_iid = ?", 201).Count(&count)
	if count != 1 {
		t.Fatalf("重复 issue created 后缺陷数 = %d, 期望 1（幂等）", count)
	}

	// 自回流：description 带 litmus-sync 标记（平台出向建的 issue 事件）→ 不建
	self := issueEventJSON("open", 202, "自回流", "正文 <!-- litmus-sync:defect-9 -->", ts(2*time.Minute))
	if w := postWebhook(t, engine, fakeWebhookSecret, self); w.Code != http.StatusOK {
		t.Fatalf("自回流事件状态码 = %d, 期望 200", w.Code)
	}
	if _, ok := findDefectByIID(t, db, 202); ok {
		t.Fatal("自回流 issue created 不应建缺陷")
	}

	// 非映射项目事件 → 忽略 200 不建
	other := strings.Replace(issueEventJSON("open", 203, "别的项目", "描述", ts(3*time.Minute)),
		`"project":{"id":42}`, `"project":{"id":99}`, 1)
	if w := postWebhook(t, engine, fakeWebhookSecret, other); w.Code != http.StatusOK {
		t.Fatalf("非映射项目事件状态码 = %d, 期望 200", w.Code)
	}
	if _, ok := findDefectByIID(t, db, 203); ok {
		t.Fatal("非映射项目事件不应建缺陷")
	}

	// note 事件 → 回流评论（source=gitlab，gitlab_note_id 幂等键落值）
	if w := postWebhook(t, engine, fakeWebhookSecret, noteEventJSON(201, 9001, "开发确认可复现")); w.Code != http.StatusOK {
		t.Fatalf("note 事件状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	var comments []store.DefectComment
	db.Where("defect_id = ?", d.ID).Find(&comments)
	if len(comments) != 1 || comments[0].Source != "gitlab" || comments[0].Content != "开发确认可复现" ||
		comments[0].GitlabNoteID == nil || *comments[0].GitlabNoteID != 9001 || comments[0].AuthorID != nil {
		t.Fatalf("回流评论字段异常: %+v", comments)
	}

	// 幂等：同 note_id 重复投递 → 评论不重复
	if w := postWebhook(t, engine, fakeWebhookSecret, noteEventJSON(201, 9001, "开发确认可复现")); w.Code != http.StatusOK {
		t.Fatalf("重复 note 事件状态码 = %d, 期望 200（幂等）", w.Code)
	}
	db.Where("defect_id = ?", d.ID).Find(&comments)
	if len(comments) != 1 {
		t.Fatalf("重复 note 后评论数 = %d, 期望 1（幂等）", len(comments))
	}

	// 自回流 note（[litmus-sync] 前缀）→ 不回流
	if w := postWebhook(t, engine, fakeWebhookSecret,
		noteEventJSON(201, 9002, "[litmus-sync] 平台评论（tst）：同步内容")); w.Code != http.StatusOK {
		t.Fatalf("自回流 note 状态码 = %d, 期望 200", w.Code)
	}
	db.Where("defect_id = ?", d.ID).Find(&comments)
	if len(comments) != 1 {
		t.Fatalf("自回流 note 不应产生新评论（当前 %d 条）", len(comments))
	}

	// close 事件 → 本地状态迁移 closed
	if w := postWebhook(t, engine, fakeWebhookSecret,
		issueEventJSON("close", 201, "外部提交的缺陷", "外部描述：登录失败", ts(time.Hour))); w.Code != http.StatusOK {
		t.Fatalf("close 事件状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	if d, _ = findDefectByIID(t, db, 201); d.Status != "closed" {
		t.Fatalf("close 事件后状态 = %s, 期望 closed", d.Status)
	}

	// reopen 事件（更晚）→ 状态 confirmed
	if w := postWebhook(t, engine, fakeWebhookSecret,
		issueEventJSON("reopen", 201, "外部提交的缺陷", "外部描述：登录失败", ts(2*time.Hour))); w.Code != http.StatusOK {
		t.Fatalf("reopen 事件状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	if d, _ = findDefectByIID(t, db, 201); d.Status != "confirmed" {
		t.Fatalf("reopen 事件后状态 = %s, 期望 confirmed", d.Status)
	}

	// 未知事件类型 → 200 不处理
	if w := postWebhook(t, engine, fakeWebhookSecret, `{"object_kind":"push"}`); w.Code != http.StatusOK {
		t.Fatalf("未知事件状态码 = %d, 期望 200", w.Code)
	}

	// 审计：入向动作留痕
	for _, action := range []string{"gitlab.sync.defect.create", "gitlab.sync.comment.create", "gitlab.sync.state.apply"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
}

// TestGitlabLastWriteWins 后写优先：本地 closed 后收到更晚的 reopen 事件 → 覆盖为 confirmed
//（+审计 apply）；收到更早的事件 → 保持本地状态（+审计 skip）。
func TestGitlabLastWriteWins(t *testing.T) {
	engine, db, fake, _, tster, project := gitlabSyncFixture(t)

	// 建缺陷（出向，iid=101）并走合法链至 closed（本地最近更新）
	d := createDefectAs(t, engine, tster, project.Id, "冲突缺陷")
	defectID := store.ID(d.Id)
	for _, status := range []string{"confirmed", "resolved", "verified", "closed"} {
		if w := patchDefectRaw(t, engine, tster, defectID, fmt.Sprintf(`{"status":"%s"}`, status)); w.Code != http.StatusOK {
			t.Fatalf("状态迁移至 %s 失败: %s", status, w.Body.String())
		}
	}
	_ = fake

	// 更晚的 reopen 事件（未来 1h）→ 后写优先覆盖 confirmed + 审计 apply
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if w := postWebhook(t, engine, fakeWebhookSecret,
		issueEventJSON("reopen", 101, "冲突缺陷", "描述", future)); w.Code != http.StatusOK {
		t.Fatalf("更晚 reopen 事件状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	if cur, ok := findDefectByIID(t, db, 101); !ok || cur.Status != "confirmed" {
		t.Fatalf("更晚 reopen 后状态 = %s, 期望 confirmed（后写优先覆盖）", cur.Status)
	}
	var n int64
	db.Model(&store.AuditLog{}).Where("action = ?", "gitlab.sync.state.apply").Count(&n)
	if n == 0 {
		t.Fatal("后写优先覆盖应落 gitlab.sync.state.apply 审计")
	}

	// 更早的 close 事件（过去 24h）→ 本地新者胜，保持 confirmed + 审计 skip
	past := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	if w := postWebhook(t, engine, fakeWebhookSecret,
		issueEventJSON("close", 101, "冲突缺陷", "描述", past)); w.Code != http.StatusOK {
		t.Fatalf("更早 close 事件状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	if cur, _ := findDefectByIID(t, db, 101); cur.Status != "confirmed" {
		t.Fatalf("更早 close 后状态 = %s, 期望 confirmed（本地新者胜）", cur.Status)
	}
	db.Model(&store.AuditLog{}).Where("action = ?", "gitlab.sync.state.skip").Count(&n)
	if n == 0 {
		t.Fatal("后写优先落败应落 gitlab.sync.state.skip 审计")
	}
}

// TestGitlabDegraded 未配置（GitlabSync nil）：建缺陷不出向（响应无 iid）、状态/评论正常，
// webhook 一律 401。
func TestGitlabDegraded(t *testing.T) {
	engine, _, _, tster, _, _, _, project := plansFixture(t)

	d := createDefectAs(t, engine, tster, project.Id, "降级下的缺陷")
	if d.GitlabIssueIid != nil {
		t.Fatalf("未配置时不应有 iid: %v", d.GitlabIssueIid)
	}
	defectID := store.ID(d.Id)
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"confirmed"}`); w.Code != http.StatusOK {
		t.Fatalf("未配置时状态迁移状态码 = %d, 期望 200", w.Code)
	}
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+defectID.String()+"/comments",
		`{"content":"降级下评论"}`, cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("未配置时评论状态码 = %d, 期望 201", w.Code)
	}
	// webhook 未配置 secret → 401（带不带 token 均拒）
	for _, token := range []string{"", "any-token"} {
		if w := postWebhook(t, engine, token, `{"object_kind":"issue"}`); w.Code != http.StatusUnauthorized {
			t.Fatalf("未配置 webhook（token=%q）状态码 = %d, 期望 401", token, w.Code)
		}
	}
}

// TestGitlabSyncConfigIncomplete 已随 M6 多项目映射改造移除：出向/入向独立启停
//（settings 配 base_url+api_token 即出向可用、config 配 webhook_secret 即入向可用），
// 旧「五项全配否则 fail-fast」语义不再成立；组内完整性校验迁移到 PATCH /integrations
//（见 settings_test.go 的 TestUpdateIntegrationsGroupIncomplete）。

// gitlabMultiFixture 多项目映射测试装配：admin 建 A（映射 42）/B（映射 43）/C（未映射）
// 三项目；同步服务指向假 GitLab（多项目通用路径）。
func gitlabMultiFixture(t *testing.T) (engine *gin.Engine, db *gorm.DB, fake *fakeGitlab, pm, tster *http.Cookie, projA, projB, projC ProjectInfo) {
	t.Helper()
	db = openTestDB(t)
	engine0, _, _ := assembleTestServer(t, db, nil, nil, config.SecurityConfig{}, nil, nil, service.NewNotifyService(db, nil), nil)
	admin := loginAdmin(t, engine0)
	createUserAs(t, engine0, admin, "mpm", "多项目经理")
	createUserAs(t, engine0, admin, "mtst", "多项目测试")
	pm = login(t, engine0, "mpm", userPassword)
	tster = login(t, engine0, "mtst", userPassword)
	projA = createProjectAs(t, engine0, admin, "多项目A")
	projB = createProjectAs(t, engine0, admin, "多项目B")
	projC = createProjectAs(t, engine0, admin, "未映射项目")

	// 项目级映射：A→42、B→43、C 不映射
	for pid, gid := range map[store.ID]int64{projA.Id: 42, projB.Id: 43} {
		if err := db.Model(&store.Project{}).Where("id = ?", int64(pid)).
			Update("gitlab_project_id", gid).Error; err != nil {
			t.Fatalf("写入项目 %s 映射失败: %v", pid, err)
		}
	}

	fake = newFakeGitlab(t)
	syncSvc := service.NewGitlabSyncService(db,
		service.NewHolder(gitlab.NewClient(fake.server.URL, fakeGitlabToken)), fakeWebhookSecret)
	engine, _, _ = assembleTestServer(t, db, nil, nil, config.SecurityConfig{}, nil, syncSvc, service.NewNotifyService(db, nil), nil)
	return engine, db, fake, pm, tster, projA, projB, projC
}

// TestGitlabMultiProjectSync 多项目映射（M6）：出向按缺陷项目取映射——A→42、B→43 各自
// 打到对应仓库，未映射项目跳过；入向按事件 project.id 反查——43 的 issue 建到 B、99 忽略。
func TestGitlabMultiProjectSync(t *testing.T) {
	engine, db, fake, _, tster, projA, projB, projC := gitlabMultiFixture(t)

	// 出向：三个项目各建缺陷
	dA := createDefectAs(t, engine, tster, projA.Id, "A 项目缺陷")
	dB := createDefectAs(t, engine, tster, projB.Id, "B 项目缺陷")
	dC := createDefectAs(t, engine, tster, projC.Id, "C 未映射缺陷")
	if n := fake.countPath(http.MethodPost, "/api/v4/projects/42/issues"); n != 1 {
		t.Fatalf("A 项目建 issue 请求数 = %d, 期望 1（打到 42 仓库）", n)
	}
	if n := fake.countPath(http.MethodPost, "/api/v4/projects/43/issues"); n != 1 {
		t.Fatalf("B 项目建 issue 请求数 = %d, 期望 1（打到 43 仓库）", n)
	}
	if dA.GitlabIssueIid == nil || dB.GitlabIssueIid == nil {
		t.Fatalf("映射项目缺陷应回填 iid: A=%v B=%v", dA.GitlabIssueIid, dB.GitlabIssueIid)
	}
	if dC.GitlabIssueIid != nil {
		t.Fatalf("未映射项目不应出向: %v", dC.GitlabIssueIid)
	}

	// 出向评论/状态同样按映射路由：A 缺陷评论 → 42 仓库 note
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/defects/"+store.ID(dA.Id).String()+"/comments",
		`{"content":"A 项目评论"}`, cookieHeader(tster)); w.Code != http.StatusCreated {
		t.Fatalf("A 项目评论状态码 = %d, 期望 201", w.Code)
	}
	if n := fake.countPath(http.MethodPost,
		fmt.Sprintf("/api/v4/projects/42/issues/%d/notes", *dA.GitlabIssueIid)); n != 1 {
		t.Fatalf("A 项目评论 note 请求数 = %d, 期望 1（打到 42 仓库）", n)
	}

	// 入向：project.id=43 的 issue open → 建到 B 项目；project.id=99 → 忽略
	ts := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	evB := strings.Replace(issueEventJSON("open", 301, "B 仓库外部缺陷", "B 描述", ts),
		`"project":{"id":42}`, `"project":{"id":43}`, 1)
	if w := postWebhook(t, engine, fakeWebhookSecret, evB); w.Code != http.StatusOK {
		t.Fatalf("B 仓库 issue 事件状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	var d store.Defect
	if err := db.Where("gitlab_issue_iid = ? AND project_id = ?", 301, int64(projB.Id)).First(&d).Error; err != nil {
		t.Fatalf("入向应建到 B 项目（project_id=%s）: %v", projB.Id, err)
	}
	if d.Title != "B 仓库外部缺陷" {
		t.Fatalf("入向缺陷标题异常: %q", d.Title)
	}

	// 未映射仓库（99）事件 → 忽略 200，不建
	ev99 := strings.Replace(issueEventJSON("open", 302, "未映射仓库", "描述", ts),
		`"project":{"id":42}`, `"project":{"id":99}`, 1)
	if w := postWebhook(t, engine, fakeWebhookSecret, ev99); w.Code != http.StatusOK {
		t.Fatalf("未映射仓库事件状态码 = %d, 期望 200（忽略）", w.Code)
	}
	var count int64
	db.Model(&store.Defect{}).Where("gitlab_issue_iid = ?", 302).Count(&count)
	if count != 0 {
		t.Fatalf("未映射仓库事件不应建缺陷: %d", count)
	}

	// 入向 note：43 仓库的 note 回流到 B 项目缺陷（iid 301）
	evNote := strings.Replace(noteEventJSON(301, 9101, "B 仓库评论"),
		`"project":{"id":42}`, `"project":{"id":43}`, 1)
	if w := postWebhook(t, engine, fakeWebhookSecret, evNote); w.Code != http.StatusOK {
		t.Fatalf("B 仓库 note 事件状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	var comments []store.DefectComment
	db.Where("defect_id = ?", d.ID).Find(&comments)
	if len(comments) != 1 || comments[0].Content != "B 仓库评论" {
		t.Fatalf("B 仓库 note 应回流到 B 项目缺陷: %+v", comments)
	}
}

// TestGitlabProjectMappingAPI 项目级映射走 PATCH projects（三态）：设置/清空/缺省不动，
// ProjectInfo 透出 gitlab_project_id；非法值 400。
func TestGitlabProjectMappingAPI(t *testing.T) {
	engine, db, _, pm, _, projA, _, _ := gitlabMultiFixture(t)

	// 当前值透出：A 已映射 42
	w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+projA.Id.String(), "", cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("项目详情状态码 = %d, 期望 200", w.Code)
	}
	var p ProjectInfo
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("解析项目详情失败: %v", err)
	}
	if p.GitlabProjectId == nil || *p.GitlabProjectId != 42 {
		t.Fatalf("项目详情 gitlab_project_id = %v, 期望 42", p.GitlabProjectId)
	}

	// 设置新映射 77（项目管理 = 全局 admin 专属）
	admin := loginAdmin(t, engine)
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+projA.Id.String(),
		`{"gitlab_project_id":77}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("设置映射状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	var row store.Project
	db.First(&row, int64(projA.Id))
	if row.GitlabProjectID == nil || *row.GitlabProjectID != 77 {
		t.Fatalf("设置后库行映射 = %v, 期望 77", row.GitlabProjectID)
	}

	// 缺省不动（仅改 name，不传 gitlab_project_id）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+projA.Id.String(),
		`{"name":"多项目A改"}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("改名字状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	db.First(&row, int64(projA.Id))
	if row.GitlabProjectID == nil || *row.GitlabProjectID != 77 {
		t.Fatalf("缺省字段不应动映射: %v", row.GitlabProjectID)
	}

	// null 清空（解除映射）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+projA.Id.String(),
		`{"gitlab_project_id":null}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("清空映射状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	db.First(&row, int64(projA.Id))
	if row.GitlabProjectID != nil {
		t.Fatalf("null 清空后映射应为 NULL: %v", row.GitlabProjectID)
	}

	// 非法值（0/负数）→ 400
	for _, body := range []string{`{"gitlab_project_id":0}`, `{"gitlab_project_id":-5}`} {
		if w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+projA.Id.String(),
			body, cookieHeader(admin)); w.Code != http.StatusBadRequest {
			t.Fatalf("非法映射 %s 状态码 = %d, 期望 400", body, w.Code)
		}
	}
}
