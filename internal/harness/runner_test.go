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

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type harnessSQLCapture struct{ statements []string }

func (c *harnessSQLCapture) LogMode(logger.LogLevel) logger.Interface      { return c }
func (c *harnessSQLCapture) Info(context.Context, string, ...interface{})  {}
func (c *harnessSQLCapture) Warn(context.Context, string, ...interface{})  {}
func (c *harnessSQLCapture) Error(context.Context, string, ...interface{}) {}
func (c *harnessSQLCapture) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	statement, _ := fc()
	c.statements = append(c.statements, statement)
}

type harnessGatewayResolver struct {
	runtime    modelgateway.ResolvedRuntime
	resolveErr error
	mu         sync.Mutex
	snapshots  []modelgateway.RuntimeSnapshot
}

func (r *harnessGatewayResolver) ResolvePinned(snapshot modelgateway.RuntimeSnapshot) (modelgateway.ResolvedRuntime, error) {
	r.mu.Lock()
	r.snapshots = append(r.snapshots, snapshot)
	err := r.resolveErr
	r.mu.Unlock()
	if err != nil {
		return modelgateway.ResolvedRuntime{}, err
	}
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
	afterAssert     func()
	moduleID        int64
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
		Where("pending_actions.completed_at IS NOT NULL AND pending_actions.decided_by IS NOT NULL AND pending_actions.decision_principal_json IS NOT NULL").
		Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%w: 缺少已执行计划", service.ErrConflict)
	}
	if e.afterAssert != nil {
		e.afterAssert()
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
			Title string `json:"title"`
		}
		if err := json.Unmarshal([]byte(action.ArgsJSON), &args); err != nil {
			return err
		}
		source := "agent"
		testCase := &store.TestCase{
			ProjectID: session.ProjectID, ModuleID: e.moduleID, CaseNo: fmt.Sprintf("AGENT-%d", action.ID), Title: args.Title,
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
	module := &store.Module{ProjectID: project.ID, Name: "Agent Cases", Path: "Agent Cases", CreatedBy: admin.ID}
	if err := db.Create(module).Error; err != nil {
		t.Fatal(err)
	}
	model := &store.AIModel{
		DisplayName: "Mock", APIFormat: "mock", ModelID: "1000", BaseURL: "https://pinned.example.com",
		Temperature: 0.25, VisionEnabled: true, Enabled: true,
	}
	if err := db.Create(model).Error; err != nil {
		t.Fatal(err)
	}
	agent := &store.Agent{ProjectID: project.ID, Kind: "case_designer", Name: "Harness Agent", LatestVersion: 1, CreatedBy: admin.ID}
	if err := db.Create(agent).Error; err != nil {
		t.Fatal(err)
	}
	snapshot := `{"api_format":"mock","base_url":"https://pinned.example.com","display_name":"Mock","model_id":"1000","temperature":0.25,"vision_enabled":true}`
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
	executor := &harnessCaseExecutor{db: db, events: events, moduleID: module.ID}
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
	principal, err := service.PrincipalRefFromIdentity(f.actor)
	if err != nil {
		t.Fatal(err)
	}
	principalJSON, err := json.Marshal(principal)
	if err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"steps":[]}`)
	canonical, digest, err := service.CanonicalArguments(args)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := json.Marshal(service.ApprovalSnapshot{
		AgentVersionID: f.version.ID, ModelSnapshot: f.version.ModelSnapshot, ToolPolicies: f.version.ToolPolicies,
		RequesterPrincipal: principal, ProjectID: f.session.ProjectID, ProviderToolCallID: "seeded-plan",
	})
	if err != nil {
		t.Fatal(err)
	}
	decisionPrincipal := string(principalJSON)
	action := &store.PendingAction{
		RunID: runID, ToolCallID: "seeded-plan", Revision: 1, ToolName: "propose_plan",
		ArgsJSON: string(canonical), ArgsSHA256: digest, Status: "executed",
		RequestSnapshotJSON: string(snapshot), DecisionPrincipalJSON: &decisionPrincipal, DecidedBy: &f.actor.UserID,
		CreatedAt: now.Add(-time.Second), DecidedAt: &now, CompletedAt: &now,
	}
	if err := f.db.Create(action).Error; err != nil {
		t.Fatal(err)
	}
	return action
}

func (f *harnessFixture) restartedRunner() *Runner {
	return &Runner{
		db: f.db, gateways: f.gateways, identities: f.runner.identities, tools: f.runner.tools,
		actions: f.actions, cases: f.executor, events: f.events, runs: f.runs, cancels: make(map[int64]context.CancelFunc),
	}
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

func (f *harnessFixture) reject(t *testing.T, action *store.PendingAction, reason string) {
	t.Helper()
	if err := f.actions.Decide(f.actor, action.ID, service.DecisionInput{
		Revision: action.Revision, ArgsSHA256: action.ArgsSHA256, Decision: "rejected", Reason: reason,
	}); err != nil {
		t.Fatalf("拒绝 action %d: %v", action.ID, err)
	}
}

func harnessTextScript(text string) modelgateway.Script {
	return modelgateway.Script{Events: []modelgateway.StreamEvent{{Type: modelgateway.StreamTextDelta, Text: text}}}
}

func harnessToolScript(call modelgateway.ToolCall) modelgateway.Script {
	return modelgateway.Script{Events: []modelgateway.StreamEvent{{Type: modelgateway.StreamToolCall, ToolCall: &call}}}
}

func harnessToolsScript(calls ...modelgateway.ToolCall) modelgateway.Script {
	script := modelgateway.Script{}
	for i := range calls {
		call := calls[i]
		script.Events = append(script.Events, modelgateway.StreamEvent{Type: modelgateway.StreamToolCall, ToolCall: &call})
	}
	return script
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

type harnessControlledGateway struct {
	started chan struct{}
	release chan struct{}
	result  error
	text    string
}

func newHarnessControlledGateway(text string) *harnessControlledGateway {
	return &harnessControlledGateway{started: make(chan struct{}), release: make(chan struct{}), text: text}
}

func (g *harnessControlledGateway) Stream(ctx context.Context, _ modelgateway.Request, emit func(modelgateway.StreamEvent) error) error {
	close(g.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-g.release:
	}
	if g.result != nil {
		return g.result
	}
	return emit(modelgateway.StreamEvent{Type: modelgateway.StreamTextDelta, Text: g.text})
}

func (f *harnessFixture) requeueAndClaim(t *testing.T, runID int64, owner string) store.AgentRun {
	t.Helper()
	now := time.Now()
	if err := f.db.Model(&store.AgentRun{}).Where("id = ?", runID).Update("lease_expires_at", now.Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.runs.RequeueExpired(now); err != nil {
		t.Fatal(err)
	}
	claimed, err := f.runs.ClaimWithCredential(f.session.ID, owner, now, time.Hour, "new-generation-credential")
	if err != nil {
		t.Fatal(err)
	}
	return *claimed
}

func TestRunnerStaleGenerationCannotFinishNewClaim(t *testing.T) {
	for _, tc := range []struct {
		name      string
		result    error
		cancelOld bool
	}{
		{name: "成功收尾"},
		{name: "错误收尾", result: errors.New("old generation failure")},
		{name: "取消收尾", cancelOld: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHarnessFixture(t, nil)
			gateway := newHarnessControlledGateway("旧执行体输出")
			gateway.result = tc.result
			f.gateways.runtime.Gateway = gateway
			run := f.newRun(t, "stale 收尾", false)
			done := make(chan error, 1)
			go func() { done <- f.runner.Run(context.Background(), run.ID) }()
			select {
			case <-gateway.started:
			case <-time.After(2 * time.Second):
				t.Fatal("旧执行体未进入模型")
			}
			old := f.currentRun(t, run.ID)
			current := f.requeueAndClaim(t, run.ID, "new-owner")
			if current.FencingToken <= old.FencingToken {
				t.Fatal("新 Claim 未提升 fencing")
			}
			if tc.cancelOld {
				f.runner.mu.Lock()
				cancel := f.runner.cancels[run.ID]
				f.runner.mu.Unlock()
				cancel()
			} else {
				close(gateway.release)
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("旧执行体未退出")
			}
			stored := f.currentRun(t, run.ID)
			if stored.Status != "running" || stored.FencingToken != current.FencingToken || stored.LeaseOwner != "new-owner" {
				t.Fatalf("旧执行体污染新代际: old fencing=%d current=%+v", old.FencingToken, stored)
			}
			for _, eventType := range []string{"run.succeeded", "run.failed", "run.cancelled"} {
				if got := harnessCountEvents(t, f.db, run.ID, eventType); got != 0 {
					t.Errorf("旧执行体写入 %s=%d", eventType, got)
				}
			}
		})
	}
}

func TestRunnerCloseLeavesRunRecoverable(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("Close 后恢复")})
	blocking := newHarnessBlockingGateway()
	f.gateways.runtime.Gateway = blocking
	run := f.newRun(t, "普通 Close", false)
	if err := f.runner.Start(run.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.started:
	case <-time.After(2 * time.Second):
		t.Fatal("模型流未启动")
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.runner.Close(closeCtx); err != nil {
		t.Fatal(err)
	}
	stored := f.currentRun(t, run.ID)
	if stored.CancelRequested || (stored.Status != "running" && stored.Status != "waiting_approval" && stored.Status != "queued") {
		t.Fatalf("普通 Close 写成终态或取消: %+v", stored)
	}
	for _, eventType := range []string{"run.cancelled", "run.failed", "run.succeeded"} {
		if got := harnessCountEvents(t, f.db, run.ID, eventType); got != 0 {
			t.Errorf("普通 Close 写入 %s=%d", eventType, got)
		}
	}
	f.gateways.runtime.Gateway = f.mock
	restarted := f.restartedRunner()
	if err := restarted.RecoverStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	harnessWaitRunStatus(t, f.db, run.ID, "succeeded")
	if got := len(f.mock.Requests()); got != 1 {
		t.Fatalf("Close 后恢复模型请求数=%d, want 1", got)
	}
}

func TestRunnerStartDispatcherDoesNotRecoverHealthyRunningRun(t *testing.T) {
	f := newHarnessFixture(t, nil)
	blocking := newHarnessBlockingGateway()
	f.gateways.runtime.Gateway = blocking
	run := f.newRun(t, "dispatcher 不得接管本进程健康 Run", false)
	if err := f.runner.Start(run.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.started:
	case <-time.After(2 * time.Second):
		t.Fatal("模型流未启动")
	}
	before := f.currentRun(t, run.ID)
	if before.Status != "running" || before.LeaseOwner == "" {
		t.Fatalf("测试前置 Run 不健康: %+v", before)
	}
	dispatcherCtx, cancelDispatcher := context.WithCancel(context.Background())
	f.runner.StartDispatcher(dispatcherCtx)
	cancelDispatcher()
	closeCtx, cancelClose := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelClose()
	if err := f.runner.Close(closeCtx); err != nil {
		t.Fatal(err)
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != before.Status || stored.FencingToken != before.FencingToken || stored.LeaseOwner != before.LeaseOwner {
		t.Fatalf("StartDispatcher 改写了健康 Run: before=%+v after=%+v", before, stored)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.requeued"); got != 0 {
		t.Fatalf("StartDispatcher 写入 run.requeued=%d, want 0", got)
	}
}

func TestRunnerRunWriteLockScopePostgresOrder(t *testing.T) {
	capture := &harnessSQLCapture{}
	db, err := gorm.Open(postgres.New(postgres.Config{
		DSN: "host=localhost user=litmus dbname=litmus sslmode=disable", PreferSimpleProtocol: true,
	}), &gorm.Config{DryRun: true, DisableAutomaticPing: true, Logger: capture})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = lockRunnerWriteScope(db, 101, 102)
	if err != nil {
		t.Fatal(err)
	}
	statements := strings.Join(capture.statements, "\n")
	sessionAt := strings.Index(statements, `FROM "agent_sessions"`)
	runAt := strings.Index(statements, `FROM "agent_runs"`)
	if sessionAt < 0 || runAt < 0 || !(sessionAt < runAt) {
		t.Fatalf("锁顺序不是 Session→Run: session=%d run=%d\n%s", sessionAt, runAt, statements)
	}
	if !strings.Contains(statements[sessionAt:runAt], "FOR UPDATE") || !strings.Contains(statements[runAt:], "FOR UPDATE") {
		t.Fatalf("Postgres 锁 SQL 缺少 FOR UPDATE:\n%s", statements)
	}
}

func TestRunnerFinishRunLocksSessionBeforeRun(t *testing.T) {
	f := newHarnessFixture(t, nil)
	run := f.newRun(t, "finish 锁顺序", false)
	claimed, err := f.runs.ClaimWithCredential(run.SessionID, "owner", time.Now(), time.Hour, "credential")
	if err != nil {
		t.Fatal(err)
	}
	capture := &harnessSQLCapture{}
	runner := &Runner{
		db:     f.db.Session(&gorm.Session{DryRun: true, Logger: capture}),
		events: f.events,
		runs:   f.runs,
	}
	_ = runner.finishRun(run.ID, claimed.FencingToken, claimed.LeaseOwner, "succeeded", "", "")
	statements := strings.Join(capture.statements, "\n")
	sessionAt := strings.Index(statements, "SELECT * FROM `agent_sessions`")
	runAt := strings.Index(statements, "SELECT * FROM `agent_runs`")
	if sessionAt < 0 || runAt < 0 || !(sessionAt < runAt) {
		t.Fatalf("finishRun 锁顺序不是 Session→Run:\n%s", statements)
	}
}

func TestRunnerOldOwnerAndFencingCannotAppendToolEvent(t *testing.T) {
	f := newHarnessFixture(t, nil)
	run := f.newRun(t, "旧事件写屏障", false)
	claimed, err := f.runs.ClaimWithCredential(run.SessionID, "old-owner", time.Now(), time.Hour, "credential")
	if err != nil {
		t.Fatal(err)
	}
	current := f.requeueAndClaim(t, run.ID, "new-owner")
	state := loopState{runner: f.runner, run: claimed, session: f.session}
	call := modelgateway.ToolCall{ID: "old-event", Name: "read_prd"}
	result := modelgateway.ToolResult{ToolCallID: call.ID, Content: "old"}
	before := harnessCountEvents(t, f.db, run.ID, "tool.completed")
	if err := state.appendToolEvent("tool.completed", call, result); !errors.Is(err, service.ErrConflict) {
		t.Fatalf("旧 owner+fencing 写事件 err=%v, want ErrConflict", err)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.completed"); got != before {
		t.Fatalf("旧 owner 写入事件 before=%d after=%d", before, got)
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "running" || stored.LeaseOwner != "new-owner" || stored.FencingToken != current.FencingToken {
		t.Fatalf("旧事件写入影响新 Run: %+v", stored)
	}
}

type harnessIdentityResolver struct {
	delegate IdentityResolver
	started  chan struct{}
	once     sync.Once
}

func (r *harnessIdentityResolver) Resolve(ctx context.Context, ref service.PrincipalRef) (*service.Identity, error) {
	if r.started != nil {
		r.once.Do(func() { close(r.started) })
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return r.delegate.Resolve(ctx, ref)
}

func TestRunnerClaimedResolveCancellationRemainsRecoverable(t *testing.T) {
	for _, tc := range []struct {
		name         string
		parentCancel bool
	}{
		{name: "Close"},
		{name: "父取消", parentCancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("Resolve 取消后恢复")})
			blocking := &harnessIdentityResolver{delegate: f.runner.identities, started: make(chan struct{})}
			f.runner.identities = blocking
			run := f.newRun(t, tc.name, false)
			parent, cancelParent := context.WithCancel(context.Background())
			t.Cleanup(cancelParent)
			done := make(chan error, 1)
			if tc.parentCancel {
				go func() { done <- f.runner.Run(parent, run.ID) }()
			} else {
				if err := f.runner.Start(run.ID); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-blocking.started:
			case <-time.After(2 * time.Second):
				t.Fatal("IdentityResolver 未进入阻塞")
			}
			claimed := f.currentRun(t, run.ID)
			if claimed.Status != "running" || claimed.LeaseOwner == "" {
				t.Fatalf("测试未在 Claim 后阻塞: %+v", claimed)
			}
			if tc.parentCancel {
				cancelParent()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("父取消后 Runner 未退出")
				}
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if err := f.runner.Close(ctx); err != nil {
					t.Fatal(err)
				}
			}
			stored := f.currentRun(t, run.ID)
			if stored.CancelRequested || stored.Status != "running" {
				t.Fatalf("内部 Resolve 取消写成终态: %+v", stored)
			}
			for _, eventType := range []string{"run.failed", "run.cancelled", "run.succeeded"} {
				if got := harnessCountEvents(t, f.db, run.ID, eventType); got != 0 {
					t.Errorf("内部 Resolve 取消写入 %s=%d", eventType, got)
				}
			}
			blocking.started = nil
			restarted := f.restartedRunner()
			if err := restarted.RecoverStartup(context.Background()); err != nil {
				t.Fatal(err)
			}
			harnessWaitRunStatus(t, f.db, run.ID, "succeeded")
			if got := len(f.mock.Requests()); got != 1 {
				t.Fatalf("Resolve 取消恢复模型请求数=%d", got)
			}
		})
	}
}

func TestRunnerIdentityResolverBusinessErrorFailsRun(t *testing.T) {
	f := newHarnessFixture(t, nil)
	run := f.newRun(t, "Resolver 业务错误", false)
	if err := f.db.Where("id = ?", f.actor.SessionID).Delete(&store.Session{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.runner.Run(context.Background(), run.ID); err == nil {
		t.Fatal("Resolver 业务错误被吞掉")
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "failed" || stored.ErrorCode != "identity_unavailable" {
		t.Fatalf("Resolver 业务错误未 failed: %+v", stored)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.failed"); got != 1 {
		t.Fatalf("run.failed=%d, want 1", got)
	}
}

func TestRunnerMapsProductionModelSnapshot(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("生产快照")})
	run := f.newRun(t, "生产快照", false)
	if run.ModelRuntimeSnapshot != f.version.ModelSnapshot {
		t.Fatalf("Run 未使用生产版本快照: %q", run.ModelRuntimeSnapshot)
	}
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.gateways.calls(); got != 1 {
		t.Fatalf("ResolvePinned 次数=%d, want 1", got)
	}
	snapshot := f.gateways.snapshots[0]
	if snapshot.ModelID != f.version.ModelID || snapshot.Model != "1000" ||
		snapshot.APIFormat != "mock" || snapshot.BaseURL != "https://pinned.example.com" || snapshot.Temperature != 0.25 {
		t.Fatalf("生产快照映射错误: %+v, 内部 model ID=%d", snapshot, f.version.ModelID)
	}
	requests := f.mock.Requests()
	if len(requests) != 1 || requests[0].Model != "1000" {
		t.Fatalf("模型请求未使用外部模型名: %+v", requests)
	}
}

func TestRunnerResolvePinnedFailureDoesNotClaim(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("不应启动")})
	f.gateways.resolveErr = errors.New("resolver unavailable")
	run := f.newRun(t, "Resolver 失败", false)
	if err := f.runner.Run(context.Background(), run.ID); err == nil {
		t.Fatal("ResolvePinned 错误被吞掉")
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "queued" || stored.LeaseOwner != "" || stored.CredentialSHA256 != "" {
		t.Fatalf("Resolver 失败后 Run 被 Claim: %+v", stored)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.started"); got != 0 {
		t.Fatalf("Resolver 失败后 run.started=%d, want 0", got)
	}
	if got := len(f.mock.Requests()); got != 0 {
		t.Fatalf("Resolver 失败后模型请求数=%d", got)
	}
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

func TestRunnerRecoverStartupRequeuesUnexpiredRunning(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("启动恢复")})
	run := f.newRun(t, "旧进程仍持有租约", false)
	claimed, err := f.runs.Claim(run.SessionID, "old-owner", time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	restarted := f.restartedRunner()
	if err := restarted.RecoverStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	harnessWaitRunStatus(t, f.db, run.ID, "succeeded")
	stored := f.currentRun(t, run.ID)
	if stored.FencingToken <= claimed.FencingToken {
		t.Fatalf("启动恢复未提升 fencing: before=%d after=%d", claimed.FencingToken, stored.FencingToken)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.requeued"); got != 1 {
		t.Fatalf("run.requeued=%d, want 1", got)
	}
	if got := len(f.mock.Requests()); got != 1 {
		t.Fatalf("恢复后的模型请求数=%d, want 1", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := restarted.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerRecoverStartupPrioritizesApprovedBeforeModel(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "startup-approved", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
		harnessTextScript("approved 优先恢复"),
	})
	run := f.newRun(t, "approved 启动恢复", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "startup-approved")
	f.approve(t, &action)
	if got := f.currentRun(t, run.ID).Status; got != "running" {
		t.Fatalf("批准后 Run status=%q", got)
	}
	restarted := f.restartedRunner()
	if err := restarted.RecoverStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.executor.planCalls.Load(); got != 1 {
		t.Fatalf("approved 未优先执行，planCalls=%d", got)
	}
	if got := f.pendingByCall(t, run.ID, "startup-approved").Status; got != "executed" {
		t.Fatalf("approved action status=%q", got)
	}
	requests := f.mock.Requests()
	if len(requests) != 2 || !harnessRequestHasToolResult(requests[1], "startup-approved", "approved") {
		t.Fatalf("启动恢复未先持久化工具结果: %+v", requests)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("恢复后 Run status=%q", got)
	}
}

func TestRunnerRecoverStartupKeepsWaitingWithoutModel(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "startup-waiting", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
		harnessTextScript("waiting 恢复完成"),
	})
	run := f.newRun(t, "waiting 启动恢复", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "startup-waiting")
	restarted := f.restartedRunner()
	if err := restarted.RecoverStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "waiting_approval" || stored.LeaseOwner != restarted.ownerID() ||
		stored.LeaseExpiresAt == nil || !stored.LeaseExpiresAt.Equal(*action.ExpiresAt) {
		t.Fatalf("waiting 启动恢复状态或租约异常: %+v, action expires=%v", stored, action.ExpiresAt)
	}
	if got := len(f.mock.Requests()); got != 1 {
		t.Fatalf("waiting 无工具结果却调用模型，请求数=%d", got)
	}
	f.approve(t, &action)
	if err := restarted.ResumeDecided(action.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("恢复批准后 Run status=%q", got)
	}
}

func TestRunnerWaitingApprovalOutlivesInitialLeaseWithoutModel(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "long-waiting", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
		harnessTextScript("长时间等待后完成"),
	})
	run := f.newRun(t, "等待超过初始租约", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "long-waiting")
	initialLeaseDeadline := time.Now().Add(runnerLeaseTTL)
	time.Sleep(time.Until(initialLeaseDeadline.Add(50 * time.Millisecond)))
	if got := len(f.mock.Requests()); got != 1 {
		t.Fatalf("等待期间额外模型请求数=%d, want 1", got)
	}
	f.approve(t, &action)
	stored := f.currentRun(t, run.ID)
	if stored.Status != "running" || stored.LeaseExpiresAt == nil || !stored.LeaseExpiresAt.Equal(*action.ExpiresAt) {
		t.Fatalf("长时间等待后的审批租约异常: %+v", stored)
	}
	if err := f.runner.ResumeDecided(action.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("长时间等待恢复后 Run status=%q", got)
	}
}

func TestRunnerRequeuedWaitingApprovalPersistsWaitingStateAndLease(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "requeued-waiting", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
		harnessTextScript("等待恢复后完成"),
	})
	run := f.newRun(t, "requeue 后恢复等待", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "requeued-waiting")
	waiting := f.currentRun(t, run.ID)
	if err := f.runner.requeueClaimedConflict(waiting); !errors.Is(err, service.ErrConflict) {
		t.Fatalf("测试前置 requeue err=%v, want ErrConflict", err)
	}
	requeued := f.currentRun(t, run.ID)
	if requeued.Status != "queued" {
		t.Fatalf("测试前置 status=%q, want queued", requeued.Status)
	}
	_ = f.runner.Run(context.Background(), run.ID)
	stored := f.currentRun(t, run.ID)
	var session store.AgentSession
	if err := f.db.First(&session, run.SessionID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != "waiting_approval" || session.Status != "waiting_approval" {
		t.Fatalf("requeue 后等待状态未持久化: run=%s session=%s", stored.Status, session.Status)
	}
	if stored.FencingToken != requeued.FencingToken || stored.LeaseOwner != f.runner.ownerID() {
		t.Fatalf("等待持久化改变 fencing 或 owner: before=%+v after=%+v", requeued, stored)
	}
	if stored.LeaseExpiresAt == nil || action.ExpiresAt == nil || !stored.LeaseExpiresAt.Equal(*action.ExpiresAt) {
		t.Fatalf("等待租约未延长到审批到期: lease=%v approval=%v", stored.LeaseExpiresAt, action.ExpiresAt)
	}
	if got := len(f.mock.Requests()); got != 1 {
		t.Fatalf("pending 恢复不应再次调用模型，requests=%d", got)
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
		name        string
		wantCreated int64
		disrupt     func(*testing.T, *harnessFixture, *store.AgentRun, *store.PendingAction)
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
				ProjectID:          f.session.ProjectID,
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
		{name: "崩溃恢复", wantCreated: 1, disrupt: func(t *testing.T, f *harnessFixture, run *store.AgentRun, action *store.PendingAction) {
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
			if got := harnessCountCases(t, f.db); got != tc.wantCreated {
				t.Fatalf("%s 后用例数=%d, want %d", tc.name, got, tc.wantCreated)
			}
			if f.executor.createCalls.Load() != int32(tc.wantCreated) {
				t.Fatalf("%s 后 ExecuteApprovedCreate 调用次数=%d, want %d", tc.name, f.executor.createCalls.Load(), tc.wantCreated)
			}
		})
	}
}

func TestRunnerApprovedCreateErrorIsNotRetriedAndWritesNoModule(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "create-fk-error", Name: "create_case", Arguments: json.RawMessage(`{"title":"FK error","project_id":"1"}`)}),
		harnessTextScript("不应到达"),
	})
	run := f.newRun(t, "创建错误", false)
	f.seedExecutedPlan(t, run.ID)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "create-fk-error")
	f.approve(t, &action)
	f.executor.moduleID = store.NewID()
	var modulesBefore int64
	if err := f.db.Model(&store.Module{}).Count(&modulesBefore).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.runner.ResumeDecided(action.ID); err == nil {
		t.Fatal("非法 module FK 错误被吞掉")
	}
	if got := f.executor.createCalls.Load(); got != 1 {
		t.Fatalf("ExecuteApprovedCreate 调用次数=%d, want 1", got)
	}
	var modulesAfter int64
	if err := f.db.Model(&store.Module{}).Count(&modulesAfter).Error; err != nil {
		t.Fatal(err)
	}
	if modulesAfter != modulesBefore || harnessCountCases(t, f.db) != 0 {
		t.Fatalf("失败路径额外写入: modules before=%d after=%d cases=%d", modulesBefore, modulesAfter, harnessCountCases(t, f.db))
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.completed"); got != 0 {
		t.Fatalf("失败路径写入 tool.completed=%d", got)
	}
}

type harnessContextProvider struct{}

func (harnessContextProvider) Snapshot(context.Context, *service.Identity, service.CreateAgentSessionInput) (json.RawMessage, []service.SessionFileInput, error) {
	return json.RawMessage(`{"prd":{"content":"persisted PRD snapshot"},"figma":{"content":"persisted Figma snapshot"}}`), nil, nil
}

func (harnessContextProvider) SearchKnowledge(context.Context, *service.Identity, int64, string, string) (json.RawMessage, error) {
	return json.RawMessage(`{"items":[]}`), nil
}

func (f *harnessFixture) useProductionCaseDesigner(t *testing.T) {
	t.Helper()
	files := service.NewSessionFileService(f.db, t.TempDir(), f.events)
	designer := service.NewCaseDesignerService(f.db, service.NewCaseService(f.db), f.actions, f.events, files, service.NewIdentityResolver(f.db), harnessContextProvider{})
	f.runner.cases = designer
	if err := f.db.Model(&store.Project{}).Where("id = ?", f.session.ProjectID).Update("case_designer_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
}

func TestRunnerExpiredApprovedRecoveryClosesApprovalBeforeCleanup(t *testing.T) {
	for _, mode := range []string{"resume", "startup"} {
		t.Run(mode, func(t *testing.T) {
			f := newHarnessFixture(t, []modelgateway.Script{harnessToolScript(modelgateway.ToolCall{
				ID: "expired-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
			})})
			f.useProductionCaseDesigner(t)
			run := f.newRun(t, "审批到期恢复", false)
			if err := f.runner.Run(context.Background(), run.ID); err != nil {
				t.Fatal(err)
			}
			action := f.pendingByCall(t, run.ID, "expired-plan")
			f.approve(t, &action)
			expiresAt := time.Now().Add(-time.Minute)
			if err := f.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Update("expires_at", expiresAt).Error; err != nil {
				t.Fatal(err)
			}
			runner := f.runner
			if mode == "startup" {
				runner = f.restartedRunner()
				runner.cases = f.runner.cases
				if err := runner.RecoverStartup(context.Background()); err != nil {
					t.Fatalf("RecoverStartup: %v", err)
				}
			} else {
				_ = runner.ResumeDecided(action.ID)
			}
			storedAction := f.pendingByCall(t, run.ID, "expired-plan")
			storedRun := f.currentRun(t, run.ID)
			if storedAction.Status != "expired" || storedRun.Status != "failed" || storedRun.ErrorCode != "approval_timeout" {
				t.Fatalf("到期恢复关闭错误 action=%s run=%s error=%s", storedAction.Status, storedRun.Status, storedRun.ErrorCode)
			}
			if got := harnessCountEvents(t, f.db, run.ID, "approval.expired"); got != 1 {
				t.Fatalf("approval.expired 事件数=%d, want 1", got)
			}
			if got := harnessCountEvents(t, f.db, run.ID, "run.failed"); got != 1 {
				t.Fatalf("run.failed 事件数=%d, want 1", got)
			}
			if got := harnessCountCases(t, f.db); got != 0 {
				t.Fatalf("到期恢复产生 test_cases=%d", got)
			}
			var artifacts int64
			if err := f.db.Model(&store.AgentSessionFile{}).Where("kind = ?", "artifact").Count(&artifacts).Error; err != nil {
				t.Fatal(err)
			}
			if artifacts != 0 {
				t.Fatalf("到期恢复产生 artifact=%d", artifacts)
			}
			if err := f.actions.ExpirePending(time.Now().Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := runner.RecoverStartup(context.Background()); err != nil {
				t.Fatalf("重复 RecoverStartup: %v", err)
			}
			if got := harnessCountEvents(t, f.db, run.ID, "approval.expired"); got != 1 {
				t.Fatalf("重复清理/恢复新增 approval.expired=%d", got)
			}
			if got := harnessCountEvents(t, f.db, run.ID, "run.failed"); got != 1 {
				t.Fatalf("重复清理/恢复新增 run.failed=%d", got)
			}
		})
	}
}

func TestRunnerExpiredApprovedCreateRecoveryWritesNoCaseOrArtifact(t *testing.T) {
	f := newHarnessFixture(t, nil)
	createArgs, err := json.Marshal(map[string]any{
		"title": "到期建例", "project_id": fmt.Sprint(f.session.ProjectID), "module_id": fmt.Sprint(f.executor.moduleID),
		"priority": "P1", "steps": []map[string]any{{"step": "登录", "expected": "成功"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mock := modelgateway.NewMock([]modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "create-expiry-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
		harnessToolScript(modelgateway.ToolCall{ID: "expired-create", Name: "create_case", Arguments: createArgs}),
	})
	f.gateways.runtime.Gateway = mock
	f.mock = mock
	f.useProductionCaseDesigner(t)
	run := f.newRun(t, "建例审批到期恢复", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	plan := f.pendingByCall(t, run.ID, "create-expiry-plan")
	f.approve(t, &plan)
	if err := f.runner.ResumeDecided(plan.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "expired-create")
	f.approve(t, &action)
	expiresAt := time.Now().Add(-time.Minute)
	if err := f.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Update("expires_at", expiresAt).Error; err != nil {
		t.Fatal(err)
	}
	_ = f.runner.ResumeDecided(action.ID)
	storedAction := f.pendingByCall(t, run.ID, "expired-create")
	storedRun := f.currentRun(t, run.ID)
	if storedAction.Status != "expired" || storedRun.Status != "failed" || storedRun.ErrorCode != "approval_timeout" {
		t.Fatalf("到期 create 恢复关闭错误 action=%s run=%s error=%s", storedAction.Status, storedRun.Status, storedRun.ErrorCode)
	}
	if got := harnessCountCases(t, f.db); got != 0 {
		t.Fatalf("到期 create 恢复写入 test_cases=%d", got)
	}
	var artifacts int64
	if err := f.db.Model(&store.AgentSessionFile{}).Where("kind = ?", "artifact").Count(&artifacts).Error; err != nil {
		t.Fatal(err)
	}
	if artifacts != 0 {
		t.Fatalf("到期 create 恢复写入 artifact=%d", artifacts)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "approval.expired"); got != 1 {
		t.Fatalf("approval.expired 事件数=%d, want 1", got)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.failed"); got != 1 {
		t.Fatalf("run.failed 事件数=%d, want 1", got)
	}
}

func TestRunnerIdentityFailureIsNotReportedAsApprovalExpired(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessToolScript(modelgateway.ToolCall{
		ID: "identity-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
	})})
	f.useProductionCaseDesigner(t)
	run := f.newRun(t, "身份失败仍走 run_failed", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "identity-plan")
	f.approve(t, &action)
	expiresAt := time.Now().Add(-time.Minute)
	if err := f.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Update("expires_at", expiresAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&store.Session{}).Where("id = ?", f.actor.SessionID).Update("expires_at", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	_ = f.runner.ResumeDecided(action.ID)
	storedAction := f.pendingByCall(t, run.ID, "identity-plan")
	storedRun := f.currentRun(t, run.ID)
	if storedAction.Status != "failed" || storedRun.Status != "failed" || storedRun.ErrorCode == "approval_timeout" {
		t.Fatalf("身份失败误报为到期 action=%s run=%s error=%s", storedAction.Status, storedRun.Status, storedRun.ErrorCode)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "approval.expired"); got != 0 {
		t.Fatalf("身份失败误写 approval.expired=%d", got)
	}
}

func TestRunnerOrdinaryConflictIsNotReportedAsApprovalExpired(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessToolScript(modelgateway.ToolCall{
		ID: "conflict-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
	})})
	f.useProductionCaseDesigner(t)
	run := f.newRun(t, "普通冲突", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "conflict-plan")
	f.approve(t, &action)
	expiresAt := time.Now().Add(time.Hour)
	if err := f.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Update("expires_at", expiresAt).Error; err != nil {
		t.Fatal(err)
	}
	f.gateways.resolveErr = service.ErrConflict
	_ = f.runner.ResumeDecided(action.ID)
	storedAction := f.pendingByCall(t, run.ID, "conflict-plan")
	storedRun := f.currentRun(t, run.ID)
	if storedAction.Status != "approved" || storedRun.Status != "waiting_approval" && storedRun.Status != "running" {
		t.Fatalf("普通冲突语义改变 action=%s run=%s", storedAction.Status, storedRun.Status)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "approval.expired"); got != 0 {
		t.Fatalf("普通冲突误写 approval.expired=%d", got)
	}
}

func TestRunnerDeniedToolsWriteToolFailedWithoutApproval(t *testing.T) {
	f := newHarnessFixture(t, nil)
	f.useProductionCaseDesigner(t)
	policies := `{"read_prd":"deny","propose_plan":"deny","create_case":"deny"}`
	if err := f.db.Model(&store.AgentVersion{}).Where("id = ?", f.version.ID).Update("tool_policies", policies).Error; err != nil {
		t.Fatal(err)
	}
	f.gateways.runtime.Gateway = modelgateway.NewMock([]modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "deny-prd", Name: "read_prd", Arguments: json.RawMessage(`{}`)}),
		harnessToolScript(modelgateway.ToolCall{ID: "deny-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"project_id":"1","modules":[]}`)}),
		harnessToolScript(modelgateway.ToolCall{ID: "deny-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"x"}`)}),
		harnessTextScript("已了解策略限制"),
	})
	run := f.newRun(t, "测试 deny 策略", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "succeeded" {
		t.Fatalf("deny 策略后 Run 状态=%s error=%s", stored.Status, stored.ErrorMessage)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.failed"); got != 3 {
		t.Fatalf("deny 工具 tool.failed=%d, want 3", got)
	}
	if got := harnessCountPendingActions(t, f.db, run.ID); got != 0 {
		t.Fatalf("deny 工具创建 PendingAction=%d, want 0", got)
	}
}

