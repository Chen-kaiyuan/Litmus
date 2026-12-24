package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type agentEventAPIFixture struct {
	engine  *gin.Engine
	db      *gorm.DB
	auth    *service.AuthService
	events  *service.AgentEventService
	admin   *http.Cookie
	adminID int64
	session *store.AgentSession
}

func newAgentEventEngine(auth *service.AuthService, events *service.AgentEventService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterHandlersWithOptions(engine, &Server{Auth: auth, AgentEvents: events}, GinServerOptions{
		Middlewares: []MiddlewareFunc{MiddlewareFunc(middleware.Auth(auth))},
	})
	return engine
}

func newAgentEventAPIFixture(t *testing.T) *agentEventAPIFixture {
	t.Helper()
	db := openTestDB(t)
	auth := service.New(db)
	events := service.NewAgentEventService(db)
	engine := newAgentEventEngine(auth, events)
	admin := loginAdmin(t, engine)
	adminID := adminUserID(t, db)

	project := &store.Project{ID: store.NewID(), Name: "Agent Event 项目", Code: "AE", CreatedBy: adminID}
	if err := db.Create(project).Error; err != nil {
		t.Fatal(err)
	}
	model := &store.AIModel{
		ID: store.NewID(), APIFormat: "openai-responses", ModelID: "event-model",
		DisplayName: "Event Model", BaseURL: "https://model.example.com", Enabled: true,
	}
	if err := db.Create(model).Error; err != nil {
		t.Fatal(err)
	}
	agent := &store.Agent{ID: store.NewID(), ProjectID: project.ID, Kind: "case_designer", Name: "Event Agent", LatestVersion: 1, CreatedBy: adminID}
	if err := db.Create(agent).Error; err != nil {
		t.Fatal(err)
	}
	version := &store.AgentVersion{
		ID: store.NewID(), AgentID: agent.ID, Version: 1, SystemPrompt: "test", ModelID: model.ID,
		ModelSnapshot: "{}", ToolPolicies: "{}", MaxSteps: 10, MaxInputTokens: 1000, MaxOutputTokens: 1000,
		ApprovalTimeoutSeconds: 900, CreatedBy: adminID,
	}
	if err := db.Create(version).Error; err != nil {
		t.Fatal(err)
	}
	session := &store.AgentSession{
		ID: store.NewID(), ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: version.ID,
		InputJSON: "{}", ContextSnapshotJSON: "{}", Status: "idle", ClientRequestID: "event-api-session", CreatedBy: adminID,
	}
	if err := db.Create(session).Error; err != nil {
		t.Fatal(err)
	}
	return &agentEventAPIFixture{engine: engine, db: db, auth: auth, events: events, admin: admin, adminID: adminID, session: session}
}

func (f *agentEventAPIFixture) path(suffix string) string {
	return fmt.Sprintf("/api/v1/agent-sessions/%s%s", store.ID(f.session.ID).String(), suffix)
}

func (f *agentEventAPIFixture) appendEvent(t *testing.T, eventType string, payload any, publish bool) *store.AgentEvent {
	t.Helper()
	var event *store.AgentEvent
	if err := f.db.Transaction(func(tx *gorm.DB) error {
		var err error
		event, err = f.events.Append(tx, service.AppendEventInput{SessionID: f.session.ID, Type: eventType, Payload: payload})
		return err
	}); err != nil {
		t.Fatalf("提交事件失败: %v", err)
	}
	if publish {
		f.events.PublishCommitted(event)
	}
	return event
}

type lockedAgentEventRecorder struct {
	mu       sync.Mutex
	recorder *httptest.ResponseRecorder
	flushes  int
}

func newLockedAgentEventRecorder() *lockedAgentEventRecorder {
	return &lockedAgentEventRecorder{recorder: httptest.NewRecorder()}
}

func (w *lockedAgentEventRecorder) Header() http.Header {
	return w.recorder.Header()
}

