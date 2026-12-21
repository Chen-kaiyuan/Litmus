package service

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

var errForceRollback = errors.New("force rollback")

func newEventServiceWithSession(t *testing.T) (*AgentEventService, *store.AgentSession) {
	t.Helper()
	sessionSvc, _, agent := newAgentSessionFixture(t)
	view := createAgentSessionForTest(t, sessionSvc, agent.ID, nil, "request-event-0001")
	var session store.AgentSession
	if err := sessionSvc.db.First(&session, view.ID).Error; err != nil {
		t.Fatal(err)
	}
	return NewAgentEventService(sessionSvc.db), &session
}

func readLastSeq(t *testing.T, db *gorm.DB, sessionID int64) int64 {
	t.Helper()
	var session store.AgentSession
	if err := db.Select("id", "last_seq", "status").First(&session, sessionID).Error; err != nil {
		t.Fatal(err)
	}
	return session.LastSeq
}

func countAgentEvents(t *testing.T, db *gorm.DB, sessionID int64) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&store.AgentEvent{}).Where("session_id = ?", sessionID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func appendCommittedEvent(t *testing.T, svc *AgentEventService, in AppendEventInput) *store.AgentEvent {
	t.Helper()
	var event *store.AgentEvent
	err := svc.db.Transaction(func(tx *gorm.DB) error {
		var err error
		event, err = svc.Append(tx, in)
		return err
	})
	if err != nil {
		t.Fatalf("提交事件失败: %v", err)
	}
	return event
}

func createAgentRunForEvent(t *testing.T, db *gorm.DB, sessionID int64) *store.AgentRun {
	t.Helper()
	now := time.Now()
	run := &store.AgentRun{
		ID: store.NewID(), SessionID: sessionID, Attempt: 1, Status: "queued",
		InputJSON: "{}", PrincipalJSON: "{}", ModelRuntimeSnapshot: "{}",
		ClientRequestID: "event-run-request", CreatedBy: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(run).Error; err != nil {
		t.Fatal(err)
	}
	return run
}

func TestAppendEventRollbackRemovesProjection(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	err := svc.db.Transaction(func(tx *gorm.DB) error {
		if _, err := svc.Append(tx, AppendEventInput{
			SessionID: session.ID, Type: "run.started", Payload: map[string]any{"ok": true}, SessionStatus: "running",
		}); err != nil {
			return err
		}
		return errForceRollback
	})
	if !errors.Is(err, errForceRollback) {
		t.Fatal(err)
	}
	if got := readLastSeq(t, svc.db, session.ID); got != 0 {
		t.Fatalf("last_seq=%d, want 0", got)
	}
	if got := countAgentEvents(t, svc.db, session.ID); got != 0 {
		t.Fatalf("回滚后事件数=%d, want 0", got)
	}
	var stored store.AgentSession
	if err := svc.db.First(&stored, session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != session.Status {
		t.Fatalf("回滚后 SessionStatus=%q, want %q", stored.Status, session.Status)
	}
}

func TestAppendEventUsesCallerTransaction(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	tx := svc.db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	event, err := svc.Append(tx, AppendEventInput{SessionID: session.ID, Type: "run.started", Payload: map[string]any{}})
	if err != nil {
		_ = tx.Rollback().Error
		t.Fatal(err)
	}
	if event.Seq != 1 {
		t.Fatalf("seq=%d, want 1", event.Seq)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("Append 不应自行提交外层事务: %v", err)
	}
	if got := readLastSeq(t, svc.db, session.ID); got != 1 {
		t.Fatalf("提交后 last_seq=%d, want 1", got)
	}
}

func TestConcurrentAgentEventSequence(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	const eventCount = 16
	start := make(chan struct{})
	errs := make(chan error, eventCount)
	var wg sync.WaitGroup
	for i := 0; i < eventCount; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs <- svc.db.Transaction(func(tx *gorm.DB) error {
				_, err := svc.Append(tx, AppendEventInput{
					SessionID: session.ID, Type: "assistant.message", Payload: map[string]any{"index": i},
				})
				return err
			})
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("并发追加失败: %v", err)
		}
	}
	var events []store.AgentEvent
	if err := svc.db.Where("session_id = ?", session.ID).Order("seq ASC").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) != eventCount {
		t.Fatalf("事件数=%d, want %d", len(events), eventCount)
	}
	seen := make(map[int64]bool, eventCount)
	for i, event := range events {
		want := int64(i + 1)
		if event.Seq != want || seen[event.Seq] {
			t.Fatalf("seq 不连续或重复: index=%d seq=%d events=%+v", i, event.Seq, events)
		}
		seen[event.Seq] = true
	}
	if got := readLastSeq(t, svc.db, session.ID); got != eventCount {
		t.Fatalf("last_seq=%d, want %d", got, eventCount)
	}
}