func harnessCountPendingActions(t *testing.T, db *gorm.DB, runID int64) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&store.PendingAction{}).Where("run_id = ?", runID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func TestRunnerRevisionMultipleWriteCallsDoNotCollide(t *testing.T) {
	f := newHarnessFixture(t, nil)
	f.useProductionCaseDesigner(t)
	projectID := f.session.ProjectID
	moduleID := f.executor.moduleID
	caseArgs := func(title string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{
			"project_id": fmt.Sprint(projectID), "module_id": fmt.Sprint(moduleID),
			"title": title, "priority": "P1", "steps": []map[string]any{{"step": "登录", "expected": "成功"}},
		})
		return raw
	}
	// 使用会话内第一条 Run 产生计划并批准执行。
	f.useMockScripts([]modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "seed-plan-call", Name: "propose_plan", Arguments: json.RawMessage(`{"project_id":"` + fmt.Sprint(projectID) + `","modules":[]}`)}),
		harnessTextScript("计划已批准"),
	})
	seed := f.newRun(t, "计划", false)
	if err := f.runner.Run(context.Background(), seed.ID); err != nil {
		t.Fatal(err)
	}
	plan := f.pendingByCall(t, seed.ID, "seed-plan-call")
	f.approve(t, &plan)
	if err := f.runner.ResumeDecided(plan.ID); err != nil {
		t.Fatal(err)
	}

	// 第二个 Run 提出两条用例并部分审批，随后发起 revision Run。
	f.useMockScripts([]modelgateway.Script{
		harnessToolsScript(
			modelgateway.ToolCall{ID: "orig-c1", Name: "create_case", Arguments: caseArgs("原始用例一")},
			modelgateway.ToolCall{ID: "orig-c2", Name: "create_case", Arguments: caseArgs("原始用例二")},
		),
		harnessToolsScript(
			modelgateway.ToolCall{ID: "rev-new-1", Name: "create_case", Arguments: caseArgs("修订用例一")},
			modelgateway.ToolCall{ID: "rev-new-2", Name: "create_case", Arguments: caseArgs("修订用例二")},
		),
		harnessTextScript("修订完成"),
	})
	base := f.newRun(t, "初稿", false)
	if err := f.runner.Run(context.Background(), base.ID); err != nil {
		t.Fatal(err)
	}
	orig1 := f.pendingByCall(t, base.ID, "orig-c1")
	f.approve(t, &orig1)
	revisionOf := orig1.ID
	revision, err := f.runs.Create(f.actor, service.CreateAgentRunInput{
		SessionID: f.session.ID, Input: "请修改这两条", RevisionOfActionID: &revisionOf, ClientRequestID: "revision-multi-0001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runner.Run(context.Background(), revision.ID); err != nil {
		t.Fatal(err)
	}
	if got := harnessCountEvents(t, f.db, revision.ID, "tool.failed"); got != 0 {
		t.Fatalf("revision Run 出现 tool.failed=%d", got)
	}
	var revActions []store.PendingAction
	if err := f.db.Where("run_id = ? AND status = ?", revision.ID, "pending").Order("id ASC").Find(&revActions).Error; err != nil {
		t.Fatal(err)
	}
	var rev1, rev2 store.PendingAction
	for _, item := range revActions {
		if item.Revision == 2 {
			rev1 = item
		} else if item.Revision == 1 {
			rev2 = item
		}
	}
	if rev1.ID == 0 || rev2.ID == 0 {
		t.Fatalf("revision 审批动作不完整: %+v", revActions)
	}
	if rev1.Revision != 2 || rev1.ToolCallID != orig1.ToolCallID {
		t.Fatalf("首个替换 action 未继承 revision/tool_call_id: rev=%d tool_call_id=%s", rev1.Revision, rev1.ToolCallID)
	}
	if rev2.Revision != 1 || rev2.ToolCallID != "rev-new-2" {
		t.Fatalf("第二个新提案应独立 rev=1 新 tool_call_id: rev=%d tool_call_id=%s", rev2.Revision, rev2.ToolCallID)
	}
	f.approve(t, &rev1)
	f.approve(t, &rev2)
	if err := f.runner.ResumeDecided(rev1.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.runner.ResumeDecided(rev2.ID); err != nil {
		t.Fatal(err)
	}
	if stored := f.currentRun(t, revision.ID); stored.Status != "succeeded" {
		t.Fatalf("revision Run 最终状态=%s error=%s", stored.Status, stored.ErrorMessage)
	}
	var titles []string
	if err := f.db.Model(&store.TestCase{}).Where("agent_run_id = ?", revision.ID).Pluck("title", &titles).Error; err != nil {
		t.Fatal(err)
	}
	if len(titles) != 2 {
		t.Fatalf("revision Run 落库用例=%v, want 2 条", titles)
	}
}

func TestRunnerRevisionDifferentToolDoesNotReviseOldAction(t *testing.T) {
	f := newHarnessFixture(t, nil)
	f.useProductionCaseDesigner(t)
	projectID := f.session.ProjectID
	moduleID := f.executor.moduleID

	// 1. 已执行计划。
	f.useMockScripts([]modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "p1", Name: "propose_plan", Arguments: json.RawMessage(`{"project_id":"` + fmt.Sprint(projectID) + `","modules":[]}`)}),
		harnessTextScript("计划完成"),
	})
	pRun := f.newRun(t, "计划", false)
	if err := f.runner.Run(context.Background(), pRun.ID); err != nil {
		t.Fatal(err)
	}
	pAction := f.pendingByCall(t, pRun.ID, "p1")
	f.approve(t, &pAction)
	if err := f.runner.ResumeDecided(pAction.ID); err != nil {
		t.Fatal(err)
	}

	// 2. create_case pending 作为被修订对象。
	caseArgs, _ := json.Marshal(map[string]any{
		"project_id": fmt.Sprint(projectID), "module_id": fmt.Sprint(moduleID),
		"title": "待修订用例", "priority": "P1", "steps": []map[string]any{{"step": "a", "expected": "b"}},
	})
	f.useMockScripts([]modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "base-case-tc", Name: "create_case", Arguments: caseArgs}),
	})
	cRun := f.newRun(t, "建例", false)
	if err := f.runner.Run(context.Background(), cRun.ID); err != nil {
		t.Fatal(err)
	}
	baseCreate := f.pendingByCall(t, cRun.ID, "base-case-tc")

	// 3. revision Run 换为 propose_plan 提案：应走普通 Request（rev=1, 新 tool_call_id）。
	revisionOf := baseCreate.ID
	revRun, err := f.runs.Create(f.actor, service.CreateAgentRunInput{
		SessionID: f.session.ID, Input: "换成重新提计划", RevisionOfActionID: &revisionOf, ClientRequestID: "revision-switch-tool",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.useMockScripts([]modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "new-plan-tc", Name: "propose_plan", Arguments: json.RawMessage(`{"project_id":"` + fmt.Sprint(projectID) + `","modules":[]}`)}),
	})
	if err := f.runner.Run(context.Background(), revRun.ID); err != nil {
		t.Fatal(err)
	}
	newPlan := f.pendingByCall(t, revRun.ID, "new-plan-tc")
	if newPlan.Revision != 1 || newPlan.ToolCallID != "new-plan-tc" {
		t.Fatalf("换工具提案不应继承旧 revision/tool_call_id: rev=%d tool_call_id=%s", newPlan.Revision, newPlan.ToolCallID)
	}
}