func (w *lockedAgentEventRecorder) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.recorder.WriteHeader(code)
}

func (w *lockedAgentEventRecorder) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.recorder.Write(p)
}

func (w *lockedAgentEventRecorder) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushes++
	w.recorder.Flush()
}

func (w *lockedAgentEventRecorder) flushCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushes
}

func (w *lockedAgentEventRecorder) snapshot() (int, http.Header, string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.recorder.Code, w.recorder.Header().Clone(), w.recorder.Body.String(), w.recorder.Flushed
}

type runningAgentEventStream struct {
	recorder *lockedAgentEventRecorder
	cancel   context.CancelFunc
	done     chan struct{}
}

func startAgentEventStream(t *testing.T, engine *gin.Engine, path string, headers map[string]string) *runningAgentEventStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	recorder := newLockedAgentEventRecorder()
	done := make(chan struct{})
	stream := &runningAgentEventStream{recorder: recorder, cancel: cancel, done: done}
	go func() {
		engine.ServeHTTP(recorder, req)
		close(done)
	}()
	t.Cleanup(stream.stop)
	return stream
}

func (s *runningAgentEventStream) stop() {
	s.cancel()
	<-s.done
}

func (s *runningAgentEventStream) body() string {
	s.recorder.mu.Lock()
	defer s.recorder.mu.Unlock()
	return s.recorder.recorder.Body.String()
}

