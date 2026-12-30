package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const (
	runnerLeaseTTL      = 30 * time.Second
	conflictRetryLimit  = 5
	conflictRetryWindow = time.Minute
)

var (
	errWaitingApproval        = errors.New("harness: waiting for approval")
	errApprovedActionsRemain  = errors.New("harness: other approved actions remain")
	errBudgetExceeded         = errors.New("harness: budget exceeded")
	errConflictRetryExhausted = errors.New("harness: conflict retry budget exhausted")
)

type GatewayResolver interface {
	ResolvePinned(modelgateway.RuntimeSnapshot) (modelgateway.ResolvedRuntime, error)
}

type CaseExecutor interface {
	EnsureContextSnapshot(ctx context.Context, sessionID int64, fencing int64) error
	AssertPlanApproved(ctx context.Context, sessionID int64) error
	ExecuteApprovedPlan(ctx context.Context, actionID int64, fencing int64) (modelgateway.ToolResult, error)
	ExecuteApprovedCreate(ctx context.Context, actionID int64, fencing int64) (*store.TestCase, error)
}

type RunnerConfig struct {
	DB           *gorm.DB
	Gateways     GatewayResolver
	Identities   IdentityResolver
	Tools        *ToolRegistry
	Actions      *service.PendingActionService
	Cases        CaseExecutor
	Events       *service.AgentEventService
	Runs         *service.AgentRunService
	Instructions *service.AgentInstructionService
	OwnerID      string
}

func NewRunner(config RunnerConfig) (*Runner, error) {
	if config.DB == nil || config.Gateways == nil || config.Identities == nil || config.Tools == nil ||
		config.Actions == nil || config.Cases == nil || config.Events == nil || config.Runs == nil {
		return nil, fmt.Errorf("%w: Runner 依赖未完整装配", service.ErrInvalidArgument)
	}
	if config.Instructions == nil {
		config.Instructions = service.NewAgentInstructionService(config.DB)
	}
	return &Runner{
		db: config.DB, gateways: config.Gateways, identities: config.Identities, tools: config.Tools,
		actions: config.Actions, cases: config.Cases, events: config.Events, runs: config.Runs, instructions: config.Instructions,
		owner: config.OwnerID, cancels: make(map[int64]context.CancelFunc),
	}, nil
}

type Runner struct {
	db           *gorm.DB
	gateways     GatewayResolver
	identities   IdentityResolver
	tools        *ToolRegistry
	actions      *service.PendingActionService
	cases        CaseExecutor
	events       *service.AgentEventService
	runs         *service.AgentRunService
	instructions *service.AgentInstructionService
	wg           sync.WaitGroup
	mu           sync.Mutex
	cancels      map[int64]context.CancelFunc

	owner            string
	closed           bool
	dispatcherCancel context.CancelFunc
}

func (r *Runner) instructionService() *service.AgentInstructionService {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.instructions == nil {
		r.instructions = service.NewAgentInstructionService(r.db)
	}
	return r.instructions
}

func (r *Runner) ownerID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == "" {
		r.owner = fmt.Sprintf("harness-%d", store.NewID())
	}
	return r.owner
}

func (r *Runner) register(parent context.Context, runID int64) (context.Context, context.CancelFunc, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, false, fmt.Errorf("%w: Runner 已关闭", service.ErrConflict)
	}
	if r.cancels == nil {
		r.cancels = make(map[int64]context.CancelFunc)
	}
	if _, exists := r.cancels[runID]; exists {
		return nil, nil, true, nil
	}
	ctx, cancel := context.WithCancel(parent)
	r.cancels[runID] = cancel
	r.wg.Add(1)
	return ctx, cancel, false, nil
}

