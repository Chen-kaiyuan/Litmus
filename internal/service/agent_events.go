package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type AppendEventInput struct {
	SessionID     int64
	RunID         *int64
	Type          string
	Payload       any
	SessionStatus string
	RunStatus     string
}

type AgentEventDelta struct {
	SessionID int64
	RunID     int64
	Delta     string
	CreatedAt time.Time
}

type AgentEventMessage struct {
	Kind  string
	Event *store.AgentEvent
	Delta *AgentEventDelta
}

type AgentEventSubscription struct {
	Events    <-chan AgentEventMessage
	sessionID int64
	id        uint64
	events    chan AgentEventMessage
}

type AgentEventService struct {
	db                 *gorm.DB
	now                func() time.Time
	mu                 sync.Mutex
	subscriptions      map[int64]map[uint64]*AgentEventSubscription
	nextSubscriptionID uint64
}

func NewAgentEventService(db *gorm.DB) *AgentEventService {
	return &AgentEventService{db: db, now: time.Now}
}

func (s *AgentEventService) timestamp() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func normalizeAppendEventInput(in AppendEventInput) (string, error) {
	if in.SessionID <= 0 || (in.RunID != nil && *in.RunID <= 0) || strings.TrimSpace(in.Type) == "" || len([]rune(in.Type)) > 128 {
		return "", fmt.Errorf("%w: session_id、run_id 或事件类型非法", ErrInvalidArgument)
	}
	if in.RunStatus != "" && in.RunID == nil {
		return "", fmt.Errorf("%w: 更新 Run 状态必须提供 run_id", ErrInvalidArgument)
	}
	payload, err := json.Marshal(in.Payload)
	if err != nil {
		return "", fmt.Errorf("%w: 事件 Payload 不是可序列化 JSON", ErrInvalidArgument)
	}
	return string(payload), nil
}

