package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type DecisionInput struct {
	Revision   int
	ArgsSHA256 string
	Decision   string
	Reason     string
}

// ApprovalSnapshot 固定审批申请时的钉版配置与无秘密申请人引用。
type ApprovalSnapshot struct {
	AgentVersionID     int64        `json:"agent_version_id"`
	ModelSnapshot      string       `json:"model_snapshot"`
	ToolPolicies       string       `json:"tool_policies"`
	RequesterPrincipal PrincipalRef `json:"requester_principal"`
	ProjectID          int64        `json:"project_id"`
	ProviderToolCallID string       `json:"provider_tool_call_id,omitempty"`
}

type PendingActionService struct {
	db         *gorm.DB
	events     *AgentEventService
	identities *IdentityResolver
	now        func() time.Time
}

func NewPendingActionService(db *gorm.DB, eventServices ...*AgentEventService) *PendingActionService {
	events := NewAgentEventService(db)
	if len(eventServices) > 0 && eventServices[0] != nil {
		events = eventServices[0]
	}
	return &PendingActionService{db: db, events: events, identities: NewIdentityResolver(db), now: time.Now}
}

func (s *PendingActionService) timestamp() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *PendingActionService) eventService() *AgentEventService {
	if s.events == nil {
		s.events = NewAgentEventService(s.db)
	}
	return s.events
}

func (s *PendingActionService) identityResolver() *IdentityResolver {
	if s.identities == nil {
		s.identities = NewIdentityResolver(s.db)
	}
	return s.identities
}

func (s *PendingActionService) appendEvent(tx *gorm.DB, committed *[]*store.AgentEvent, in AppendEventInput) error {
	in.RunStatus = ""
	event, err := s.eventService().Append(tx, in)
	if err != nil {
		return err
	}
	*committed = append(*committed, event)
	return nil
}

func (s *PendingActionService) publishCommitted(events []*store.AgentEvent) {
	for _, event := range events {
		s.eventService().PublishCommitted(event)
	}
}

func lockPendingAction(tx *gorm.DB, actionID int64) (*store.PendingAction, error) {
	query := tx
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var action store.PendingAction
	err := query.Where("id = ?", actionID).Take(&action).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("锁定 Pending Action: %w", err)
	}
	return &action, nil
}

func pendingActionRunID(db *gorm.DB, actionID int64) (int64, error) {
	var action store.PendingAction
	err := db.Select("run_id").Where("id = ?", actionID).Take(&action).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("查询 Pending Action Run: %w", err)
	}
	return action.RunID, nil
}