func (r *Runner) CancelRun(runID int64) {
	r.mu.Lock()
	cancel := r.cancels[runID]
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (r *Runner) unregister(runID int64, cancel context.CancelFunc) {
	cancel()
	r.mu.Lock()
	delete(r.cancels, runID)
	r.mu.Unlock()
	r.wg.Done()
}

func (r *Runner) Run(ctx context.Context, runID int64) error {
	runCtx, cancel, active, err := r.register(ctx, runID)
	if err != nil || active {
		return err
	}
	defer r.unregister(runID, cancel)
	return r.execute(runCtx, runID, 0, false)
}

func (r *Runner) Start(runID int64) error {
	runCtx, cancel, active, err := r.register(context.Background(), runID)
	if err != nil || active {
		return err
	}
	go func() {
		defer r.unregister(runID, cancel)
		_ = r.execute(runCtx, runID, 0, false)
	}()
	return nil
}

func (r *Runner) ResumeDecided(actionID int64) error {
	return r.resumeDecided(actionID, false)
}

func (r *Runner) launch(fn func()) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		fn()
	}()
	return true
}

func (r *Runner) NotifyDecided(actionID int64) {
	if actionID <= 0 {
		return
	}
	r.launch(func() {
		_ = r.resumeDecided(actionID, true)
	})
}

func (r *Runner) shouldResumeRejected(run *store.AgentRun, action *store.PendingAction) (bool, error) {
	if run.CancelRequested || (run.Status != "running" && run.Status != "waiting_approval" && run.Status != "queued") {
		return false, nil
	}
	var pendingCount int64
	if err := r.db.Model(&store.PendingAction{}).Where("run_id = ? AND status = ?", run.ID, "pending").Count(&pendingCount).Error; err != nil {
		return false, err
	}
	if pendingCount > 0 {
		return false, nil
	}
	callID, err := persistedProviderCallID(*action)
	if err != nil {
		return false, err
	}
	var events []store.AgentEvent
	if err := r.db.Select("payload_json").Where("run_id = ? AND type IN ?", run.ID, []string{"tool.completed", "tool.failed", "tool.simulated"}).Find(&events).Error; err != nil {
		return false, err
	}
	for _, event := range events {
		var payload toolEventPayload
		if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
			continue
		}
		if payload.ToolCallID == callID || payload.Result.ToolCallID == callID {
			return false, nil
		}
	}
	return true, nil
}

func (r *Runner) resumeDecided(actionID int64, allowQueued bool) error {
	var action store.PendingAction
	if err := r.db.First(&action, actionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return service.ErrNotFound
		}
		return err
	}
	if action.Status != "approved" && action.Status != "rejected" {
		return nil
	}
	if action.Status == "rejected" {
		var run store.AgentRun
		if err := r.db.First(&run, action.RunID).Error; err != nil {
			return err
		}
		ok, err := r.shouldResumeRejected(&run, &action)
		if err != nil || !ok {
			return err
		}
	}
	runCtx, cancel, active, err := r.register(context.Background(), action.RunID)
	if err != nil || active {
		return err
	}
	defer r.unregister(action.RunID, cancel)
	return r.execute(runCtx, action.RunID, actionID, allowQueued)
}

func (r *Runner) prepareLease(runID int64, credentialSHA256 string) (*store.AgentRun, error) {
	var current store.AgentRun
	if err := r.db.First(&current, runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, service.ErrNotFound
		}
		return nil, err
	}
	now := time.Now()
	if current.CancelRequested || current.Status == "cancelling" {
		return &current, errRunCancelled
	}
	if current.Status == "queued" {
		return r.runs.ClaimWithCredential(current.SessionID, r.ownerID(), now, runnerLeaseTTL, credentialSHA256)
	}
	if current.Status != "running" && current.Status != "waiting_approval" {
		return nil, fmt.Errorf("%w: Agent Run 已处于终态", service.ErrConflict)
	}
	if current.LeaseOwner != r.ownerID() || current.LeaseExpiresAt == nil || !current.LeaseExpiresAt.After(now) {
		return nil, fmt.Errorf("%w: Agent Run 租约不属于当前 Runner 或已过期", service.ErrConflict)
	}
	expiresAt := now.Add(runnerLeaseTTL)
	if err := r.runs.Heartbeat(current.ID, current.LeaseOwner, current.FencingToken, expiresAt); err != nil {
		return nil, err
	}
	current.LeaseExpiresAt = &expiresAt
	current.HeartbeatAt = &now
	return &current, nil
}