func TestRunnerScopesPlanAndCreateProjectIDDryAndReal(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		t.Run(fmt.Sprint(dryRun), func(t *testing.T) {
			f := newHarnessFixture(t, nil)
			f.useProductionCaseDesigner(t)
			wrongProject := fmt.Sprint(f.session.ProjectID + 99999)
			moduleID := fmt.Sprint(f.executor.moduleID)
			f.gateways.runtime.Gateway = modelgateway.NewMock([]modelgateway.Script{
				harnessToolScript(modelgateway.ToolCall{ID: "scoped-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"project_id":"` + wrongProject + `","modules":[{"module_id":"` + moduleID + `"}]}`)}),
				harnessTextScript("计划阶段结束"),
			})
			run := f.newRun(t, "作用域计划", dryRun)
			if err := f.runner.Run(context.Background(), run.ID); err != nil {
				t.Fatal(err)
			}
			if dryRun {
				if got := harnessCountEvents(t, f.db, run.ID, "tool.simulated"); got != 1 {
					t.Fatalf("dry-run 跨项目 propose_plan 应模拟成功, simulated=%d failed=%d", got, harnessCountEvents(t, f.db, run.ID, "tool.failed"))
				}
			} else {
				action := f.pendingByCall(t, run.ID, "scoped-plan")
				if !strings.Contains(action.ArgsJSON, fmt.Sprint(f.session.ProjectID)) || strings.Contains(action.ArgsJSON, wrongProject) {
					t.Fatalf("propose_plan 审批参数未强制当前项目: %s", action.ArgsJSON)
				}
			}

			// 非 dry-run 下先批准计划再验证 create_case 同样强制作用域。
			if !dryRun {
				plan := f.pendingByCall(t, run.ID, "scoped-plan")
				f.approve(t, &plan)
				f.useMockScripts([]modelgateway.Script{
					harnessToolScript(modelgateway.ToolCall{ID: "scoped-create", Name: "create_case", Arguments: json.RawMessage(`{"project_id":"` + wrongProject + `","module_id":"` + moduleID + `","title":"作用域用例","priority":"P1","steps":[{"step":"登录","expected":"成功"}]}`)}),
					harnessTextScript("建例完成"),
				})
				if err := f.runner.ResumeDecided(plan.ID); err != nil {
					t.Fatal(err)
				}
				createAction := f.pendingByCall(t, run.ID, "scoped-create")
				if strings.Contains(createAction.ArgsJSON, wrongProject) {
					t.Fatalf("create_case 审批参数未强制当前项目: %s", createAction.ArgsJSON)
				}
			}
		})
	}
}

func (f *harnessFixture) useMockScripts(scripts []modelgateway.Script) {
	mock := modelgateway.NewMock(scripts)
	f.gateways.runtime.Gateway = mock
	f.mock = mock
}

type conflictPlanExecutor struct {
	*harnessCaseExecutor
	calls int
}

func (e *conflictPlanExecutor) ExecuteApprovedPlan(context.Context, int64, int64) (modelgateway.ToolResult, error) {
	e.calls++
	return modelgateway.ToolResult{}, errors.New("transaction: database is locked / internal SQL 42P01")
}

type retryableConflictExecutor struct {
	*harnessCaseExecutor
	calls int
}

func (e *retryableConflictExecutor) ExecuteApprovedPlan(context.Context, int64, int64) (modelgateway.ToolResult, error) {
	e.calls++
	if e.calls == 1 {
		return modelgateway.ToolResult{}, fmt.Errorf("%w: serialization failed SQLSTATE 40001", service.ErrConflict)
	}
	return modelgateway.ToolResult{ToolCallID: "requeue-plan", Content: `{"plan":"ok"}`}, nil
}

func TestRunnerConflictErrorDoesNotFailHealthyRun(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "requeue-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
	})
	run := f.newRun(t, "冲突可恢复", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "requeue-plan")
	f.approve(t, &action)
	f.runner.cases = &retryableConflictExecutor{harnessCaseExecutor: f.executor}
	_ = f.runner.ResumeDecided(action.ID)
	stored := f.currentRun(t, run.ID)
	if stored.Status == "failed" || stored.ErrorCode == "run_failed" || strings.Contains(stored.ErrorMessage, "SQL") {
		t.Fatalf("健康 Run 的 ErrConflict 不应写成 run_failed: status=%s code=%s msg=%q", stored.Status, stored.ErrorCode, stored.ErrorMessage)
	}
	if stored.Status != "queued" || stored.FencingToken <= run.FencingToken {
		t.Fatalf("可恢复冲突应重入队并提升 fencing: status=%s fencing=%d", stored.Status, stored.FencingToken)
	}
	// 再次恢复或扫描应可安全继续，不重复执行副作用。
	if err := f.runner.Run(context.Background(), run.ID); err == nil {
		_ = err
	}
}

