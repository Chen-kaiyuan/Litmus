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

	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const runnerLeaseTTL = 30 * time.Second

var (
	errWaitingApproval = errors.New("harness: waiting for approval")
	errBudgetExceeded  = errors.New("harness: budget exceeded")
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

type Runner struct {
	db         *gorm.DB
	gateways   GatewayResolver
	identities IdentityResolver
	tools      *ToolRegistry
	actions    *service.PendingActionService
	cases      CaseExecutor
	events     *service.AgentEventService
	runs       *service.AgentRunService
	wg         sync.WaitGroup
	mu         sync.Mutex
	cancels    map[int64]context.CancelFunc

	owner            string
	closed           bool
	dispatcherCancel context.CancelFunc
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
	return r.execute(runCtx, runID, 0)
}

func (r *Runner) Start(runID int64) error {
	runCtx, cancel, active, err := r.register(context.Background(), runID)
	if err != nil || active {
		return err
	}
	go func() {
		defer r.unregister(runID, cancel)
		_ = r.execute(runCtx, runID, 0)
	}()
	return nil
}

func (r *Runner) ResumeDecided(actionID int64) error {
	var action store.PendingAction
	if err := r.db.First(&action, actionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return service.ErrNotFound
		}
		return err
	}
	if action.Status != "approved" {
		return nil
	}
	runCtx, cancel, active, err := r.register(context.Background(), action.RunID)
	if err != nil || active {
		return err
	}
	defer r.unregister(action.RunID, cancel)
	return r.execute(runCtx, action.RunID, actionID)
}

func (r *Runner) prepareLease(runID int64, resume bool) (*store.AgentRun, error) {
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
		if resume {
			return nil, fmt.Errorf("%w: 审批恢复不得 Claim 已 requeue 的旧 Run", service.ErrConflict)
		}
		return r.runs.Claim(current.SessionID, r.ownerID(), now, runnerLeaseTTL)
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

func (r *Runner) execute(ctx context.Context, runID, resumeActionID int64) error {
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
		if action.Status != "approved" || action.RunID != run.ID {
			return nil
		}
	}
	if run.CancelRequested || run.Status == "cancelling" {
		return r.finishRun(run.ID, run.FencingToken, "cancelled", "", "")
	}
	if run.Status != "queued" && run.Status != "running" && run.Status != "waiting_approval" {
		if resumeActionID > 0 {
			return nil
		}
		return nil
	}
	leased, err := r.prepareLease(runID, resumeActionID > 0)
	if errors.Is(err, errRunCancelled) {
		return r.finishRun(run.ID, run.FencingToken, "cancelled", "", "")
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
		_ = r.finishRun(run.ID, run.FencingToken, "failed", "identity_unavailable", err.Error())
		return err
	}
	var session store.AgentSession
	if err := r.db.WithContext(ctx).First(&session, run.SessionID).Error; err != nil {
		return err
	}
	var version store.AgentVersion
	if err := r.db.WithContext(ctx).First(&version, session.AgentVersionID).Error; err != nil {
		return err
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
			paused, err := r.resumeApproved(groupCtx, &run, actor, resumeActionID)
			if err != nil {
				return err
			}
			if paused {
				return errWaitingApproval
			}
			if err := r.db.WithContext(groupCtx).First(&run, run.ID).Error; err != nil {
				return err
			}
		}
		runtime, err := r.resolveRuntime(run, version)
		if err != nil {
			return err
		}
		if err := r.recordRuntime(&run, runtime.CredentialSHA256); err != nil {
			return err
		}
		state := loopState{
			runner: r, run: &run, session: &session, version: &version,
			actor: actor, principal: principal, runtime: runtime,
		}
		err = state.execute(groupCtx)
		switch {
		case err == nil:
			return r.finishRun(run.ID, run.FencingToken, "succeeded", "", "")
		case errors.Is(err, errWaitingApproval):
			return nil
		case errors.Is(err, errBudgetExceeded):
			if finishErr := r.finishRun(run.ID, run.FencingToken, "failed", "budget_exceeded", errBudgetExceeded.Error()); finishErr != nil {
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
	if loadErr := r.db.First(&current, run.ID).Error; loadErr == nil {
		if current.Status == "waiting_approval" && errors.Is(err, errWaitingApproval) {
			return nil
		}
		if current.CancelRequested || current.Status == "cancelling" || errors.Is(err, context.Canceled) {
			if finishErr := r.finishRun(current.ID, current.FencingToken, "cancelled", "", ""); finishErr == nil {
				return nil
			}
		}
		if current.Status == "queued" || current.Status == "running" || current.Status == "waiting_approval" {
			_ = r.finishRun(current.ID, current.FencingToken, "failed", "run_failed", err.Error())
		}
	}
	return err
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
	var snapshot modelgateway.RuntimeSnapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		var compatible struct {
			ModelID     json.RawMessage `json:"model_id"`
			APIFormat   string          `json:"api_format"`
			Model       string          `json:"model"`
			BaseURL     string          `json:"base_url"`
			Temperature float64         `json:"temperature"`
		}
		if compatibleErr := json.Unmarshal([]byte(raw), &compatible); compatibleErr != nil {
			return snapshot, fmt.Errorf("解析模型钉版快照: %w", err)
		}
		var numeric int64
		if len(compatible.ModelID) > 0 {
			_ = json.Unmarshal(compatible.ModelID, &numeric)
			if numeric == 0 {
				var text string
				_ = json.Unmarshal(compatible.ModelID, &text)
				if text != "" {
					_ = json.Unmarshal([]byte(text), &numeric)
				}
			}
		}
		snapshot = modelgateway.RuntimeSnapshot{
			ModelID: numeric, APIFormat: compatible.APIFormat, Model: compatible.Model,
			BaseURL: compatible.BaseURL, Temperature: compatible.Temperature,
		}
	}
	if snapshot.ModelID == 0 {
		snapshot.ModelID = version.ModelID
	}
	if snapshot.ModelID == 0 {
		return snapshot, fmt.Errorf("%w: Run 缺少有效模型快照", service.ErrConflict)
	}
	return snapshot, nil
}

func (r *Runner) recordRuntime(run *store.AgentRun, credentialSHA string) error {
	var committed *store.AgentEvent
	err := r.db.Transaction(func(tx *gorm.DB) error {
		var current store.AgentRun
		if err := tx.First(&current, run.ID).Error; err != nil {
			return err
		}
		if current.FencingToken != run.FencingToken || current.LeaseOwner != r.ownerID() ||
			(current.Status != "running" && current.Status != "waiting_approval") || current.CancelRequested {
			return fmt.Errorf("%w: 记录模型运行时前 Run 已变化", service.ErrConflict)
		}
		if current.CredentialSHA256 == credentialSHA {
			run.CredentialSHA256 = credentialSHA
			return nil
		}
		result := tx.Model(&store.AgentRun{}).
			Where("id = ? AND fencing_token = ? AND lease_owner = ? AND status IN ?", run.ID, run.FencingToken, r.ownerID(), []string{"running", "waiting_approval"}).
			Update("credential_sha256", credentialSHA)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: 记录 credential sha 时 Run 已变化", service.ErrConflict)
		}
		runID := run.ID
		var err error
		committed, err = r.events.Append(tx, service.AppendEventInput{
			SessionID: run.SessionID, RunID: &runID, Type: "run.started",
			Payload: map[string]any{"fencing_token": run.FencingToken},
		})
		return err
	})
	if err == nil {
		run.CredentialSHA256 = credentialSHA
		r.events.PublishCommitted(committed)
	}
	return err
}

