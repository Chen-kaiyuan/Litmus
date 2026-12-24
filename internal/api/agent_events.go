package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const (
	agentEventStreamBuffer    = 64
	agentEventStreamPageSize  = 500
	agentEventStreamPending   = 256
	agentEventHeartbeatPeriod = 15 * time.Second
)

func agentEventsUnavailable(c *gin.Context) {
	c.JSON(http.StatusServiceUnavailable, Error{Message: "agent_events_unavailable"})
}

func parseAgentEventSessionID(sessionID Id) (int64, error) {
	id := int64(sessionID)
	if id <= 0 {
		return 0, fmt.Errorf("session ID 格式非法")
	}
	return id, nil
}

func agentEventCursor(afterSeq *int64, lastEventID *string) (int64, error) {
	if afterSeq != nil {
		if *afterSeq < 0 {
			return 0, fmt.Errorf("after_seq 不能为负数")
		}
		return *afterSeq, nil
	}
	if lastEventID == nil {
		return 0, nil
	}
	cursor, err := strconv.ParseInt(*lastEventID, 10, 64)
	if err != nil || cursor < 0 {
		return 0, fmt.Errorf("Last-Event-ID 必须是非负整数")
	}
	return cursor, nil
}

func agentEventInfoOf(event *store.AgentEvent) (AgentEventInfo, error) {
	decoder := json.NewDecoder(strings.NewReader(event.PayloadJSON))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return AgentEventInfo{}, fmt.Errorf("解析 Agent Event Payload: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("存在多个 JSON 值")
		}
		return AgentEventInfo{}, fmt.Errorf("解析 Agent Event Payload: %w", err)
	}
	var runID *Id
	if event.RunID != nil {
		id := store.ID(*event.RunID)
		runID = &id
	}
	return AgentEventInfo{
		Id: store.ID(event.ID), Kind: AgentEvent, Payload: payload,
		RunId: runID, Seq: event.Seq, SessionId: store.ID(event.SessionID),
		Type: event.Type, CreatedAt: event.CreatedAt,
	}, nil
}

func writeAgentEventFrame(w io.Writer, event *store.AgentEvent) error {
	if strings.ContainsAny(event.Type, "\r\n") {
		return fmt.Errorf("Agent Event 类型包含换行")
	}
	info, err := agentEventInfoOf(event)
	if err != nil {
		return err
	}
	data, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("序列化 Agent Event: %w", err)
	}
	_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.Seq, event.Type, data)
	return err
}