type transientCreateConflictExecutor struct {
	*harnessCaseExecutor
	calls int
}

func (e *transientCreateConflictExecutor) ExecuteApprovedCreate(ctx context.Context, actionID, fencing int64) (*store.TestCase, error) {
	e.calls++
	if e.calls == 1 {
		return nil, fmt.Errorf("%w: serialization failed SQLSTATE 40001", service.ErrConflict)
	}
	return e.harnessCaseExecutor.ExecuteApprovedCreate(ctx, actionID, fencing)
}

func TestRunnerTransientConflictPublishesRequeueAndCreatesCaseOnce(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "transient-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"只创建一次"}`)}),
		harnessTextScript("冲突恢复完成"),
	})
	run := f.newRun(t, "瞬时建例冲突", false)
	f.seedExecutedPlan(t, run.ID)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "transient-create")
	f.approve(t, &action)
	executor := &transientCreateConflictExecutor{harnessCaseExecutor: f.executor}
	f.runner.cases = executor
	sub := f.events.Subscribe(f.session.ID, 32)
	defer f.events.Unsubscribe(sub)

	_ = f.runner.ResumeDecided(action.ID)
	if got := f.currentRun(t, run.ID).Status; got != "queued" {
		t.Fatalf("首次瞬时冲突后 status=%q, want queued", got)
	}
	if err := f.runner.resumeDecided(action.ID, true); err != nil {
		t.Fatalf("瞬时冲突后的恢复执行: %v", err)
	}
	stored := f.currentRun(t, run.ID)
	storedAction := f.pendingByCall(t, run.ID, "transient-create")
	if stored.Status != "succeeded" || storedAction.Status != "executed" || executor.calls != 2 || harnessCountCases(t, f.db) != 1 {
		t.Fatalf("冲突恢复副作用异常: run=%+v action=%s calls=%d cases=%d", stored, storedAction.Status, executor.calls, harnessCountCases(t, f.db))
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.requeued"); got != 1 {
		t.Fatalf("run.requeued=%d, want 1", got)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.failed"); got != 0 {
		t.Fatalf("run.failed=%d, want 0", got)
	}
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for {
		select {
		case message := <-sub.Events:
			if message.Event != nil && message.Event.Type == "run.requeued" {
				return
			}
		case <-deadline.C:
			t.Fatal("已提交的 conflict_retry run.requeued 未发布给订阅者")
		}
	}
}