var errRunCancelled = errors.New("harness: run cancelled")

func (r *Runner) execute(ctx context.Context, runID, resumeActionID int64, allowQueuedResume bool) error {
	var run store.AgentRun
	if err := r.db.WithContext(ctx).First(&run, runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return service.ErrNotFound
		}
		return err
	}
	if resumeActionID > 0 {
		var action store.PendingAction
		if err := r.db.WithContext(ctx).First(&action, resumeActionID).Error; err != nil {
			return err
		}
		if (action.Status != "approved" && action.Status != "rejected") || action.RunID != run.ID {
			return nil
		}
		if action.Status == "rejected" {
			ok, err := r.shouldResumeRejected(&run, &action)
			if err != nil || !ok {
				return err
			}
		}
	}
	if run.CancelRequested || run.Status == "cancelling" {
		return r.finishRun(run.ID, run.FencingToken, run.LeaseOwner, "cancelled", "", "")
	}
	if run.Status != "queued" && run.Status != "running" && run.Status != "waiting_approval" {
		if resumeActionID > 0 {
			return nil
		}
		return nil
	}
	if run.Status == "queued" && resumeActionID > 0 && !allowQueuedResume {
		return fmt.Errorf("%w: 公开审批恢复不得 Claim 已 requeue 的旧 Run", service.ErrConflict)
	}
	var session store.AgentSession
	if err := r.db.WithContext(ctx).First(&session, run.SessionID).Error; err != nil {
		return err
	}
	var version store.AgentVersion
	if err := r.db.WithContext(ctx).First(&version, session.AgentVersionID).Error; err != nil {
		return err
	}
	runtime, err := r.resolveRuntime(run, version)
	if err != nil {
		return err
	}
	leased, err := r.prepareLease(runID, runtime.CredentialSHA256)
	if errors.Is(err, errRunCancelled) {
		return r.finishRun(run.ID, run.FencingToken, run.LeaseOwner, "cancelled", "", "")
	}
	if err != nil {
		return err
	}
	run = *leased

	var principal service.PrincipalRef
	if err := json.Unmarshal([]byte(run.PrincipalJSON), &principal); err != nil {
		return fmt.Errorf("解析 Run principal: %w", err)
	}
	actor, err := r.identities.Resolve(ctx, principal)
	if err != nil {
		if resumeActionID > 0 {
			if closer, ok := r.cases.(interface {
				FailExecutionAuthorization(int64, int64, error) error
			}); ok {
				if closeErr := closer.FailExecutionAuthorization(resumeActionID, run.FencingToken, err); closeErr != nil && !errors.Is(closeErr, service.ErrConflict) && !errors.Is(closeErr, err) {
					return closeErr
				}
			}
		}
		return r.finishClaimedError(run, err, "identity_unavailable")
	}

	runCtx, cancel := context.WithCancel(ctx)
	group, groupCtx := errgroup.WithContext(runCtx)
	leaseRunID, leaseFencing, leaseOwner := run.ID, run.FencingToken, r.ownerID()
	group.Go(func() error {
		ticker := time.NewTicker(runnerLeaseTTL / 3)
		defer ticker.Stop()
		for {
			select {
			case <-groupCtx.Done():
				return nil
			case <-ticker.C:
				if err := r.runs.Heartbeat(leaseRunID, leaseOwner, leaseFencing, time.Now().Add(runnerLeaseTTL)); err != nil {
					cancel()
					return err
				}
			}
		}
	})
	group.Go(func() error {
		defer cancel()
		if resumeActionID > 0 {
			var decided store.PendingAction
			if err := r.db.WithContext(groupCtx).First(&decided, resumeActionID).Error; err != nil {
				return err
			}
			if decided.Status == "approved" {
				paused, err := r.resumeApproved(groupCtx, &run, actor, resumeActionID)
				if errors.Is(err, errApprovedActionsRemain) {
					return nil
				}
				if err != nil {
					return err
				}
				if paused {
					return errWaitingApproval
				}
			}
		}
		state := loopState{
			runner: r, run: &run, session: &session, version: &version,
			actor: actor, principal: principal, runtime: runtime,
		}
		err = state.execute(groupCtx)
		switch {
		case err == nil:
			return r.finishRun(run.ID, run.FencingToken, run.LeaseOwner, "succeeded", "", "")
		case errors.Is(err, errWaitingApproval):
			return errWaitingApproval
		case errors.Is(err, errBudgetExceeded):
			if finishErr := r.finishRun(run.ID, run.FencingToken, run.LeaseOwner, "failed", "budget_exceeded", errBudgetExceeded.Error()); finishErr != nil {
				return finishErr
			}
			return nil
		default:
			return err
		}
	})
	err = group.Wait()
	cancel()
	if err == nil {
		return nil
	}
	var current store.AgentRun
	if loadErr := r.db.Select("status", "cancel_requested", "fencing_token", "lease_owner").First(&current, run.ID).Error; loadErr == nil {
		if errors.Is(err, errWaitingApproval) {
			if (current.Status == "running" || current.Status == "waiting_approval") && !current.CancelRequested &&
				current.FencingToken == run.FencingToken && current.LeaseOwner == run.LeaseOwner {
				if err := r.persistWaitingApproval(&run); err != nil {
					return err
				}
				return nil
			}
			return err
		}
	}
	return r.finishClaimedError(run, err, "run_failed")
}

