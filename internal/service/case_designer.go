package service

import (
	"bytes"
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

type CaseProvenance struct {
	SessionID       int64
	RunID           int64
	PendingActionID int64
}

type ContextProvider interface {
	Snapshot(ctx context.Context, actor *Identity, in CreateAgentSessionInput) (json.RawMessage, []SessionFileInput, error)
	SearchKnowledge(ctx context.Context, actor *Identity, projectID int64, query, typ string) (json.RawMessage, error)
}

const caseDesignerMaxTransactionAttempts = 3

func caseDesignerRetryableTransactionError(err error) bool {
	if err == nil || errors.Is(err, ErrConflict) {
		return false
	}
	var stateErr interface{ SQLState() string }
	if errors.As(err, &stateErr) {
		switch strings.ToLower(stateErr.SQLState()) {
		case "40001", "40p01":
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{"40001", "40p01", "database is locked", "database table is locked", "sqlite_busy"} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func (s *CaseDesignerService) transaction(fn func(tx *gorm.DB) error) error {
	var err error
	for attempt := 1; attempt <= caseDesignerMaxTransactionAttempts; attempt++ {
		err = s.db.Transaction(func(tx *gorm.DB) error {
			return fn(tx)
		})
		if err == nil {
			return nil
		}
		if !caseDesignerRetryableTransactionError(err) || attempt == caseDesignerMaxTransactionAttempts {
			break
		}
		time.Sleep(time.Duration(attempt*5) * time.Millisecond)
	}
	return normalizePendingActionTransactionError(err)
}

type CaseDraftView struct {
	Action store.PendingAction
	Case   *store.TestCase
}

type CaseDesignerService struct {
	db         *gorm.DB
	cases      *CaseService
	actions    *PendingActionService
	events     *AgentEventService
	files      *SessionFileService
	identities *IdentityResolver
	context    ContextProvider
}

func NewCaseDesignerService(
	db *gorm.DB,
	cases *CaseService,
	actions *PendingActionService,
	events *AgentEventService,
	files *SessionFileService,
	identities *IdentityResolver,
	provider ContextProvider,
) *CaseDesignerService {
	if events == nil {
		events = NewAgentEventService(db)
	}
	if identities == nil {
		identities = NewIdentityResolver(db)
	}
	return &CaseDesignerService{db: db, cases: cases, actions: actions, events: events, files: files, identities: identities, context: provider}
}

func (s *CaseDesignerService) appendEvent(tx *gorm.DB, committed *[]*store.AgentEvent, in AppendEventInput) error {
	event, err := s.events.Append(tx, in)
	if err == nil {
		*committed = append(*committed, event)
	}
	return err
}

func (s *CaseDesignerService) publishCommitted(events []*store.AgentEvent) {
	for _, event := range events {
		s.events.PublishCommitted(event)
	}
}

func lockCaseDesignerAction(tx *gorm.DB, actionID int64) (*store.PendingAction, error) {
	query := tx
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var action store.PendingAction
	if err := query.First(&action, actionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("锁定 Case Designer Action: %w", err)
	}
	return &action, nil
}

func (s *CaseDesignerService) locateAction(actionID int64) (*store.PendingAction, *store.AgentRun, *store.AgentSession, error) {
	var action store.PendingAction
	if err := s.db.First(&action, actionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, ErrNotFound
		}
		return nil, nil, nil, err
	}
	var run store.AgentRun
	if err := s.db.First(&run, action.RunID).Error; err != nil {
		return nil, nil, nil, err
	}
	var session store.AgentSession
	if err := s.db.First(&session, run.SessionID).Error; err != nil {
		return nil, nil, nil, err
	}
	return &action, &run, &session, nil
}

func (s *CaseDesignerService) authorizeExecution(ctx context.Context, run *store.AgentRun, action *store.PendingAction, projectID int64) (*Identity, *Identity, error) {
	requester, err := s.resolvePrincipal(ctx, run.PrincipalJSON)
	if err != nil {
		return nil, nil, err
	}
	if action.DecisionPrincipalJSON == nil || strings.TrimSpace(*action.DecisionPrincipalJSON) == "" {
		return nil, nil, fmt.Errorf("%w: 审批者 PrincipalRef 缺失", ErrUnauthenticated)
	}
	approver, err := s.resolvePrincipal(ctx, *action.DecisionPrincipalJSON)
	if err != nil {
		return nil, nil, err
	}
	var project struct {
		ID                  int64
		CaseDesignerEnabled bool
	}
	if err := s.db.Table("projects").Select("id, case_designer_enabled").Where("id = ?", projectID).Take(&project).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	if !project.CaseDesignerEnabled {
		return nil, nil, fmt.Errorf("%w: 项目未启用 Case Designer", ErrConflict)
	}
	if err := authorizeProjectResource(s.db, requester, projectID, ResCases, ScopeWrite); err != nil {
		return nil, nil, err
	}
	if err := authorizeProjectResource(s.db, approver, projectID, ResCases, ScopeWrite); err != nil {
		return nil, nil, err
	}
	return requester, approver, nil
}

func (s *CaseDesignerService) FailExecutionAuthorization(actionID, fencing int64, cause error) error {
	return s.failExecutionAuthorization(actionID, fencing, cause)
}

func (s *CaseDesignerService) failExecutionAuthorization(actionID, fencing int64, cause error) error {
	return s.failExecution(actionID, fencing, cause, "identity_or_permission_revoked", "执行身份或权限已失效")
}

func (s *CaseDesignerService) failExecution(actionID, fencing int64, cause error, code, publicMessage string) error {
	var committed []*store.AgentEvent
	err := s.transaction(func(tx *gorm.DB) error {
		committed = nil
		var located struct {
			ID        int64
			RunID     int64
			SessionID int64
		}
		if err := tx.Table("pending_actions").Select("pending_actions.id, pending_actions.run_id, agent_runs.session_id").
			Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").Where("pending_actions.id = ?", actionID).Take(&located).Error; err != nil {
			return err
		}
		_, err := lockAgentRunSession(tx, located.SessionID)
		if err != nil {
			return err
		}
		run, err := lockAgentRun(tx, located.RunID)
		if err != nil {
			return err
		}
		action, err := lockCaseDesignerAction(tx, actionID)
		if err != nil {
			return err
		}
		if action.RunID != run.ID || run.SessionID != located.SessionID || run.FencingToken != fencing || action.Status != "approved" || run.CancelRequested ||
			(run.Status != "running" && run.Status != "waiting_approval") {
			return nil
		}
		now := time.Now()
		query := tx.Where("run_id = ? AND status = ? AND completed_at IS NULL", run.ID, "approved").Order("id ASC")
		if tx.Dialector.Name() == "postgres" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var approvedActions []store.PendingAction
		if err := query.Find(&approvedActions).Error; err != nil {
			return err
		}
		for _, approvedAction := range approvedActions {
			result := tx.Model(&store.PendingAction{}).Where("id = ? AND status = ? AND completed_at IS NULL", approvedAction.ID, "approved").
				Updates(map[string]any{"status": "failed", "completed_at": &now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrConflict
			}
			if err := s.appendEvent(tx, &committed, AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "tool.failed", Payload: map[string]any{
				"action_id": approvedAction.ID, "tool_call_id": approvedAction.ToolCallID, "tool_name": approvedAction.ToolName,
				"result": modelgateway.ToolResult{ToolCallID: approvedAction.ToolCallID, Content: publicMessage, IsError: true},
			}}); err != nil {
				return err
			}
		}
		if err := updateAgentRunFenced(tx, run.ID, fencing, []string{run.Status}, map[string]any{
			"status": "failed", "error_code": code, "error_message": publicMessage,
			"lease_owner": "", "lease_expires_at": nil, "heartbeat_at": nil, "completed_at": &now, "updated_at": now,
		}); err != nil {
			return err
		}
		return s.appendEvent(tx, &committed, AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "run.failed", SessionStatus: "failed", Payload: map[string]any{
			"action_id": action.ID, "error_code": code,
		}})
	})
	if err != nil {
		return err
	}
	s.publishCommitted(committed)
	return cause
}

func (s *CaseDesignerService) prepareExecution(ctx context.Context, actionID, fencing int64, expectedTool string) (*store.PendingAction, *store.AgentRun, *store.AgentSession, *Identity, error) {
	action, run, session, err := s.locateAction(actionID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if action.ToolName != expectedTool {
		return nil, nil, nil, nil, fmt.Errorf("%w: Action 工具类型不匹配", ErrConflict)
	}
	requester, _, err := s.authorizeExecution(ctx, run, action, session.ProjectID)
	if err != nil {
		return nil, nil, nil, nil, s.failExecutionAuthorization(actionID, fencing, err)
	}
	return action, run, session, requester, nil
}

func validateCaseDesignerRun(run *store.AgentRun, fencing int64, now time.Time) error {
	if run.FencingToken != fencing {
		return fmt.Errorf("%w: Run fencing 不匹配", ErrConflict)
	}
	return validatePendingActionRun(run, now, "running", "waiting_approval")
}

var errApprovedActionExpired = errors.New("case designer: approved action expired")

func validateApprovedActionNotExpired(action *store.PendingAction, now time.Time) error {
	if action.ExpiresAt != nil && !action.ExpiresAt.After(now) {
		return errApprovedActionExpired
	}
	return nil
}

func (s *CaseDesignerService) closeExpiredExecution(actionID, fencing int64) error {
	var committed []*store.AgentEvent
	closed := false
	err := s.transaction(func(tx *gorm.DB) error {
		committed = nil
		closed = false
		var located struct {
			RunID     int64
			SessionID int64
		}
		if err := tx.Table("pending_actions").Select("pending_actions.run_id, agent_runs.session_id").
			Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").Where("pending_actions.id = ?", actionID).Take(&located).Error; err != nil {
			return err
		}
		session, err := lockAgentRunSession(tx, located.SessionID)
		if err != nil {
			return err
		}
		run, err := lockAgentRun(tx, located.RunID)
		if err != nil {
			return err
		}
		action, err := lockCaseDesignerAction(tx, actionID)
		if err != nil {
			return err
		}
		if action.RunID != run.ID || run.SessionID != session.ID {
			return ErrNotFound
		}
		if run.FencingToken != fencing || run.Status != "failed" && run.Status != "running" && run.Status != "waiting_approval" {
			return nil
		}
		if run.Status == "failed" && run.ErrorCode == "approval_timeout" {
			closed = true
			return nil
		}
		now := time.Now()
		if action.Status != "approved" || validateApprovedActionNotExpired(action, now) == nil {
			return nil
		}
		closed, err = s.actions.expireRunLocked(tx, session, run, now, &committed)
		return err
	})
	if err != nil {
		return err
	}
	s.publishCommitted(committed)
	if !closed {
		return errApprovedActionExpired
	}
	return nil
}

func (s *CaseDesignerService) AssertPlanApproved(ctx context.Context, sessionID int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var count int64
	err := s.db.Table("pending_actions").Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
		Where("agent_runs.session_id = ? AND pending_actions.tool_name = ? AND pending_actions.status = ?", sessionID, "propose_plan", "executed").
		Where("pending_actions.completed_at IS NOT NULL AND pending_actions.decision_principal_json IS NOT NULL").Count(&count).Error
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%w: create_case 需要同 Session 未被 supersede 的已执行计划", ErrConflict)
	}
	return nil
}