func pendingActionBusy(err error) bool {
	if err == nil {
		return false
	}
	var stateErr sqlStateError
	if errors.As(err, &stateErr) {
		switch stateErr.SQLState() {
		case "40001", "40P01", "23505":
			return true
		}
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") || strings.Contains(message, "sqlite_busy") ||
		strings.Contains(message, "deadlock") || strings.Contains(message, "duplicate key") ||
		strings.Contains(message, "unique constraint")
}

func normalizePendingActionTransactionError(err error) error {
	if err != nil && !errors.Is(err, ErrConflict) && pendingActionBusy(err) {
		return fmt.Errorf("%w: 审批事务发生并发冲突", ErrConflict)
	}
	return err
}

func validatePendingActionRun(run *store.AgentRun, now time.Time, allowedStatuses ...string) error {
	if run == nil || run.FencingToken <= 0 || run.CancelRequested || !containsAgentRunStatus(allowedStatuses, run.Status) ||
		strings.TrimSpace(run.LeaseOwner) == "" || run.LeaseExpiresAt == nil || !run.LeaseExpiresAt.After(now) {
		return fmt.Errorf("%w: Agent Run 状态、取消标记、fencing 或租约无效", ErrConflict)
	}
	return nil
}

func validateApprovalDecisionRun(run *store.AgentRun, now time.Time) error {
	if run == nil || run.Status != "waiting_approval" || run.FencingToken <= 0 || run.CancelRequested ||
		strings.TrimSpace(run.LeaseOwner) == "" || run.LeaseExpiresAt == nil || !run.LeaseExpiresAt.After(now) {
		return fmt.Errorf("%w: 只有具有有效租约的 waiting_approval Run 可以审批", ErrConflict)
	}
	return nil
}

func validateRunArgument(current store.AgentRun, argument store.AgentRun) error {
	if argument.ID <= 0 || argument.SessionID <= 0 || argument.FencingToken <= 0 || strings.TrimSpace(argument.LeaseOwner) == "" {
		return fmt.Errorf("%w: Agent Run 必须提供正数 SessionID、fencing token 和非空 owner", ErrConflict)
	}
	if current.ID != argument.ID || current.SessionID != argument.SessionID ||
		current.FencingToken != argument.FencingToken || current.LeaseOwner != argument.LeaseOwner {
		return fmt.Errorf("%w: Agent Run 快照或租约 owner 已变化", ErrConflict)
	}
	return nil
}

func lockPendingActionSession(tx *gorm.DB, run *store.AgentRun) (*store.AgentSession, error) {
	session, err := lockAgentRunSession(tx, run.SessionID)
	if err != nil {
		return nil, err
	}
	if session.LatestRunID == nil || *session.LatestRunID != run.ID {
		return nil, fmt.Errorf("%w: Agent Run 不是 Session 当前 Run", ErrConflict)
	}
	return session, nil
}

func loadApprovalVersion(tx *gorm.DB, session *store.AgentSession, snapshot ApprovalSnapshot) (*store.AgentVersion, error) {
	if snapshot.ProjectID != session.ProjectID || snapshot.AgentVersionID != session.AgentVersionID {
		return nil, fmt.Errorf("%w: 审批快照与 Session 不一致", ErrConflict)
	}
	var version store.AgentVersion
	err := tx.Where("id = ? AND agent_id = ?", session.AgentVersionID, session.AgentID).Take(&version).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取审批钉版 AgentVersion: %w", err)
	}
	if snapshot.ModelSnapshot != version.ModelSnapshot || snapshot.ToolPolicies != version.ToolPolicies {
		return nil, fmt.Errorf("%w: 审批模型或工具策略快照已变化", ErrConflict)
	}
	return &version, nil
}

func requireExecutedApprovedPlan(tx *gorm.DB, sessionID int64) error {
	var count int64
	err := tx.Table("pending_actions").
		Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
		Where("agent_runs.session_id = ? AND pending_actions.tool_name = ? AND pending_actions.status = ?", sessionID, "propose_plan", "executed").
		Where("pending_actions.completed_at IS NOT NULL AND pending_actions.decided_by IS NOT NULL AND pending_actions.decision_principal_json IS NOT NULL").
		Count(&count).Error
	if err != nil {
		return fmt.Errorf("检查已批准且已执行计划: %w", err)
	}
	if count == 0 {
		return fmt.Errorf("%w: create_case 需要同 Session 已批准且已执行的 propose_plan", ErrConflict)
	}
	return nil
}

func canonicalPendingActionCall(call modelgateway.ToolCall) (json.RawMessage, string, error) {
	if strings.TrimSpace(call.ID) == "" || strings.TrimSpace(call.Name) == "" {
		return nil, "", fmt.Errorf("%w: tool_call_id 或 tool_name 为空", ErrInvalidArgument)
	}
	return CanonicalArguments(call.Arguments)
}

func validateApprovalRequester(actor *Identity, snapshot ApprovalSnapshot) (PrincipalRef, error) {
	if err := authorizeAgentWrite(actor); err != nil {
		return PrincipalRef{}, err
	}
	ref, err := PrincipalRefFromIdentity(actor)
	if err != nil {
		return PrincipalRef{}, err
	}
	if snapshot.RequesterPrincipal != ref {
		return PrincipalRef{}, fmt.Errorf("%w: 审批申请人与当前身份不一致", ErrForbidden)
	}
	return ref, nil
}