func transientTransactionConflict(err error) bool {
	if err == nil {
		return false
	}
	var stateErr interface{ SQLState() string }
	if errors.As(err, &stateErr) {
		switch strings.ToLower(stateErr.SQLState()) {
		case "40001", "40p01":
			return true
		}
	}
	for current := err; current != nil; current = errors.Unwrap(current) {
		message := strings.ToLower(current.Error())
		for _, marker := range []string{"40001", "40p01", "could not serialize", "deadlock detected", "database is locked", "database table is locked", "sqlite_busy"} {
			if strings.Contains(message, marker) {
				return true
			}
		}
	}
	return false
}

func (r *Runner) finishClaimedError(run store.AgentRun, cause error, code string) error {
	var persisted struct {
		Status          string
		CancelRequested bool
	}
	if err := r.db.Model(&store.AgentRun{}).Select("status", "cancel_requested").Where("id = ?", run.ID).Take(&persisted).Error; err != nil {
		return err
	}
	if persisted.CancelRequested || persisted.Status == "cancelling" {
		if err := r.finishRun(run.ID, run.FencingToken, run.LeaseOwner, "cancelled", "", ""); err != nil && !errors.Is(err, service.ErrConflict) {
			return err
		}
		return nil
	}
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		return nil
	}
	if transientTransactionConflict(cause) {
		err := r.requeueClaimedConflict(run)
		if !errors.Is(err, errConflictRetryExhausted) {
			return err
		}
		code = "conflict_retry_exhausted"
	}
	if err := r.finishRun(run.ID, run.FencingToken, run.LeaseOwner, "failed", code, publicRunErrorMessage(code, cause)); err != nil && !errors.Is(err, service.ErrConflict) {
		return err
	}
	return cause
}

func publicRunErrorMessage(code string, cause error) string {
	switch code {
	case "budget_exceeded":
		return "超出执行预算"
	case "approval_timeout":
		return "审批已超时"
	case "identity_unavailable", "identity_or_permission_revoked":
		return "执行身份或权限已失效"
	case "model_error":
		return "模型服务调用失败"
	default:
		if cause != nil {
			if errors.Is(cause, service.ErrInvalidArgument) {
				return "执行参数校验未通过"
			}
			if errors.Is(cause, service.ErrForbidden) {
				return "当前执行身份无权限"
			}
		}
		return "运行执行失败"
	}
}