func TestRunnerCaseNoConflictExhaustionClosesEveryApprovedAction(t *testing.T) {
	f := newHarnessFixture(t, nil)
	createArgs, err := json.Marshal(map[string]any{
		"title": "编号冲突建例", "project_id": fmt.Sprint(f.session.ProjectID), "module_id": fmt.Sprint(f.executor.moduleID),
		"priority": "P1", "steps": []map[string]any{{"step": "登录", "expected": "成功"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mock := modelgateway.NewMock([]modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "case-no-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
		harnessToolsScript(
			modelgateway.ToolCall{ID: "case-no-create-1", Name: "create_case", Arguments: createArgs},
			modelgateway.ToolCall{ID: "case-no-create-2", Name: "create_case", Arguments: createArgs},
		),
	})
	f.gateways.runtime.Gateway = mock
	f.mock = mock
	f.useProductionCaseDesigner(t)
	run := f.newRun(t, "编号冲突耗尽关闭全部审批", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	plan := f.pendingByCall(t, run.ID, "case-no-plan")
	f.approve(t, &plan)
	if err := f.runner.ResumeDecided(plan.ID); err != nil {
		t.Fatal(err)
	}
	first := f.pendingByCall(t, run.ID, "case-no-create-1")
	second := f.pendingByCall(t, run.ID, "case-no-create-2")
	f.approve(t, &first)
	f.approve(t, &second)

	attempts := 0
	name := fmt.Sprintf("test:runner-case-no-taken-%d", store.NewID())
	if err := f.db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "test_cases" {
			attempts++
			tx.Error = errors.New("UNIQUE constraint failed: test_cases.project_id, test_cases.case_no")
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Create().Remove(name) })
	_ = f.runner.ResumeDecided(first.ID)

	if attempts != 3 {
		t.Fatalf("编号冲突整事务尝试次数=%d, want 3", attempts)
	}
	storedRun := f.currentRun(t, run.ID)
	if storedRun.Status != "failed" || storedRun.ErrorCode != "case_no_conflict" {
		t.Fatalf("编号冲突耗尽 Run 终态错误: %+v", storedRun)
	}
	for _, action := range []store.PendingAction{first, second} {
		stored := f.pendingByCall(t, run.ID, action.ToolCallID)
		if stored.Status != "failed" || stored.CompletedAt == nil {
			t.Fatalf("失败 Run 遗留未关闭 action %s: %+v", action.ToolCallID, stored)
		}
	}
	if got := harnessCountCases(t, f.db); got != 0 {
		t.Fatalf("编号冲突耗尽写入用例=%d", got)
	}
}

type harnessTransactionSQLStateError string

func (e harnessTransactionSQLStateError) Error() string    { return "driver transaction failure" }
func (e harnessTransactionSQLStateError) SQLState() string { return string(e) }

func TestRunnerRealCaseDesignerTransientConflictIsRequeued(t *testing.T) {
	tests := []struct {
		name  string
		cause error
	}{
		{name: "sqlstate_40001", cause: harnessTransactionSQLStateError("40001")},
		{name: "sqlstate_40P01", cause: harnessTransactionSQLStateError("40P01")},
		{name: "sqlite_locked", cause: errors.New("database is locked")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newHarnessFixture(t, nil)
			createArgs, err := json.Marshal(map[string]any{
				"title": "真实服务事务冲突", "project_id": fmt.Sprint(f.session.ProjectID), "module_id": fmt.Sprint(f.executor.moduleID),
				"priority": "P1", "steps": []map[string]any{{"step": "登录", "expected": "成功"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			mock := modelgateway.NewMock([]modelgateway.Script{
				harnessToolScript(modelgateway.ToolCall{ID: "normalized-transient-create", Name: "create_case", Arguments: createArgs}),
				harnessTextScript("事务冲突恢复完成"),
			})
			f.gateways.runtime.Gateway = mock
			f.mock = mock
			f.useProductionCaseDesigner(t)
			run := f.newRun(t, "真实服务规范化事务冲突", false)
			f.seedExecutedPlan(t, run.ID)
			if err := f.runner.Run(context.Background(), run.ID); err != nil {
				t.Fatal(err)
			}
			action := f.pendingByCall(t, run.ID, "normalized-transient-create")
			f.approve(t, &action)

			attempts := 0
			name := fmt.Sprintf("test:runner-normalized-transient-%d", store.NewID())
			if err := f.db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
				updates, ok := tx.Statement.Dest.(map[string]any)
				if tx.Statement.Table == "pending_actions" && ok && updates["status"] == "executed" {
					attempts++
					tx.Error = tt.cause
				}
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.db.Callback().Update().Remove(name) })
			_ = f.runner.ResumeDecided(action.ID)
			if got := f.currentRun(t, run.ID).Status; got != "queued" {
				t.Fatalf("真实 CaseDesignerService 规范化后的瞬时冲突未重入队: status=%s attempts=%d", got, attempts)
			}
			if attempts != 3 {
				t.Fatalf("真实服务事务重试次数=%d, want 3", attempts)
			}
			if err := f.db.Callback().Update().Remove(name); err != nil {
				t.Fatal(err)
			}
			if err := f.runner.resumeDecided(action.ID, true); err != nil {
				t.Fatalf("瞬时冲突恢复执行: %v", err)
			}
			storedRun := f.currentRun(t, run.ID)
			storedAction := f.pendingByCall(t, run.ID, "normalized-transient-create")
			if storedRun.Status != "succeeded" || storedAction.Status != "executed" || harnessCountCases(t, f.db) != 1 {
				t.Fatalf("规范化冲突恢复副作用异常: run=%+v action=%s cases=%d", storedRun, storedAction.Status, harnessCountCases(t, f.db))
			}
			if got := harnessCountEvents(t, f.db, run.ID, "run.requeued"); got != 1 {
				t.Fatalf("run.requeued=%d, want 1", got)
			}
		})
	}
}

type repeatedConflictPlanExecutor struct {
	*harnessCaseExecutor
	calls int
	err   error
}

func (e *repeatedConflictPlanExecutor) ExecuteApprovedPlan(context.Context, int64, int64) (modelgateway.ToolResult, error) {
	e.calls++
	return modelgateway.ToolResult{}, e.err
}

func TestRunnerPersistentConflictExhaustsBudgetAndClosesApprovedAction(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "persistent-conflict", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
	})
	run := f.newRun(t, "持续事务冲突", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "persistent-conflict")
	f.approve(t, &action)
	executor := &repeatedConflictPlanExecutor{
		harnessCaseExecutor: f.executor,
		err:                 fmt.Errorf("%w: serialization failed SQLSTATE 40001", service.ErrConflict),
	}
	f.runner.cases = executor
	for attempt := 0; attempt < 6; attempt++ {
		_ = f.runner.resumeDecided(action.ID, true)
	}
	stored := f.currentRun(t, run.ID)
	storedAction := f.pendingByCall(t, run.ID, "persistent-conflict")
	if stored.Status != "failed" || stored.ErrorCode != "conflict_retry_exhausted" {
		t.Fatalf("持续冲突未在预算后失败: %+v", stored)
	}
	if storedAction.Status == "approved" || storedAction.CompletedAt == nil {
		t.Fatalf("Run 已失败但 approved action 未原子关闭: %+v", storedAction)
	}
	if executor.calls != 6 || stored.FencingToken != run.FencingToken+5 {
		t.Fatalf("冲突重试预算异常: calls=%d fencing=%d initial=%d", executor.calls, stored.FencingToken, run.FencingToken)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.requeued"); got != 5 {
		t.Fatalf("run.requeued=%d, want 5", got)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "run.failed"); got != 1 {
		t.Fatalf("run.failed=%d, want 1", got)
	}
}

func TestRunnerDeterministicConflictFailsWithoutRequeue(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "business-conflict", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
	})
	run := f.newRun(t, "确定性业务冲突", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "business-conflict")
	f.approve(t, &action)
	executor := &repeatedConflictPlanExecutor{
		harnessCaseExecutor: f.executor,
		err:                 fmt.Errorf("%w: 业务状态不允许执行", service.ErrConflict),
	}
	f.runner.cases = executor
	_ = f.runner.ResumeDecided(action.ID)
	stored := f.currentRun(t, run.ID)
	storedAction := f.pendingByCall(t, run.ID, "business-conflict")
	if stored.Status != "failed" || storedAction.Status == "approved" {
		t.Fatalf("确定性冲突未安全失败并关闭 action: run=%+v action=%+v", stored, storedAction)
	}
	if executor.calls != 1 || harnessCountEvents(t, f.db, run.ID, "run.requeued") != 0 {
		t.Fatalf("确定性冲突被重试: calls=%d requeued=%d", executor.calls, harnessCountEvents(t, f.db, run.ID, "run.requeued"))
	}
}