func providerCallID(action *store.PendingAction) (string, error) {
	var snapshot ApprovalSnapshot
	if err := json.Unmarshal([]byte(action.RequestSnapshotJSON), &snapshot); err != nil {
		return "", err
	}
	if strings.TrimSpace(snapshot.ProviderToolCallID) == "" {
		return "", fmt.Errorf("%w: 缺少 provider_tool_call_id", ErrConflict)
	}
	return snapshot.ProviderToolCallID, nil
}

func (s *CaseDesignerService) ExecuteApprovedPlan(ctx context.Context, actionID, fencing int64) (modelgateway.ToolResult, error) {
	locatedAction, _, session, _, err := s.prepareExecution(ctx, actionID, fencing, "propose_plan")
	if err != nil {
		return modelgateway.ToolResult{}, err
	}
	var result modelgateway.ToolResult
	var committed []*store.AgentEvent
	err = s.transaction(func(tx *gorm.DB) error {
		committed = nil
		_, err := lockAgentRunSession(tx, session.ID)
		if err != nil {
			return err
		}
		run, err := lockAgentRun(tx, locatedAction.RunID)
		if err != nil {
			return err
		}
		action, err := lockCaseDesignerAction(tx, actionID)
		if err != nil {
			return err
		}
		if action.RunID != run.ID || run.SessionID != session.ID {
			return ErrNotFound
		}
		callID, err := providerCallID(action)
		if err != nil {
			return err
		}
		result = modelgateway.ToolResult{ToolCallID: callID}
		if action.Status == "executed" {
			result.Content = string([]byte(fmt.Sprintf(`{"plan":"approved","arguments":%s}`, action.ArgsJSON)))
			return nil
		}
		if action.Status != "approved" || action.ToolName != "propose_plan" {
			return fmt.Errorf("%w: propose_plan 不是 approved", ErrConflict)
		}
		now := time.Now()
		if err := validateCaseDesignerRun(run, fencing, now); err != nil {
			return err
		}
		if err := validateApprovedActionNotExpired(action, now); err != nil {
			return err
		}
		updated := tx.Model(&store.PendingAction{}).Where("id = ? AND status = ?", actionID, "approved").
			Updates(map[string]any{"status": "executed", "completed_at": &now})
		if updated.Error != nil || updated.RowsAffected != 1 {
			if updated.Error != nil {
				return updated.Error
			}
			return ErrConflict
		}
		content, err := json.Marshal(map[string]any{"plan": "approved", "arguments": json.RawMessage(action.ArgsJSON)})
		if err != nil {
			return err
		}
		result.Content = string(content)
		if err := s.appendEvent(tx, &committed, AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "plan.approved", Payload: map[string]any{
			"action_id": action.ID, "tool_call_id": callID,
		}}); err != nil {
			return err
		}
		return s.appendEvent(tx, &committed, AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "tool.completed", Payload: map[string]any{
			"action_id": action.ID, "tool_call_id": callID, "tool_name": action.ToolName, "result": result,
		}})
	})
	if errors.Is(err, errApprovedActionExpired) {
		return modelgateway.ToolResult{}, s.closeExpiredExecution(actionID, fencing)
	}
	if err != nil {
		return modelgateway.ToolResult{}, err
	}
	s.publishCommitted(committed)
	return result, nil
}