func (r *Runner) finishRun(runID, fencing int64, status, code, message string) error {
	var committed *store.AgentEvent
	now := time.Now()
	err := r.db.Transaction(func(tx *gorm.DB) error {
		committed = nil
		var run store.AgentRun
		if err := tx.First(&run, runID).Error; err != nil {
			return err
		}
		if run.FencingToken != fencing {
			return fmt.Errorf("%w: 终态写入 fencing 已变化", service.ErrConflict)
		}
		if run.Status != "queued" && run.Status != "running" && run.Status != "waiting_approval" && run.Status != "cancelling" {
			return nil
		}
		updates := map[string]any{
			"status": status, "error_code": code, "error_message": message,
			"lease_owner": "", "lease_expires_at": nil, "heartbeat_at": nil,
			"completed_at": &now, "updated_at": now,
		}
		result := tx.Model(&store.AgentRun{}).
			Where("id = ? AND fencing_token = ? AND status IN ?", runID, fencing, []string{"queued", "running", "waiting_approval", "cancelling"}).
			Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: Run 终态已变化", service.ErrConflict)
		}
		eventType := "run." + status
		payload := map[string]any{}
		if code != "" {
			payload["error_code"] = code
		}
		var err error
		committed, err = r.events.Append(tx, service.AppendEventInput{
			SessionID: run.SessionID, RunID: &runID, Type: eventType,
			SessionStatus: status, Payload: payload,
		})
		return err
	})
	if err == nil {
		r.events.PublishCommitted(committed)
	}
	return err
}

func (r *Runner) finalizeCancelling() error {
	var runs []store.AgentRun
	if err := r.db.Where("status = ? OR (cancel_requested = ? AND status IN ?)", "cancelling", true,
		[]string{"queued", "running", "waiting_approval"}).Find(&runs).Error; err != nil {
		return err
	}
	for _, run := range runs {
		if err := r.finishRun(run.ID, run.FencingToken, "cancelled", "", ""); err != nil && !errors.Is(err, service.ErrConflict) {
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
	var queued []int64
	if err := r.db.WithContext(ctx).Model(&store.AgentRun{}).Where("status = ?", "queued").Order("id ASC").Pluck("id", &queued).Error; err != nil {
		return err
	}
	for _, runID := range queued {
		if err := r.Start(runID); err != nil && !errors.Is(err, service.ErrConflict) {
			return err
		}
	}
	if recovering {
		return nil
	}
	var approved []int64
	if err := r.db.WithContext(ctx).Model(&store.PendingAction{}).
		Select("pending_actions.id").Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
		Where("pending_actions.status = ? AND agent_runs.status IN ? AND agent_runs.cancel_requested = ?", "approved", []string{"running", "waiting_approval"}, false).
		Order("pending_actions.id ASC").Pluck("id", &approved).Error; err != nil {
		return err
	}
	for _, actionID := range approved {
		if err := r.ResumeDecided(actionID); err != nil && !errors.Is(err, service.ErrConflict) && !errors.Is(err, context.Canceled) {
			return err
		}
	}
	return nil
}

func (r *Runner) RecoverStartup(ctx context.Context) error {
	return r.scan(ctx, true)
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
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			_ = r.scan(dispatcherCtx, false)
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