func (r *Runner) requeueClaimedConflict(run store.AgentRun) error {
	var committed *store.AgentEvent
	exhausted := false
	err := r.db.Transaction(func(tx *gorm.DB) error {
		committed = nil
		exhausted = false
		session, current, err := lockRunnerWriteScope(tx, run.SessionID, run.ID)
		if err != nil {
			return err
		}
		if session.LatestRunID == nil || *session.LatestRunID != current.ID || current.CancelRequested ||
			current.Status != "running" && current.Status != "waiting_approval" && current.Status != "queued" ||
			current.FencingToken != run.FencingToken || current.LeaseOwner != run.LeaseOwner || current.LeaseOwner == "" {
			return nil
		}
		now := time.Now()
		var recent []store.AgentEvent
		if err := tx.Select("payload_json").Where("run_id = ? AND type = ? AND created_at >= ?", current.ID, "run.requeued", now.Add(-conflictRetryWindow)).
			Find(&recent).Error; err != nil {
			return err
		}
		retries := 0
		for _, event := range recent {
			var payload struct {
				Reason string `json:"reason"`
			}
			if json.Unmarshal([]byte(event.PayloadJSON), &payload) == nil && payload.Reason == "conflict_retry" {
				retries++
			}
		}
		if retries >= conflictRetryLimit {
			exhausted = true
			return nil
		}
		nextFencing := current.FencingToken + 1
		res := tx.Model(&store.AgentRun{}).
			Where("id = ? AND fencing_token = ? AND status IN ?", current.ID, current.FencingToken, []string{"running", "waiting_approval", "queued"}).
			Updates(map[string]any{
				"status": "queued", "fencing_token": nextFencing, "lease_owner": "",
				"lease_expires_at": nil, "heartbeat_at": nil, "error_code": "", "error_message": "", "updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return nil
		}
		committed, err = r.events.Append(tx, service.AppendEventInput{
			SessionID: session.ID, RunID: &current.ID, Type: "run.requeued", SessionStatus: "queued",
			Payload: map[string]any{"previous_fencing_token": current.FencingToken, "fencing_token": nextFencing, "reason": "conflict_retry"},
		})
		return err
	})
	if err != nil {
		return err
	}
	if exhausted {
		return errConflictRetryExhausted
	}
	r.events.PublishCommitted(committed)
	return service.ErrConflict
}

func (r *Runner) resolveRuntime(run store.AgentRun, version store.AgentVersion) (modelgateway.ResolvedRuntime, error) {
	snapshot, err := runtimeSnapshot(run.ModelRuntimeSnapshot, version)
	if err != nil {
		return modelgateway.ResolvedRuntime{}, err
	}
	resolved, err := r.gateways.ResolvePinned(snapshot)
	if err != nil {
		return modelgateway.ResolvedRuntime{}, err
	}
	if resolved.Gateway == nil {
		return modelgateway.ResolvedRuntime{}, errors.New("harness: resolved gateway is nil")
	}
	return resolved, nil
}

func runtimeSnapshot(raw string, version store.AgentVersion) (modelgateway.RuntimeSnapshot, error) {
	if strings.TrimSpace(raw) == "" {
		raw = version.ModelSnapshot
	}
	var pinned struct {
		APIFormat     string  `json:"api_format"`
		BaseURL       string  `json:"base_url"`
		DisplayName   string  `json:"display_name"`
		ModelID       string  `json:"model_id"`
		Temperature   float64 `json:"temperature"`
		VisionEnabled bool    `json:"vision_enabled"`
	}
	if err := json.Unmarshal([]byte(raw), &pinned); err != nil {
		return modelgateway.RuntimeSnapshot{}, fmt.Errorf("解析生产模型钉版快照: %w", err)
	}
	if version.ModelID <= 0 || strings.TrimSpace(pinned.ModelID) == "" {
		return modelgateway.RuntimeSnapshot{}, fmt.Errorf("%w: Run 缺少内部模型 ID 或外部模型名", service.ErrConflict)
	}
	return modelgateway.RuntimeSnapshot{
		ModelID: version.ModelID, Model: pinned.ModelID, APIFormat: pinned.APIFormat,
		BaseURL: pinned.BaseURL, Temperature: pinned.Temperature,
	}, nil
}

func lockRunnerWriteScope(tx *gorm.DB, sessionID, runID int64) (*store.AgentSession, *store.AgentRun, error) {
	sessionQuery := tx
	runQuery := tx
	if tx.Dialector.Name() == "postgres" {
		sessionQuery = sessionQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		runQuery = runQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var session store.AgentSession
	if err := sessionQuery.Where("id = ?", sessionID).Take(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, service.ErrNotFound
		}
		return nil, nil, err
	}
	var run store.AgentRun
	if err := runQuery.Where("id = ?", runID).Take(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, service.ErrNotFound
		}
		return nil, nil, err
	}
	return &session, &run, nil
}