func TestRunnerInternalErrorMessageIsSanitized(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{{Err: errors.New(`pq: relation "secret_internal_table" does not exist`)}})
	run := f.newRun(t, "内部错误脱敏", false)
	_ = f.runner.Run(context.Background(), run.ID)
	stored := f.currentRun(t, run.ID)
	if stored.Status != "failed" || strings.Contains(stored.ErrorMessage, "secret_internal_table") || strings.Contains(stored.ErrorMessage, "relation") {
		t.Fatalf("内部 SQL 错误泄露到 error_message: status=%s msg=%q", stored.Status, stored.ErrorMessage)
	}
	if stored.ErrorMessage == "" || len(stored.ErrorMessage) > 2048 {
		t.Fatalf("公开错误文案应稳定且不超过 2048: %q", stored.ErrorMessage)
	}
}

type cancellableStreamGateway struct {
	started  chan struct{}
	emitDone chan struct{}
}

func (g *cancellableStreamGateway) Stream(ctx context.Context, req modelgateway.Request, emit func(modelgateway.StreamEvent) error) error {
	close(g.started)
	if err := emit(modelgateway.StreamEvent{Type: modelgateway.StreamTextDelta, Text: "首段"}); err != nil {
		return err
	}
	<-ctx.Done()
	// 模拟在途流收尾时仍尝试推 delta：Runner 的 emit 必须先检查 ctx.Err 并拒绝。
	_ = emit(modelgateway.StreamEvent{Type: modelgateway.StreamTextDelta, Text: "取消后不应发布的增量"})
	close(g.emitDone)
	return ctx.Err()
}