func decodeCaseDesignerInput(action *store.PendingAction) (int64, CaseInput, error) {
	decoder := json.NewDecoder(strings.NewReader(action.ArgsJSON))
	decoder.UseNumber()
	var args struct {
		ProjectID    json.Number      `json:"project_id"`
		ModuleID     json.Number      `json:"module_id"`
		Title        string           `json:"title"`
		Precondition string           `json:"precondition"`
		Priority     string           `json:"priority"`
		Tags         []string         `json:"tags"`
		Requirement  string           `json:"requirement"`
		Steps        []store.CaseStep `json:"steps"`
	}
	if err := decoder.Decode(&args); err != nil {
		return 0, CaseInput{}, fmt.Errorf("%w: create_case 参数非法", ErrInvalidArgument)
	}
	projectID, err := args.ProjectID.Int64()
	if err != nil {
		return 0, CaseInput{}, fmt.Errorf("%w: project_id 非法", ErrInvalidArgument)
	}
	moduleID, err := args.ModuleID.Int64()
	if err != nil {
		return 0, CaseInput{}, fmt.Errorf("%w: module_id 非法", ErrInvalidArgument)
	}
	return projectID, CaseInput{ModuleID: moduleID, Title: args.Title, Precondition: args.Precondition, Priority: args.Priority, Tags: args.Tags, Requirement: args.Requirement, Steps: args.Steps}, nil
}

