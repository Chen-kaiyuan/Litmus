package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type harnessGatewayResolver struct {
	runtime  modelgateway.ResolvedRuntime
	mu       sync.Mutex
	snapshots []modelgateway.RuntimeSnapshot
}

func (r *harnessGatewayResolver) ResolvePinned(snapshot modelgateway.RuntimeSnapshot) (modelgateway.ResolvedRuntime, error) {
	r.mu.Lock()
	r.snapshots = append(r.snapshots, snapshot)
	r.mu.Unlock()
	resolved := r.runtime
	resolved.Snapshot = snapshot
	if resolved.CredentialSHA256 == "" {
		resolved.CredentialSHA256 = "current-credential-sha256"
	}
	return resolved, nil
}

func (r *harnessGatewayResolver) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.snapshots)
}

type harnessCaseExecutor struct {
	db              *gorm.DB
	events          *service.AgentEventService
	ensureReads     atomic.Int32
	assertPlanCalls atomic.Int32
	planCalls       atomic.Int32
	createCalls     atomic.Int32
	beforeCreate    func()
}

func (e *harnessCaseExecutor) EnsureContextSnapshot(ctx context.Context, sessionID int64, fencing int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var session store.AgentSession
	if err := e.db.First(&session, sessionID).Error; err != nil {
		return err
	}
	if session.ContextSHA256 != "" && session.ContextSnapshotJSON != "" && session.ContextSnapshotJSON != "{}" {
		return nil
	}
	e.ensureReads.Add(1)
	snapshot := `{"prd":{"content":"persisted PRD snapshot"},"figma":{"content":"persisted Figma snapshot"}}`
	digest := sha256.Sum256([]byte(snapshot))
	var committed *store.AgentEvent
	err := e.db.Transaction(func(tx *gorm.DB) error {
		var current store.AgentSession
		if err := tx.First(&current, sessionID).Error; err != nil {
			return err
		}
		var run store.AgentRun
		if err := tx.Where("session_id = ? AND fencing_token = ? AND status IN ?", sessionID, fencing, []string{"running", "waiting_approval"}).
			First(&run).Error; err != nil {
			return err
		}
		if current.ContextSHA256 != "" && current.ContextSnapshotJSON != "" && current.ContextSnapshotJSON != "{}" {
			return nil
		}
		if err := tx.Model(&store.AgentSession{}).Where("id = ?", sessionID).Updates(map[string]any{
			"context_snapshot_json": snapshot,
			"context_sha256":        hex.EncodeToString(digest[:]),
		}).Error; err != nil {
			return err
		}
		var err error
		committed, err = e.events.Append(tx, service.AppendEventInput{
			SessionID: sessionID, RunID: &run.ID, Type: "context.snapshotted",
			Payload: map[string]any{"context_sha256": hex.EncodeToString(digest[:])},
		})
		return err
	})
	if err == nil && committed != nil {
		e.events.PublishCommitted(committed)
	}
	return err
}

func (e *harnessCaseExecutor) AssertPlanApproved(ctx context.Context, sessionID int64) error {
	e.assertPlanCalls.Add(1)
	if err := ctx.Err(); err != nil {
		return err
	}
	var count int64
	if err := e.db.Model(&store.PendingAction{}).
		Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
		Where("agent_runs.session_id = ? AND pending_actions.tool_name = ? AND pending_actions.status = ?", sessionID, "propose_plan", "executed").
		Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%w: 缺少已执行计划", service.ErrConflict)
	}
	return nil
}