func validateRunnerWriteScope(tx *gorm.DB, run *store.AgentRun) error {
	session, current, err := lockRunnerWriteScope(tx, run.SessionID, run.ID)
	if err != nil {
		return err
	}
	if session.LatestRunID == nil || *session.LatestRunID != run.ID || current.SessionID != session.ID ||
		current.FencingToken != run.FencingToken || current.LeaseOwner != run.LeaseOwner ||
		current.CancelRequested || (current.Status != "running" && current.Status != "waiting_approval") ||
		current.LeaseOwner == "" || current.LeaseExpiresAt == nil || !current.LeaseExpiresAt.After(time.Now()) {
		return fmt.Errorf("%w: Session、owner、fencing、状态或租约已变化", service.ErrConflict)
	}
	return nil
}

func (r *Runner) finishRun(runID, fencing int64, owner, status, code, message string) error {
	var location struct{ SessionID int64 }
	if err := r.db.Model(&store.AgentRun{}).Select("session_id").Where("id = ?", runID).Take(&location).Error; err != nil {
		return err
	}
	var committed []*store.AgentEvent
	now := time.Now()
	err := r.db.Transaction(func(tx *gorm.DB) error {
		committed = nil
		session, run, err := lockRunnerWriteScope(tx, location.SessionID, runID)
		if err != nil {
			return err
		}
		if session.LatestRunID == nil || *session.LatestRunID != run.ID || run.SessionID != session.ID ||
			run.FencingToken != fencing || run.LeaseOwner != owner {
			return fmt.Errorf("%w: 终态写入 Session、owner 或 fencing 已变化", service.ErrConflict)
		}
		if run.Status != "queued" && run.Status != "running" && run.Status != "waiting_approval" && run.Status != "cancelling" {
			return nil
		}
		if status == "cancelled" {
			if !run.CancelRequested && run.Status != "cancelling" {
				return fmt.Errorf("%w: 非持久取消不得写 cancelled", service.ErrConflict)
			}
		} else if run.CancelRequested || run.Status == "cancelling" || run.LeaseOwner == "" ||
			run.LeaseExpiresAt == nil || !run.LeaseExpiresAt.After(now) {
			return fmt.Errorf("%w: 非取消终态需要有效捕获租约", service.ErrConflict)
		}
		if status == "failed" {
			query := tx.Where("run_id = ? AND status = ? AND completed_at IS NULL", run.ID, "approved").Order("id ASC")
			if tx.Dialector.Name() == "postgres" {
				query = query.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			var actions []store.PendingAction
			if err := query.Find(&actions).Error; err != nil {
				return err
			}
			for _, action := range actions {
				result := tx.Model(&store.PendingAction{}).Where("id = ? AND status = ? AND completed_at IS NULL", action.ID, "approved").
					Updates(map[string]any{"status": "failed", "completed_at": &now})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return fmt.Errorf("%w: 失败 Run 的 approved action 已变化", service.ErrConflict)
				}
				event, err := r.events.Append(tx, service.AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "tool.failed", Payload: map[string]any{
					"action_id": action.ID, "tool_call_id": action.ToolCallID, "tool_name": action.ToolName,
					"result": modelgateway.ToolResult{ToolCallID: action.ToolCallID, Content: message, IsError: true},
				}})
				if err != nil {
					return err
				}
				committed = append(committed, event)
			}
		}
		updates := map[string]any{
			"status": status, "error_code": code, "error_message": message,
			"lease_owner": "", "lease_expires_at": nil, "heartbeat_at": nil,
			"completed_at": &now, "updated_at": now,
		}
		result := tx.Model(&store.AgentRun{}).
			Where("id = ? AND fencing_token = ? AND lease_owner = ? AND status IN ?", runID, fencing, owner, []string{"queued", "running", "waiting_approval", "cancelling"}).
			Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: Run 终态已变化", service.ErrConflict)
		}
		eventType := "run." + status
		sessionStatus := status
		if status == "succeeded" {
			sessionStatus = "completed"
		}
		payload := map[string]any{}
		if code != "" {
			payload["error_code"] = code
		}
		event, err := r.events.Append(tx, service.AppendEventInput{
			SessionID: run.SessionID, RunID: &runID, Type: eventType,
			SessionStatus: sessionStatus, Payload: payload,
		})
		if err != nil {
			return err
		}
		committed = append(committed, event)
		return nil
	})
	if err == nil {
		for _, event := range committed {
			r.events.PublishCommitted(event)
		}
	}
	return err
}