func (s *PendingActionService) Request(actor *Identity, run store.AgentRun, call modelgateway.ToolCall, snapshot ApprovalSnapshot) (*store.PendingAction, error) {
	canonical, digest, err := canonicalPendingActionCall(call)
	if err != nil {
		return nil, err
	}
	if _, err := validateApprovalRequester(actor, snapshot); err != nil {
		return nil, err
	}
	snapshot.ProviderToolCallID = call.ID
	snapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("序列化审批快照: %w", err)
	}

	var created *store.PendingAction
	var committed []*store.AgentEvent
	err = s.db.Transaction(func(tx *gorm.DB) error {
		created = nil
		committed = nil
		now := s.timestamp()
		currentRun, err := lockAgentRun(tx, run.ID)
		if err != nil {
			return err
		}
		if err := validateRunArgument(*currentRun, run); err != nil {
			return err
		}
		if err := validatePendingActionRun(currentRun, now, "running", "waiting_approval"); err != nil {
			return err
		}
		session, err := lockPendingActionSession(tx, currentRun)
		if err != nil {
			return err
		}
		if err := authorizeProjectResource(tx, actor, session.ProjectID, ResCases, ScopeWrite); err != nil {
			return err
		}
		version, err := loadApprovalVersion(tx, session, snapshot)
		if err != nil {
			return err
		}
		if call.Name == "create_case" {
			if err := requireExecutedApprovedPlan(tx, session.ID); err != nil {
				return err
			}
		}
		if version.ApprovalTimeoutSeconds <= 0 {
			return fmt.Errorf("%w: approval_timeout_seconds 非法", ErrInvalidArgument)
		}
		expiresAt := now.Add(time.Duration(version.ApprovalTimeoutSeconds) * time.Second)
		action := &store.PendingAction{
			RunID: currentRun.ID, ToolCallID: call.ID, Revision: 1, ToolName: call.Name,
			ArgsJSON: string(canonical), ArgsSHA256: digest, Status: "pending",
			RequestSnapshotJSON: string(snapshotJSON), CreatedAt: now, ExpiresAt: &expiresAt,
		}
		if err := tx.Create(action).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: 同一工具调用的审批 revision 冲突", ErrConflict)
			}
			return fmt.Errorf("创建 Pending Action: %w", err)
		}
		if err := updateAgentRunFenced(tx, currentRun.ID, currentRun.FencingToken, []string{currentRun.Status}, map[string]any{
			"status": "waiting_approval", "updated_at": now,
		}); err != nil {
			return err
		}
		runID := currentRun.ID
		if err := s.appendEvent(tx, &committed, AppendEventInput{
			SessionID: session.ID, RunID: &runID, Type: "approval.requested", SessionStatus: "waiting_approval",
			Payload: map[string]any{
				"action_id": action.ID, "tool_call_id": action.ToolCallID, "revision": action.Revision,
				"tool_name": action.ToolName, "args_sha256": action.ArgsSHA256, "expires_at": expiresAt,
			},
		}); err != nil {
			return err
		}
		created = action
		return nil
	})
	if err != nil {
		return nil, normalizePendingActionTransactionError(err)
	}
	s.publishCommitted(committed)
	return created, nil
}