func (e *harnessCaseExecutor) lockExecutableAction(tx *gorm.DB, actionID int64, fencing int64) (*store.PendingAction, *store.AgentRun, *store.AgentSession, error) {
	var located store.PendingAction
	if err := tx.First(&located, actionID).Error; err != nil {
		return nil, nil, nil, err
	}
	var run store.AgentRun
	if err := tx.First(&run, located.RunID).Error; err != nil {
		return nil, nil, nil, err
	}
	var session store.AgentSession
	if err := tx.First(&session, run.SessionID).Error; err != nil {
		return nil, nil, nil, err
	}
	var action store.PendingAction
	if err := tx.First(&action, actionID).Error; err != nil {
		return nil, nil, nil, err
	}
	if action.Status != "approved" || action.RunID != run.ID || run.FencingToken != fencing ||
		run.CancelRequested || (run.Status != "running" && run.Status != "waiting_approval") ||
		run.LeaseOwner == "" || run.LeaseExpiresAt == nil || !run.LeaseExpiresAt.After(time.Now()) {
		return nil, nil, nil, fmt.Errorf("%w: Run 与 PendingAction 联合条件失效", service.ErrConflict)
	}
	return &action, &run, &session, nil
}

func (e *harnessCaseExecutor) ExecuteApprovedPlan(ctx context.Context, actionID int64, fencing int64) (modelgateway.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return modelgateway.ToolResult{}, err
	}
	e.planCalls.Add(1)
	result := modelgateway.ToolResult{Content: `{"plan":"approved"}`}
	err := e.db.Transaction(func(tx *gorm.DB) error {
		action, _, _, err := e.lockExecutableAction(tx, actionID, fencing)
		if err != nil {
			return err
		}
		now := time.Now()
		res := tx.Model(&store.PendingAction{}).Where("id = ? AND status = ?", action.ID, "approved").
			Updates(map[string]any{"status": "executed", "completed_at": &now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return service.ErrConflict
		}
		result.ToolCallID = action.ToolCallID
		return nil
	})
	return result, err
}