func (s *CaseDesignerService) ExecuteApprovedCreate(ctx context.Context, actionID, fencing int64) (*store.TestCase, error) {
	locatedAction, _, session, requester, err := s.prepareExecution(ctx, actionID, fencing, "create_case")
	if err != nil {
		return nil, err
	}
	var created *store.TestCase
	var committed []*store.AgentEvent
	for attempt := 1; attempt <= caseDesignerMaxTransactionAttempts; attempt++ {
		err = s.transaction(func(tx *gorm.DB) error {
			created = nil
			committed = nil
			_, err := lockAgentRunSession(tx, session.ID)
			if err != nil {
				return err
			}
			run, err := lockAgentRun(tx, locatedAction.RunID)
			if err != nil {
				return err
			}
			action, err := lockCaseDesignerAction(tx, actionID)
			if err != nil {
				return err
			}
			if action.RunID != run.ID || run.SessionID != session.ID {
				return ErrNotFound
			}
			if action.Status == "executed" {
				var existing store.TestCase
				if err := tx.Where("origin_pending_action_id = ?", actionID).Take(&existing).Error; err != nil {
					return fmt.Errorf("%w: executed create_case 缺少唯一来源用例", ErrConflict)
				}
				created = &existing
				return nil
			}
			if action.Status != "approved" || action.ToolName != "create_case" {
				return fmt.Errorf("%w: create_case 不是 approved", ErrConflict)
			}
			now := time.Now()
			if err := validateCaseDesignerRun(run, fencing, now); err != nil {
				return err
			}
			if err := validateApprovedActionNotExpired(action, now); err != nil {
				return err
			}
			var existing store.TestCase
			err = tx.Where("origin_pending_action_id = ?", actionID).Take(&existing).Error
			if err == nil {
				created = &existing
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			projectID, input, err := decodeCaseDesignerInput(action)
			if err != nil {
				return err
			}
			if projectID != session.ProjectID {
				return fmt.Errorf("%w: create_case 项目与 Session 不一致", ErrForbidden)
			}
			if err := requireExecutedApprovedPlan(tx, session.ID); err != nil {
				return err
			}
			var project store.Project
			if err := tx.First(&project, projectID).Error; err != nil {
				return err
			}
			if _, err := loadModuleInProject(tx, input.ModuleID, projectID); err != nil {
				return err
			}
			if err := validateTitle(input.Title); err != nil {
				return err
			}
			if err := validatePriority(input.Priority); err != nil {
				return err
			}
			if err := validateSteps(input.Steps); err != nil {
				return err
			}
			input.Steps = normalizeSteps(input.Steps)
			value, err := createCaseInTx(tx, requester, &project, input, &CaseProvenance{SessionID: session.ID, RunID: run.ID, PendingActionID: action.ID})
			if err != nil {
				return err
			}
			created = &value
			updated := tx.Model(&store.PendingAction{}).Where("id = ? AND status = ?", actionID, "approved").
				Updates(map[string]any{"status": "executed", "completed_at": &now})
			if updated.Error != nil || updated.RowsAffected != 1 {
				if updated.Error != nil {
					return updated.Error
				}
				return ErrConflict
			}
			artifact, err := json.Marshal(map[string]any{
				"case_id": value.ID, "project_id": value.ProjectID, "module_id": value.ModuleID,
				"case_no": value.CaseNo, "title": value.Title, "version": value.Version,
				"source": "case_designer", "session_id": session.ID, "run_id": run.ID, "origin_pending_action_id": action.ID,
			})
			if err != nil {
				return err
			}
			file, fileEvent, err := s.files.saveArtifactWithEvent(tx, requester, session.ID, SessionFileInput{FileName: "case-review.json", Size: int64(len(artifact)), Content: bytes.NewReader(artifact), RunID: &run.ID})
			if err != nil {
				return err
			}
			committed = append(committed, fileEvent)
			callID, err := providerCallID(action)
			if err != nil {
				return err
			}
			result := modelgateway.ToolResult{ToolCallID: callID}
			content, err := json.Marshal(map[string]any{"case_id": value.ID, "title": value.Title})
			if err != nil {
				return err
			}
			result.Content = string(content)
			if err := s.appendEvent(tx, &committed, AppendEventInput{SessionID: session.ID, RunID: &run.ID, Type: "case.created", Payload: map[string]any{
				"action_id": action.ID, "case_id": value.ID, "session_file_id": file.ID, "source": "case_designer",
			}}); err != nil {
				return err
			}
			return s.appendEvent(tx, &committed, AppendEventInput{SessionID: session.ID, RunID: &run.ID, Type: "tool.completed", Payload: map[string]any{
				"action_id": action.ID, "tool_call_id": callID, "tool_name": action.ToolName, "result": result,
			}})
		})
		if !errors.Is(err, errCaseNoTaken) || attempt == caseDesignerMaxTransactionAttempts {
			break
		}
	}
	if errors.Is(err, errCaseNoTaken) {
		return nil, s.failExecution(actionID, fencing, fmt.Errorf("%w: 用例编号冲突重试耗尽", ErrConflict), "case_no_conflict", "用例编号分配持续冲突")
	}
	if errors.Is(err, errApprovedActionExpired) {
		return nil, s.closeExpiredExecution(actionID, fencing)
	}
	if err != nil {
		return nil, err
	}
	s.publishCommitted(committed)
	return created, nil
}

func (s *CaseDesignerService) AssertNewRunEnabled(actor *Identity, sessionID int64) error {
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeWrite); err != nil {
		return err
	}
	var enabled bool
	if err := s.db.Model(&store.Project{}).Where("id = ?", session.ProjectID).Select("case_designer_enabled").Scan(&enabled).Error; err != nil {
		return err
	}
	if !enabled {
		return fmt.Errorf("%w: 项目未启用 Case Designer", ErrConflict)
	}
	return nil
}