func (s *runningAgentEventStream) waitForBody(t *testing.T, fragment string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		body := s.body()
		if strings.Contains(body, fragment) {
			return body
		}
		select {
		case <-s.done:
			code, _, body, _ := s.recorder.snapshot()
			t.Fatalf("事件流提前结束: code=%d body=%q", code, body)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待事件流内容 %q 超时，当前响应: %q", fragment, s.body())
	return ""
}

func agentEventHeaders(cookie *http.Cookie, extra map[string]string) map[string]string {
	headers := cookieHeader(cookie)
	for key, value := range extra {
		headers[key] = value
	}
	return headers
}

type resumingAgentEventConsumer struct {
	t               *testing.T
	fixture         *agentEventAPIFixture
	stream          *runningAgentEventStream
	offset          int
	frames          []int64
	seenFrames      map[int64]struct{}
	duplicateFrames []int64
	lastAppliedSeq  int64
	applied         map[int64]struct{}
	order           []int64
}

func newResumingAgentEventConsumer(t *testing.T, fixture *agentEventAPIFixture) *resumingAgentEventConsumer {
	return &resumingAgentEventConsumer{
		t: t, fixture: fixture, seenFrames: make(map[int64]struct{}), applied: make(map[int64]struct{}),
	}
}

func (c *resumingAgentEventConsumer) connect() {
	c.t.Helper()
	headers := agentEventHeaders(c.fixture.admin, map[string]string{
		"Last-Event-ID": strconv.FormatInt(c.lastAppliedSeq, 10),
	})
	c.stream = startAgentEventStream(c.t, c.fixture.engine, c.fixture.path("/events/stream"), headers)
	c.stream.waitForBody(c.t, "retry: 3000\n\n", 2*time.Second)
	c.offset = 0
}

func (c *resumingAgentEventConsumer) stop() {
	c.t.Helper()
	c.stream.stop()
	// handler 已退出，此时 recorder 中不会再有新帧；排空停止前已经到达的所有完整帧。
	for c.applyNextFrame() {
	}
	if remainder := strings.TrimSpace(c.stream.body()[c.offset:]); remainder != "" {
		c.t.Fatalf("连接结束时存在不完整 SSE 帧: %q", remainder)
	}
	c.stream = nil
	c.offset = 0
}

func (c *resumingAgentEventConsumer) applyNextFrame() bool {
	c.t.Helper()
	for {
		body := c.stream.body()
		if c.offset > len(body) {
			c.t.Fatalf("消费者读取位置越界: offset=%d body=%q", c.offset, body)
		}
		relativeEnd := strings.Index(body[c.offset:], "\n\n")
		if relativeEnd < 0 {
			return false
		}
		block := body[c.offset : c.offset+relativeEnd]
		c.offset += relativeEnd + 2
		if !strings.HasPrefix(block, "id: ") {
			continue
		}
		lines := strings.Split(block, "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[1], "event: ") || !strings.HasPrefix(lines[2], "data: ") {
			c.t.Fatalf("持久事件帧格式异常: %q", block)
		}
		seq, err := strconv.ParseInt(strings.TrimPrefix(lines[0], "id: "), 10, 64)
		if err != nil {
			c.t.Fatalf("解析 SSE id: %q: %v", block, err)
		}
		var info AgentEventInfo
		if err := json.Unmarshal([]byte(strings.TrimPrefix(lines[2], "data: ")), &info); err != nil {
			c.t.Fatalf("解析 SSE data: %q: %v", block, err)
		}
		if info.Seq != seq {
			c.t.Fatalf("SSE id 与 data.seq 不一致: id=%d data=%d", seq, info.Seq)
		}
		// 传输观察先于应用幂等，重复线上帧必须独立暴露，不能被应用去重吞掉。
		c.frames = append(c.frames, seq)
		if _, duplicate := c.seenFrames[seq]; duplicate {
			c.duplicateFrames = append(c.duplicateFrames, seq)
		} else {
			c.seenFrames[seq] = struct{}{}
		}
		if _, duplicate := c.applied[seq]; duplicate {
			return true
		}
		if expected := c.lastAppliedSeq + 1; seq != expected {
			c.t.Fatalf("应用顺序不连续: got=%d want=%d applied=%v", seq, expected, c.order)
		}
		c.applied[seq] = struct{}{}
		c.order = append(c.order, seq)
		c.lastAppliedSeq = seq
		return true
	}
}

func (c *resumingAgentEventConsumer) consumeThrough(target int64) {
	c.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for c.lastAppliedSeq < target && time.Now().Before(deadline) {
		if c.applyNextFrame() {
			continue
		}
		select {
		case <-c.stream.done:
			c.t.Fatalf("等待应用 seq=%d 时事件流结束: %q", target, c.stream.body())
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if c.lastAppliedSeq < target {
		c.t.Fatalf("等待应用 seq=%d 超时: last=%d order=%v body=%q", target, c.lastAppliedSeq, c.order, c.stream.body())
	}
}

func assertCanonicalAgentEventFrames(t *testing.T, body string) {
	t.Helper()
	for _, block := range strings.Split(body, "\n\n") {
		if !strings.HasPrefix(block, "id: ") {
			continue
		}
		lines := strings.Split(block, "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "id: ") || !strings.HasPrefix(lines[1], "event: ") || !strings.HasPrefix(lines[2], "data: ") {
			t.Fatalf("SSE 持久事件格式异常: %q", block)
		}
		data := strings.TrimPrefix(lines[2], "data: ")
		var info AgentEventInfo
		if err := json.Unmarshal([]byte(data), &info); err != nil {
			t.Fatalf("SSE data 不是单行 JSON: %q: %v", data, err)
		}
		canonical, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		if data != string(canonical) {
			t.Fatalf("SSE data 非 canonical JSON:\ngot  %s\nwant %s", data, canonical)
		}
	}
}

func TestAgentEventReplayHTTP(t *testing.T) {
	f := newAgentEventAPIFixture(t)
	for i := 1; i <= 3; i++ {
		f.appendEvent(t, "assistant.message", map[string]any{"index": i, "text": "line1\nline2"}, false)
	}

	w := doJSON(t, f.engine, http.MethodGet, f.path("/events?after_seq=1"), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("Replay 状态码=%d body=%s", w.Code, w.Body.String())
	}
	var response AgentEventListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 2 || response.Items[0].Seq != 2 || response.Items[1].Seq != 3 {
		t.Fatalf("after_seq 重放异常: %+v", response.Items)
	}
	if strings.Contains(w.Body.String(), `"seq":1`) {
		t.Fatalf("响应不应包含 seq=1: %s", w.Body.String())
	}

	w = doJSON(t, f.engine, http.MethodGet, f.path("/events?after_seq=1&limit=1"), "", cookieHeader(f.admin))
	response.Items = nil
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || len(response.Items) != 1 || response.Items[0].Seq != 2 {
		t.Fatalf("Replay limit 异常: code=%d items=%+v", w.Code, response.Items)
	}
}

func TestAgentEventReplayValidationAndAuthorization(t *testing.T) {
	f := newAgentEventAPIFixture(t)
	f.appendEvent(t, "run.started", map[string]any{}, false)

	for _, path := range []string{"/events?after_seq=-1", "/events?after_seq=bad", "/events?limit=-1"} {
		if w := doJSON(t, f.engine, http.MethodGet, f.path(path), "", cookieHeader(f.admin)); w.Code != http.StatusBadRequest {
			t.Errorf("%s 状态码=%d, want 400", path, w.Code)
		}
	}
	if w := doJSON(t, f.engine, http.MethodGet, f.path("/events"), "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名 Replay 状态码=%d, want 401", w.Code)
	}
	_, token, err := f.auth.CreatePAT(f.adminID, "write-only", []string{"cases:write"})
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	if w := doJSON(t, f.engine, http.MethodGet, f.path("/events"), "", headers); w.Code != http.StatusForbidden {
		t.Fatalf("无 cases:read Replay 状态码=%d, want 403", w.Code)
	}
	stream := startAgentEventStream(t, f.engine, f.path("/events/stream"), headers)
	select {
	case <-stream.done:
	case <-time.After(2 * time.Second):
		t.Fatal("无权限 SSE 未在首包前结束")
	}
	code, responseHeaders, body, _ := stream.recorder.snapshot()
	if code != http.StatusForbidden || responseHeaders.Get("Content-Type") == "text/event-stream" || strings.Contains(body, "retry:") {
		t.Fatalf("无权限 SSE 首包异常: code=%d headers=%v body=%q", code, responseHeaders, body)
	}
}

func TestAgentEventStreamResumeAndHeaders(t *testing.T) {
	f := newAgentEventAPIFixture(t)
	for i := 1; i <= 3; i++ {
		f.appendEvent(t, "assistant.message", map[string]any{"index": i, "text": "line1\nline2"}, false)
	}

	stream := startAgentEventStream(t, f.engine, f.path("/events/stream"), agentEventHeaders(f.admin, map[string]string{"Last-Event-ID": "1"}))
	body := stream.waitForBody(t, "id: 3\n", 2*time.Second)
	code, headers, _, flushed := stream.recorder.snapshot()
	if code != http.StatusOK || !flushed {
		t.Fatalf("SSE 首包 code=%d flushed=%v", code, flushed)
	}
	if headers.Get("Content-Type") != "text/event-stream" || headers.Get("Cache-Control") != "no-cache" || headers.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("SSE headers 异常: %v", headers)
	}
	if !strings.HasPrefix(body, "retry: 3000\n\n") {
		t.Fatalf("SSE 初始 retry 异常: %q", body)
	}
	if strings.Contains(body, "id: 1\n") || strings.Count(body, "id: 2\n") != 1 || strings.Count(body, "id: 3\n") != 1 {
		t.Fatalf("Last-Event-ID 重放异常: %q", body)
	}
	if !strings.Contains(body, "event: assistant.message\n") || strings.Contains(body, "line1\nline2") {
		t.Fatalf("SSE event/data 格式异常: %q", body)
	}
	assertCanonicalAgentEventFrames(t, body)
	stream.stop()
}

func TestAgentEventStreamAssistantDeltaDoesNotConsumeSequence(t *testing.T) {
	f := newAgentEventAPIFixture(t)
	stream := startAgentEventStream(t, f.engine, f.path("/events/stream"), cookieHeader(f.admin))
	stream.waitForBody(t, "retry: 3000\n\n", 2*time.Second)
	flushesBeforeDelta := stream.recorder.flushCount()

	runID := store.NewID()
	createdAt := time.Date(2026, 12, 24, 10, 30, 0, 123456000, time.UTC)
	f.events.PublishDelta(service.AgentEventDelta{
		SessionID: f.session.ID, RunID: runID, Delta: "首段\n第二段", CreatedAt: createdAt,
	})
	stream.waitForBody(t, "event: assistant.delta\n", 2*time.Second)
	deadline := time.Now().Add(2 * time.Second)
	for stream.recorder.flushCount() <= flushesBeforeDelta && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if stream.recorder.flushCount() <= flushesBeforeDelta {
		t.Fatal("assistant.delta 写入后未 Flush")
	}

	f.events.PublishDelta(service.AgentEventDelta{SessionID: f.session.ID, RunID: 0, Delta: "invalid-delta-marker"})
	f.appendEvent(t, "assistant.message", map[string]any{"index": 1}, true)
	f.appendEvent(t, "assistant.message", map[string]any{"index": 2}, true)
	body := stream.waitForBody(t, "id: 2\n", 2*time.Second)
	stream.stop()

	info := AssistantDeltaInfo{
		CreatedAt: createdAt, Delta: "首段\n第二段", Kind: AssistantDeltaInfoKindAssistantDelta,
		RunId: store.ID(runID), SessionId: store.ID(f.session.ID), Type: AssistantDeltaInfoTypeAssistantDelta,
	}
	data, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	frame := fmt.Sprintf("event: assistant.delta\ndata: %s\n\n", data)
	if count := strings.Count(body, frame); count != 1 {
		t.Fatalf("assistant.delta canonical 帧次数=%d, want 1; body=%q", count, body)
	}
	if strings.Contains(body, "invalid-delta-marker") {
		t.Fatalf("无效 delta 不应输出: %q", body)
	}
	for seq := int64(1); seq <= 2; seq++ {
		if count := strings.Count(body, fmt.Sprintf("id: %d\n", seq)); count != 1 {
			t.Fatalf("delta 后持久 seq=%d 次数=%d, want 1; body=%q", seq, count, body)
		}
	}
	if strings.Contains(body, "id: 3\n") {
		t.Fatalf("delta 不应消耗持久 seq: %q", body)
	}
	var persisted int64
	if err := f.db.Model(&store.AgentEvent{}).Where("session_id = ?", f.session.ID).Count(&persisted).Error; err != nil {
		t.Fatal(err)
	}
	if persisted != 2 {
		t.Fatalf("delta 不应落库，持久事件数=%d, want 2", persisted)
	}
	assertCanonicalAgentEventFrames(t, body)
}

func TestAgentEventStreamAfterSeqOverridesLastEventID(t *testing.T) {
	f := newAgentEventAPIFixture(t)
	for i := 1; i <= 3; i++ {
		f.appendEvent(t, "assistant.message", map[string]any{"index": i}, false)
	}
	stream := startAgentEventStream(t, f.engine, f.path("/events/stream?after_seq=2"), agentEventHeaders(f.admin, map[string]string{"Last-Event-ID": "not-a-number"}))
	body := stream.waitForBody(t, "id: 3\n", 2*time.Second)
	if strings.Contains(body, "id: 1\n") || strings.Contains(body, "id: 2\n") || strings.Count(body, "id: 3\n") != 1 {
		t.Fatalf("after_seq 应优先于 Last-Event-ID: %q", body)
	}
}

func TestAgentEventStreamReconnectConsumer(t *testing.T) {
	f := newAgentEventAPIFixture(t)
	for i := 1; i <= 3; i++ {
		f.appendEvent(t, "assistant.message", map[string]any{"index": i}, false)
	}
	consumer := newResumingAgentEventConsumer(t, f)
	consumer.connect()
	// 先只消费到 2 再断线；停止时排空已到达帧，并以实际应用进度确定重连游标。
	consumer.consumeThrough(2)
	consumer.stop()
	if consumer.lastAppliedSeq < 2 || consumer.lastAppliedSeq > 3 {
		t.Fatalf("停止并排空已到达帧后的游标=%d, want 2 或 3", consumer.lastAppliedSeq)
	}

	event4 := f.appendEvent(t, "assistant.message", map[string]any{"index": 4}, true)
	event5 := f.appendEvent(t, "assistant.message", map[string]any{"index": 5}, false)
	event6 := f.appendEvent(t, "assistant.message", map[string]any{"index": 6}, true)
	resumeCursor := consumer.lastAppliedSeq
	consumer.connect()
	if consumer.lastAppliedSeq != resumeCursor {
		t.Fatalf("重连改变了应用游标: got=%d want=%d", consumer.lastAppliedSeq, resumeCursor)
	}
	consumer.consumeThrough(4)

	// 实时 8 发现缺口后由 DB 补 7；此前 5/6 仍来自重连后的数据库重放。
	f.appendEvent(t, "assistant.message", map[string]any{"index": 7}, false)
	event8 := f.appendEvent(t, "assistant.message", map[string]any{"index": 8}, true)
	consumer.consumeThrough(8)
	f.events.PublishCommitted(event5)
	f.events.PublishCommitted(event6)
	f.events.PublishCommitted(event4)
	f.events.PublishCommitted(event8)
	f.appendEvent(t, "assistant.message", map[string]any{"index": 9}, true)
	consumer.consumeThrough(9)
	consumer.stop()

	if len(consumer.duplicateFrames) != 0 {
		t.Errorf("线上 SSE 帧存在重复: duplicates=%v frames=%v", consumer.duplicateFrames, consumer.frames)
	}
	if len(consumer.frames) != 9 {
		t.Errorf("线上帧数=%d, want 9; frames=%v", len(consumer.frames), consumer.frames)
	}
	for i, seq := range consumer.frames {
		if want := int64(i + 1); seq != want {
			t.Errorf("线上帧顺序不连续: index=%d got=%d want=%d frames=%v", i, seq, want, consumer.frames)
		}
	}
	if len(consumer.applied) != 9 || len(consumer.order) != 9 {
		t.Fatalf("事件必须恰好应用一次: applied=%v order=%v", consumer.applied, consumer.order)
	}
	for i, seq := range consumer.order {
		if want := int64(i + 1); seq != want {
			t.Fatalf("应用顺序不连续: index=%d got=%d want=%d order=%v", i, seq, want, consumer.order)
		}
	}
}

func TestAgentEventStreamGapReplay(t *testing.T) {
	f := newAgentEventAPIFixture(t)
	for i := 1; i <= 3; i++ {
		f.appendEvent(t, "assistant.message", map[string]any{"index": i}, false)
	}
	stream := startAgentEventStream(t, f.engine, f.path("/events/stream?after_seq=3"), cookieHeader(f.admin))
	stream.waitForBody(t, "retry: 3000\n\n", 2*time.Second)

	event4 := f.appendEvent(t, "assistant.message", map[string]any{"index": 4}, true)
	stream.waitForBody(t, "id: 4\n", 2*time.Second)
	event5 := f.appendEvent(t, "assistant.message", map[string]any{"index": 5}, false)
	event6 := f.appendEvent(t, "assistant.message", map[string]any{"index": 6}, true)
	body := stream.waitForBody(t, "id: 6\n", 2*time.Second)
	if !(strings.Index(body, "id: 4\n") < strings.Index(body, "id: 5\n") && strings.Index(body, "id: 5\n") < strings.Index(body, "id: 6\n")) {
		t.Fatalf("缺口对账顺序异常: %q", body)
	}

	f.events.PublishCommitted(event5)
	f.events.PublishCommitted(event6)
	f.events.PublishCommitted(event4)
	event7 := f.appendEvent(t, "assistant.message", map[string]any{"index": 7}, true)
	_ = event7
	body = stream.waitForBody(t, "id: 7\n", 2*time.Second)
	for seq := int64(4); seq <= 7; seq++ {
		if count := strings.Count(body, fmt.Sprintf("id: %d\n", seq)); count != 1 {
			t.Fatalf("seq=%d 渲染次数=%d, want 1; body=%q", seq, count, body)
		}
	}
	assertCanonicalAgentEventFrames(t, body)
}

func TestAgentEventStreamValidationAndAvailability(t *testing.T) {
	f := newAgentEventAPIFixture(t)
	for _, tc := range []struct {
		path   string
		header string
	}{
		{path: "/events/stream?after_seq=-1"},
		{path: "/events/stream?after_seq=bad"},
		{path: "/events/stream", header: "bad"},
		{path: "/events/stream", header: "-1"},
	} {
		headers := cookieHeader(f.admin)
		if tc.header != "" {
			headers["Last-Event-ID"] = tc.header
		}
		if w := doJSON(t, f.engine, http.MethodGet, f.path(tc.path), "", headers); w.Code != http.StatusBadRequest {
			t.Errorf("%s Last-Event-ID=%q 状态码=%d, want 400", tc.path, tc.header, w.Code)
		}
	}
	if w := doJSON(t, f.engine, http.MethodGet, f.path("/events/stream"), "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("匿名 SSE 状态码=%d, want 401", w.Code)
	}

	unavailable := newAgentEventEngine(f.auth, nil)
	for _, suffix := range []string{"/events", "/events/stream"} {
		w := doJSON(t, unavailable, http.MethodGet, f.path(suffix), "", cookieHeader(f.admin))
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("AgentEvents=nil %s 状态码=%d, want 503", suffix, w.Code)
		}
		if strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
			t.Errorf("503 不应写 SSE headers: %v", w.Header())
		}
	}
}

