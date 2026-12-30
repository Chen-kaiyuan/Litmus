package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type QueueAgentInstructionInput struct {
	Input           string `json:"input"`
	ClientRequestID string `json:"client_request_id"`
}

type AgentInstructionService struct {
	db     *gorm.DB
	events *AgentEventService
	now    func() time.Time
}

func NewAgentInstructionService(db *gorm.DB) *AgentInstructionService {
	return &AgentInstructionService{db: db, events: NewAgentEventService(db), now: time.Now}
}

func (s *AgentInstructionService) Queue(actor *Identity, sessionID int64, in QueueAgentInstructionInput) (*store.AgentSessionInstruction, error) {
	if actor == nil {
		return nil, ErrUnauthenticated
	}
	in.Input = strings.TrimSpace(in.Input)
	if sessionID <= 0 || in.Input == "" || len([]rune(in.Input)) > 65536 || len([]rune(in.ClientRequestID)) < 8 || len([]rune(in.ClientRequestID)) > 128 {
		return nil, fmt.Errorf("%w: session_id、input 或 client_request_id 非法", ErrInvalidArgument)
	}
	var result *store.AgentSessionInstruction
	var committed []*store.AgentEvent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		session, err := lockAgentRunSession(tx, sessionID)
		if err != nil {
			return err
		}
		if err := authorizeProjectResource(tx, actor, session.ProjectID, ResCases, ScopeWrite); err != nil {
			return err
		}
		if session.LatestRunID == nil {
			return fmt.Errorf("%w: Session 没有可接收补充指令的活跃 Run", ErrConflict)
		}
		run, err := lockAgentRun(tx, *session.LatestRunID)
		if err != nil {
			return err
		}
		var existing store.AgentSessionInstruction
		err = tx.Where("run_id = ? AND client_request_id = ?", run.ID, in.ClientRequestID).Take(&existing).Error
		if err == nil {
			if existing.Input != in.Input {
				return fmt.Errorf("%w: client_request_id 已用于不同补充指令", ErrConflict)
			}
			result = &existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if run.SessionID != session.ID || !containsAgentRunStatus(agentRunOpenStatuses, run.Status) {
			return fmt.Errorf("%w: 当前 Run 不可接收补充指令", ErrConflict)
		}
		now := s.now()
		row := store.AgentSessionInstruction{SessionID: session.ID, RunID: run.ID, ClientRequestID: in.ClientRequestID, Input: in.Input, Status: "queued", CreatedBy: actor.UserID, CreatedAt: now}
		if err := tx.Create(&row).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: 补充指令请求冲突", ErrConflict)
			}
			return err
		}
		event, err := s.events.Append(tx, AppendEventInput{SessionID: session.ID, RunID: &run.ID, Type: "instruction.queued", Payload: map[string]any{"instruction_id": row.ID, "input": row.Input, "client_request_id": row.ClientRequestID}})
		if err != nil {
			return err
		}
		committed = append(committed, event)
		result = &row
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, event := range committed {
		s.events.PublishCommitted(event)
	}
	return result, nil
}

// InjectNext moves exactly one queued instruction into the event stream. The model loop
// consumes it on the next rebuild and marks it delivered only after a model response arrives.
func (s *AgentInstructionService) InjectNext(runID, fencing int64) (*store.AgentSessionInstruction, error) {
	var result *store.AgentSessionInstruction
	var committed *store.AgentEvent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		run, err := lockAgentRun(tx, runID)
		if err != nil {
			return err
		}
		if run.FencingToken != fencing || !containsAgentRunStatus(agentRunOpenStatuses, run.Status) {
			return fmt.Errorf("%w: Run fencing 或状态已变化", ErrConflict)
		}
		var row store.AgentSessionInstruction
		err = tx.Where("run_id = ? AND status = ?", runID, "queued").Order("id ASC").Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			result = nil
			return nil
		}
		if err != nil {
			return err
		}
		now := s.now()
		res := tx.Model(&store.AgentSessionInstruction{}).Where("id = ? AND status = ?", row.ID, "queued").Updates(map[string]any{"status": "injected", "injected_at": &now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("%w: 补充指令已被其他执行器处理", ErrConflict)
		}
		row.Status, row.InjectedAt = "injected", &now
		event, err := s.events.Append(tx, AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "instruction.injected", Payload: map[string]any{"instruction_id": row.ID, "input": row.Input, "client_request_id": row.ClientRequestID}})
		if err != nil {
			return err
		}
		committed, result = event, &row
		return nil
	})
	if err != nil {
		return nil, err
	}
	if committed != nil {
		s.events.PublishCommitted(committed)
	}
	return result, nil
}

func (s *AgentInstructionService) MarkDelivered(runID, fencing int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	var committed []*store.AgentEvent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		run, err := lockAgentRun(tx, runID)
		if err != nil {
			return err
		}
		if run.FencingToken != fencing {
			return fmt.Errorf("%w: Run fencing 已变化", ErrConflict)
		}
		for _, id := range ids {
			now := s.now()
			res := tx.Model(&store.AgentSessionInstruction{}).Where("id = ? AND run_id = ? AND status = ?", id, runID, "injected").Updates(map[string]any{"status": "delivered", "delivered_at": &now})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				var current store.AgentSessionInstruction
				if err := tx.First(&current, id).Error; err != nil {
					return err
				}
				if current.Status != "delivered" {
					return fmt.Errorf("%w: 补充指令状态已变化", ErrConflict)
				}
				continue
			}
			event, err := s.events.Append(tx, AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "instruction.delivered", Payload: map[string]any{"instruction_id": id}})
			if err != nil {
				return err
			}
			committed = append(committed, event)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, event := range committed {
		s.events.PublishCommitted(event)
	}
	return nil
}

type AgentInstructionPage struct {
	Items  []store.AgentSessionInstruction `json:"items"`
	Total  int64                           `json:"total"`
	Limit  int                             `json:"limit"`
	Offset int                             `json:"offset"`
}

func (s *AgentInstructionService) List(actor *Identity, sessionID int64, limit, offset int) (*AgentInstructionPage, error) {
	if actor == nil {
		return nil, ErrUnauthenticated
	}
	if sessionID <= 0 || offset < 0 {
		return nil, fmt.Errorf("%w: session_id 或 offset 非法", ErrInvalidArgument)
	}
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: limit 必须在 1..200", ErrInvalidArgument)
	}
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		return nil, ErrNotFound
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	page := &AgentInstructionPage{Items: make([]store.AgentSessionInstruction, 0), Limit: limit, Offset: offset}
	query := s.db.Model(&store.AgentSessionInstruction{}).Where("session_id = ?", sessionID)
	if err := query.Count(&page.Total).Error; err != nil {
		return nil, err
	}
	return page, query.Order("id ASC").Limit(limit).Offset(offset).Find(&page.Items).Error
}

func (s *AgentInstructionService) CancelForRun(tx *gorm.DB, runID int64) error {
	now := s.now()
	return tx.Model(&store.AgentSessionInstruction{}).Where("run_id = ? AND status IN ?", runID, []string{"queued", "injected"}).Updates(map[string]any{"status": "cancelled", "cancelled_at": &now}).Error
}
