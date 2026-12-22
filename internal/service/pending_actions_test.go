package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type pendingApprovalFixture struct {
	svc       *PendingActionService
	run       *store.AgentRun
	requester *Identity
	snapshot  ApprovalSnapshot
}

func newPendingApprovalFixture(t *testing.T) *pendingApprovalFixture {
	t.Helper()
	runSvc, session := newAgentRunFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	runSvc.now = func() time.Time { return now }
	createQueuedRunForSession(t, runSvc, session.ID, "approval-run-request-0001", "请求审批")
	claimed, err := runSvc.Claim(session.ID, "approval-owner", now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	requester := agentRunActor()
	if err := runSvc.db.Create(&store.Session{
		ID: requester.SessionID, UserID: requester.UserID, ExpiresAt: now.Add(time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	resolver := NewIdentityResolver(runSvc.db)
	ref, err := PrincipalRefFromIdentity(requester)
	if err != nil {
		t.Fatal(err)
	}
	requester, err = resolver.Resolve(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	version := readAgentVersion(t, runSvc.db, session.AgentID, 1)
	if err := runSvc.db.Model(&store.AgentVersion{}).Where("id = ?", version.ID).
		Update("approval_timeout_seconds", 120).Error; err != nil {
		t.Fatal(err)
	}
	version.ApprovalTimeoutSeconds = 120
	svc := &PendingActionService{
		db: runSvc.db, events: runSvc.events, identities: resolver,
		now: func() time.Time { return now },
	}
	return &pendingApprovalFixture{
		svc: svc, run: claimed, requester: requester,
		snapshot: ApprovalSnapshot{
			AgentVersionID: version.ID, ModelSnapshot: version.ModelSnapshot,
			ToolPolicies: version.ToolPolicies, RequesterPrincipal: ref, ProjectID: session.ProjectID,
		},
	}
}

func (f *pendingApprovalFixture) newApprover(t *testing.T, name string) *Identity {
	t.Helper()
	user := store.User{Username: name, DisplayName: name, IsAdmin: true}
	if err := f.svc.db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	sessionID := strings.Repeat("a", 32) + fmt.Sprintf("%032x", user.ID)
	if err := f.svc.db.Create(&store.Session{
		ID: sessionID, UserID: user.ID, ExpiresAt: time.Now().Add(time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	actor, err := f.svc.identities.Resolve(context.Background(), PrincipalRef{
		UserID: user.ID, Source: SourceWeb, SessionID: sessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return actor
}

func newPendingCreateCaseAction(t *testing.T) (*pendingApprovalFixture, *store.PendingAction) {
	t.Helper()
	f := newPendingApprovalFixture(t)
	plan, err := f.svc.Request(f.requester, *f.run, modelgateway.ToolCall{
		ID: "plan-call", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
	}, f.snapshot)
	if err != nil {
		t.Fatalf("显式播种 propose_plan 审批: %v", err)
	}
	if err := f.svc.Decide(f.requester, plan.ID, DecisionInput{
		Revision: 1, ArgsSHA256: plan.ArgsSHA256, Decision: "approved",
	}); err != nil {
		t.Fatalf("批准 propose_plan: %v", err)
	}
	var approvedPlan store.PendingAction
	if err := f.svc.db.First(&approvedPlan, plan.ID).Error; err != nil {
		t.Fatal(err)
	}
	if approvedPlan.Status != "approved" {
		t.Fatalf("计划 fixture status=%q, want approved", approvedPlan.Status)
	}
	completedAt := f.svc.now()
	if err := f.svc.db.Model(&store.PendingAction{}).Where("id = ? AND status = ?", plan.ID, "approved").
		Updates(map[string]any{"status": "executed", "completed_at": &completedAt}).Error; err != nil {
		t.Fatal(err)
	}
	action, err := f.svc.Request(f.requester, *f.run, modelgateway.ToolCall{
		ID: "create-call", Name: "create_case",
		Arguments: json.RawMessage(`{"title":"审批创建","project_id":"1"}`),
	}, f.snapshot)
	if err != nil {
		t.Fatalf("create_case 应在已批准且已执行计划后进入审批: %v", err)
	}
	return f, action
}

func newPendingRevisionFixture(t *testing.T) (*pendingApprovalFixture, *store.PendingAction, *store.AgentRun, *AgentRunService) {
	t.Helper()
	f, old := newPendingCreateCaseAction(t)
	if err := f.svc.Decide(f.requester, old.ID, decisionInput(old, "approved")); err != nil {
		t.Fatal(err)
	}
	runSvc := NewAgentRunService(f.svc.db, f.svc.events)
	runSvc.now = f.svc.now
	newRun, err := runSvc.Create(f.requester, CreateAgentRunInput{
		SessionID: f.run.SessionID, Input: "修改已审批参数", ClientRequestID: "approval-revision-request-0001",
		RevisionOfActionID: &old.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := runSvc.Claim(newRun.SessionID, "revision-owner", f.svc.now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return f, old, claimed, runSvc
}

func readPendingAction(t *testing.T, db *gorm.DB, id int64) store.PendingAction {
	t.Helper()
	var action store.PendingAction
	if err := db.First(&action, id).Error; err != nil {
		t.Fatal(err)
	}
	return action
}

func decisionInput(action *store.PendingAction, decision string) DecisionInput {
	return DecisionInput{Revision: action.Revision, ArgsSHA256: action.ArgsSHA256, Decision: decision}
}

func TestPendingActionLockScopePostgresOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		runIDs []int64
	}{
		{name: "单 Run", runIDs: []int64{102}},
		{name: "Revise 新旧 Run 排序", runIDs: []int64{103, 102}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture := &agentSQLCapture{}
			db, err := gorm.Open(postgres.New(postgres.Config{
				DSN: "host=localhost user=litmus dbname=litmus sslmode=disable", PreferSimpleProtocol: true,
			}), &gorm.Config{DryRun: true, DisableAutomaticPing: true, Logger: capture})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := lockPendingActionScope(db, 101, tc.runIDs, 104); err != nil {
				t.Fatalf("生成锁作用域 SQL: %v", err)
			}
			statements := strings.Join(capture.statements, "\n")
			sessionAt := strings.Index(statements, `FROM "agent_sessions"`)
			runAt := strings.Index(statements, `FROM "agent_runs"`)
			actionAt := strings.Index(statements, `FROM "pending_actions"`)
			if sessionAt < 0 || runAt < 0 || actionAt < 0 {
				t.Fatalf("缺少 Session/Run/PendingAction 锁 SQL:\n%s", statements)
			}
			if !strings.Contains(statements[sessionAt:runAt], "FOR UPDATE") ||
				!strings.Contains(statements[runAt:actionAt], "FOR UPDATE") ||
				!strings.Contains(statements[actionAt:], "FOR UPDATE") {
				t.Fatalf("锁作用域缺少 FOR UPDATE:\n%s", statements)
			}
			if !(sessionAt < runAt && runAt < actionAt) {
				t.Fatalf("锁顺序不是 Session→Run→PendingAction: session=%d run=%d action=%d\n%s", sessionAt, runAt, actionAt, statements)
			}
			if got := strings.Count(statements, `FROM "agent_runs"`); got != len(tc.runIDs) {
				t.Fatalf("Run 锁 SQL 数=%d, want %d（应排序且不去重遗漏）\n%s", got, len(tc.runIDs), statements)
			}
		})
	}
}

func TestPendingActionCanonicalArgumentsAndTimeoutSnapshot(t *testing.T) {
	first := newPendingApprovalFixture(t)
	second := newPendingApprovalFixture(t)
	one, err := first.svc.Request(first.requester, *first.run, modelgateway.ToolCall{
		ID: "ordered", Name: "propose_plan", Arguments: json.RawMessage(`{"b":2,"a":1}`),
	}, first.snapshot)
	if err != nil {
		t.Fatal(err)
	}
	two, err := second.svc.Request(second.requester, *second.run, modelgateway.ToolCall{
		ID: "reordered", Name: "propose_plan", Arguments: json.RawMessage(`{"a":1,"b":2}`),
	}, second.snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if one.ArgsJSON != `{"a":1,"b":2}` || two.ArgsJSON != one.ArgsJSON || one.ArgsSHA256 != two.ArgsSHA256 {
		t.Fatalf("相同语义参数未规范化: first=%+v second=%+v", one, two)
	}
	wantExpiry := first.svc.now().Add(120 * time.Second)
	if one.ExpiresAt == nil || !one.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("expires_at=%v, want %v", one.ExpiresAt, wantExpiry)
	}
	if readRunStatus(t, first.svc.db, first.run.ID) != "waiting_approval" ||
		readAgentSessionRow(t, first.svc.db, first.run.SessionID).Status != "waiting_approval" {
		t.Fatal("Request 未同步 waiting_approval 投影")
	}
}

func TestPendingActionRequestRequiresExactLeasedRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*store.AgentRun)
	}{
		{name: "仅 ID", mutate: func(run *store.AgentRun) { *run = store.AgentRun{ID: run.ID} }},
		{name: "缺失 SessionID", mutate: func(run *store.AgentRun) { run.SessionID = 0 }},
		{name: "错误 SessionID", mutate: func(run *store.AgentRun) { run.SessionID++ }},
		{name: "缺失 fencing", mutate: func(run *store.AgentRun) { run.FencingToken = 0 }},
		{name: "错误 fencing", mutate: func(run *store.AgentRun) { run.FencingToken++ }},
		{name: "缺失 owner", mutate: func(run *store.AgentRun) { run.LeaseOwner = "" }},
		{name: "错误 owner", mutate: func(run *store.AgentRun) { run.LeaseOwner = "wrong-owner" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPendingApprovalFixture(t)
			argument := *f.run
			tc.mutate(&argument)
			beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
			_, err := f.svc.Request(f.requester, argument, modelgateway.ToolCall{
				ID: "bound-request", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
			}, f.snapshot)
			if !errors.Is(err, ErrConflict) {
				t.Errorf("Request err=%v, want ErrConflict", err)
			}
			var count int64
			if err := f.svc.db.Model(&store.PendingAction{}).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if count != 0 || readLastSeq(t, f.svc.db, f.run.SessionID) != beforeSeq {
				t.Errorf("非法 Run 绑定产生部分写入: actions=%d", count)
			}
		})
	}
}

func TestPendingActionReviseRequiresExactRunningLeasedRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*store.AgentRun)
	}{
		{name: "仅 ID", mutate: func(run *store.AgentRun) { *run = store.AgentRun{ID: run.ID} }},
		{name: "缺失 SessionID", mutate: func(run *store.AgentRun) { run.SessionID = 0 }},
		{name: "错误 SessionID", mutate: func(run *store.AgentRun) { run.SessionID++ }},
		{name: "缺失 fencing", mutate: func(run *store.AgentRun) { run.FencingToken = 0 }},
		{name: "错误 fencing", mutate: func(run *store.AgentRun) { run.FencingToken++ }},
		{name: "缺失 owner", mutate: func(run *store.AgentRun) { run.LeaseOwner = "" }},
		{name: "错误 owner", mutate: func(run *store.AgentRun) { run.LeaseOwner = "wrong-owner" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, old, claimed, _ := newPendingRevisionFixture(t)
			argument := *claimed
			tc.mutate(&argument)
			beforeSeq := readLastSeq(t, f.svc.db, claimed.SessionID)
			_, err := f.svc.Revise(f.requester, old.ID, argument, modelgateway.ToolCall{
				ID: "bound-revision", Name: "create_case", Arguments: json.RawMessage(`{"title":"修订"}`),
			})
			if !errors.Is(err, ErrConflict) {
				t.Errorf("Revise err=%v, want ErrConflict", err)
			}
			var count int64
			if err := f.svc.db.Model(&store.PendingAction{}).Where("run_id = ?", claimed.ID).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if count != 0 || readLastSeq(t, f.svc.db, claimed.SessionID) != beforeSeq {
				t.Errorf("非法 newRun 绑定产生部分写入: actions=%d", count)
			}
		})
	}
}

func TestPendingActionRequestRejectsRequeuedAndExpiredRuns(t *testing.T) {
	t.Run("requeued 无租约", func(t *testing.T) {
		f := newPendingApprovalFixture(t)
		runSvc := NewAgentRunService(f.svc.db, f.svc.events)
		runSvc.now = f.svc.now
		shortLease := f.svc.now().Add(time.Minute)
		if err := runSvc.Heartbeat(f.run.ID, f.run.LeaseOwner, f.run.FencingToken, shortLease); err != nil {
			t.Fatal(err)
		}
		requeueAt := shortLease.Add(time.Nanosecond)
		if _, err := runSvc.RequeueExpired(requeueAt); err != nil {
			t.Fatal(err)
		}
		argument := readAgentRunRow(t, f.svc.db, f.run.ID)
		f.svc.now = func() time.Time { return requeueAt }
		if _, err := f.svc.Request(f.requester, argument, modelgateway.ToolCall{
			ID: "queued-request", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
		}, f.snapshot); !errors.Is(err, ErrConflict) {
			t.Errorf("queued Request err=%v, want ErrConflict", err)
		}
	})
	t.Run("租约到期", func(t *testing.T) {
		f := newPendingApprovalFixture(t)
		expiredAt := f.svc.now().Add(-time.Nanosecond)
		if err := f.svc.db.Model(&store.AgentRun{}).Where("id = ?", f.run.ID).
			Update("lease_expires_at", &expiredAt).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Request(f.requester, *f.run, modelgateway.ToolCall{
			ID: "expired-request", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
		}, f.snapshot); !errors.Is(err, ErrConflict) {
			t.Errorf("过期租约 Request err=%v, want ErrConflict", err)
		}
	})
}

func TestPendingActionReviseRejectsNonRunningRun(t *testing.T) {
	for _, status := range []string{"queued", "waiting_approval"} {
		t.Run(status, func(t *testing.T) {
			f, old, claimed, _ := newPendingRevisionFixture(t)
			updates := map[string]any{"status": status}
			if status == "queued" {
				updates["lease_owner"] = ""
				updates["lease_expires_at"] = nil
			}
			if err := f.svc.db.Model(&store.AgentRun{}).Where("id = ?", claimed.ID).Updates(updates).Error; err != nil {
				t.Fatal(err)
			}
			argument := readAgentRunRow(t, f.svc.db, claimed.ID)
			beforeSeq := readLastSeq(t, f.svc.db, claimed.SessionID)
			if _, err := f.svc.Revise(f.requester, old.ID, argument, modelgateway.ToolCall{
				ID: "non-running-revision", Name: "create_case", Arguments: json.RawMessage(`{"title":"修订"}`),
			}); !errors.Is(err, ErrConflict) {
				t.Errorf("%s Revise err=%v, want ErrConflict", status, err)
			}
			if readLastSeq(t, f.svc.db, claimed.SessionID) != beforeSeq {
				t.Errorf("%s Revise 写入了事件", status)
			}
		})
	}
}

func TestPendingActionCreateCaseRequiresExecutedApprovedPlan(t *testing.T) {
	f := newPendingApprovalFixture(t)
	beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
	_, err := f.svc.Request(f.requester, *f.run, modelgateway.ToolCall{
		ID: "unplanned-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"无计划"}`),
	}, f.snapshot)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("无计划 create_case err=%v, want ErrConflict", err)
	}
	var actionCount int64
	if err := f.svc.db.Model(&store.PendingAction{}).Count(&actionCount).Error; err != nil {
		t.Fatal(err)
	}
	if actionCount != 0 || readLastSeq(t, f.svc.db, f.run.SessionID) != beforeSeq {
		t.Fatalf("计划门禁产生部分写入: actions=%d last_seq=%d", actionCount, readLastSeq(t, f.svc.db, f.run.SessionID))
	}
}

func TestApprovalDecisionIsAtomicAndStoresOnlyApproverPrincipal(t *testing.T) {
	f, action := newPendingCreateCaseAction(t)
	approverIdentity := f.newApprover(t, "atomic-approver")
	beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
	beforeApprovals := countRunEvents(t, f.svc.db, f.run.ID, "approval.approved")
	var beforeCases int64
	if err := f.svc.db.Model(&store.TestCase{}).Count(&beforeCases).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Decide(approverIdentity, action.ID, DecisionInput{
		Revision: 1, ArgsSHA256: action.ArgsSHA256, Decision: "approved",
	}); err != nil {
		t.Fatal(err)
	}
	stored := readPendingAction(t, f.svc.db, action.ID)
	if stored.Status != "approved" || stored.DecidedBy == nil || *stored.DecidedBy != approverIdentity.UserID ||
		stored.DecisionPrincipalJSON == nil || stored.DecidedAt == nil {
		t.Fatalf("审批决定未完整持久化: %+v", stored)
	}
	ref, err := PrincipalRefFromIdentity(approverIdentity)
	if err != nil {
		t.Fatal(err)
	}
	wantPrincipal, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	if *stored.DecisionPrincipalJSON != string(wantPrincipal) {
		t.Fatalf("decision_principal_json=%s, want %s", *stored.DecisionPrincipalJSON, wantPrincipal)
	}
	for _, secret := range []string{"scope", "permission", "cookie", "api_key", "cases:write"} {
		if strings.Contains(*stored.DecisionPrincipalJSON, secret) {
			t.Errorf("审批者快照泄露 %q", secret)
		}
	}
	session := readAgentSessionRow(t, f.svc.db, f.run.SessionID)
	if session.LastSeq != beforeSeq+1 || session.Status != "running" || readRunStatus(t, f.svc.db, f.run.ID) != "running" {
		t.Fatalf("审批投影不原子: before=%d session=%+v run=%s", beforeSeq, session, readRunStatus(t, f.svc.db, f.run.ID))
	}
	if got := countRunEvents(t, f.svc.db, f.run.ID, "approval.approved"); got != beforeApprovals+1 {
		t.Fatalf("approval.approved=%d, want %d", got, beforeApprovals+1)
	}
	var afterCases int64
	if err := f.svc.db.Model(&store.TestCase{}).Count(&afterCases).Error; err != nil {
		t.Fatal(err)
	}
	if afterCases != beforeCases {
		t.Fatalf("Decide 写业务用例: before=%d after=%d", beforeCases, afterCases)
	}
}

func TestApprovalDecisionRejectsRevisionAndArgumentTampering(t *testing.T) {
	f, action := newPendingCreateCaseAction(t)
	originalArgs := action.ArgsJSON
	for _, in := range []DecisionInput{
		{Revision: action.Revision + 1, ArgsSHA256: action.ArgsSHA256, Decision: "approved"},
		{Revision: action.Revision, ArgsSHA256: strings.Repeat("0", 64), Decision: "approved"},
	} {
		beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
		if err := f.svc.Decide(f.requester, action.ID, in); !errors.Is(err, ErrConflict) {
			t.Fatalf("篡改决策 input=%+v err=%v, want ErrConflict", in, err)
		}
		stored := readPendingAction(t, f.svc.db, action.ID)
		if stored.Status != "pending" || stored.ArgsJSON != originalArgs || stored.DecisionPrincipalJSON != nil ||
			readLastSeq(t, f.svc.db, f.run.SessionID) != beforeSeq {
			t.Fatalf("篡改尝试改写审批: %+v", stored)
		}
	}
	if err := f.svc.Decide(f.requester, action.ID, decisionInput(action, "approved")); err != nil {
		t.Fatal(err)
	}
	if got := readPendingAction(t, f.svc.db, action.ID).ArgsJSON; got != originalArgs {
		t.Fatalf("审批替换原参数: before=%s after=%s", originalArgs, got)
	}
}

func TestApprovalConcurrentDecisionsHaveSingleWinner(t *testing.T) {
	f, action := newPendingCreateCaseAction(t)
	approvers := []*Identity{f.newApprover(t, "approver-one"), f.newApprover(t, "approver-two")}
	beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
	beforeApprovals := countRunEvents(t, f.svc.db, f.run.ID, "approval.approved")
	start := make(chan struct{})
	errs := make(chan error, len(approvers))
	var wg sync.WaitGroup
	for _, approver := range approvers {
		wg.Add(1)
		go func(actor *Identity) {
			defer wg.Done()
			<-start
			errs <- f.svc.Decide(actor, action.ID, decisionInput(action, "approved"))
		}(approver)
	}
	close(start)
	wg.Wait()
	close(errs)
	successes := 0
	for err := range errs {
		if err == nil {
			successes++
			continue
		}
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("竞争失败 err=%v, want ErrConflict", err)
		}
	}
	if successes != 1 {
		t.Fatalf("并发审批成功数=%d, want 1", successes)
	}
	stored := readPendingAction(t, f.svc.db, action.ID)
	if stored.Status != "approved" || stored.DecidedBy == nil ||
		(*stored.DecidedBy != approvers[0].UserID && *stored.DecidedBy != approvers[1].UserID) {
		t.Fatalf("有效决定异常: %+v", stored)
	}
	if got := countRunEvents(t, f.svc.db, f.run.ID, "approval.approved"); got != beforeApprovals+1 {
		t.Fatalf("并发审批事件数=%d, want %d", got, beforeApprovals+1)
	}
	if got := readLastSeq(t, f.svc.db, f.run.SessionID); got != beforeSeq+1 {
		t.Fatalf("并发审批 last_seq=%d, want %d", got, beforeSeq+1)
	}
	assertNoBusinessWrites(t, f.svc.db)
}

func TestApprovalDecisionWaitsForAllPendingActions(t *testing.T) {
	for _, decisions := range [][]string{{"approved", "rejected"}, {"rejected", "approved"}} {
		t.Run(decisions[0]+"后"+decisions[1], func(t *testing.T) {
			f, first := newPendingCreateCaseAction(t)
			second, err := f.svc.Request(f.requester, *f.run, modelgateway.ToolCall{
				ID: "second-pending", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"second"}]}`),
			}, f.snapshot)
			if err != nil {
				t.Fatal(err)
			}
			beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
			if err := f.svc.Decide(f.requester, first.ID, decisionInput(first, decisions[0])); err != nil {
				t.Fatalf("第一个决定: %v", err)
			}
			if got := readRunStatus(t, f.svc.db, f.run.ID); got != "waiting_approval" {
				t.Errorf("仍有 pending 时 Run status=%q, want waiting_approval", got)
			}
			if got := readAgentSessionRow(t, f.svc.db, f.run.SessionID); got.Status != "waiting_approval" || got.LastSeq != beforeSeq+1 {
				t.Errorf("第一个决定的事件投影=%+v, want waiting_approval seq=%d", got, beforeSeq+1)
			}
			if got := readPendingAction(t, f.svc.db, second.ID).Status; got != "pending" {
				t.Fatalf("第二个 action 被提前关闭为 %q", got)
			}
			if err := f.svc.Decide(f.requester, second.ID, decisionInput(second, decisions[1])); err != nil {
				t.Fatalf("最后一个决定: %v", err)
			}
			if got := readRunStatus(t, f.svc.db, f.run.ID); got != "running" {
				t.Errorf("零 pending 后 Run status=%q, want running", got)
			}
			if got := readAgentSessionRow(t, f.svc.db, f.run.SessionID); got.Status != "running" || got.LastSeq != beforeSeq+2 {
				t.Errorf("最后决定的事件投影=%+v, want running seq=%d", got, beforeSeq+2)
			}
			assertNoBusinessWrites(t, f.svc.db)
		})
	}
}

func TestApprovalRejectionDoesNotWriteCase(t *testing.T) {
	f, action := newPendingCreateCaseAction(t)
	if err := f.svc.Decide(f.requester, action.ID, DecisionInput{
		Revision: action.Revision, ArgsSHA256: action.ArgsSHA256, Decision: "rejected", Reason: "不创建",
	}); err != nil {
		t.Fatal(err)
	}
	stored := readPendingAction(t, f.svc.db, action.ID)
	if stored.Status != "rejected" || stored.DecisionReason != "不创建" ||
		readRunStatus(t, f.svc.db, f.run.ID) != "running" {
		t.Fatalf("拒绝结果异常: action=%+v run=%s", stored, readRunStatus(t, f.svc.db, f.run.ID))
	}
	assertNoBusinessWrites(t, f.svc.db)
	beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
	if err := f.svc.Decide(f.requester, action.ID, decisionInput(action, "approved")); !errors.Is(err, ErrConflict) {
		t.Fatalf("重复决策 err=%v, want ErrConflict", err)
	}
	if readLastSeq(t, f.svc.db, f.run.SessionID) != beforeSeq || countRunEvents(t, f.svc.db, f.run.ID, "approval.rejected") != 1 {
		t.Fatal("重复决策追加了事件或投影")
	}
}

func TestPendingActionReviseRequiresPersistedRevisionSource(t *testing.T) {
	t.Run("新 Run 以 A 为来源却修订 B", func(t *testing.T) {
		f, source := newPendingCreateCaseAction(t)
		other, err := f.svc.Request(f.requester, *f.run, modelgateway.ToolCall{
			ID: "other-create-call", Name: "create_case", Arguments: json.RawMessage(`{"title":"另一个审批"}`),
		}, f.snapshot)
		if err != nil {
			t.Fatal(err)
		}
		runSvc := NewAgentRunService(f.svc.db, f.svc.events)
		runSvc.now = f.svc.now
		newRun, err := runSvc.Create(f.requester, CreateAgentRunInput{
			SessionID: f.run.SessionID, Input: "仅修订 A", ClientRequestID: "wrong-revision-source-0001",
			RevisionOfActionID: &source.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := runSvc.Claim(newRun.SessionID, "revision-owner", f.svc.now(), time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		claimed.InputJSON = fmt.Sprintf(`{"input":"伪造调用方来源","dry_run":false,"revision_of_action_id":%d}`, other.ID)
		beforeSeq := readLastSeq(t, f.svc.db, claimed.SessionID)
		_, err = f.svc.Revise(f.requester, other.ID, *claimed, modelgateway.ToolCall{
			ID: "wrong-source-revision", Name: "create_case", Arguments: json.RawMessage(`{"title":"错误来源"}`),
		})
		if !errors.Is(err, ErrConflict) {
			t.Errorf("Revise err=%v, want ErrConflict", err)
		}
		var count int64
		if err := f.svc.db.Model(&store.PendingAction{}).Where("run_id = ?", claimed.ID).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 || readLastSeq(t, f.svc.db, claimed.SessionID) != beforeSeq {
			t.Errorf("错误来源 Revise 产生部分写入: actions=%d", count)
		}
	})
	t.Run("持久化 InputJSON 缺失来源", func(t *testing.T) {
		f, old, claimed, _ := newPendingRevisionFixture(t)
		if err := f.svc.db.Model(&store.AgentRun{}).Where("id = ?", claimed.ID).
			Update("input_json", `{"input":"缺失来源","dry_run":false}`).Error; err != nil {
			t.Fatal(err)
		}
		beforeSeq := readLastSeq(t, f.svc.db, claimed.SessionID)
		if _, err := f.svc.Revise(f.requester, old.ID, *claimed, modelgateway.ToolCall{
			ID: "missing-source-revision", Name: "create_case", Arguments: json.RawMessage(`{"title":"缺失来源"}`),
		}); !errors.Is(err, ErrConflict) {
			t.Errorf("缺失来源 Revise err=%v, want ErrConflict", err)
		}
		if readLastSeq(t, f.svc.db, claimed.SessionID) != beforeSeq {
			t.Error("缺失来源 Revise 写入了事件")
		}
	})
}

func TestPendingActionReviseSupersedesOldApprovalAndUsesStableCallID(t *testing.T) {
	f, old := newPendingCreateCaseAction(t)
	if err := f.svc.Decide(f.requester, old.ID, decisionInput(old, "approved")); err != nil {
		t.Fatal(err)
	}
	runSvc := NewAgentRunService(f.svc.db, f.svc.events)
	runSvc.now = f.svc.now
	newRun, err := runSvc.Create(f.requester, CreateAgentRunInput{
		SessionID: f.run.SessionID, Input: "修改已审批参数", ClientRequestID: "approval-revision-request-0001",
		RevisionOfActionID: &old.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := runSvc.Claim(newRun.SessionID, "revision-owner", f.svc.now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	beforeSuperseded := countRunEvents(t, f.svc.db, old.RunID, "approval.superseded")
	revised, err := f.svc.Revise(f.requester, old.ID, *claimed, modelgateway.ToolCall{
		ID: "provider-new-call", Name: "create_case",
		Arguments: json.RawMessage(`{"project_id":"1","title":"修改后的参数"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if revised.RunID != newRun.ID || revised.Revision != old.Revision+1 || revised.ToolCallID != old.ToolCallID ||
		revised.ArgsSHA256 == old.ArgsSHA256 || revised.ArgsJSON != `{"project_id":"1","title":"修改后的参数"}` || revised.Status != "pending" {
		t.Fatalf("修订结果异常: %+v", revised)
	}
	var snapshot ApprovalSnapshot
	if err := json.Unmarshal([]byte(revised.RequestSnapshotJSON), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.ProviderToolCallID != "provider-new-call" {
		t.Fatalf("provider_tool_call_id=%q, want provider-new-call", snapshot.ProviderToolCallID)
	}
	if got := readPendingAction(t, f.svc.db, old.ID).Status; got != "superseded" {
		t.Fatalf("参数变化后旧审批 status=%q, want superseded", got)
	}
	if got := countRunEvents(t, f.svc.db, old.RunID, "approval.superseded"); got != beforeSuperseded {
		t.Fatalf("Revise 重复发布旧 superseded 事件: before=%d after=%d", beforeSuperseded, got)
	}
	if got := countRunEvents(t, f.svc.db, newRun.ID, "approval.requested"); got != 1 {
		t.Fatalf("新 approval.requested=%d, want 1", got)
	}
	if readRunStatus(t, f.svc.db, newRun.ID) != "waiting_approval" ||
		readAgentSessionRow(t, f.svc.db, newRun.SessionID).Status != "waiting_approval" {
		t.Fatal("修订未同步 waiting_approval 投影")
	}
	assertNoBusinessWrites(t, f.svc.db)
}

func TestApprovalExpiryBoundary(t *testing.T) {
	t.Run("到期前一纳秒可审批", func(t *testing.T) {
		f, action := newPendingCreateCaseAction(t)
		expiresAt := *action.ExpiresAt
		f.svc.now = func() time.Time { return expiresAt.Add(-time.Nanosecond) }
		if err := f.svc.Decide(f.requester, action.ID, decisionInput(action, "approved")); err != nil {
			t.Fatalf("expires_at 前 1ns 审批失败: %v", err)
		}
		if got := readPendingAction(t, f.svc.db, action.ID).Status; got != "approved" {
			t.Fatalf("status=%q, want approved", got)
		}
	})
	for _, offset := range []time.Duration{0, time.Nanosecond} {
		t.Run(fmt.Sprintf("到期后只能 expired offset=%s", offset), func(t *testing.T) {
			f, action := newPendingCreateCaseAction(t)
			expiresAt := *action.ExpiresAt
			f.svc.now = func() time.Time { return expiresAt.Add(offset) }
			if err := f.svc.Decide(f.requester, action.ID, decisionInput(action, "approved")); !errors.Is(err, ErrConflict) {
				t.Fatalf("到期审批 err=%v, want ErrConflict", err)
			}
			stored := readPendingAction(t, f.svc.db, action.ID)
			run := readAgentRunRow(t, f.svc.db, f.run.ID)
			if stored.Status != "expired" || run.Status != "failed" || run.ErrorCode != "approval_timeout" ||
				readAgentSessionRow(t, f.svc.db, run.SessionID).Status != "failed" {
				t.Fatalf("到期关闭异常: action=%+v run=%+v", stored, run)
			}
			beforeSeq := readLastSeq(t, f.svc.db, run.SessionID)
			if err := f.svc.Decide(f.requester, action.ID, decisionInput(action, "approved")); !errors.Is(err, ErrConflict) {
				t.Fatalf("重复到期决策 err=%v, want ErrConflict", err)
			}
			if readLastSeq(t, f.svc.db, run.SessionID) != beforeSeq || countRunEvents(t, f.svc.db, run.ID, "approval.expired") != 1 {
				t.Fatal("到期后的重复决策追加了事件")
			}
			assertNoBusinessWrites(t, f.svc.db)
		})
	}
}

func TestPendingActionExpirePendingClosesWholeRunIdempotently(t *testing.T) {
	f, pending := newPendingCreateCaseAction(t)
	approved, err := f.svc.Request(f.requester, *f.run, modelgateway.ToolCall{
		ID: "approved-unexecuted", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"new"}]}`),
	}, f.snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Decide(f.requester, approved.ID, decisionInput(approved, "approved")); err != nil {
		t.Fatal(err)
	}
	expiresAt := *pending.ExpiresAt
	if err := f.svc.ExpirePending(expiresAt); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{pending.ID, approved.ID} {
		if got := readPendingAction(t, f.svc.db, id).Status; got != "expired" {
			t.Errorf("action %d status=%q, want expired", id, got)
		}
	}
	var planCount int64
	if err := f.svc.db.Model(&store.PendingAction{}).
		Where("run_id = ? AND tool_name = ? AND status = ?", f.run.ID, "propose_plan", "executed").Count(&planCount).Error; err != nil {
		t.Fatal(err)
	}
	if planCount != 1 {
		t.Fatalf("已执行计划被关闭或丢失: count=%d", planCount)
	}
	run := readAgentRunRow(t, f.svc.db, f.run.ID)
	session := readAgentSessionRow(t, f.svc.db, run.SessionID)
	if run.Status != "failed" || run.ErrorCode != "approval_timeout" || session.Status != "failed" {
		t.Fatalf("到期 Run/Session 投影异常: run=%+v session=%+v", run, session)
	}
	if got := countRunEvents(t, f.svc.db, run.ID, "approval.expired"); got != 2 {
		t.Fatalf("approval.expired=%d, want 2", got)
	}
	if got := countRunEvents(t, f.svc.db, run.ID, "run.failed"); got != 1 {
		t.Fatalf("run.failed=%d, want 1", got)
	}
	beforeSeq := session.LastSeq
	if err := f.svc.ExpirePending(expiresAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := readLastSeq(t, f.svc.db, run.SessionID); got != beforeSeq {
		t.Fatalf("重复 ExpirePending 追加事件: before=%d after=%d", beforeSeq, got)
	}
	if err := f.svc.Decide(f.requester, pending.ID, decisionInput(pending, "approved")); !errors.Is(err, ErrConflict) {
		t.Fatalf("已 expired 动作仍可决策: %v", err)
	}
	runSvc := NewAgentRunService(f.svc.db, f.svc.events)
	if _, err := runSvc.Claim(run.SessionID, "late-dispatcher", expiresAt, time.Hour); !errors.Is(err, ErrConflict) {
		t.Fatalf("终态 Run 被 dispatcher Claim: %v", err)
	}
	if ids, err := runSvc.RequeueExpired(expiresAt.Add(24 * time.Hour)); err != nil || len(ids) != 0 {
		t.Fatalf("终态 Run 被恢复: ids=%v err=%v", ids, err)
	}
	if readLastSeq(t, f.svc.db, run.SessionID) != beforeSeq {
		t.Fatal("终态决策、调度或恢复写入了事件")
	}
	assertNoBusinessWrites(t, f.svc.db)
}

func TestApprovalDecisionUsesCurrentResolvedPermissions(t *testing.T) {
	f, action := newPendingCreateCaseAction(t)
	roleName := "approval-read-only"
	if err := EnsureJobRole(f.svc.db, roleName); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.db.Model(&store.JobRole{}).Where("name = ?", roleName).
		Update("permissions", store.PermList{"cases:read"}).Error; err != nil {
		t.Fatal(err)
	}
	user := store.User{Username: "read-only-approver", JobRole: &roleName}
	if err := f.svc.db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	sessionID := strings.Repeat("r", 64)
	if err := f.svc.db.Create(&store.Session{ID: sessionID, UserID: user.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	actor, err := f.svc.identities.Resolve(context.Background(), PrincipalRef{UserID: user.ID, Source: SourceWeb, SessionID: sessionID})
	if err != nil {
		t.Fatal(err)
	}
	actor.IsAdmin = true
	actor.JobRolePermissions = []string{"*"}
	beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
	if err := f.svc.Decide(actor, action.ID, decisionInput(action, "approved")); !errors.Is(err, ErrIdentityForbidden) {
		t.Fatalf("伪造旧权限 err=%v, want ErrIdentityForbidden", err)
	}
	if got := readPendingAction(t, f.svc.db, action.ID); got.Status != "pending" || got.DecisionPrincipalJSON != nil {
		t.Fatalf("权限拒绝后动作被改写: %+v", got)
	}
	if readLastSeq(t, f.svc.db, f.run.SessionID) != beforeSeq {
		t.Fatal("权限拒绝后写入了事件")
	}
}

func TestApprovalDecisionRejectsRequeuedRunWithoutLease(t *testing.T) {
	f, action := newPendingCreateCaseAction(t)
	runSvc := NewAgentRunService(f.svc.db, f.svc.events)
	runSvc.now = f.svc.now
	shortLease := f.svc.now().Add(time.Minute)
	if err := runSvc.Heartbeat(f.run.ID, f.run.LeaseOwner, f.run.FencingToken, shortLease); err != nil {
		t.Fatal(err)
	}
	requeueAt := shortLease.Add(time.Nanosecond)
	ids, err := runSvc.RequeueExpired(requeueAt)
	if err != nil || len(ids) != 1 || ids[0] != f.run.ID {
		t.Fatalf("RequeueExpired ids=%v err=%v", ids, err)
	}
	requeued := readAgentRunRow(t, f.svc.db, f.run.ID)
	if requeued.Status != "queued" || requeued.LeaseOwner != "" || requeued.LeaseExpiresAt != nil {
		t.Fatalf("Requeue 前置状态异常: %+v", requeued)
	}
	beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
	f.svc.now = func() time.Time { return requeueAt }
	decisionErr := f.svc.Decide(f.requester, action.ID, decisionInput(action, "approved"))
	after := readAgentRunRow(t, f.svc.db, f.run.ID)
	if !errors.Is(decisionErr, ErrConflict) {
		t.Errorf("Requeue 后 Decide err=%v, want ErrConflict", decisionErr)
	}
	if after.Status != "queued" || after.LeaseOwner != "" || after.LeaseExpiresAt != nil {
		t.Errorf("Decide 产生无租约 running 或改写 queued Run: %+v", after)
	}
	if got := readPendingAction(t, f.svc.db, action.ID).Status; got != "pending" {
		t.Errorf("Requeue 后 action status=%q, want pending", got)
	}
	if got := readLastSeq(t, f.svc.db, f.run.SessionID); got != beforeSeq {
		t.Errorf("Requeue 后 Decide 追加事件: before=%d after=%d", beforeSeq, got)
	}
}

func TestApprovalDecisionRejectsCancelledAndTerminalRuns(t *testing.T) {
	for _, status := range []string{"cancelling", "failed"} {
		t.Run(status, func(t *testing.T) {
			f, action := newPendingCreateCaseAction(t)
			updates := map[string]any{"status": status, "cancel_requested": status == "cancelling"}
			if err := f.svc.db.Model(&store.AgentRun{}).Where("id = ?", f.run.ID).Updates(updates).Error; err != nil {
				t.Fatal(err)
			}
			beforeSeq := readLastSeq(t, f.svc.db, f.run.SessionID)
			if err := f.svc.Decide(f.requester, action.ID, decisionInput(action, "approved")); !errors.Is(err, ErrConflict) {
				t.Fatalf("%s Run 决策 err=%v, want ErrConflict", status, err)
			}
			if got := readPendingAction(t, f.svc.db, action.ID).Status; got != "pending" {
				t.Fatalf("终态 Run 的 action 被恢复或关闭为 %q", got)
			}
			if readLastSeq(t, f.svc.db, f.run.SessionID) != beforeSeq {
				t.Fatal("终态 Run 决策写入了事件")
			}
		})
	}
}
