package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

var (
	agentRunActiveStatuses   = []string{"queued", "running", "waiting_approval", "cancelling"}
	agentRunLeasedStatuses   = []string{"running", "waiting_approval"}
	agentRunOpenStatuses     = []string{"queued", "running", "waiting_approval"}
	agentRunCloseableActions = []string{"pending", "approved"}
)

type AgentRunService struct {
	db     *gorm.DB
	events *AgentEventService
	now    func() time.Time
}

type CreateAgentRunInput struct {
	SessionID          int64
	Input              string
	DryRun             bool
	ClientRequestID    string
	RevisionOfActionID *int64
}

type agentRunInputSnapshot struct {
	Input              string `json:"input"`
	DryRun             bool   `json:"dry_run"`
	RevisionOfActionID *int64 `json:"revision_of_action_id"`
}

func NewAgentRunService(db *gorm.DB, eventServices ...*AgentEventService) *AgentRunService {
	events := NewAgentEventService(db)
	if len(eventServices) > 0 && eventServices[0] != nil {
		events = eventServices[0]
	}
	return &AgentRunService{db: db, events: events, now: time.Now}
}

func (s *AgentRunService) timestamp() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *AgentRunService) eventService() *AgentEventService {
	if s.events == nil {
		s.events = NewAgentEventService(s.db)
	}
	return s.events
}

func normalizeCreateAgentRunInput(in CreateAgentRunInput) (CreateAgentRunInput, error) {
	if in.SessionID <= 0 || len([]rune(in.ClientRequestID)) < 8 || len([]rune(in.ClientRequestID)) > 128 {
		return in, fmt.Errorf("%w: session_id 或 client_request_id 非法", ErrInvalidArgument)
	}
	if strings.TrimSpace(in.Input) == "" || len([]rune(in.Input)) > 65536 {
		return in, fmt.Errorf("%w: input 长度必须在 1–65536 之间", ErrInvalidArgument)
	}
	if in.RevisionOfActionID != nil && *in.RevisionOfActionID <= 0 {
		return in, fmt.Errorf("%w: revision_of_action_id 非法", ErrInvalidArgument)
	}
	return in, nil
}

func lockAgentRunSession(tx *gorm.DB, sessionID int64) (*store.AgentSession, error) {
	query := tx
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var session store.AgentSession
	err := query.Where("id = ?", sessionID).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("锁定 Agent Session: %w", err)
	}
	return &session, nil
}

func lockAgentRun(tx *gorm.DB, runID int64) (*store.AgentRun, error) {
	query := tx
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var run store.AgentRun
	err := query.Where("id = ?", runID).Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("锁定 Agent Run: %w", err)
	}
	return &run, nil
}

func loadAgentRunByRequest(tx *gorm.DB, sessionID int64, requestID string) (*store.AgentRun, error) {
	var run store.AgentRun
	err := tx.Where("session_id = ? AND client_request_id = ?", sessionID, requestID).Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询幂等 Agent Run: %w", err)
	}
	return &run, nil
}

func updateAgentRunFenced(tx *gorm.DB, runID, fencing int64, fromStatuses []string, updates map[string]any) error {
	query := tx.Model(&store.AgentRun{}).Where("id = ? AND fencing_token = ?", runID, fencing)
	if len(fromStatuses) > 0 {
		query = query.Where("status IN ?", fromStatuses)
	}
	res := query.Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("更新带 fencing 的 Agent Run: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("%w: Agent Run fencing token 或状态已变化", ErrConflict)
	}
	return nil
}

func (s *AgentRunService) appendEvent(tx *gorm.DB, events *[]*store.AgentEvent, in AppendEventInput) error {
	// Run 状态必须先由 id + fencing_token 条件更新；这里绝不借 Append 绕过 fencing。
	in.RunStatus = ""
	event, err := s.eventService().Append(tx, in)
	if err != nil {
		return err
	}
	*events = append(*events, event)
	return nil
}

func (s *AgentRunService) publishCommitted(events []*store.AgentEvent) {
	for _, event := range events {
		s.eventService().PublishCommitted(event)
	}
}