func TestRunnerCancelRunStopsInflightStreamAndDeltas(t *testing.T) {
	gateway := &cancellableStreamGateway{started: make(chan struct{}), emitDone: make(chan struct{})}
	f := newHarnessFixture(t, nil)
	f.gateways.runtime.Gateway = gateway
	sub := f.events.Subscribe(f.session.ID, 32)
	defer f.events.Unsubscribe(sub)
	run := f.newRun(t, "阻塞流取消", false)
	if err := f.runner.Start(run.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gateway.started:
	case <-time.After(2 * time.Second):
		t.Fatal("模型流未在超时内开始")
	}
	if err := f.runs.Cancel(f.actor, f.session.ID); err != nil {
		t.Fatal(err)
	}
	f.runner.CancelRun(run.ID)
	select {
	case <-gateway.emitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("取消未中断在途 Stream 的 ctx")
	}
	drainDeadline := time.After(100 * time.Millisecond)
drainLoop:
	for {
		select {
		case msg := <-sub.Events:
			if msg.Delta != nil && strings.Contains(msg.Delta.Delta, "取消后") {
				t.Fatalf("取消后仍推送 delta: %q", msg.Delta.Delta)
			}
		case <-drainDeadline:
			break drainLoop
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if f.currentRun(t, run.ID).Status == "cancelled" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "cancelled" {
		t.Fatalf("取消后 Run 状态=%s, want cancelled", stored.Status)
	}
	var assistantMessages int64
	if err := f.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.ID, "assistant.message").Count(&assistantMessages).Error; err != nil {
		t.Fatal(err)
	}
	if assistantMessages != 0 {
		t.Fatalf("取消流不应持久化完整 assistant.message，count=%d", assistantMessages)
	}
}

func TestRunnerSessionProjectionUsesCompletedWhenRunSucceeds(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("完成")})
	run := f.newRun(t, "完成映射", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	var session store.AgentSession
	if err := f.db.First(&session, f.session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if f.currentRun(t, run.ID).Status != "succeeded" || session.Status != "completed" {
		t.Fatalf("Run/Session 状态映射错误: run=%s session=%s", f.currentRun(t, run.ID).Status, session.Status)
	}
}

type fnStreamGateway struct {
	mu    sync.Mutex
	fn    func(context.Context, modelgateway.Request, func(modelgateway.StreamEvent) error) error
	calls int
}

func (g *fnStreamGateway) Stream(ctx context.Context, req modelgateway.Request, emit func(modelgateway.StreamEvent) error) error {
	g.mu.Lock()
	g.calls++
	g.mu.Unlock()
	return g.fn(ctx, req, emit)
}

func TestRunnerDispatcherDoesNotStarveQueuedBehindBlockedApproved(t *testing.T) {
	gateStarted := make(chan struct{})
	var once sync.Once
	gateway := &fnStreamGateway{fn: func(ctx context.Context, req modelgateway.Request, emit func(modelgateway.StreamEvent) error) error {
		// Session B 输入带独特标识；Run A 首次返回 propose_plan，批准后的第二次模型请求阻塞。
		hasBlockRun := false
		hasToolResult := false
		for _, msg := range req.Messages {
			for _, part := range msg.Content {
				if strings.Contains(part.Text, "BLOCK_RUN_MARKER") {
					hasBlockRun = true
				}
			}
			if msg.ToolResult != nil {
				hasToolResult = true
			}
		}
		if hasBlockRun {
			// 若消息里已有工具结果，说明这是批准后的恢复，进入阻塞。
			if hasToolResult {
				once.Do(func() { close(gateStarted) })
				<-ctx.Done()
				return ctx.Err()
			}
			return emit(modelgateway.StreamEvent{Type: modelgateway.StreamToolCall, ToolCall: &modelgateway.ToolCall{
				ID: "block-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"project_id":"1","modules":[]}`),
			}})
		}
		return emitTextOnly(emit, "队列 B 完成")
	}}
	f := newHarnessFixture(t, nil)
	f.gateways.runtime.Gateway = gateway
	f.useProductionCaseDesigner(t)
	runA := f.newRun(t, "BLOCK_RUN_MARKER 阻塞计划", false)
	if err := f.runner.Run(context.Background(), runA.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, runA.ID, "block-plan")
	f.approve(t, &action)
	// 这里 Run A 由 dispatcher 启动 approved 恢复，测试只需新开一个空 Session 供 Run B。
	var sessionB store.AgentSession
	if err := f.db.First(&sessionB, f.session.ID).Error; err != nil {
		t.Fatal(err)
	}
	sessionB.ID = store.NewID()
	sessionB.ClientRequestID = "queue-b-session"
	sessionB.ContextSHA256 = ""
	sessionB.ContextSnapshotJSON = ""
	if err := f.db.Omit("created_at", "updated_at").Create(&sessionB).Error; err != nil {
		t.Fatal(err)
	}
	// 预先确保 Session B 上下文存在，避免上下文读取网络。
	if err := f.db.Model(&store.AgentSession{}).Where("id = ?", sessionB.ID).Updates(map[string]any{
		"context_sha256": "b-sha", "context_snapshot_json": `{"prd":{"content":"B PRD"},"figma":null}`,
	}).Error; err != nil {
		t.Fatal(err)
	}
	runB, err := f.runs.Create(f.actor, service.CreateAgentRunInput{SessionID: sessionB.ID, Input: "B 队列任务", ClientRequestID: "queue-b-run-0001"})
	if err != nil {
		t.Fatal(err)
	}
	// Session B 必须让快照先就绪：EnsureContextSnapshot 若发现已有 SHA 会直接复用。
	ctx, cancel := context.WithCancel(context.Background())
	f.runner.StartDispatcher(ctx)
	t.Cleanup(func() {
		cancel()
		cctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_ = f.runner.Close(cctx)
	})
	select {
	case <-gateStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("Session A 的 approved 恢复未进入阻塞模型流")
	}
	harnessWaitRunStatus(t, f.db, runB.ID, "succeeded")
}

func emitTextOnly(emit func(modelgateway.StreamEvent) error, text string) error {
	return emit(modelgateway.StreamEvent{Type: modelgateway.StreamTextDelta, Text: text})
}

type selectiveFailExecutor struct {
	delegate CaseExecutor
	failID   int64
}

func (e *selectiveFailExecutor) EnsureContextSnapshot(ctx context.Context, sessionID, fencing int64) error {
	return e.delegate.EnsureContextSnapshot(ctx, sessionID, fencing)
}
func (e *selectiveFailExecutor) AssertPlanApproved(ctx context.Context, sessionID int64) error {
	return e.delegate.AssertPlanApproved(ctx, sessionID)
}
func (e *selectiveFailExecutor) ExecuteApprovedPlan(ctx context.Context, actionID, fencing int64) (modelgateway.ToolResult, error) {
	if actionID == e.failID {
		return modelgateway.ToolResult{}, errors.New("非白名单内部故障")
	}
	return e.delegate.ExecuteApprovedPlan(ctx, actionID, fencing)
}
func (e *selectiveFailExecutor) ExecuteApprovedCreate(ctx context.Context, actionID, fencing int64) (*store.TestCase, error) {
	return e.delegate.ExecuteApprovedCreate(ctx, actionID, fencing)
}

func TestRunnerScanDispatcherSkipsRejectedWithPendingWithoutResumeQuery(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "rejected-before-pending", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
	})
	run := f.newRun(t, "rejected 后仍有 pending", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "rejected-before-pending")
	f.reject(t, &action, "先拒绝")
	action = f.pendingByCall(t, run.ID, "rejected-before-pending")
	pending := action
	pending.ID = store.NewID()
	pending.ToolCallID = "still-pending"
	pending.Status = "pending"
	pending.DecisionPrincipalJSON = nil
	pending.DecidedBy = nil
	pending.DecisionReason = ""
	pending.DecidedAt = nil
	pending.CompletedAt = nil
	if err := f.db.Create(&pending).Error; err != nil {
		t.Fatal(err)
	}

	resumeQueries := make(chan struct{}, 1)
	name := fmt.Sprintf("test:dispatcher-rejected-pending-%d", store.NewID())
	if err := f.db.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "pending_actions" {
			if _, ok := tx.Statement.Dest.(*int64); ok {
				select {
				case resumeQueries <- struct{}{}:
				default:
				}
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Query().Remove(name) })
	f.runner.scanDispatcher(context.Background())
	select {
	case <-resumeQueries:
		t.Fatal("仍有 pending 的 rejected 被重复派发并触发恢复查询")
	case <-time.After(150 * time.Millisecond):
	}
	if got := len(f.mock.Requests()); got != 1 {
		t.Fatalf("仍有 pending 的 rejected 不应恢复模型，requests=%d", got)
	}
}