func (r *Runner) persistWaitingApproval(run *store.AgentRun) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		session, current, err := lockRunnerWriteScope(tx, run.SessionID, run.ID)
		if err != nil {
			return err
		}
		now := time.Now()
		if session.LatestRunID == nil || *session.LatestRunID != current.ID || current.SessionID != session.ID ||
			current.FencingToken != run.FencingToken || current.LeaseOwner != run.LeaseOwner || current.CancelRequested ||
			(current.Status != "running" && current.Status != "waiting_approval") || current.LeaseOwner == "" ||
			current.LeaseExpiresAt == nil || !current.LeaseExpiresAt.After(now) {
			return fmt.Errorf("%w: waiting 持久化时 Session、owner、fencing、状态或租约已变化", service.ErrConflict)
		}
		var earliest store.PendingAction
		err = tx.Select("expires_at").Where("run_id = ? AND status = ? AND expires_at IS NOT NULL", current.ID, "pending").
			Order("expires_at ASC").Take(&earliest).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if earliest.ExpiresAt == nil {
			return fmt.Errorf("%w: waiting Run 缺少审批到期时间", service.ErrConflict)
		}
		result := tx.Model(&store.AgentRun{}).
			Where("id = ? AND fencing_token = ? AND lease_owner = ? AND status IN ?", current.ID, current.FencingToken, current.LeaseOwner, []string{"running", "waiting_approval"}).
			Where("lease_expires_at IS NOT NULL AND lease_expires_at > ?", now).
			Updates(map[string]any{
				"status": "waiting_approval", "lease_expires_at": earliest.ExpiresAt, "heartbeat_at": &now, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: waiting Run 状态或租约已变化", service.ErrConflict)
		}
		result = tx.Model(&store.AgentSession{}).Where("id = ?", session.ID).
			Updates(map[string]any{"status": "waiting_approval", "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: waiting Session 状态已变化", service.ErrConflict)
		}
		return nil
	})
}

func (r *Runner) finalizeCancelling() error {
	var runs []store.AgentRun
	if err := r.db.Where("status = ? OR (cancel_requested = ? AND status IN ?)", "cancelling", true,
		[]string{"queued", "running", "waiting_approval"}).Find(&runs).Error; err != nil {
		return err
	}
	for _, run := range runs {
		r.CancelRun(run.ID)
		if err := r.finishRun(run.ID, run.FencingToken, run.LeaseOwner, "cancelled", "", ""); err != nil && !errors.Is(err, service.ErrConflict) {
			return err
		}
	}
	return nil
}