func (s *AgentRunService) supersedeUnexecutedActions(tx *gorm.DB, sessionID, runID int64, reason string, events *[]*store.AgentEvent) error {
	query := tx.Where("run_id = ? AND status IN ? AND completed_at IS NULL", runID, agentRunCloseableActions).Order("id ASC")
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var actions []store.PendingAction
	if err := query.Find(&actions).Error; err != nil {
		return fmt.Errorf("锁定待关闭 Agent Action: %w", err)
	}
	for _, action := range actions {
		res := tx.Model(&store.PendingAction{}).
			Where("id = ? AND status = ? AND completed_at IS NULL", action.ID, action.Status).
			Update("status", "superseded")
		if res.Error != nil {
			return fmt.Errorf("关闭 Agent Action: %w", res.Error)
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("%w: Agent Action 状态已变化", ErrConflict)
		}
		runIDCopy := runID
		if err := s.appendEvent(tx, events, AppendEventInput{
			SessionID: sessionID, RunID: &runIDCopy, Type: "approval.superseded",
			Payload: map[string]any{"action_id": action.ID, "reason": reason},
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *AgentRunService) Create(actor *Identity, in CreateAgentRunInput) (*store.AgentRun, error) {
	if err := authorizeAgentWrite(actor); err != nil {
		return nil, err
	}
	in, err := normalizeCreateAgentRunInput(in)
	if err != nil {
		return nil, err
	}
	principal, err := PrincipalRefFromIdentity(actor)
	if err != nil {
		return nil, err
	}
	principalJSON, err := json.Marshal(principal)
	if err != nil {
		return nil, fmt.Errorf("规范化 Run principal: %w", err)
	}
	inputJSON, err := json.Marshal(agentRunInputSnapshot{
		Input: in.Input, DryRun: in.DryRun, RevisionOfActionID: in.RevisionOfActionID,
	})
	if err != nil {
		return nil, fmt.Errorf("规范化 Run 输入: %w", err)
	}

	var created *store.AgentRun
	var committed []*store.AgentEvent
	err = s.db.Transaction(func(tx *gorm.DB) error {
		created = nil
		committed = nil
		session, err := lockAgentRunSession(tx, in.SessionID)
		if err != nil {
			return err
		}
		if err := authorizeProjectResource(tx, actor, session.ProjectID, ResCases, ScopeWrite); err != nil {
			return err
		}
		existing, err := loadAgentRunByRequest(tx, session.ID, in.ClientRequestID)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.InputJSON != string(inputJSON) || existing.DryRun != in.DryRun {
				return fmt.Errorf("%w: client_request_id 已用于不同的 Run 输入", ErrConflict)
			}
			created = existing
			return nil
		}

		var previous *store.AgentRun
		if in.RevisionOfActionID != nil {
			var source struct {
				RunID int64 `gorm:"column:run_id"`
			}
			err := tx.Table("pending_actions").Select("pending_actions.run_id").
				Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
				Where("pending_actions.id = ? AND agent_runs.session_id = ?", *in.RevisionOfActionID, session.ID).
				Take(&source).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			if err != nil {
				return fmt.Errorf("查询追问来源 Action: %w", err)
			}
			previous, err = lockAgentRun(tx, source.RunID)
			if err != nil {
				return err
			}
			if previous.SessionID != session.ID {
				return ErrNotFound
			}
			if !containsAgentRunStatus(agentRunOpenStatuses, previous.Status) {
				return fmt.Errorf("%w: 追问来源 Run 不是可 supersede 的活跃状态", ErrConflict)
			}
			var otherActive int64
			if err := tx.Model(&store.AgentRun{}).
				Where("session_id = ? AND id <> ? AND status IN ?", session.ID, previous.ID, agentRunActiveStatuses).
				Count(&otherActive).Error; err != nil {
				return fmt.Errorf("检查 Session 其他活跃 Run: %w", err)
			}
			if otherActive != 0 {
				return fmt.Errorf("%w: Session 当前活跃 Run 与追问来源不一致", ErrConflict)
			}
		} else {
			var active int64
			if err := tx.Model(&store.AgentRun{}).Where("session_id = ? AND status IN ?", session.ID, agentRunActiveStatuses).
				Count(&active).Error; err != nil {
				return fmt.Errorf("检查 Session 活跃 Run: %w", err)
			}
			if active != 0 {
				return fmt.Errorf("%w: Session 已存在活跃 Run", ErrConflict)
			}
		}

		var version store.AgentVersion
		err = tx.Where("id = ? AND agent_id = ?", session.AgentVersionID, session.AgentID).Take(&version).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("读取 Session 钉版 AgentVersion: %w", err)
		}
		var maxAttempt int
		if err := tx.Model(&store.AgentRun{}).Where("session_id = ?", session.ID).
			Select("COALESCE(MAX(attempt), 0)").Scan(&maxAttempt).Error; err != nil {
			return fmt.Errorf("计算 Run attempt: %w", err)
		}
		now := s.timestamp()
		if previous != nil {
			if err := updateAgentRunFenced(tx, previous.ID, previous.FencingToken, []string{previous.Status}, map[string]any{
				"status": "superseded", "lease_owner": "", "lease_expires_at": nil, "heartbeat_at": nil,
				"completed_at": &now, "updated_at": now,
			}); err != nil {
				return err
			}
			previousID := previous.ID
			if err := s.appendEvent(tx, &committed, AppendEventInput{
				SessionID: session.ID, RunID: &previousID, Type: "run.superseded",
				Payload: map[string]any{"revision_of_action_id": *in.RevisionOfActionID},
			}); err != nil {
				return err
			}
			if err := s.supersedeUnexecutedActions(tx, session.ID, previous.ID, "run_superseded", &committed); err != nil {
				return err
			}
		}

		run := &store.AgentRun{
			ID: store.NewID(), SessionID: session.ID, Attempt: maxAttempt + 1, Status: "queued",
			InputJSON: string(inputJSON), PrincipalJSON: string(principalJSON), ModelRuntimeSnapshot: version.ModelSnapshot,
			DryRun: in.DryRun, FencingToken: 1, ClientRequestID: in.ClientRequestID,
			CreatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(run).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: Run attempt 或 client_request_id 冲突", ErrConflict)
			}
			return fmt.Errorf("创建 Agent Run: %w", err)
		}
		res := tx.Model(&store.AgentSession{}).Where("id = ?", session.ID).
			Updates(map[string]any{"latest_run_id": run.ID, "updated_at": now})
		if res.Error != nil || res.RowsAffected != 1 {
			if res.Error != nil {
				return fmt.Errorf("更新 Session 当前 Run: %w", res.Error)
			}
			return fmt.Errorf("%w: Session 当前 Run 投影冲突", ErrConflict)
		}
		if err := s.appendEvent(tx, &committed, AppendEventInput{
			SessionID: session.ID, RunID: &run.ID, Type: "run.created", SessionStatus: "queued",
			Payload: map[string]any{"attempt": run.Attempt, "dry_run": run.DryRun},
		}); err != nil {
			return err
		}
		if err := s.appendEvent(tx, &committed, AppendEventInput{
			SessionID: session.ID, RunID: &run.ID, Type: "message.user",
			Payload: agentRunInputSnapshot{Input: in.Input, DryRun: in.DryRun, RevisionOfActionID: in.RevisionOfActionID},
		}); err != nil {
			return err
		}
		created = run
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishCommitted(committed)
	return created, nil
}

func containsAgentRunStatus(statuses []string, status string) bool {
	for _, candidate := range statuses {
		if candidate == status {
			return true
		}
	}
	return false
}

func (s *AgentRunService) Claim(sessionID int64, owner string, now time.Time, ttl time.Duration) (*store.AgentRun, error) {
	return s.claim(sessionID, owner, now, ttl, "")
}

// ClaimWithCredential 在同一 Claim 事务中记录当前 credential SHA 和唯一 run.started。
func (s *AgentRunService) ClaimWithCredential(sessionID int64, owner string, now time.Time, ttl time.Duration, credentialSHA256 string) (*store.AgentRun, error) {
	if strings.TrimSpace(credentialSHA256) == "" {
		return nil, fmt.Errorf("%w: credential SHA 不能为空", ErrInvalidArgument)
	}
	return s.claim(sessionID, owner, now, ttl, credentialSHA256)
}

func (s *AgentRunService) claim(sessionID int64, owner string, now time.Time, ttl time.Duration, credentialSHA256 string) (*store.AgentRun, error) {
	if sessionID <= 0 || strings.TrimSpace(owner) == "" || now.IsZero() || ttl <= 0 {
		return nil, fmt.Errorf("%w: session_id、owner、now 或 ttl 非法", ErrInvalidArgument)
	}
	var claimed *store.AgentRun
	var committed []*store.AgentEvent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		claimed = nil
		committed = nil
		session, err := lockAgentRunSession(tx, sessionID)
		if err != nil {
			return err
		}
		if session.LatestRunID == nil {
			return fmt.Errorf("%w: Session 没有可 Claim 的 Run", ErrConflict)
		}
		run, err := lockAgentRun(tx, *session.LatestRunID)
		if err != nil {
			return err
		}
		if run.SessionID != session.ID || run.Status != "queued" {
			return fmt.Errorf("%w: 只有 queued Run 可以 Claim", ErrConflict)
		}
		expiresAt := now.Add(ttl)
		updates := map[string]any{
			"status": "running", "lease_owner": owner, "lease_expires_at": &expiresAt,
			"heartbeat_at": &now, "updated_at": now,
		}
		if credentialSHA256 != "" {
			updates["credential_sha256"] = credentialSHA256
		}
		if err := updateAgentRunFenced(tx, run.ID, run.FencingToken, []string{"queued"}, updates); err != nil {
			return err
		}
		run.Status = "running"
		run.LeaseOwner = owner
		run.LeaseExpiresAt = &expiresAt
		run.HeartbeatAt = &now
		run.UpdatedAt = now
		if credentialSHA256 != "" {
			run.CredentialSHA256 = credentialSHA256
		}
		if err := s.appendEvent(tx, &committed, AppendEventInput{
			SessionID: session.ID, RunID: &run.ID, Type: "run.started", SessionStatus: "running",
			Payload: map[string]any{"fencing_token": run.FencingToken},
		}); err != nil {
			return err
		}
		claimed = run
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishCommitted(committed)
	return claimed, nil
}

func (s *AgentRunService) Heartbeat(runID int64, owner string, fencing int64, expiresAt time.Time) error {
	if runID <= 0 || strings.TrimSpace(owner) == "" || expiresAt.IsZero() {
		return fmt.Errorf("%w: run_id、owner 或 expires_at 非法", ErrInvalidArgument)
	}
	now := s.timestamp()
	res := s.db.Model(&store.AgentRun{}).
		Where("id = ? AND fencing_token = ? AND lease_owner = ? AND status IN ?", runID, fencing, owner, agentRunLeasedStatuses).
		Where("lease_expires_at IS NOT NULL AND lease_expires_at > ?", now).
		Updates(map[string]any{"lease_expires_at": &expiresAt, "heartbeat_at": &now, "updated_at": now})
	if res.Error != nil {
		return fmt.Errorf("更新 Agent Run 租约心跳: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("%w: Agent Run 租约、fencing token 或状态已变化", ErrConflict)
	}
	return nil
}

func (s *AgentRunService) Cancel(actor *Identity, sessionID int64) error {
	if err := authorizeAgentWrite(actor); err != nil {
		return err
	}
	if sessionID <= 0 {
		return fmt.Errorf("%w: session_id 非法", ErrInvalidArgument)
	}
	var committed []*store.AgentEvent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		committed = nil
		session, err := lockAgentRunSession(tx, sessionID)
		if err != nil {
			return err
		}
		if err := authorizeProjectResource(tx, actor, session.ProjectID, ResCases, ScopeWrite); err != nil {
			return err
		}
		if session.LatestRunID == nil {
			return fmt.Errorf("%w: Session 没有可取消的活跃 Run", ErrConflict)
		}
		run, err := lockAgentRun(tx, *session.LatestRunID)
		if err != nil {
			return err
		}
		if run.SessionID != session.ID || !containsAgentRunStatus(agentRunOpenStatuses, run.Status) {
			return fmt.Errorf("%w: 只有 queued、running 或 waiting_approval Run 可以取消", ErrConflict)
		}
		now := s.timestamp()
		if err := updateAgentRunFenced(tx, run.ID, run.FencingToken, []string{run.Status}, map[string]any{
			"status": "cancelling", "cancel_requested": true, "updated_at": now,
		}); err != nil {
			return err
		}
		if err := s.appendEvent(tx, &committed, AppendEventInput{
			SessionID: session.ID, RunID: &run.ID, Type: "run.cancel_requested", SessionStatus: "cancelling",
			Payload: map[string]any{},
		}); err != nil {
			return err
		}
		if err := NewAgentInstructionService(s.db).CancelForRun(tx, run.ID); err != nil {
			return err
		}
		return s.supersedeUnexecutedActions(tx, session.ID, run.ID, "run_cancel_requested", &committed)
	})
	if err != nil {
		return err
	}
	s.publishCommitted(committed)
	return nil
}

func (s *AgentRunService) requeueRun(tx *gorm.DB, run *store.AgentRun, now time.Time, events *[]*store.AgentEvent) error {
	nextFencing := run.FencingToken + 1
	if err := updateAgentRunFenced(tx, run.ID, run.FencingToken, []string{run.Status}, map[string]any{
		"status": "queued", "fencing_token": nextFencing, "lease_owner": "",
		"lease_expires_at": nil, "heartbeat_at": nil, "updated_at": now,
	}); err != nil {
		return err
	}
	return s.appendEvent(tx, events, AppendEventInput{
		SessionID: run.SessionID, RunID: &run.ID, Type: "run.requeued", SessionStatus: "queued",
		Payload: map[string]any{"previous_fencing_token": run.FencingToken, "fencing_token": nextFencing},
	})
}

func (s *AgentRunService) RequeueExpired(now time.Time) ([]int64, error) {
	if now.IsZero() {
		return nil, fmt.Errorf("%w: now 非法", ErrInvalidArgument)
	}
	var candidates []store.AgentRun
	if err := s.db.Select("id", "session_id").Where(
		"status IN ? AND lease_expires_at IS NOT NULL AND lease_expires_at <= ?", agentRunLeasedStatuses, now,
	).Order("id ASC").Find(&candidates).Error; err != nil {
		return nil, fmt.Errorf("查询过期 Agent Run 租约: %w", err)
	}
	requeued := make([]int64, 0, len(candidates))
	for _, candidate := range candidates {
		var events []*store.AgentEvent
		recovered := false
		err := s.db.Transaction(func(tx *gorm.DB) error {
			events = nil
			if _, err := lockAgentRunSession(tx, candidate.SessionID); err != nil {
				return err
			}
			run, err := lockAgentRun(tx, candidate.ID)
			if err != nil {
				return err
			}
			if run.SessionID != candidate.SessionID || !containsAgentRunStatus(agentRunLeasedStatuses, run.Status) ||
				run.LeaseExpiresAt == nil || run.LeaseExpiresAt.After(now) {
				return nil
			}
			if err := s.requeueRun(tx, run, now, &events); err != nil {
				return err
			}
			recovered = true
			return nil
		})
		if err != nil {
			return requeued, err
		}
		if recovered {
			requeued = append(requeued, candidate.ID)
		}
		s.publishCommitted(events)
	}
	return requeued, nil
}

// RequeueForRecovery 仅在进程启动时接管旧 owner：running 增 fencing 后 requeue；waiting 保留状态并延长审批租约。
func (s *AgentRunService) RequeueForRecovery(owner string, now time.Time, ttl time.Duration) ([]int64, error) {
	if strings.TrimSpace(owner) == "" || now.IsZero() || ttl <= 0 {
		return nil, fmt.Errorf("%w: owner、now 或 ttl 非法", ErrInvalidArgument)
	}
	var candidates []store.AgentRun
	if err := s.db.Select("id", "session_id").
		Where("status IN ? AND cancel_requested = ?", []string{"running", "waiting_approval"}, false).Order("id ASC").Find(&candidates).Error; err != nil {
		return nil, fmt.Errorf("查询启动恢复 Agent Run: %w", err)
	}
	requeued := make([]int64, 0, len(candidates))
	for _, candidate := range candidates {
		var events []*store.AgentEvent
		recovered := false
		err := s.db.Transaction(func(tx *gorm.DB) error {
			events = nil
			if _, err := lockAgentRunSession(tx, candidate.SessionID); err != nil {
				return err
			}
			run, err := lockAgentRun(tx, candidate.ID)
			if err != nil {
				return err
			}
			if run.SessionID != candidate.SessionID || run.CancelRequested {
				return nil
			}
			switch run.Status {
			case "running":
				if err := s.requeueRun(tx, run, now, &events); err != nil {
					return err
				}
				recovered = true
				return nil
			case "waiting_approval":
				expiresAt := now.Add(ttl)
				var earliest store.PendingAction
				err := tx.Select("expires_at").Where("run_id = ? AND status = ? AND expires_at IS NOT NULL", run.ID, "pending").
					Order("expires_at ASC").Take(&earliest).Error
				if err == nil && earliest.ExpiresAt != nil {
					expiresAt = *earliest.ExpiresAt
				} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return fmt.Errorf("查询最早审批到期时间: %w", err)
				}
				return updateAgentRunFenced(tx, run.ID, run.FencingToken, []string{"waiting_approval"}, map[string]any{
					"lease_owner": owner, "lease_expires_at": &expiresAt, "heartbeat_at": &now, "updated_at": now,
				})
			default:
				return nil
			}
		})
		if err != nil {
			return requeued, err
		}
		if recovered {
			requeued = append(requeued, candidate.ID)
		}
		s.publishCommitted(events)
	}
	return requeued, nil
}