// ListAgentEvents GET /api/v1/agent-sessions/{sessionId}/events。
func (s *Server) ListAgentEvents(c *gin.Context, sessionID Id, params ListAgentEventsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	if s.AgentEvents == nil {
		agentEventsUnavailable(c)
		return
	}
	id, err := parseAgentEventSessionID(sessionID)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	afterSeq := int64(0)
	if params.AfterSeq != nil {
		afterSeq = *params.AfterSeq
	}
	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	if afterSeq < 0 || limit < 0 {
		c.JSON(http.StatusBadRequest, Error{Message: "after_seq 和 limit 不能为负数"})
		return
	}
	events, err := s.AgentEvents.ReplayContext(c.Request.Context(), middleware.GetIdentity(c), id, afterSeq, limit)
	if err != nil {
		if c.Request.Context().Err() != nil {
			return
		}
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	items := make([]AgentEventInfo, 0, len(events))
	for i := range events {
		info, err := agentEventInfoOf(&events[i])
		if err != nil {
			s.internalError(c, err)
			return
		}
		items = append(items, info)
	}
	c.JSON(http.StatusOK, AgentEventListResponse{Items: items})
}

type agentEventStreamState struct {
	ctx       context.Context
	events    *service.AgentEventService
	actor     *service.Identity
	sessionID int64
	lastSeq   int64
	pending   map[int64]*store.AgentEvent
	write     func(*store.AgentEvent) error
}

func (s *agentEventStreamState) emit(event *store.AgentEvent) error {
	if err := s.write(event); err != nil {
		return err
	}
	s.lastSeq = event.Seq
	return nil
}

func (s *agentEventStreamState) drainPending() error {
	for {
		event, ok := s.pending[s.lastSeq+1]
		if !ok {
			return nil
		}
		if err := s.emit(event); err != nil {
			return err
		}
		delete(s.pending, event.Seq)
	}
}

func (s *agentEventStreamState) replay() error {
	if err := s.drainPending(); err != nil {
		return err
	}
	for {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		events, err := s.events.ReplayContext(s.ctx, s.actor, s.sessionID, s.lastSeq, agentEventStreamPageSize)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		for i := range events {
			event := &events[i]
			if event.Seq <= s.lastSeq {
				continue
			}
			if event.Seq != s.lastSeq+1 {
				pending := *event
				s.pending[event.Seq] = &pending
				return nil
			}
			if err := s.emit(event); err != nil {
				return err
			}
			if err := s.drainPending(); err != nil {
				return err
			}
		}
		if len(events) < agentEventStreamPageSize {
			return nil
		}
	}
}

func (s *agentEventStreamState) addLive(event *store.AgentEvent) error {
	if event.SessionID != s.sessionID || event.Seq <= s.lastSeq {
		return nil
	}
	if _, ok := s.pending[event.Seq]; !ok {
		if len(s.pending) >= agentEventStreamPending {
			clear(s.pending)
			return s.replay()
		}
		pending := *event
		s.pending[event.Seq] = &pending
	}
	if err := s.drainPending(); err != nil {
		return err
	}
	if len(s.pending) > 0 {
		return s.replay()
	}
	return nil
}

func logAgentEventStreamError(c *gin.Context, err error) {
	if err != nil && c.Request.Context().Err() == nil {
		slog.Error("Agent Event 流中断", "err", err, "path", c.Request.URL.Path)
	}
}

// StreamAgentEvents GET /api/v1/agent-sessions/{sessionId}/events/stream。
func (s *Server) StreamAgentEvents(c *gin.Context, sessionID Id, params StreamAgentEventsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	if s.AgentEvents == nil {
		agentEventsUnavailable(c)
		return
	}
	id, err := parseAgentEventSessionID(sessionID)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	afterSeq, err := agentEventCursor(params.AfterSeq, params.LastEventID)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		return
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, Error{Message: "当前连接不支持事件流"})
		return
	}
	actor := middleware.GetIdentity(c)
	sub := s.AgentEvents.Subscribe(id, agentEventStreamBuffer)
	defer func() { s.AgentEvents.Unsubscribe(sub) }()
	// 订阅先于首次数据库读取，鉴权与项目边界仍由 Replay 统一执行。
	if _, err := s.AgentEvents.ReplayContext(c.Request.Context(), actor, id, afterSeq, 1); err != nil {
		if c.Request.Context().Err() != nil {
			return
		}
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(c.Writer, "retry: 3000\n\n"); err != nil {
		return
	}
	flusher.Flush()

	state := agentEventStreamState{
		ctx: c.Request.Context(), events: s.AgentEvents, actor: actor, sessionID: id,
		lastSeq: afterSeq, pending: make(map[int64]*store.AgentEvent),
	}
	state.write = func(event *store.AgentEvent) error {
		if err := writeAgentEventFrame(c.Writer, event); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	if err := state.replay(); err != nil {
		logAgentEventStreamError(c, err)
		return
	}

	ticker := time.NewTicker(agentEventHeartbeatPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			if len(state.pending) > 0 {
				if err := state.replay(); err != nil {
					logAgentEventStreamError(c, err)
					return
				}
			}
			if _, err := io.WriteString(c.Writer, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case message, open := <-sub.Events:
			if !open {
				s.AgentEvents.Unsubscribe(sub)
				sub = s.AgentEvents.Subscribe(id, agentEventStreamBuffer)
				if err := state.replay(); err != nil {
					logAgentEventStreamError(c, err)
					return
				}
				continue
			}
			if message.Kind == "assistant_delta" {
				delta := message.Delta
				if delta == nil || delta.SessionID != id || delta.RunID <= 0 {
					continue
				}
				info := AssistantDeltaInfo{
					CreatedAt: delta.CreatedAt, Delta: delta.Delta, Kind: AssistantDeltaInfoKindAssistantDelta,
					RunId: store.ID(delta.RunID), SessionId: store.ID(delta.SessionID), Type: AssistantDeltaInfoTypeAssistantDelta,
				}
				data, err := json.Marshal(info)
				if err != nil {
					continue
				}
				if _, err := fmt.Fprintf(c.Writer, "event: assistant.delta\ndata: %s\n\n", data); err != nil {
					logAgentEventStreamError(c, err)
					return
				}
				flusher.Flush()
				continue
			}
			if message.Kind != "agent_event" || message.Event == nil {
				continue
			}
			if err := state.addLive(message.Event); err != nil {
				logAgentEventStreamError(c, err)
				return
			}
		}
	}
}