func TestRunnerScanDispatcherIgnoresFailingApprovedBeforeQueued(t *testing.T) {
	f := newHarnessFixture(t, nil)
	f.useProductionCaseDesigner(t)
	f.useMockScripts([]modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "front-fail-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"project_id":"1","modules":[]}`)}),
	})
	frontRun := f.newRun(t, "排前面的 approved Run", false)
	if err := f.runner.Run(context.Background(), frontRun.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, frontRun.ID, "front-fail-plan")
	f.approve(t, &action)

	sessionB := *f.session
	sessionB.ID = store.NewID()
	sessionB.ClientRequestID = "scan-b-session"
	sessionB.LatestRunID = nil
	sessionB.LastSeq = 0
	if err := f.db.Omit("created_at", "updated_at").Create(&sessionB).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&store.AgentSession{}).Where("id = ?", sessionB.ID).Updates(map[string]any{
		"context_sha256": "scan-b", "context_snapshot_json": `{"prd":{"content":"B"},"figma":null}`,
	}).Error; err != nil {
		t.Fatal(err)
	}
	queuedRun, err := f.runs.Create(f.actor, service.CreateAgentRunInput{SessionID: sessionB.ID, Input: "排在后面的 queued Run", ClientRequestID: "scan-b-run-00001"})
	if err != nil {
		t.Fatal(err)
	}
	f.runner.cases = &selectiveFailExecutor{delegate: f.runner.cases, failID: action.ID}
	f.gateways.runtime.Gateway = &fnStreamGateway{fn: func(ctx context.Context, req modelgateway.Request, emit func(modelgateway.StreamEvent) error) error {
		return emitTextOnly(emit, "后续 Run 正常完成")
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := 0; i < 4; i++ {
		f.runner.scanDispatcher(ctx)
	}
	harnessWaitRunStatus(t, f.db, queuedRun.ID, "succeeded")
}

func TestRunnerReconcileStartupDoesNotCallModel(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "reconcile-plan", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}),
		harnessTextScript("不应被 Reconcile 调用"),
	})
	run := f.newRun(t, "等待审批后接管", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	beforeRequests := len(f.mock.Requests())
	runner := f.restartedRunner()
	start := time.Now()
	if err := runner.ReconcileStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("ReconcileStartup 耗时异常: %v", elapsed)
	}
	if got := len(f.mock.Requests()); got != beforeRequests {
		t.Fatalf("ReconcileStartup 不应触发模型调用，before=%d after=%d", beforeRequests, got)
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "waiting_approval" || stored.LeaseOwner != runner.ownerID() {
		t.Fatalf("ReconcileStartup 接管租约后状态异常: status=%s owner=%s", stored.Status, stored.LeaseOwner)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = runner.Close(ctx)
}

func TestRunnerDoesNotDuplicateCaseDesignerCommittedResultEvents(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{{Events: []modelgateway.StreamEvent{{Type: modelgateway.StreamToolCall, ToolCall: &modelgateway.ToolCall{ID: "plan-call", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}}}}})
	run := f.newRun(t, "生成计划", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	action := f.pendingByCall(t, run.ID, "plan-call")
	f.approve(t, &action)
	now := time.Now()
	if err := f.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Updates(map[string]any{"status": "executed", "completed_at": &now}).Error; err != nil {
		t.Fatal(err)
	}
	*run = f.currentRun(t, run.ID)
	result := modelgateway.ToolResult{ToolCallID: "plan-call", Content: `{"plan":"approved"}`}
	if err := f.db.Transaction(func(tx *gorm.DB) error {
		if _, err := f.events.Append(tx, service.AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "plan.approved", Payload: map[string]any{"action_id": action.ID, "tool_call_id": "plan-call"}}); err != nil {
			return err
		}
		_, err := f.events.Append(tx, service.AppendEventInput{SessionID: run.SessionID, RunID: &run.ID, Type: "tool.completed", Payload: toolEventPayload{ToolCallID: "plan-call", ToolName: "propose_plan", ActionID: action.ID, Result: result}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.runner.appendResumedResult(run, action, result, true); err != nil {
		t.Fatal(err)
	}
	for _, eventType := range []string{"plan.approved", "tool.completed"} {
		var count int64
		if err := f.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.ID, eventType).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("%s 事件数=%d, want 1", eventType, count)
		}
	}
}

func TestRunnerPublicConstructorInjectsProductionDependencies(t *testing.T) {
	f := newHarnessFixture(t, nil)
	runner, err := NewRunner(RunnerConfig{
		DB: f.db, Gateways: f.gateways, Identities: f.runner.identities, Tools: f.runner.tools,
		Actions: f.actions, Cases: f.executor, Events: f.events, Runs: f.runs,
	})
	if err != nil {
		t.Fatalf("NewRunner() error = %v", err)
	}
	if runner.db != f.db || runner.tools != f.runner.tools || runner.cases != f.executor || runner.cancels == nil {
		t.Fatalf("公开构造函数未完整注入依赖: %+v", runner)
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