func (e *harnessCaseExecutor) ExecuteApprovedCreate(ctx context.Context, actionID int64, fencing int64) (*store.TestCase, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.createCalls.Add(1)
	if e.beforeCreate != nil {
		e.beforeCreate()
	}
	var created *store.TestCase
	err := e.db.Transaction(func(tx *gorm.DB) error {
		action, run, session, err := e.lockExecutableAction(tx, actionID, fencing)
		if err != nil {
			return err
		}
		var args struct {
			ProjectID json.Number `json:"project_id"`
			Title     string      `json:"title"`
		}
		decoder := json.NewDecoder(strings.NewReader(action.ArgsJSON))
		decoder.UseNumber()
		if err := decoder.Decode(&args); err != nil {
			return err
		}
		projectID := session.ProjectID
		if args.ProjectID != "" {
			parsed, err := args.ProjectID.Int64()
			if err != nil {
				return err
			}
			projectID = parsed
		}
		source := "agent"
		testCase := &store.TestCase{
			ProjectID: projectID, CaseNo: fmt.Sprintf("AGENT-%d", action.ID), Title: args.Title,
			Priority: "P1", Version: 1, Source: &source, AgentSessionID: &session.ID,
			AgentRunID: &run.ID, OriginPendingActionID: &action.ID, CreatedBy: run.CreatedBy,
		}
		if err := tx.Create(testCase).Error; err != nil {
			return err
		}
		now := time.Now()
		res := tx.Model(&store.PendingAction{}).Where("id = ? AND status = ?", action.ID, "approved").
			Updates(map[string]any{"status": "executed", "completed_at": &now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return service.ErrConflict
		}
		created = testCase
		return nil
	})
	return created, err
}

type harnessFixture struct {
	db        *gorm.DB
	actor     *service.Identity
	session   *store.AgentSession
	version   *store.AgentVersion
	events    *service.AgentEventService
	runs      *service.AgentRunService
	actions   *service.PendingActionService
	executor  *harnessCaseExecutor
	gateways  *harnessGatewayResolver
	runner    *Runner
	mock      *modelgateway.Mock
	requestID atomic.Int64
}

func newHarnessFixture(t *testing.T, scripts []modelgateway.Script) *harnessFixture {
	t.Helper()
	db, err := store.Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "harness.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	admin := &store.User{ID: 1, Username: "admin", DisplayName: "Admin", IsAdmin: true}
	if err := db.Create(admin).Error; err != nil {
		t.Fatal(err)
	}
	actor := &service.Identity{UserID: admin.ID, IsAdmin: true, Source: service.SourceWeb, SessionID: strings.Repeat("h", 64)}
	if err := db.Create(&store.Session{ID: actor.SessionID, UserID: admin.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	project := &store.Project{ID: store.NewID(), Name: "Harness", Code: "HARNESS", CreatedBy: admin.ID}
	if err := db.Create(project).Error; err != nil {
		t.Fatal(err)
	}
	model := &store.AIModel{DisplayName: "Mock", APIFormat: "mock", ModelID: "mock-model", Enabled: true}
	if err := db.Create(model).Error; err != nil {
		t.Fatal(err)
	}
	agent := &store.Agent{ProjectID: project.ID, Kind: "case_designer", Name: "Harness Agent", LatestVersion: 1, CreatedBy: admin.ID}
	if err := db.Create(agent).Error; err != nil {
		t.Fatal(err)
	}
	snapshot, err := json.Marshal(modelgateway.RuntimeSnapshot{ModelID: model.ID, APIFormat: "mock", Model: model.ModelID, BaseURL: "https://pinned.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	policies := map[string]service.ToolPolicy{
		"read_prd": service.PolicyAllow, "figma_context": service.PolicyAllow,
		"search_knowledge": service.PolicyAllow, "list_modules": service.PolicyAllow,
		"list_cases": service.PolicyAllow, "get_case": service.PolicyAllow,
		"propose_plan": service.PolicyAsk, "create_case": service.PolicyAsk,
	}
	policyJSON, err := json.Marshal(policies)
	if err != nil {
		t.Fatal(err)
	}
	version := &store.AgentVersion{
		AgentID: agent.ID, Version: 1, SystemPrompt: "pinned system prompt", ModelID: model.ID,
		ModelSnapshot: string(snapshot), ToolPolicies: string(policyJSON), MaxSteps: 8,
		MaxInputTokens: 10000, MaxOutputTokens: 10000, ApprovalTimeoutSeconds: 900, CreatedBy: admin.ID,
	}
	if err := db.Create(version).Error; err != nil {
		t.Fatal(err)
	}
	session := &store.AgentSession{
		ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: version.ID,
		EnvironmentSnapshot: "{}", InputJSON: `{"prd_source":"text","prd_content":"source PRD"}`,
		ContextSnapshotJSON: "{}", Status: "idle", CreatedBy: admin.ID, ClientRequestID: "harness-session-0001",
	}
	if err := db.Create(session).Error; err != nil {
		t.Fatal(err)
	}
	events := service.NewAgentEventService(db)
	runs := service.NewAgentRunService(db, events)
	actions := service.NewPendingActionService(db, events)
	identities := service.NewIdentityResolver(db)
	registry := newTestRegistry(t, identities)
	mock := modelgateway.NewMock(scripts)
	gateways := &harnessGatewayResolver{runtime: modelgateway.ResolvedRuntime{Gateway: mock}}
	executor := &harnessCaseExecutor{db: db, events: events}
	runner := &Runner{
		db: db, gateways: gateways, identities: identities, tools: registry, actions: actions,
		cases: executor, events: events, runs: runs, cancels: make(map[int64]context.CancelFunc),
	}
	return &harnessFixture{
		db: db, actor: actor, session: session, version: version, events: events, runs: runs,
		actions: actions, executor: executor, gateways: gateways, runner: runner, mock: mock,
	}
}

func (f *harnessFixture) newRun(t *testing.T, input string, dryRun bool) *store.AgentRun {
	t.Helper()
	requestID := fmt.Sprintf("harness-run-%08d", f.requestID.Add(1))
	run, err := f.runs.Create(f.actor, service.CreateAgentRunInput{
		SessionID: f.session.ID, Input: input, DryRun: dryRun, ClientRequestID: requestID,
	})
	if err != nil {
		t.Fatalf("创建 Run: %v", err)
	}
	return run
}

func (f *harnessFixture) seedExecutedPlan(t *testing.T, runID int64) *store.PendingAction {
	t.Helper()
	now := time.Now()
	action := &store.PendingAction{
		RunID: runID, ToolCallID: "seeded-plan", Revision: 1, ToolName: "propose_plan",
		ArgsJSON: `{"steps":[]}`, ArgsSHA256: strings.Repeat("a", 64), Status: "executed",
		RequestSnapshotJSON: "{}", CreatedAt: now.Add(-time.Second), CompletedAt: &now,
	}
	if err := f.db.Create(action).Error; err != nil {
		t.Fatal(err)
	}
	return action
}

func (f *harnessFixture) currentRun(t *testing.T, runID int64) store.AgentRun {
	t.Helper()
	var run store.AgentRun
	if err := f.db.First(&run, runID).Error; err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *harnessFixture) pendingByCall(t *testing.T, runID int64, callID string) store.PendingAction {
	t.Helper()
	var action store.PendingAction
	if err := f.db.Where("run_id = ? AND tool_call_id = ?", runID, callID).First(&action).Error; err != nil {
		t.Fatal(err)
	}
	return action
}

func (f *harnessFixture) approve(t *testing.T, action *store.PendingAction) {
	t.Helper()
	if err := f.actions.Decide(f.actor, action.ID, service.DecisionInput{
		Revision: action.Revision, ArgsSHA256: action.ArgsSHA256, Decision: "approved",
	}); err != nil {
		t.Fatalf("批准 action %d: %v", action.ID, err)
	}
}

func harnessTextScript(text string) modelgateway.Script {
	return modelgateway.Script{Events: []modelgateway.StreamEvent{{Type: modelgateway.StreamTextDelta, Text: text}}}
}

func harnessToolScript(call modelgateway.ToolCall) modelgateway.Script {
	return modelgateway.Script{Events: []modelgateway.StreamEvent{{Type: modelgateway.StreamToolCall, ToolCall: &call}}}
}

func harnessCountEvents(t *testing.T, db *gorm.DB, runID int64, eventType string) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", runID, eventType).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func harnessCountCases(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&store.TestCase{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func harnessWaitRunStatus(t *testing.T, db *gorm.DB, runID int64, want string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var status string
		if err := db.Model(&store.AgentRun{}).Where("id = ?", runID).Pluck("status", &status).Error; err != nil {
			t.Fatal(err)
		}
		if status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	var run store.AgentRun
	if err := db.First(&run, runID).Error; err != nil {
		t.Fatal(err)
	}
	t.Fatalf("等待 Run status=%q 超时，当前 %+v", want, run)
}

type harnessBlockingGateway struct {
	started chan struct{}
	done    chan struct{}
	once    sync.Once
}

func newHarnessBlockingGateway() *harnessBlockingGateway {
	return &harnessBlockingGateway{started: make(chan struct{}), done: make(chan struct{})}
}

func (g *harnessBlockingGateway) Stream(ctx context.Context, _ modelgateway.Request, emit func(modelgateway.StreamEvent) error) error {
	g.once.Do(func() { close(g.started) })
	if err := emit(modelgateway.StreamEvent{Type: modelgateway.StreamTextDelta, Text: "partial"}); err != nil {
		return err
	}
	<-ctx.Done()
	close(g.done)
	return ctx.Err()
}

func TestRunnerCancelsBlockedStreamAndSingleflight(t *testing.T) {
	f := newHarnessFixture(t, nil)
	blocking := newHarnessBlockingGateway()
	f.gateways.runtime.Gateway = blocking
	run := f.newRun(t, "阻塞流", false)
	if err := f.runner.Start(run.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.started:
	case <-time.After(2 * time.Second):
		t.Fatal("模型流未启动")
	}
	if err := f.runner.Start(run.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.gateways.calls(); got != 1 {
		t.Fatalf("singleflight gateway 解析次数=%d, want 1", got)
	}
	if err := f.runs.Cancel(f.actor, run.SessionID); err != nil {
		t.Fatal(err)
	}
	f.runner.mu.Lock()
	cancel := f.runner.cancels[run.ID]
	f.runner.mu.Unlock()
	if cancel == nil {
		t.Fatal("活跃 Run 未注册 cancel")
	}
	cancel()
	harnessWaitRunStatus(t, f.db, run.ID, "cancelled")
	select {
	case <-blocking.done:
	case <-time.After(time.Second):
		t.Fatal("阻塞 Gateway 未收到取消")
	}
	if got := harnessCountEvents(t, f.db, run.ID, "assistant.delta"); got != 0 {
		t.Fatalf("assistant delta 持久化了 %d 条", got)
	}
	ctx, cancelClose := context.WithTimeout(context.Background(), time.Second)
	defer cancelClose()
	if err := f.runner.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestRunnerCloseStopsDispatcherAndWaits(t *testing.T) {
	f := newHarnessFixture(t, nil)
	blocking := newHarnessBlockingGateway()
	f.gateways.runtime.Gateway = blocking
	run := f.newRun(t, "关闭 Runner", false)
	f.runner.StartDispatcher(context.Background())
	if err := f.runner.Start(run.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.started:
	case <-time.After(2 * time.Second):
		t.Fatal("模型流未启动")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.runner.Close(ctx); err != nil {
		t.Fatalf("Close 未等待活跃 Run 退出: %v", err)
	}
	select {
	case <-blocking.done:
	default:
		t.Fatal("Close 返回时 Gateway 仍未退出")
	}
}

func TestRunnerApprovalExpiryAndTerminalActionNotRecovered(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessToolScript(modelgateway.ToolCall{
		ID: "plan-expire", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
	})})
	run := f.newRun(t, "审批到期", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "plan-expire")
	expiredAt := time.Now().Add(-time.Second)
	if err := f.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Update("expires_at", &expiredAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.runner.RecoverStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "failed" || stored.ErrorCode != "approval_timeout" {
		t.Fatalf("到期 Run=%+v", stored)
	}
	if got := f.pendingByCall(t, run.ID, "plan-expire").Status; got != "expired" {
		t.Fatalf("到期 action status=%q", got)
	}
	if err := f.runner.ResumeDecided(action.ID); err != nil {
		t.Fatal(err)
	}
	if f.executor.planCalls.Load() != 0 || harnessCountCases(t, f.db) != 0 {
		t.Fatal("终态 Run 的 action 被恢复执行")
	}
}

func TestRunnerApprovedCreateCannotEscapeRunActionJointGate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		disrupt func(*testing.T, *harnessFixture, *store.AgentRun, *store.PendingAction)
	}{
		{name: "取消", disrupt: func(t *testing.T, f *harnessFixture, run *store.AgentRun, action *store.PendingAction) {
			if err := f.runs.Cancel(f.actor, run.SessionID); err != nil {
				t.Fatal(err)
			}
			if err := f.runner.RecoverStartup(context.Background()); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "审批超时", disrupt: func(t *testing.T, f *harnessFixture, run *store.AgentRun, action *store.PendingAction) {
			current := f.currentRun(t, run.ID)
			snapshot := service.ApprovalSnapshot{
				AgentVersionID: f.version.ID, ModelSnapshot: f.version.ModelSnapshot, ToolPolicies: f.version.ToolPolicies,
				RequesterPrincipal: service.PrincipalRef{UserID: f.actor.UserID, Source: service.SourceWeb, SessionID: f.actor.SessionID},
				ProjectID: f.session.ProjectID,
			}
			pending, err := f.actions.Request(f.actor, current, modelgateway.ToolCall{
				ID: "timeout-pending", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
			}, snapshot)
			if err != nil {
				t.Fatal(err)
			}
			expiredAt := time.Now().Add(-time.Second)
			if err := f.db.Model(&store.PendingAction{}).Where("id = ?", pending.ID).Update("expires_at", &expiredAt).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.runner.RecoverStartup(context.Background()); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "追问", disrupt: func(t *testing.T, f *harnessFixture, run *store.AgentRun, action *store.PendingAction) {
			if _, err := f.runs.Create(f.actor, service.CreateAgentRunInput{
				SessionID: run.SessionID, Input: "追问替代审批", ClientRequestID: "harness-revision-0001", RevisionOfActionID: &action.ID,
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "崩溃恢复", disrupt: func(t *testing.T, f *harnessFixture, run *store.AgentRun, action *store.PendingAction) {
			expiredAt := time.Now().Add(-time.Second)
			if err := f.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Update("lease_expires_at", &expiredAt).Error; err != nil {
				t.Fatal(err)
			}
			restarted := &Runner{
				db: f.db, gateways: f.gateways, identities: f.runner.identities, tools: f.runner.tools,
				actions: f.actions, cases: f.executor, events: f.events, runs: f.runs, cancels: make(map[int64]context.CancelFunc),
			}
			if err := restarted.RecoverStartup(context.Background()); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := restarted.Close(ctx); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "终态 Run", disrupt: func(t *testing.T, f *harnessFixture, run *store.AgentRun, action *store.PendingAction) {
			if err := f.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Updates(map[string]any{"status": "failed", "error_code": "test_terminal"}).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.runner.RecoverStartup(context.Background()); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHarnessFixture(t, []modelgateway.Script{
				harnessToolScript(modelgateway.ToolCall{ID: "approved-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"禁止逃逸","project_id":"1"}`)}),
				harnessTextScript("恢复后不应执行旧审批"),
			})
			run := f.newRun(t, "审批后异常", false)
			f.seedExecutedPlan(t, run.ID)
			if err := f.runner.Run(context.Background(), run.ID); err != nil {
				t.Fatal(err)
			}
			action := f.pendingByCall(t, run.ID, "approved-create")
			f.approve(t, &action)
			tc.disrupt(t, f, run, &action)
			if err := f.runner.ResumeDecided(action.ID); err != nil && !errors.Is(err, service.ErrConflict) {
				t.Fatalf("ResumeDecided: %v", err)
			}
			if got := harnessCountCases(t, f.db); got != 0 {
				t.Fatalf("%s 后 approved-but-unexecuted 写入了 %d 个用例", tc.name, got)
			}
			if f.executor.createCalls.Load() != 0 {
				t.Fatalf("%s 后 ExecuteApprovedCreate 调用次数=%d", tc.name, f.executor.createCalls.Load())
			}
		})
	}
}

func TestRunnerStaleJointCheckHasZeroBusinessWrites(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessToolScript(modelgateway.ToolCall{
		ID: "stale-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"stale","project_id":"1"}`),
	})})
	run := f.newRun(t, "联合门禁", false)
	f.seedExecutedPlan(t, run.ID)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "stale-create")
	f.approve(t, &action)
	f.executor.beforeCreate = func() {
		_ = f.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Update("cancel_requested", true).Error
	}
	_ = f.runner.ResumeDecided(action.ID)
	if got := harnessCountCases(t, f.db); got != 0 {
		t.Fatalf("联合条件失败写入 test_cases=%d", got)
	}
	if got := f.pendingByCall(t, run.ID, "stale-create").Status; got != "approved" {
		t.Fatalf("联合条件失败改写 action status=%q", got)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.completed"); got != 0 {
		t.Fatalf("联合条件失败写入 tool.completed=%d", got)
	}
}