func agentEventUniqueConflict(err error) bool {
	var stateErr sqlStateError
	if errors.As(err, &stateErr) && stateErr.SQLState() == "23505" {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint") || strings.Contains(message, "duplicate key")
}

// Append 只在调用方事务内追加事件；调用方必须在事务成功返回后自行发布返回的事件。
func (s *AgentEventService) Append(tx *gorm.DB, in AppendEventInput) (*store.AgentEvent, error) {
	if tx == nil || tx.Statement == nil || tx.Statement.ConnPool == nil {
		return nil, fmt.Errorf("%w: 必须提供调用方事务", ErrInvalidArgument)
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return nil, fmt.Errorf("%w: 必须提供真实事务而非普通数据库连接", ErrInvalidArgument)
	}
	payloadJSON, err := normalizeAppendEventInput(in)
	if err != nil {
		return nil, err
	}

	query := tx
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var session store.AgentSession
	err = query.Select("id", "last_seq").Where("id = ?", in.SessionID).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("锁定 Agent Session: %w", err)
	}
	if in.RunID != nil {
		var run store.AgentRun
		err = tx.Select("id", "session_id").Where("id = ?", *in.RunID).Take(&run).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("查询事件 Agent Run: %w", err)
		}
		if run.SessionID != in.SessionID {
			return nil, fmt.Errorf("%w: Run 不属于指定 Session", ErrInvalidArgument)
		}
	}

	now := s.timestamp()
	updates := map[string]any{
		"last_seq":   gorm.Expr("last_seq + 1"),
		"updated_at": now,
	}
	if in.SessionStatus != "" {
		updates["status"] = in.SessionStatus
	}
	result := tx.Model(&store.AgentSession{}).
		Where("id = ? AND last_seq = ?", in.SessionID, session.LastSeq).
		Updates(updates)
	if result.Error != nil {
		return nil, fmt.Errorf("推进 Agent Session 事件序号: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return nil, fmt.Errorf("%w: Agent Session 事件序号已变化", ErrConflict)
	}
	var nextSeq int64
	if err := tx.Table("agent_sessions").Select("last_seq").Where("id = ?", in.SessionID).Scan(&nextSeq).Error; err != nil {
		return nil, fmt.Errorf("读回 Agent Session 事件序号: %w", err)
	}

	event := &store.AgentEvent{
		SessionID: in.SessionID, Seq: nextSeq, RunID: in.RunID, Type: in.Type,
		PayloadJSON: payloadJSON, CreatedAt: now,
	}
	if err := tx.Create(event).Error; err != nil {
		if agentEventUniqueConflict(err) {
			return nil, fmt.Errorf("%w: Agent Session 事件序号冲突", ErrConflict)
		}
		return nil, fmt.Errorf("持久化 Agent Event: %w", err)
	}
	if in.RunStatus != "" {
		result := tx.Model(&store.AgentRun{}).
			Where("id = ? AND session_id = ?", *in.RunID, in.SessionID).
			Updates(map[string]any{"status": in.RunStatus, "updated_at": now})
		if result.Error != nil {
			return nil, fmt.Errorf("更新 Agent Run 投影: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return nil, fmt.Errorf("%w: Agent Run 投影冲突", ErrConflict)
		}
	}
	return event, nil
}

// Replay 重新鉴权后只从服务数据库连接读取已提交事件，不使用任何未提交事务句柄。
func (s *AgentEventService) Replay(actor *Identity, sessionID, afterSeq int64, limit int) ([]store.AgentEvent, error) {
	return s.ReplayContext(context.Background(), actor, sessionID, afterSeq, limit)
}

// ReplayContext 与 Replay 相同，并在请求取消时中断数据库读取。
func (s *AgentEventService) ReplayContext(ctx context.Context, actor *Identity, sessionID, afterSeq int64, limit int) ([]store.AgentEvent, error) {
	if sessionID <= 0 || afterSeq < 0 || limit < 0 {
		return nil, fmt.Errorf("%w: session_id、after_seq 或 limit 非法", ErrInvalidArgument)
	}
	if limit == 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	db := s.db.WithContext(ctx)
	var session store.AgentSession
	err := db.Select("id", "project_id").Where("id = ?", sessionID).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询 Replay Agent Session: %w", err)
	}
	if err := authorizeProjectResource(db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	events := make([]store.AgentEvent, 0)
	if err := db.Where("session_id = ? AND seq > ?", sessionID, afterSeq).
		Order("seq ASC").Limit(limit).Find(&events).Error; err != nil {
		return nil, fmt.Errorf("重放 Agent Event: %w", err)
	}
	return events, nil
}

// Subscribe 返回有界订阅；缓冲满时发布会关闭该订阅，调用方应通过 Replay 补齐。
func (s *AgentEventService) Subscribe(sessionID int64, capacity ...int) *AgentEventSubscription {
	buffer := 16
	if len(capacity) > 0 && capacity[0] > 0 {
		buffer = capacity[0]
	}
	events := make(chan AgentEventMessage, buffer)
	sub := &AgentEventSubscription{sessionID: sessionID, Events: events, events: events}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subscriptions == nil {
		s.subscriptions = make(map[int64]map[uint64]*AgentEventSubscription)
	}
	s.nextSubscriptionID++
	sub.id = s.nextSubscriptionID
	if s.subscriptions[sessionID] == nil {
		s.subscriptions[sessionID] = make(map[uint64]*AgentEventSubscription)
	}
	s.subscriptions[sessionID][sub.id] = sub
	return sub
}

// Unsubscribe 幂等取消订阅；所有关闭与发布发送均在同一互斥锁下完成。
func (s *AgentEventService) Unsubscribe(sub *AgentEventSubscription) {
	if sub == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeSubscriptionLocked(sub)
}

func (s *AgentEventService) removeSubscriptionLocked(sub *AgentEventSubscription) {
	subscribers := s.subscriptions[sub.sessionID]
	current, ok := subscribers[sub.id]
	if !ok || current != sub {
		return
	}
	delete(subscribers, sub.id)
	close(sub.events)
	if len(subscribers) == 0 {
		delete(s.subscriptions, sub.sessionID)
	}
}

func cloneAgentEventMessage(message AgentEventMessage) AgentEventMessage {
	cloned := message
	if message.Event != nil {
		event := *message.Event
		if message.Event.RunID != nil {
			runID := *message.Event.RunID
			event.RunID = &runID
		}
		cloned.Event = &event
	}
	if message.Delta != nil {
		delta := *message.Delta
		cloned.Delta = &delta
	}
	return cloned
}

func (s *AgentEventService) publish(sessionID int64, message AgentEventMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, sub := range s.subscriptions[sessionID] {
		select {
		case sub.events <- cloneAgentEventMessage(message):
		default:
			delete(s.subscriptions[sessionID], id)
			close(sub.events)
		}
	}
	if len(s.subscriptions[sessionID]) == 0 {
		delete(s.subscriptions, sessionID)
	}
}

// PublishCommitted 只能由调用方在持久事务成功返回后调用；Append 本身绝不发布。
func (s *AgentEventService) PublishCommitted(event *store.AgentEvent) {
	if event == nil {
		return
	}
	eventCopy := *event
	if event.RunID != nil {
		runID := *event.RunID
		eventCopy.RunID = &runID
	}
	s.publish(event.SessionID, AgentEventMessage{Kind: "agent_event", Event: &eventCopy})
}

// PublishDelta 只发布进程内瞬时 delta，不分配 seq，也不访问数据库。
func (s *AgentEventService) PublishDelta(delta AgentEventDelta) {
	if delta.CreatedAt.IsZero() {
		delta.CreatedAt = s.timestamp()
	}
	s.publish(delta.SessionID, AgentEventMessage{Kind: "assistant_delta", Delta: &delta})
}