func (s *CaseDesignerService) ListAgents(actor *Identity, projectID int64) ([]store.Agent, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var agents []store.Agent
	err := s.db.Where("project_id = ?", projectID).Order("created_at DESC, id DESC").Find(&agents).Error
	return agents, err
}

func (s *CaseDesignerService) GetAgent(actor *Identity, agentID int64) (*store.Agent, error) {
	var agent store.Agent
	if err := s.db.First(&agent, agentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, agent.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	return &agent, nil
}

func (s *CaseDesignerService) AgentVersionID(agentID int64, version int) (int64, error) {
	var id int64
	if err := s.db.Model(&store.AgentVersion{}).Where("agent_id = ? AND version = ?", agentID, version).Select("id").Scan(&id).Error; err != nil {
		return 0, err
	}
	if id == 0 {
		return 0, ErrNotFound
	}
	return id, nil
}

func (s *CaseDesignerService) ListAgentVersions(actor *Identity, agentID int64) ([]store.AgentVersion, error) {
	agent, err := s.GetAgent(actor, agentID)
	if err != nil {
		return nil, err
	}
	var versions []store.AgentVersion
	err = s.db.Where("agent_id = ?", agent.ID).Order("version DESC").Find(&versions).Error
	return versions, err
}

func (s *CaseDesignerService) GetPendingAction(actor *Identity, actionID int64) (*store.PendingAction, *store.AgentSession, error) {
	action, _, session, err := s.locateAction(actionID)
	if err != nil {
		return nil, nil, err
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, nil, err
	}
	return action, session, nil
}

func (s *CaseDesignerService) GetRunStartedAt(runID int64) (*time.Time, error) {
	var event store.AgentEvent
	if err := s.db.Select("created_at").Where("run_id = ? AND type = ?", runID, "run.started").Order("seq ASC").First(&event).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("查询 Run 启动事件: %w", err)
	}
	created := event.CreatedAt
	return &created, nil
}

