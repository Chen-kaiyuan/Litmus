package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/feishu"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M5-3 接口级测试（验收核心）：httptest 假飞书全覆盖通知触发点（建缺陷/草稿转正式→
// 【缺陷新建】、状态变更→旧态→新态、指派变更→指派给 XXX、计划 completed→汇总数字）、
// 降级（全局无凭据/项目无 chat_id → 业务 201 + 假飞书零请求）、发送失败（假飞书 500 →
// 业务不受影响 + 失败审计）、PATCH projects 配 chat_id（manager 200 / tester 403 /
// 非法格式 400 / null 清空）。绝不真实调外部飞书（假服务即 BaseURL）。

// 假飞书的固定凭据与通知目标群（与 fakeFeishu/fixture 一一对应）。
const (
	feishuNotifyAppID    = "cli_notify_app"
	feishuNotifyAppKey   = "notify-secret-key"
	feishuNotifyToken    = "t-gc-notify-token"
	feishuNotifyChatID   = "oc_notify_target"
	feishuNotifyPassword = "pass-123456"
)

// feishuMsgRecord 假飞书记录的一次 im/v1/messages 请求（Content 为字符串化 JSON，断言时再解析）。
type feishuMsgRecord struct {
	ReceiveID string
	MsgType   string
	Content   string
}

// fakeFeishu 假飞书开放平台：tenant_access_token + im/v1/messages 两接口，
// 全量记录消息请求供断言；fail=true 时发消息接口返回 500（发送失败降级用）。
type fakeFeishu struct {
	server     *httptest.Server
	mu         sync.Mutex
	msgs       []feishuMsgRecord
	fail       bool
	tokenCalls int32
}

// newFakeFeishu 启动假飞书（用例结束自动关闭）。
func newFakeFeishu(t *testing.T) *fakeFeishu {
	t.Helper()
	f := &fakeFeishu{}
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&f.tokenCalls, 1)
		var body struct {
			AppID     string `json:"app_id"`
			AppSecret string `json:"app_secret"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":230001,"msg":"bad json"}`))
			return
		}
		if body.AppID != feishuNotifyAppID || body.AppSecret != feishuNotifyAppKey {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":10003,"msg":"invalid app_secret"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fmt.Sprintf(`{"code":0,"msg":"ok","tenant_access_token":%q,"expire":7200}`, feishuNotifyToken)))
	})
	mux.HandleFunc("/open-apis/im/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+feishuNotifyToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":99991663,"msg":"invalid tenant_access_token"}`))
			return
		}
		if got := r.URL.Query().Get("receive_id_type"); got != "chat_id" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(fmt.Sprintf(`{"code":230001,"msg":"bad receive_id_type: %q"}`, got)))
			return
		}
		var body struct {
			ReceiveID string `json:"receive_id"`
			MsgType   string `json:"msg_type"`
			Content   string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":230001,"msg":"bad json"}`))
			return
		}
		f.mu.Lock()
		shouldFail := f.fail
		f.msgs = append(f.msgs, feishuMsgRecord{ReceiveID: body.ReceiveID, MsgType: body.MsgType, Content: body.Content})
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if shouldFail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":99991400,"msg":"internal error"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"om_1"}}`))
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

// messages 返回消息记录快照。
func (f *fakeFeishu) messages() []feishuMsgRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]feishuMsgRecord, len(f.msgs))
	copy(out, f.msgs)
	return out
}

// messageText 解析第 n 条消息（0 基）的 text 字段（content 为字符串化 JSON）。
func messageText(t *testing.T, f *fakeFeishu, n int) string {
	t.Helper()
	msgs := f.messages()
	if n >= len(msgs) {
		return ""
	}
	var content map[string]string
	if err := json.Unmarshal([]byte(msgs[n].Content), &content); err != nil {
		t.Fatalf("解析消息 content 失败: %v, 原文 %s", err, msgs[n].Content)
	}
	return content["text"]
}