func TestAppendEventProjectsOnlyExplicitStatuses(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	run := createAgentRunForEvent(t, svc.db, session.ID)
	event := appendCommittedEvent(t, svc, AppendEventInput{
		SessionID: session.ID, RunID: &run.ID, Type: "run.started",
		Payload: map[string]any{"z": 1, "a": "first"}, RunStatus: "running",
	})
	if event.RunID == nil || *event.RunID != run.ID || event.PayloadJSON != `{"a":"first","z":1}` {
		t.Fatalf("持久事件异常: %+v", event)
	}
	var storedSession store.AgentSession
	var storedRun store.AgentRun
	if err := svc.db.First(&storedSession, session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.First(&storedRun, run.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedSession.Status != "idle" || storedRun.Status != "running" {
		t.Fatalf("空 SessionStatus 不应隐式迁移: session=%q run=%q", storedSession.Status, storedRun.Status)
	}

	appendCommittedEvent(t, svc, AppendEventInput{
		SessionID: session.ID, RunID: &run.ID, Type: "approval.requested", Payload: map[string]any{},
		SessionStatus: "waiting_approval", RunStatus: "waiting_approval",
	})
	if err := svc.db.First(&storedSession, session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.First(&storedRun, run.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedSession.Status != "waiting_approval" || storedRun.Status != "waiting_approval" || storedSession.LastSeq != 2 {
		t.Fatalf("显式投影异常: session=%+v run=%+v", storedSession, storedRun)
	}
}

func TestAppendEventRejectsInvalidInputAndCrossSessionRun(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	otherView := createAgentSessionForTest(t, NewAgentSessionService(svc.db), session.AgentID, nil, "request-event-0002")
	otherRun := createAgentRunForEvent(t, svc.db, otherView.ID)
	tests := []struct {
		name string
		in   AppendEventInput
	}{
		{name: "空类型", in: AppendEventInput{SessionID: session.ID, Payload: map[string]any{}}},
		{name: "RunStatus 缺少 RunID", in: AppendEventInput{SessionID: session.ID, Type: "run.started", Payload: map[string]any{}, RunStatus: "running"}},
		{name: "无法序列化 Payload", in: AppendEventInput{SessionID: session.ID, Type: "run.started", Payload: func() {}}},
		{name: "跨 Session Run", in: AppendEventInput{SessionID: session.ID, RunID: &otherRun.ID, Type: "run.started", Payload: map[string]any{}, RunStatus: "running"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := svc.db.Transaction(func(tx *gorm.DB) error {
				_, err := svc.Append(tx, tt.in)
				return err
			})
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v, want ErrInvalidArgument", err)
			}
		})
	}
	if got := readLastSeq(t, svc.db, session.ID); got != 0 {
		t.Fatalf("非法输入推进了 last_seq=%d", got)
	}
	if got := countAgentEvents(t, svc.db, session.ID); got != 0 {
		t.Fatalf("非法输入写入事件数=%d", got)
	}
	var run store.AgentRun
	if err := svc.db.First(&run, otherRun.ID).Error; err != nil {
		t.Fatal(err)
	}
	if run.Status != "queued" {
		t.Fatalf("跨 Session Run 被投影为 %q", run.Status)
	}
}

func TestAppendEventUniqueConflictDoesNotSkipSequence(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	existing := store.AgentEvent{ID: store.NewID(), SessionID: session.ID, Seq: 1, Type: "existing", PayloadJSON: "{}", CreatedAt: time.Now()}
	if err := svc.db.Create(&existing).Error; err != nil {
		t.Fatal(err)
	}
	err := svc.db.Transaction(func(tx *gorm.DB) error {
		_, err := svc.Append(tx, AppendEventInput{SessionID: session.ID, Type: "conflicting", Payload: map[string]any{}})
		return err
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err=%v, want ErrConflict", err)
	}
	if got := readLastSeq(t, svc.db, session.ID); got != 0 {
		t.Fatalf("唯一冲突后 last_seq=%d, want 0", got)
	}
	if got := countAgentEvents(t, svc.db, session.ID); got != 1 {
		t.Fatalf("唯一冲突不得跳号继续或覆盖事件, count=%d", got)
	}
	var types []string
	if err := svc.db.Model(&store.AgentEvent{}).Where("session_id = ?", session.ID).Pluck("type", &types).Error; err != nil {
		t.Fatal(err)
	}
	if len(types) != 1 || types[0] != "existing" {
		t.Fatalf("已有事件被修改: %v", types)
	}
}

func TestAppendEventRejectsMissingSessionAndRun(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	missingRunID := store.NewID()
	tests := []AppendEventInput{
		{SessionID: store.NewID(), Type: "run.started", Payload: map[string]any{}},
		{SessionID: session.ID, RunID: &missingRunID, Type: "run.started", Payload: map[string]any{}},
	}
	for i, in := range tests {
		t.Run(fmt.Sprintf("missing-%d", i), func(t *testing.T) {
			err := svc.db.Transaction(func(tx *gorm.DB) error {
				_, err := svc.Append(tx, in)
				return err
			})
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("err=%v, want ErrNotFound", err)
			}
		})
	}
}

func TestAppendEventReplayAuthorizationOrderingAndBounds(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	for i := 0; i < 3; i++ {
		appendCommittedEvent(t, svc, AppendEventInput{
			SessionID: session.ID, Type: "assistant.message", Payload: map[string]any{"index": i},
		})
	}
	page, err := svc.Replay(agentAdminIdentity(), session.ID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].Seq != 2 || page[0].Type != "assistant.message" {
		t.Fatalf("Replay 分页或排序异常: %+v", page)
	}
	readDenied := &Identity{UserID: 1, Source: SourceAPI, Scopes: []string{"cases:write"}}
	if _, err := svc.Replay(nil, session.ID, 0, 10); !errors.Is(err, ErrForbidden) {
		t.Fatalf("nil actor err=%v, want ErrForbidden", err)
	}
	if _, err := svc.Replay(readDenied, session.ID, 0, 10); !errors.Is(err, ErrForbidden) {
		t.Fatalf("缺少 cases:read err=%v, want ErrForbidden", err)
	}
	if _, err := svc.Replay(agentAdminIdentity(), session.ID, -1, 10); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("负 afterSeq err=%v, want ErrInvalidArgument", err)
	}
	if _, err := svc.Replay(agentAdminIdentity(), session.ID, 0, -1); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("负 limit err=%v, want ErrInvalidArgument", err)
	}
	if _, err := svc.Replay(agentAdminIdentity(), store.NewID(), 0, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("未知 Session err=%v, want ErrNotFound", err)
	}
}

func TestAppendEventReplayLimitDefaultsAndCaps(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	events := make([]store.AgentEvent, 505)
	now := time.Now()
	for i := range events {
		events[i] = store.AgentEvent{
			ID: store.NewID(), SessionID: session.ID, Seq: int64(i + 1), Type: "bulk",
			PayloadJSON: "{}", CreatedAt: now,
		}
	}
	if err := svc.db.CreateInBatches(&events, 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.AgentSession{}).Where("id = ?", session.ID).Update("last_seq", len(events)).Error; err != nil {
		t.Fatal(err)
	}
	defaultPage, err := svc.Replay(agentAdminIdentity(), session.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(defaultPage) != 100 || defaultPage[0].Seq != 1 || defaultPage[99].Seq != 100 {
		t.Fatalf("默认 limit 应为 100: len=%d first=%+v last=%+v", len(defaultPage), defaultPage[0], defaultPage[len(defaultPage)-1])
	}
	cappedPage, err := svc.Replay(agentAdminIdentity(), session.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(cappedPage) != 500 || cappedPage[0].Seq != 1 || cappedPage[499].Seq != 500 {
		t.Fatalf("最大 limit 应为 500: len=%d", len(cappedPage))
	}
	tail, err := svc.Replay(agentAdminIdentity(), session.ID, 500, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(tail) != 5 || tail[0].Seq != 501 || tail[4].Seq != 505 {
		t.Fatalf("afterSeq 边界异常: %+v", tail)
	}
}

func TestAppendEventReplayReadsOnlyCommittedRows(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	tx := svc.db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	if _, err := svc.Append(tx, AppendEventInput{SessionID: session.ID, Type: "run.started", Payload: map[string]any{}}); err != nil {
		_ = tx.Rollback().Error
		t.Fatal(err)
	}
	beforeCommit, err := svc.Replay(agentAdminIdentity(), session.ID, 0, 10)
	if err != nil {
		_ = tx.Rollback().Error
		t.Fatal(err)
	}
	if len(beforeCommit) != 0 {
		_ = tx.Rollback().Error
		t.Fatalf("Replay 读到未提交事件: %+v", beforeCommit)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	afterRollback, err := svc.Replay(agentAdminIdentity(), session.ID, 0, 10)
	if err != nil || len(afterRollback) != 0 {
		t.Fatalf("回滚后 Replay 应仍为空: events=%+v err=%v", afterRollback, err)
	}
	appendCommittedEvent(t, svc, AppendEventInput{SessionID: session.ID, Type: "run.started", Payload: map[string]any{}})
	afterCommit, err := svc.Replay(agentAdminIdentity(), session.ID, 0, 10)
	if err != nil || len(afterCommit) != 1 || afterCommit[0].Seq != 1 {
		t.Fatalf("提交后 Replay 异常: events=%+v err=%v", afterCommit, err)
	}
}

func assertNoAgentEventMessage(t *testing.T, sub *AgentEventSubscription) {
	t.Helper()
	select {
	case message, ok := <-sub.Events:
		t.Fatalf("不应提前收到 Broker 消息: message=%+v ok=%v", message, ok)
	default:
	}
}

func TestAgentEventBrokerPublishesOnlyAfterExplicitCommittedCall(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	sub := svc.Subscribe(session.ID, 1)
	defer svc.Unsubscribe(sub)
	tx := svc.db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	if _, err := svc.Append(tx, AppendEventInput{SessionID: session.ID, Type: "run.started", Payload: map[string]any{}}); err != nil {
		_ = tx.Rollback().Error
		t.Fatal(err)
	}
	assertNoAgentEventMessage(t, sub)
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	assertNoAgentEventMessage(t, sub)

	committed := appendCommittedEvent(t, svc, AppendEventInput{SessionID: session.ID, Type: "run.started", Payload: map[string]any{}})
	assertNoAgentEventMessage(t, sub)
	svc.PublishCommitted(committed)
	select {
	case message := <-sub.Events:
		if message.Kind != "agent_event" || message.Event == nil || message.Event.Seq != committed.Seq || message.Delta != nil {
			t.Fatalf("提交后消息异常: %+v", message)
		}
	case <-time.After(time.Second):
		t.Fatal("显式 PublishCommitted 后未收到事件")
	}
}

func TestAgentEventBrokerClosesSlowSubscriberAndReplayRecovers(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	slow := svc.Subscribe(session.ID, 1)
	fast := svc.Subscribe(session.ID, 4)
	defer svc.Unsubscribe(fast)
	first := appendCommittedEvent(t, svc, AppendEventInput{SessionID: session.ID, Type: "assistant.message", Payload: map[string]any{"n": 1}})
	second := appendCommittedEvent(t, svc, AppendEventInput{SessionID: session.ID, Type: "assistant.message", Payload: map[string]any{"n": 2}})
	svc.PublishCommitted(first)
	published := make(chan struct{})
	go func() {
		svc.PublishCommitted(second)
		close(published)
	}()
	select {
	case <-published:
	case <-time.After(time.Second):
		t.Fatal("慢订阅者阻塞了 PublishCommitted")
	}
	message, ok := <-slow.Events
	if !ok || message.Event == nil || message.Event.Seq != first.Seq {
		t.Fatalf("慢订阅者未保留关闭前已缓冲事件: message=%+v ok=%v", message, ok)
	}
	if _, ok := <-slow.Events; ok {
		t.Fatal("订阅缓冲区满后应关闭订阅以要求重放")
	}
	svc.Unsubscribe(slow)
	svc.Unsubscribe(slow)
	for i, want := range []int64{first.Seq, second.Seq} {
		select {
		case message := <-fast.Events:
			if message.Event == nil || message.Event.Seq != want {
				t.Fatalf("健康订阅者第 %d 条消息异常: %+v", i, message)
			}
		case <-time.After(time.Second):
			t.Fatal("健康订阅者不应被慢订阅者影响")
		}
	}
	assertNoAgentEventMessage(t, fast)
	replayed, err := svc.Replay(agentAdminIdentity(), session.ID, 0, 10)
	if err != nil || len(replayed) != 2 || replayed[0].Seq != first.Seq || replayed[1].Seq != second.Seq {
		t.Fatalf("慢订阅关闭后应通过 Replay 补齐: events=%+v err=%v", replayed, err)
	}
}

func TestAgentEventBrokerDeltaHasNoSequenceOrPersistence(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	sub := svc.Subscribe(session.ID, 1)
	defer svc.Unsubscribe(sub)
	svc.PublishDelta(AgentEventDelta{SessionID: session.ID, RunID: 42, Delta: "token"})
	select {
	case message := <-sub.Events:
		if message.Kind != "assistant_delta" || message.Delta == nil || message.Event != nil {
			t.Fatalf("delta 与 committed event 混用: %+v", message)
		}
		if message.Delta.SessionID != session.ID || message.Delta.RunID != 42 || message.Delta.Delta != "token" || message.Delta.CreatedAt.IsZero() {
			t.Fatalf("delta 内容异常: %+v", message.Delta)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到实时 delta")
	}
	if got := readLastSeq(t, svc.db, session.ID); got != 0 {
		t.Fatalf("delta 占用了持久 seq: %d", got)
	}
	if got := countAgentEvents(t, svc.db, session.ID); got != 0 {
		t.Fatalf("delta 写入了数据库事件: %d", got)
	}
	replayed, err := svc.Replay(agentAdminIdentity(), session.ID, 0, 10)
	if err != nil || len(replayed) != 0 {
		t.Fatalf("delta 不应进入 Replay: events=%+v err=%v", replayed, err)
	}
}

func TestAgentEventBrokerConcurrentUnsubscribeAndPublish(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	sub := svc.Subscribe(session.ID, 1)
	event := appendCommittedEvent(t, svc, AppendEventInput{SessionID: session.ID, Type: "assistant.message", Payload: map[string]any{}})
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 100; j++ {
				svc.PublishCommitted(event)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		svc.Unsubscribe(sub)
	}()
	close(start)
	wg.Wait()
	svc.Unsubscribe(sub)
	for {
		select {
		case _, ok := <-sub.Events:
			if !ok {
				return
			}
		case <-time.After(time.Second):
			t.Fatal("并发 Unsubscribe/Publish 后订阅未关闭")
		}
	}
}

func TestAppendEventRejectsDirectDBWithoutAnyWrites(t *testing.T) {
	t.Run("正常输入", func(t *testing.T) {
		svc, session := newEventServiceWithSession(t)
		run := createAgentRunForEvent(t, svc.db, session.ID)
		event, err := svc.Append(svc.db, AppendEventInput{
			SessionID: session.ID, RunID: &run.ID, Type: "run.started", Payload: map[string]any{},
			SessionStatus: "running", RunStatus: "running",
		})
		if event != nil || !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("直接传 svc.db 应在写入前拒绝: event=%+v err=%v", event, err)
		}
		if got := readLastSeq(t, svc.db, session.ID); got != 0 {
			t.Errorf("非事务调用推进 last_seq=%d", got)
		}
		if got := countAgentEvents(t, svc.db, session.ID); got != 0 {
			t.Errorf("非事务调用写入事件数=%d", got)
		}
		var storedSession store.AgentSession
		var storedRun store.AgentRun
		if err := svc.db.First(&storedSession, session.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := svc.db.First(&storedRun, run.ID).Error; err != nil {
			t.Fatal(err)
		}
		if storedSession.Status != "idle" || storedRun.Status != "queued" {
			t.Errorf("非事务调用修改投影: session=%q run=%q", storedSession.Status, storedRun.Status)
		}
	})

	t.Run("预置唯一冲突", func(t *testing.T) {
		svc, session := newEventServiceWithSession(t)
		existing := store.AgentEvent{ID: store.NewID(), SessionID: session.ID, Seq: 1, Type: "existing", PayloadJSON: "{}", CreatedAt: time.Now()}
		if err := svc.db.Create(&existing).Error; err != nil {
			t.Fatal(err)
		}
		event, err := svc.Append(svc.db, AppendEventInput{
			SessionID: session.ID, Type: "conflicting", Payload: map[string]any{}, SessionStatus: "running",
		})
		if event != nil || !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("唯一冲突前就应拒绝非事务 DB: event=%+v err=%v", event, err)
		}
		if got := readLastSeq(t, svc.db, session.ID); got != 0 {
			t.Errorf("非事务冲突留下 seq 缺口: last_seq=%d", got)
		}
		if got := countAgentEvents(t, svc.db, session.ID); got != 1 {
			t.Errorf("非事务冲突写入或删除事件: count=%d", got)
		}
		var stored store.AgentSession
		if err := svc.db.First(&stored, session.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != "idle" {
			t.Errorf("非事务冲突修改 SessionStatus=%q", stored.Status)
		}
	})
}

func TestAppendEventAcceptsPreparedStatementTransaction(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	preparedDB := svc.db.Session(&gorm.Session{PrepareStmt: true})
	if err := preparedDB.Transaction(func(tx *gorm.DB) error {
		_, err := svc.Append(tx, AppendEventInput{SessionID: session.ID, Type: "run.started", Payload: map[string]any{}})
		return err
	}); err != nil {
		t.Fatalf("prepared statement 合法事务应可用: %v", err)
	}
	if got := readLastSeq(t, svc.db, session.ID); got != 1 {
		t.Fatalf("prepared statement 事务未提交事件序号: %d", got)
	}
}

func TestAgentEventBrokerEventMessagesAreIsolated(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	firstSub := svc.Subscribe(session.ID, 1)
	secondSub := svc.Subscribe(session.ID, 1)
	defer svc.Unsubscribe(firstSub)
	defer svc.Unsubscribe(secondSub)
	runID := int64(42)
	original := &store.AgentEvent{SessionID: session.ID, RunID: &runID, Type: "original", PayloadJSON: `{"value":"original"}`}
	svc.PublishCommitted(original)
	original.Type = "caller-changed"
	*original.RunID = 100
	first := <-firstSub.Events
	second := <-secondSub.Events
	if first.Event == original || second.Event == original || first.Event == second.Event {
		t.Fatal("Event 消息与调用方或其他订阅者共享指针")
	}
	first.Event.Type = "subscriber-changed"
	*first.Event.RunID = 200
	first.Event.PayloadJSON = `{"value":"subscriber-changed"}`
	if second.Event.Type != "original" || second.Event.RunID == nil || *second.Event.RunID != 42 || second.Event.PayloadJSON != `{"value":"original"}` {
		t.Fatalf("一个订阅者修改污染另一订阅者: %+v", second.Event)
	}
	if original.Type != "caller-changed" || *original.RunID != 100 {
		t.Fatalf("订阅者修改污染调用方原 Event: %+v", original)
	}
}

func TestAgentEventBrokerDeltaMessagesAreIsolated(t *testing.T) {
	svc, session := newEventServiceWithSession(t)
	firstSub := svc.Subscribe(session.ID, 1)
	secondSub := svc.Subscribe(session.ID, 1)
	defer svc.Unsubscribe(firstSub)
	defer svc.Unsubscribe(secondSub)
	original := AgentEventDelta{SessionID: session.ID, RunID: 42, Delta: "original"}
	svc.PublishDelta(original)
	original.Delta = "caller-changed"
	original.RunID = 100
	first := <-firstSub.Events
	second := <-secondSub.Events
	if first.Delta == second.Delta {
		t.Fatal("Delta 消息在订阅者之间共享指针")
	}
	first.Delta.Delta = "subscriber-changed"
	first.Delta.RunID = 200
	if second.Delta.Delta != "original" || second.Delta.RunID != 42 {
		t.Fatalf("一个订阅者修改污染另一订阅者: %+v", second.Delta)
	}
	if original.Delta != "caller-changed" || original.RunID != 100 {
		t.Fatalf("订阅者修改污染调用方原 Delta: %+v", original)
	}
}