func (r *Runner) scan(ctx context.Context, recovering bool) error {
	if err := r.finalizeCancelling(); err != nil {
		return err
	}
	if err := r.actions.ExpirePending(time.Now()); err != nil {
		return err
	}
	if _, err := r.runs.RequeueExpired(time.Now()); err != nil {
		return err
	}
	if recovering {
		if _, err := r.runs.RequeueForRecovery(r.ownerID(), time.Now(), runnerLeaseTTL); err != nil {
			return err
		}
	}
	var approved []int64
	if err := r.db.WithContext(ctx).Model(&store.PendingAction{}).
		Select("pending_actions.id").Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
		Where("pending_actions.status = ? AND agent_runs.status IN ? AND agent_runs.cancel_requested = ?", "approved", []string{"queued", "running", "waiting_approval"}, false).
		Order("pending_actions.id ASC").Pluck("id", &approved).Error; err != nil {
		return err
	}
	for _, actionID := range approved {
		if err := r.resumeDecided(actionID, true); err != nil && !errors.Is(err, service.ErrConflict) && !errors.Is(err, context.Canceled) &&
			!errors.Is(err, service.ErrUnauthenticated) && !errors.Is(err, service.ErrForbidden) {
			return err
		}
	}
	var queued []int64
	if err := r.db.WithContext(ctx).Model(&store.AgentRun{}).Where("status = ?", "queued").Order("id ASC").Pluck("id", &queued).Error; err != nil {
		return err
	}
	for _, runID := range queued {
		if err := r.Start(runID); err != nil && !errors.Is(err, service.ErrConflict) {
			return err
		}
	}
	return nil
}

func (r *Runner) RecoverStartup(ctx context.Context) error {
	return r.scan(ctx, true)
}

// ReconcileStartup 只做状态接管与到期清理，不执行任何模型循环。
func (r *Runner) ReconcileStartup(ctx context.Context) error {
	var errs []error
	if err := r.finalizeCancelling(); err != nil {
		errs = append(errs, err)
	}
	if err := r.actions.ExpirePending(time.Now()); err != nil {
		errs = append(errs, err)
	}
	if _, err := r.runs.RequeueExpired(time.Now()); err != nil {
		errs = append(errs, err)
	}
	if _, err := r.runs.RequeueForRecovery(r.ownerID(), time.Now(), runnerLeaseTTL); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return ctx.Err()
}

// scanDispatcher 每轮非阻塞派发 approved/无 pending 的 rejected/queued；任何单项或维护失败都不提前退出本轮。
func (r *Runner) scanDispatcher(ctx context.Context) {
	if err := ctx.Err(); err != nil {
		return
	}
	_ = r.finalizeCancelling()
	_ = r.actions.ExpirePending(time.Now())
	_, _ = r.runs.RequeueExpired(time.Now())

	var decided []int64
	if err := r.db.WithContext(ctx).Table("pending_actions").
		Select("pending_actions.id").
		Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
		Where("(pending_actions.status = ? OR (pending_actions.status = ? AND NOT EXISTS (SELECT 1 FROM pending_actions AS pending WHERE pending.run_id = pending_actions.run_id AND pending.status = ?))) AND agent_runs.status IN ? AND agent_runs.cancel_requested = ?",
			"approved", "rejected", "pending", []string{"queued", "running", "waiting_approval"}, false).
		Order("pending_actions.id ASC").Pluck("id", &decided).Error; err == nil {
		for _, id := range decided {
			id := id
			r.launch(func() {
				_ = r.resumeDecided(id, true)
			})
		}
	}
	var queued []int64
	if err := r.db.WithContext(ctx).Model(&store.AgentRun{}).Where("status = ?", "queued").Order("id ASC").Pluck("id", &queued).Error; err == nil {
		for _, runID := range queued {
			_ = r.Start(runID)
		}
	}
}

func (r *Runner) StartDispatcher(ctx context.Context) {
	r.mu.Lock()
	if r.closed || r.dispatcherCancel != nil {
		r.mu.Unlock()
		return
	}
	dispatcherCtx, cancel := context.WithCancel(ctx)
	r.dispatcherCancel = cancel
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			r.scanDispatcher(dispatcherCtx)
			select {
			case <-dispatcherCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (r *Runner) Close(ctx context.Context) error {
	r.mu.Lock()
	r.closed = true
	dispatcherCancel := r.dispatcherCancel
	cancels := make([]context.CancelFunc, 0, len(r.cancels))
	for _, cancel := range r.cancels {
		cancels = append(cancels, cancel)
	}
	r.mu.Unlock()
	if dispatcherCancel != nil {
		dispatcherCancel()
	}
	for _, cancel := range cancels {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("关闭 Agent Runner: %w", ctx.Err())
	}
}

func errorMessage(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}