func (s *CaseDesignerService) GetCancelledRun(actor *Identity, sessionID, preferredID int64) (*store.AgentRun, error) {
	run, err := s.GetLatestRun(actor, sessionID)
	if err != nil {
		return nil, err
	}
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	if preferredID > 0 {
		var preferred store.AgentRun
		if err := s.db.Where("id = ? AND session_id = ? AND cancel_requested = ?", preferredID, sessionID, true).First(&preferred).Error; err == nil {
			return &preferred, nil
		}
	}
	var cancelled store.AgentRun
	if err := s.db.Where("session_id = ? AND cancel_requested = ?", sessionID, true).Order("id DESC").First(&cancelled).Error; err != nil {
		return run, nil
	}
	return &cancelled, nil
}

func (s *CaseDesignerService) GetLatestRun(actor *Identity, sessionID int64) (*store.AgentRun, error) {
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var run store.AgentRun
	if err := s.db.Where("session_id = ?", sessionID).Order("id DESC").First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &run, nil
}

func (s *CaseDesignerService) GetCaseDraft(actor *Identity, actionID int64) (*CaseDraftView, error) {
	action, _, err := s.GetPendingAction(actor, actionID)
	if err != nil {
		return nil, err
	}
	if action.ToolName != "create_case" {
		return nil, fmt.Errorf("%w: 不是用例草稿", ErrNotFound)
	}
	view := &CaseDraftView{Action: *action}
	var created store.TestCase
	if err := s.db.Where("origin_pending_action_id = ?", actionID).Take(&created).Error; err == nil {
		view.Case = &created
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	return view, nil
}

func (s *CaseDesignerService) ListPendingActions(actor *Identity, sessionID int64) ([]store.PendingAction, error) {
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var actions []store.PendingAction
	err := s.db.Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").Where("agent_runs.session_id = ?", sessionID).Order("pending_actions.id ASC").Find(&actions).Error
	return actions, err
}

func (s *CaseDesignerService) ListSessionFiles(actor *Identity, sessionID int64) ([]store.AgentSessionFile, error) {
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var files []store.AgentSessionFile
	err := s.db.Where("session_id = ?", sessionID).Order("created_at DESC, id DESC").Find(&files).Error
	return files, err
}

func (s *CaseDesignerService) ListCaseDrafts(actor *Identity, sessionID int64) ([]CaseDraftView, error) {
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var actions []store.PendingAction
	if err := s.db.Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
		Where("agent_runs.session_id = ? AND pending_actions.tool_name = ?", sessionID, "create_case").Order("pending_actions.id ASC").Find(&actions).Error; err != nil {
		return nil, err
	}
	views := make([]CaseDraftView, 0, len(actions))
	for i := range actions {
		view := CaseDraftView{Action: actions[i]}
		var created store.TestCase
		if err := s.db.Where("origin_pending_action_id = ?", actions[i].ID).Take(&created).Error; err == nil {
			view.Case = &created
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *CaseDesignerService) DecideCaseDraft(actor *Identity, actionID int64, in DecisionInput) error {
	return s.actions.Decide(actor, actionID, in)
}