func (s *PendingActionService) expireRunLocked(tx *gorm.DB, run *store.AgentRun, now time.Time, committed *[]*store.AgentEvent) (bool, error) {
	query := tx.Where("run_id = ? AND status IN ? AND completed_at IS NULL", run.ID, agentRunCloseableActions).Order("id ASC")
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var actions []store.PendingAction
	if err := query.Find(&actions).Error; err != nil {
		return false, fmt.Errorf("锁定到期 Run 的 Pending Action: %w", err)
	}
	hasExpiredPending := false
	for _, action := range actions {
		if action.Status == "pending" && action.ExpiresAt != nil && !action.ExpiresAt.After(now) {
			hasExpiredPending = true
			break
		}
	}
	if !hasExpiredPending {
		return false, nil
	}
	session, err := lockPendingActionSession(tx, run)
	if err != nil {
		return false, err
	}
	runID := run.ID
	for _, action := range actions {
		result := tx.Model(&store.PendingAction{}).
			Where("id = ? AND run_id = ? AND status = ? AND completed_at IS NULL", action.ID, run.ID, action.Status).
			Update("status", "expired")
		if result.Error != nil {
			return false, fmt.Errorf("关闭到期 Pending Action: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return false, fmt.Errorf("%w: Pending Action 状态已变化", ErrConflict)
		}
		if err := s.appendEvent(tx, committed, AppendEventInput{
			SessionID: session.ID, RunID: &runID, Type: "approval.expired",
			Payload: map[string]any{"action_id": action.ID, "previous_status": action.Status, "reason": "approval_timeout"},
		}); err != nil {
			return false, err
		}
	}
	if err := updateAgentRunFenced(tx, run.ID, run.FencingToken, []string{run.Status}, map[string]any{
		"status": "failed", "error_code": "approval_timeout", "error_message": "审批已超时",
		"lease_owner": "", "lease_expires_at": nil, "heartbeat_at": nil,
		"completed_at": &now, "updated_at": now,
	}); err != nil {
		return false, err
	}
	if err := s.appendEvent(tx, committed, AppendEventInput{
		SessionID: session.ID, RunID: &runID, Type: "run.failed", SessionStatus: "failed",
		Payload: map[string]any{"error_code": "approval_timeout"},
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (s *PendingActionService) Decide(actor *Identity, actionID int64, in DecisionInput) error {
	if actionID <= 0 {
		return fmt.Errorf("%w: action_id 非法", ErrInvalidArgument)
	}
	if in.Decision != "approved" && in.Decision != "rejected" {
		return fmt.Errorf("%w: decision 必须为 approved 或 rejected", ErrInvalidArgument)
	}
	ref, err := PrincipalRefFromIdentity(actor)
	if err != nil {
		return err
	}
	resolved, err := s.identityResolver().Resolve(context.Background(), ref)
	if err != nil {
		return err
	}
	principalJSON, err := json.Marshal(ref)
	if err != nil {
		return fmt.Errorf("序列化审批者 PrincipalRef: %w", err)
	}
	runID, err := pendingActionRunID(s.db, actionID)
	if err != nil {
		return err
	}

	expired := false
	var committed []*store.AgentEvent
	err = s.db.Transaction(func(tx *gorm.DB) error {
		expired = false
		committed = nil
		now := s.timestamp()
		run, err := lockAgentRun(tx, runID)
		if err != nil {
			return err
		}
		action, err := lockPendingAction(tx, actionID)
		if err != nil {
			return err
		}
		if action.RunID != run.ID {
			return fmt.Errorf("%w: Pending Action Run 已变化", ErrConflict)
		}
		if err := validateApprovalDecisionRun(run, now); err != nil {
			return err
		}
		if action.Status != "pending" {
			return fmt.Errorf("%w: 只有 pending Action 可以决策", ErrConflict)
		}
		if action.ExpiresAt != nil && !action.ExpiresAt.After(now) {
			var err error
			expired, err = s.expireRunLocked(tx, run, now, &committed)
			return err
		}
		session, err := lockPendingActionSession(tx, run)
		if err != nil {
			return err
		}
		if err := authorizeProjectResource(tx, resolved, session.ProjectID, ResCases, ScopeWrite); err != nil {
			return err
		}
		if action.Revision != in.Revision || action.ArgsSHA256 != in.ArgsSHA256 {
			return fmt.Errorf("%w: revision 或 args_sha256 与审批快照不匹配", ErrConflict)
		}
		principal := string(principalJSON)
		result := tx.Model(&store.PendingAction{}).
			Where("id = ? AND run_id = ? AND status = ? AND revision = ? AND args_sha256 = ?", action.ID, run.ID, "pending", in.Revision, in.ArgsSHA256).
			Updates(map[string]any{
				"status": in.Decision, "decision_principal_json": &principal, "decided_by": resolved.UserID,
				"decision_reason": in.Reason, "decided_at": &now,
			})
		if result.Error != nil {
			return fmt.Errorf("保存审批决定: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: Pending Action 已被其他审批者处理", ErrConflict)
		}
		var remainingPending int64
		if err := tx.Model(&store.PendingAction{}).Where("run_id = ? AND status = ?", run.ID, "pending").
			Count(&remainingPending).Error; err != nil {
			return fmt.Errorf("统计剩余 pending Action: %w", err)
		}
		nextStatus := "waiting_approval"
		if remainingPending == 0 {
			nextStatus = "running"
		}
		if err := updateAgentRunFenced(tx, run.ID, run.FencingToken, []string{run.Status}, map[string]any{
			"status": nextStatus, "updated_at": now,
		}); err != nil {
			return err
		}
		currentRunID := run.ID
		return s.appendEvent(tx, &committed, AppendEventInput{
			SessionID: session.ID, RunID: &currentRunID, Type: "approval." + in.Decision, SessionStatus: nextStatus,
			Payload: map[string]any{
				"action_id": action.ID, "revision": action.Revision, "args_sha256": action.ArgsSHA256,
				"decided_by": resolved.UserID, "reason": in.Reason,
			},
		})
	})
	if err != nil {
		return normalizePendingActionTransactionError(err)
	}
	s.publishCommitted(committed)
	if expired {
		return fmt.Errorf("%w: 审批已到期并关闭为 expired", ErrConflict)
	}
	return nil
}

func (s *PendingActionService) Revise(actor *Identity, actionID int64, newRun store.AgentRun, call modelgateway.ToolCall) (*store.PendingAction, error) {
	if actionID <= 0 {
		return nil, fmt.Errorf("%w: action_id 非法", ErrInvalidArgument)
	}
	canonical, digest, err := canonicalPendingActionCall(call)
	if err != nil {
		return nil, err
	}
	if err := authorizeAgentWrite(actor); err != nil {
		return nil, err
	}
	ref, err := PrincipalRefFromIdentity(actor)
	if err != nil {
		return nil, err
	}
	sourceRunID, err := pendingActionRunID(s.db, actionID)
	if err != nil {
		return nil, err
	}

	var created *store.PendingAction
	var committed []*store.AgentEvent
	err = s.db.Transaction(func(tx *gorm.DB) error {
		created = nil
		committed = nil
		now := s.timestamp()
		currentRun, err := lockAgentRun(tx, newRun.ID)
		if err != nil {
			return err
		}
		if err := validateRunArgument(*currentRun, newRun); err != nil {
			return err
		}
		if err := validatePendingActionRun(currentRun, now, "running"); err != nil {
			return err
		}
		var input agentRunInputSnapshot
		if err := json.Unmarshal([]byte(currentRun.InputJSON), &input); err != nil ||
			input.RevisionOfActionID == nil || *input.RevisionOfActionID != actionID {
			return fmt.Errorf("%w: 持久化 newRun 的 revision_of_action_id 与当前 Action 不匹配", ErrConflict)
		}
		oldAction, err := lockPendingAction(tx, actionID)
		if err != nil {
			return err
		}
		if oldAction.RunID != sourceRunID || oldAction.RunID == currentRun.ID || oldAction.Status != "superseded" {
			return fmt.Errorf("%w: 追问来源 Action 尚未被 superseded", ErrConflict)
		}
		if oldAction.ToolName != call.Name {
			return fmt.Errorf("%w: 修订不得更换工具", ErrInvalidArgument)
		}
		var previousRun store.AgentRun
		if err := tx.Select("id", "session_id", "status").Where("id = ?", oldAction.RunID).Take(&previousRun).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("读取追问来源 Run: %w", err)
		}
		if previousRun.SessionID != currentRun.SessionID || previousRun.Status != "superseded" {
			return fmt.Errorf("%w: 追问来源 Run 与当前修订不一致", ErrConflict)
		}
		session, err := lockPendingActionSession(tx, currentRun)
		if err != nil {
			return err
		}
		if err := authorizeProjectResource(tx, actor, session.ProjectID, ResCases, ScopeWrite); err != nil {
			return err
		}
		var snapshot ApprovalSnapshot
		if err := json.Unmarshal([]byte(oldAction.RequestSnapshotJSON), &snapshot); err != nil {
			return fmt.Errorf("解析原审批快照: %w", err)
		}
		if snapshot.RequesterPrincipal != ref {
			return fmt.Errorf("%w: 修订人与原审批申请人不一致", ErrForbidden)
		}
		version, err := loadApprovalVersion(tx, session, snapshot)
		if err != nil {
			return err
		}
		if call.Name == "create_case" {
			if err := requireExecutedApprovedPlan(tx, session.ID); err != nil {
				return err
			}
		}
		snapshot.ProviderToolCallID = call.ID
		snapshotJSON, err := json.Marshal(snapshot)
		if err != nil {
			return fmt.Errorf("序列化修订审批快照: %w", err)
		}
		expiresAt := now.Add(time.Duration(version.ApprovalTimeoutSeconds) * time.Second)
		action := &store.PendingAction{
			RunID: currentRun.ID, ToolCallID: oldAction.ToolCallID, Revision: oldAction.Revision + 1,
			ToolName: oldAction.ToolName, ArgsJSON: string(canonical), ArgsSHA256: digest, Status: "pending",
			RequestSnapshotJSON: string(snapshotJSON), CreatedAt: now, ExpiresAt: &expiresAt,
		}
		if err := tx.Create(action).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: 修订工具调用 revision 冲突", ErrConflict)
			}
			return fmt.Errorf("创建修订 Pending Action: %w", err)
		}
		if err := updateAgentRunFenced(tx, currentRun.ID, currentRun.FencingToken, []string{currentRun.Status}, map[string]any{
			"status": "waiting_approval", "updated_at": now,
		}); err != nil {
			return err
		}
		runID := currentRun.ID
		if err := s.appendEvent(tx, &committed, AppendEventInput{
			SessionID: session.ID, RunID: &runID, Type: "approval.requested", SessionStatus: "waiting_approval",
			Payload: map[string]any{
				"action_id": action.ID, "tool_call_id": action.ToolCallID, "provider_tool_call_id": call.ID,
				"revision": action.Revision, "revision_of_action_id": oldAction.ID,
				"tool_name": action.ToolName, "args_sha256": action.ArgsSHA256, "expires_at": expiresAt,
			},
		}); err != nil {
			return err
		}
		created = action
		return nil
	})
	if err != nil {
		return nil, normalizePendingActionTransactionError(err)
	}
	s.publishCommitted(committed)
	return created, nil
}

func (s *PendingActionService) ExpirePending(now time.Time) error {
	if now.IsZero() {
		return fmt.Errorf("%w: now 非法", ErrInvalidArgument)
	}
	var runIDs []int64
	if err := s.db.Model(&store.PendingAction{}).
		Where("status = ? AND expires_at IS NOT NULL AND expires_at <= ?", "pending", now).
		Distinct().Order("run_id ASC").Pluck("run_id", &runIDs).Error; err != nil {
		return fmt.Errorf("扫描到期 Pending Action: %w", err)
	}
	for _, runID := range runIDs {
		var committed []*store.AgentEvent
		err := s.db.Transaction(func(tx *gorm.DB) error {
			committed = nil
			run, err := lockAgentRun(tx, runID)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if run.CancelRequested || run.FencingToken <= 0 || !containsAgentRunStatus(agentRunOpenStatuses, run.Status) {
				return nil
			}
			_, err = s.expireRunLocked(tx, run, now, &committed)
			return err
		})
		if err != nil {
			return normalizePendingActionTransactionError(err)
		}
		s.publishCommitted(committed)
	}
	return nil
}