// waitForText 轮询等待出现一条含 want 子串的消息（通知为异步 goroutine 发送且多条并发
// 不保序，断言一律按文本检索而非固定序号），返回该条消息全文（超时 Fatal）。
func waitForText(t *testing.T, f *fakeFeishu, want string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range f.messages() {
			var content map[string]string
			if err := json.Unmarshal([]byte(m.Content), &content); err != nil {
				continue
			}
			if strings.Contains(content["text"], want) {
				return content["text"]
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待含 %q 的消息超时（当前 %d 条）", want, len(f.messages()))
	return ""
}

// waitForNotifySuccessAudit 等待指定事件的成功审计落库，并返回审计条数。
func waitForNotifySuccessAudit(t *testing.T, db *gorm.DB, event string) int64 {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var n int64
	for time.Now().Before(deadline) {
		db.Model(&store.AuditLog{}).
			Where("action = ? AND path = ?", "feishu.notify.success", event).Count(&n)
		if n > 0 {
			return n
		}
		time.Sleep(10 * time.Millisecond)
	}
	var actual []string
	db.Model(&store.AuditLog{}).
		Where("action = ?", "feishu.notify.success").Pluck("path", &actual)
	t.Fatalf("等待成功审计事件 %s 落库超时（实际成功审计事件: %v）", event, actual)
	return 0
}

// assertNoNewMessages 等待一段静默期后断言消息条数保持 baseline（异步通知未新增）。
func assertNoNewMessages(t *testing.T, f *fakeFeishu, baseline int) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	if got := len(f.messages()); got != baseline {
		t.Fatalf("消息条数 = %d, 期望保持 %d（不应新增）", got, baseline)
	}
}

// notifyFixture 通知测试装配：同一 db 上两台 engine——第一台（client nil 降级）建用户/项目，
// 第二台注入指向假飞书的通知服务跑测试主体（会话 cookie 跨 engine 通用）。
func notifyFixture(t *testing.T) (engine, engine0 *gin.Engine, db *gorm.DB, fake *fakeFeishu, pm, tster *http.Cookie, project ProjectInfo) {
	t.Helper()
	db = openTestDB(t)
	engine0, _, _ = assembleTestServer(t, db, nil, nil, config.SecurityConfig{}, nil, nil, service.NewNotifyService(db, nil), nil)

	admin := loginAdmin(t, engine0)
	createUserAs(t, engine0, admin, "npm", "通知项目经理")
	createUserAs(t, engine0, admin, "ntst", "通知测试工程师")
	pm = login(t, engine0, "npm", userPassword)
	tster = login(t, engine0, "ntst", userPassword)
	project = createProjectAs(t, engine0, admin, "通知项目")

	fake = newFakeFeishu(t)
	client, err := feishu.NewClient(feishuNotifyAppID, feishuNotifyAppKey, fake.server.URL)
	if err != nil {
		t.Fatalf("构造飞书客户端失败: %v", err)
	}
	engine, _, _ = assembleTestServer(t, db, nil, nil, config.SecurityConfig{}, nil, nil, service.NewNotifyService(db, service.NewHolder(client)), nil)
	return engine, engine0, db, fake, pm, tster, project
}

// patchProjectChatID PATCH /projects/{id} 配置 feishu_chat_id 并断言 200。
func patchProjectChatID(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, body string) ProjectInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+projectID.String(), body, cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH 项目 chat_id 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var p ProjectInfo
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("解析 PATCH 项目响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return p
}

// TestNotifyDefectEvents 缺陷触发点全链路：建缺陷→【缺陷新建】（含标题/严重级/创建人）、
// 状态变更→旧态→新态、指派变更→指派给 XXX、草稿转正式→【缺陷新建】（转正式链路中的
// 单用例计划 completed 顺带触发【计划完成】）；消息走 receive_id=项目 chat_id、
// msg_type=text；成功审计留痕。异步通知不保序，断言一律按文本检索。
func TestNotifyDefectEvents(t *testing.T) {
	engine, _, db, fake, pm, tster, project := notifyFixture(t)

	// 项目未配 chat_id 时先建缺陷：零请求（项目层降级）
	d0 := createDefectAs(t, engine, tster, project.Id, "配置前的缺陷")
	assertNoNewMessages(t, fake, 0)

	// admin 配 chat_id → 响应回显 + 库行落值
	admin := loginAdmin(t, engine)
	p := patchProjectChatID(t, engine, admin, project.Id, `{"feishu_chat_id":"`+feishuNotifyChatID+`"}`)
	if p.FeishuChatId == nil || *p.FeishuChatId != feishuNotifyChatID {
		t.Fatalf("PATCH 后 feishu_chat_id = %v, 期望 %q", p.FeishuChatId, feishuNotifyChatID)
	}
	var row store.Project
	db.First(&row, int64(project.Id))
	if row.FeishuChatID == nil || *row.FeishuChatID != feishuNotifyChatID {
		t.Fatalf("库行 feishu_chat_id = %v", row.FeishuChatID)
	}

	// 建缺陷 → 【缺陷新建】（标题/严重级/创建人）
	d := createDefectAs(t, engine, tster, project.Id, "登录页验证码不刷新")
	text := waitForText(t, fake, "【缺陷新建】登录页验证码不刷新")
	if !strings.Contains(text, "S1") || !strings.Contains(text, "通知测试工程师") {
		t.Fatalf("缺陷新建通知文案异常: %q", text)
	}
	msgs := fake.messages()
	if msgs[0].ReceiveID != feishuNotifyChatID || msgs[0].MsgType != "text" {
		t.Fatalf("消息 receive_id/msg_type 异常: %+v", msgs[0])
	}

	// 状态变更 → 旧态→新态
	defectID := store.ID(d.Id)
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"confirmed"}`); w.Code != http.StatusOK {
		t.Fatalf("状态迁移状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	if text := waitForText(t, fake, "【缺陷状态变更】登录页验证码不刷新"); !strings.Contains(text, "open → confirmed") {
		t.Fatalf("状态变更通知文案异常: %q", text)
	}

	// 指派变更 → 指派给 XXX（指派对象显示名）
	pmID := userIDByName(t, engine, "npm")
	if w := patchDefectRaw(t, engine, tster, defectID, `{"assignee_id":"`+pmID.String()+`"}`); w.Code != http.StatusOK {
		t.Fatalf("指派变更状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	if text := waitForText(t, fake, "【缺陷指派】登录页验证码不刷新"); !strings.Contains(text, "指派给 通知项目经理") {
		t.Fatalf("指派通知文案异常: %q", text)
	}
	// 取消指派（显式 null）→ 消息含「取消指派」结尾
	if w := patchDefectRaw(t, engine, tster, defectID, `{"assignee_id":null}`); w.Code != http.StatusOK {
		t.Fatalf("取消指派状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	waitForText(t, fake, "【缺陷指派】登录页验证码不刷新：取消指派")

	// 草稿转正式 → 【缺陷新建】（转正式等同新建；链路中单用例计划 completed 顺带触发
	// 一条【计划完成】失败计划通知）
	draft, _ := createDraftFromFailedItem(t, engine, pm, project, "通知草稿模块", "购物车结算失败")
	cw := doJSON(t, engine, http.MethodPost, "/api/v1/defect-drafts/"+draft.Id.String()+"/convert",
		"", cookieHeader(pm))
	if cw.Code != http.StatusCreated {
		t.Fatalf("草稿转正式状态码 = %d, 响应 %s", cw.Code, cw.Body.String())
	}
	if text := waitForText(t, fake, "【缺陷新建】购物车结算失败"); !strings.Contains(text, "S2") {
		t.Fatalf("转正式通知文案异常: %q", text)
	}
	waitForText(t, fake, "【计划完成】失败计划") // 草稿来源计划（单用例 failed）completed 的顺带通知
	_ = d0

	// 成功审计：各事件类型留痕（Path 记事件类型）
	for _, event := range []string{"notify:defect.create", "notify:defect.status", "notify:defect.assignee"} {
		waitForNotifySuccessAudit(t, db, event)
	}
}

// TestNotifyPlanCompleted 计划 completed 触发：两项结果全部提交后收到汇总
// （名称/总数/通过/失败/阻塞/跳过）；重复提交最后一项不重复通知；未完成（还有 pending）不通知。
func TestNotifyPlanCompleted(t *testing.T) {
	engine, _, db, fake, pm, _, project := notifyFixture(t)
	patchProjectChatID(t, engine, loginAdmin(t, engine), project.Id, `{"feishu_chat_id":"`+feishuNotifyChatID+`"}`)

	// 两用例计划：一项通过、一项失败
	mod := createModuleAs(t, engine, pm, project.Id, "完成通知模块", nil)
	c1 := createCaseAs(t, engine, pm, project.Id, mod.Id, "通过用例")
	c2 := createCaseAs(t, engine, pm, project.Id, mod.Id, "失败用例")
	plan := createPlanAs(t, engine, pm, project.Id, "回归计划", c1.Id, c2.Id)

	// 首项提交（计划 in_progress，未完成不通知）
	item1 := store.ID(plan.Items[0].Id)
	submitAndCheck(t, engine, pm, store.ID(plan.Id), item1,
		`{"steps":[{"no":1,"result":"passed"}]}`)
	assertNoNewMessages(t, fake, 0)

	// 末项提交 → completed → 汇总通知（名称/总数/四类结果计数）
	item2 := store.ID(plan.Items[1].Id)
	detail := submitAndCheck(t, engine, pm, store.ID(plan.Id), item2,
		`{"steps":[{"no":1,"result":"failed","actual":"断言失败"}]}`)
	if detail.Status != "completed" {
		t.Fatalf("计划状态 = %s, 期望 completed", detail.Status)
	}
	text := waitForText(t, fake, "【计划完成】回归计划")
	if !strings.Contains(text, "共 2 项") || !strings.Contains(text, "通过 1") ||
		!strings.Contains(text, "失败 1") || !strings.Contains(text, "阻塞 0") ||
		!strings.Contains(text, "跳过 0") {
		t.Fatalf("计划完成通知文案异常: %q", text)
	}

	// 重复提交末项结果（状态仍 completed）→ 不重复通知（条数保持）
	base := len(fake.messages())
	submitAndCheck(t, engine, pm, store.ID(plan.Id), item2,
		`{"steps":[{"no":1,"result":"passed"}]}`)
	assertNoNewMessages(t, fake, base)

	if n := waitForNotifySuccessAudit(t, db, "notify:plan.completed"); n != 1 {
		t.Fatalf("计划完成成功审计 = %d, 期望 1", n)
	}
}

// TestNotifyDegradedNoCredentials 全局凭据未配置（client nil）：建缺陷/状态/指派/计划完成
// 业务全部正常（201/200）+ 假飞书零请求（整体降级不报错）+ 零通知审计。
func TestNotifyDegradedNoCredentials(t *testing.T) {
	_, engine0, db, fake, pm, tster, project := notifyFixture(t)

	d := createDefectAs(t, engine0, tster, project.Id, "无凭据下的缺陷")
	defectID := store.ID(d.Id)
	if w := patchDefectRaw(t, engine0, tster, defectID, `{"status":"confirmed"}`); w.Code != http.StatusOK {
		t.Fatalf("无凭据时状态迁移状态码 = %d, 期望 200", w.Code)
	}
	if w := patchDefectRaw(t, engine0, tster, defectID, `{"assignee_id":null}`); w.Code != http.StatusOK {
		t.Fatalf("无凭据时指派变更状态码 = %d, 期望 200", w.Code)
	}
	mod := createModuleAs(t, engine0, pm, project.Id, "无凭据模块", nil)
	c := createCaseAs(t, engine0, pm, project.Id, mod.Id, "无凭据用例")
	plan := createPlanAs(t, engine0, pm, project.Id, "无凭据计划", c.Id)
	submitAndCheck(t, engine0, pm, store.ID(plan.Id), store.ID(plan.Items[0].Id),
		`{"steps":[{"no":1,"result":"passed"}]}`)
	assertNoNewMessages(t, fake, 0)
	var n int64
	db.Model(&store.AuditLog{}).Where("action LIKE ?", "feishu.notify%").Count(&n)
	if n != 0 {
		t.Fatalf("降级下不应有通知审计（当前 %d 条）", n)
	}
}

// TestNotifyDegradedNoChatID 项目未配 chat_id（client 已配）：建缺陷 201 + 假飞书零请求
// （项目层降级；配置前的缺陷已在 TestNotifyDefectEvents 覆盖，此处单测独立断言）。
func TestNotifyDegradedNoChatID(t *testing.T) {
	engine, _, _, fake, _, tster, project := notifyFixture(t)

	d := createDefectAs(t, engine, tster, project.Id, "未配群缺陷")
	if d.Status != "open" {
		t.Fatalf("建缺陷状态 = %s, 期望 open", d.Status)
	}
	assertNoNewMessages(t, fake, 0)
}

// TestNotifySendFailureNotBlocking 发送失败（假飞书 500）：建缺陷仍 201、状态迁移 200，
// 失败审计落库（action=feishu.notify.failed, status_code=500）。
func TestNotifySendFailureNotBlocking(t *testing.T) {
	engine, _, db, fake, _, tster, project := notifyFixture(t)
	patchProjectChatID(t, engine, loginAdmin(t, engine), project.Id, `{"feishu_chat_id":"`+feishuNotifyChatID+`"}`)
	fake.mu.Lock()
	fake.fail = true
	fake.mu.Unlock()

	d := createDefectAs(t, engine, tster, project.Id, "发送失败缺陷")
	if d.Status != "open" {
		t.Fatalf("发送失败下建缺陷状态异常: %s", d.Status)
	}
	defectID := store.ID(d.Id)
	if w := patchDefectRaw(t, engine, tster, defectID, `{"status":"confirmed"}`); w.Code != http.StatusOK {
		t.Fatalf("发送失败下状态迁移状态码 = %d, 期望 200", w.Code)
	}
	// 异步发送失败 → 失败审计（等待落库）
	deadline := time.Now().Add(3 * time.Second)
	var n int64
	for time.Now().Before(deadline) {
		db.Model(&store.AuditLog{}).
			Where("action = ? AND path = ? AND status_code = ?", "feishu.notify.failed", "notify:defect.create", 500).
			Count(&n)
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n != 1 {
		t.Fatalf("发送失败审计（feishu.notify.failed/defect.create/500）= %d, 期望 1", n)
	}
}

// TestProjectFeishuChatIDConfig PATCH projects 配置权限与校验：admin 200（含 null 清空回显）、
// 普通用户 403、非法格式 400、空 body（仅其他字段）不影响 chat_id。
func TestProjectFeishuChatIDConfig(t *testing.T) {
	engine, _, db, _, _, tster, project := notifyFixture(t)
	admin := loginAdmin(t, engine)

	// 普通用户（非 admin）→ 403
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+project.Id.String(),
		`{"feishu_chat_id":"oc_hacked"}`, cookieHeader(tster)); w.Code != http.StatusForbidden {
		t.Fatalf("tester PATCH chat_id 状态码 = %d, 期望 403", w.Code)
	}

	// 非法格式（无 oc_ 前缀 / 空 oc_ / 空串）→ 400
	for _, bad := range []string{`"chat_123"`, `"oc_"`, `""`} {
		if w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+project.Id.String(),
			`{"feishu_chat_id":`+bad+`}`, cookieHeader(admin)); w.Code != http.StatusBadRequest {
			t.Fatalf("非法 chat_id %s 状态码 = %d, 期望 400, 响应 %s", bad, w.Code, w.Body.String())
		}
	}

	// admin 配置 → 200 回显
	p := patchProjectChatID(t, engine, admin, project.Id, `{"feishu_chat_id":"oc_another_group"}`)
	if p.FeishuChatId == nil || *p.FeishuChatId != "oc_another_group" {
		t.Fatalf("配置后回显 = %v", p.FeishuChatId)
	}

	// 显式 null → 清空（回显 null，库行 NULL）
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+project.Id.String(),
		`{"feishu_chat_id":null}`, cookieHeader(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("null 清空状态码 = %d, 响应 %s", w.Code, w.Body.String())
	}
	var cleared ProjectInfo
	if err := json.Unmarshal(w.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("解析清空响应失败: %v", err)
	}
	if cleared.FeishuChatId != nil {
		t.Fatalf("清空后回显 = %v, 期望 null", cleared.FeishuChatId)
	}
	var row store.Project
	db.First(&row, int64(project.Id))
	if row.FeishuChatID != nil {
		t.Fatalf("清空后库行 = %v, 期望 NULL", row.FeishuChatID)
	}

	// 空请求（全字段缺省）→ 400
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/projects/"+project.Id.String(),
		`{}`, cookieHeader(admin)); w.Code != http.StatusBadRequest {
		t.Fatalf("空请求状态码 = %d, 期望 400", w.Code)
	}
}