func TestAgentEventStreamHeartbeatAndDisconnect(t *testing.T) {
	if testing.Short() {
		t.Skip("真实 15 秒心跳测试")
	}
	f := newAgentEventAPIFixture(t)
	run := &store.AgentRun{
		ID: store.NewID(), SessionID: f.session.ID, Attempt: 1, Status: "running", InputJSON: "{}",
		PrincipalJSON: "{}", ModelRuntimeSnapshot: "{}", ClientRequestID: "event-stream-run", CreatedBy: f.adminID,
	}
	if err := f.db.Create(run).Error; err != nil {
		t.Fatal(err)
	}
	stream := startAgentEventStream(t, f.engine, f.path("/events/stream"), cookieHeader(f.admin))
	stream.waitForBody(t, "retry: 3000\n\n", 2*time.Second)
	started := time.Now()
	body := stream.waitForBody(t, ": heartbeat\n\n", 17*time.Second)
	if elapsed := time.Since(started); elapsed < 14*time.Second {
		t.Fatalf("心跳过早: %s", elapsed)
	}
	if strings.Count(body, ": heartbeat\n\n") != 1 {
		t.Fatalf("心跳格式异常: %q", body)
	}
	stream.stop()

	var stored store.AgentRun
	if err := f.db.First(&stored, run.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != "running" || stored.CancelRequested {
		t.Fatalf("断流不应取消 Run: %+v", stored)
	}
	f.appendEvent(t, "assistant.message", map[string]any{"after": "disconnect"}, true)
}
