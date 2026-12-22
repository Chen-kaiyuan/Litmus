package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func agentRunActor() *Identity {
	actor := agentAdminIdentity()
	actor.SessionID = "agent-run-web-session"
	return actor
}

func newAgentRunFixture(t *testing.T) (*AgentRunService, *store.AgentSession) {
	t.Helper()
	sessionSvc, _, agent := newAgentSessionFixture(t)
	view := createAgentSessionForTest(t, sessionSvc, agent.ID, nil, "run-session-request-0001")
	session := readAgentSessionRow(t, sessionSvc.db, view.ID)
	return NewAgentRunService(sessionSvc.db), &session
}

func createQueuedRunForSession(t *testing.T, svc *AgentRunService, sessionID int64, requestID, input string) *store.AgentRun {
	t.Helper()
	run, err := svc.Create(agentRunActor(), CreateAgentRunInput{
		SessionID: sessionID, Input: input, ClientRequestID: requestID,
	})
	if err != nil {
		t.Fatalf("创建 Agent Run: %v", err)
	}
	return run
}

func newQueuedRun(t *testing.T) (*AgentRunService, *store.AgentRun) {
	t.Helper()
	svc, session := newAgentRunFixture(t)
	return svc, createQueuedRunForSession(t, svc, session.ID, "run-request-0001", "请生成测试用例")
}

func readAgentRunRow(t *testing.T, db *gorm.DB, id int64) store.AgentRun {
	t.Helper()
	var row store.AgentRun
	if err := db.First(&row, id).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func readRunStatus(t *testing.T, db *gorm.DB, id int64) string {
	t.Helper()
	return readAgentRunRow(t, db, id).Status
}

func agentRunEvents(t *testing.T, db *gorm.DB, sessionID int64) []store.AgentEvent {
	t.Helper()
	var events []store.AgentEvent
	if err := db.Where("session_id = ?", sessionID).Order("seq ASC").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	return events
}

func countRunEvents(t *testing.T, db *gorm.DB, runID int64, eventType string) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", runID, eventType).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func finishRunForTest(t *testing.T, db *gorm.DB, run *store.AgentRun, status string) {
	t.Helper()
	now := time.Now()
	res := db.Model(&store.AgentRun{}).Where("id = ? AND fencing_token = ?", run.ID, run.FencingToken).
		Updates(map[string]any{"status": status, "completed_at": &now})
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("设置 Run 终态 rows=%d err=%v", res.RowsAffected, res.Error)
	}
}

func seedRunActions(t *testing.T, db *gorm.DB, runID int64) []store.PendingAction {
	t.Helper()
	now := time.Now()
	statuses := []string{"pending", "approved", "executed", "rejected", "expired", "superseded"}
	actions := make([]store.PendingAction, 0, len(statuses))
	for i, status := range statuses {
		action := store.PendingAction{
			ID: store.NewID(), RunID: runID, ToolCallID: fmt.Sprintf("call-%d", i), Revision: 1,
			ToolName: "create_case", ArgsJSON: "{}", ArgsSHA256: fmt.Sprintf("sha-%d", i),
			Status: status, RequestSnapshotJSON: "{}", CreatedAt: now,
		}
		if status == "executed" {
			action.CompletedAt = &now
		}
		if err := db.Create(&action).Error; err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action)
	}
	return actions
}

func assertOnlyPendingAndApprovedSuperseded(t *testing.T, db *gorm.DB, actions []store.PendingAction) {
	t.Helper()
	for _, original := range actions {
		var current store.PendingAction
		if err := db.First(&current, original.ID).Error; err != nil {
			t.Fatal(err)
		}
		want := original.Status
		if original.Status == "pending" || original.Status == "approved" {
			want = "superseded"
		}
		if current.Status != want {
			t.Errorf("action %d status=%q, want %q", original.ID, current.Status, want)
		}
		if original.Status == "executed" && (current.CompletedAt == nil || !current.CompletedAt.Equal(*original.CompletedAt)) {
			t.Errorf("executed action %d 被改写: %+v", original.ID, current)
		}
	}
}

func assertApprovalSupersededEvents(t *testing.T, db *gorm.DB, runID int64, actions []store.PendingAction) {
	t.Helper()
	events := agentRunEvents(t, db, readAgentRunRow(t, db, runID).SessionID)
	got := map[int64]int{}
	for _, event := range events {
		if event.RunID == nil || *event.RunID != runID || event.Type != "approval.superseded" {
			continue
		}
		var payload struct {
			ActionID int64 `json:"action_id"`
		}
		if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
			t.Fatal(err)
		}
		got[payload.ActionID]++
	}
	for _, action := range actions[:2] {
		if got[action.ID] != 1 {
			t.Errorf("action %d 的 approval.superseded 次数=%d, want 1", action.ID, got[action.ID])
		}
		delete(got, action.ID)
	}
	if len(got) != 0 {
		t.Errorf("不应关闭的 action 出现 superseded 事件: %+v", got)
	}
}

func assertNoBusinessWrites(t *testing.T, db *gorm.DB) {
	t.Helper()
	var count int64
	if err := db.Model(&store.TestCase{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("取消或追问产生了业务写入: test_cases=%d", count)
	}
}

func TestAgentRunCreatePersistsPinnedSnapshotsAndSafePrincipal(t *testing.T) {
	svc, session := newAgentRunFixture(t)
	version := readAgentVersion(t, svc.db, session.AgentID, 1)
	if err := svc.db.Model(&store.AIModel{}).Where("id = ?", version.ModelID).Updates(map[string]any{
		"enabled": false, "model_id": "mutable-new-model", "base_url": "https://new-model.example.com",
	}).Error; err != nil {
		t.Fatal(err)
	}
	actor := &Identity{
		UserID: 1, IsAdmin: true, Source: SourceAPI, PATID: 987654,
		Scopes: []string{"cases:write"}, JobRolePermissions: []string{"cases:write"},
	}
	run, err := svc.Create(actor, CreateAgentRunInput{
		SessionID: session.ID, Input: "钉版输入", DryRun: true, ClientRequestID: "snapshot-request-0001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Attempt != 1 || run.Status != "queued" || !run.DryRun || run.FencingToken != 1 || run.CredentialSHA256 != "" {
		t.Fatalf("新 Run 初始字段异常: %+v", run)
	}
	if run.ModelRuntimeSnapshot != version.ModelSnapshot || strings.Contains(run.ModelRuntimeSnapshot, "mutable-new-model") {
		t.Fatalf("Run 未复制 Session 钉版模型快照: %s", run.ModelRuntimeSnapshot)
	}
	var principal map[string]any
	if err := json.Unmarshal([]byte(run.PrincipalJSON), &principal); err != nil {
		t.Fatal(err)
	}
	if len(principal) != 3 || principal["user_id"] != float64(1) || principal["source"] != SourceAPI || principal["pat_id"] != float64(987654) {
		t.Fatalf("principal_json 异常: %s", run.PrincipalJSON)
	}
	for _, forbidden := range []string{"scope", "permission", "cookie", "token", "api_key", "cases:write"} {
		if strings.Contains(run.PrincipalJSON, forbidden) {
			t.Errorf("principal_json 泄露 %q: %s", forbidden, run.PrincipalJSON)
		}
	}
	storedSession := readAgentSessionRow(t, svc.db, session.ID)
	if storedSession.LatestRunID == nil || *storedSession.LatestRunID != run.ID || storedSession.Status != "queued" {
		t.Fatalf("Session Run 投影异常: %+v", storedSession)
	}
	events := agentRunEvents(t, svc.db, session.ID)
	if len(events) != 2 || events[0].Type != "run.created" || events[1].Type != "message.user" {
		t.Fatalf("新 Run 事件异常: %+v", events)
	}
}

func TestAgentRunCreateExposesActiveRunInSessionGetAndList(t *testing.T) {
	svc, session := newAgentRunFixture(t)
	run := createQueuedRunForSession(t, svc, session.ID, "run-projection-0001", "验证 Session 公开投影")
	sessionSvc := NewAgentSessionService(svc.db)
	actor := agentRunActor()

	assertProjection := func(view AgentSessionView, active bool) {
		t.Helper()
		if view.LastRunID == nil || *view.LastRunID != run.ID {
			t.Fatalf("Session status=%q last_run_id=%v, want %d", view.Status, view.LastRunID, run.ID)
		}
		if active {
			if view.ActiveRunID == nil || *view.ActiveRunID != run.ID {
				t.Fatalf("Session status=%q active_run_id=%v, want %d", view.Status, view.ActiveRunID, run.ID)
			}
		} else if view.ActiveRunID != nil {
			t.Fatalf("Session status=%q active_run_id=%d, want nil", view.Status, *view.ActiveRunID)
		}
	}
	get, err := sessionSvc.Get(actor, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertProjection(*get, true)

	listed, err := sessionSvc.List(actor, session.ProjectID, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, view := range listed {
		if view.Source == "agent" && view.ID == session.ID {
			assertProjection(view, true)
			found = true
		}
	}
	if !found {
		t.Fatalf("List 未返回 Session %d", session.ID)
	}

	for _, status := range []string{"running", "waiting_approval", "cancelling", "idle", "completed", "failed", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			if err := svc.db.Model(&store.AgentSession{}).Where("id = ?", session.ID).Update("status", status).Error; err != nil {
				t.Fatal(err)
			}
			view, err := sessionSvc.Get(actor, session.ID)
			if err != nil {
				t.Fatal(err)
			}
			assertProjection(*view, status == "running" || status == "waiting_approval" || status == "cancelling")
		})
	}
}

func TestAgentRunTerminalLatestRunClearsActiveRunProjection(t *testing.T) {
	svc, run := newQueuedRun(t)
	events := NewAgentEventService(svc.db)
	var committed *store.AgentEvent
	err := svc.db.Transaction(func(tx *gorm.DB) error {
		var err error
		committed, err = events.Append(tx, AppendEventInput{
			SessionID: run.SessionID, RunID: &run.ID, Type: "run.succeeded", RunStatus: "succeeded",
			Payload: map[string]any{},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	events.PublishCommitted(committed)
	if got := readRunStatus(t, svc.db, run.ID); got != "succeeded" {
		t.Fatalf("latest Run status=%q, want succeeded", got)
	}
	if got := readAgentSessionRow(t, svc.db, run.SessionID).Status; got != "queued" {
		t.Fatalf("Session 显式投影应保持 queued, got %q", got)
	}

	sessionSvc := NewAgentSessionService(svc.db)
	actor := agentRunActor()
	get, err := sessionSvc.Get(actor, run.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := sessionSvc.List(actor, readAgentSessionRow(t, svc.db, run.SessionID).ProjectID, false)
	if err != nil {
		t.Fatal(err)
	}
	var fromList *AgentSessionView
	for i := range listed {
		if listed[i].Source == "agent" && listed[i].ID == run.SessionID {
			fromList = &listed[i]
			break
		}
	}
	if fromList == nil {
		t.Fatalf("List 未返回 Session %d", run.SessionID)
	}
	for _, item := range []struct {
		name string
		view *AgentSessionView
	}{{"Get", get}, {"List", fromList}} {
		if item.view.LastRunID == nil || *item.view.LastRunID != run.ID {
			t.Errorf("%s last_run_id=%v, want %d", item.name, item.view.LastRunID, run.ID)
		}
		if item.view.ActiveRunID != nil {
			t.Errorf("%s 在 latest Run 已终态时 active_run_id=%d, want nil", item.name, *item.view.ActiveRunID)
		}
	}
}

func TestAgentRunAttemptAndClientRequestID(t *testing.T) {
	svc, run := newQueuedRun(t)
	input := CreateAgentRunInput{SessionID: run.SessionID, Input: "请生成测试用例", ClientRequestID: "run-request-0001"}
	retry, err := svc.Create(agentRunActor(), input)
	if err != nil || retry.ID != run.ID {
		t.Fatalf("幂等重试未返回原 Run: retry=%+v err=%v", retry, err)
	}
	if got := len(agentRunEvents(t, svc.db, run.SessionID)); got != 2 {
		t.Fatalf("幂等重试追加了事件: %d", got)
	}
	conflict := input
	conflict.Input = "不同输入"
	if _, err := svc.Create(agentRunActor(), conflict); !errors.Is(err, ErrConflict) {
		t.Fatalf("同键不同输入 err=%v, want ErrConflict", err)
	}
	finishRunForTest(t, svc.db, run, "succeeded")
	second := createQueuedRunForSession(t, svc, run.SessionID, "run-request-0002", "第二次执行")
	if second.Attempt != 2 {
		t.Fatalf("attempt=%d, want 2", second.Attempt)
	}
	third := CreateAgentRunInput{SessionID: run.SessionID, Input: "并发活跃 Run", ClientRequestID: "run-request-0003"}
	if _, err := svc.Create(agentRunActor(), third); !errors.Is(err, ErrConflict) {
		t.Fatalf("活跃 Run 存在时再次创建 err=%v, want ErrConflict", err)
	}
}

func TestAgentRunRejectsIllegalStateTransitions(t *testing.T) {
	svc, run := newQueuedRun(t)
	now := time.Now()
	claimed, err := svc.Claim(run.SessionID, "owner-a", now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Claim(run.SessionID, "owner-b", now, time.Minute); !errors.Is(err, ErrConflict) {
		t.Fatalf("running -> running 抢占 err=%v, want ErrConflict", err)
	}
	if err := svc.Heartbeat(run.ID, "owner-a", claimed.FencingToken-1, now.Add(2*time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("错误 fencing heartbeat err=%v, want ErrConflict", err)
	}
	if err := svc.Cancel(agentRunActor(), run.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Cancel(agentRunActor(), run.SessionID); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancelling -> cancelling err=%v, want ErrConflict", err)
	}
	if err := svc.Heartbeat(run.ID, "owner-a", claimed.FencingToken, now.Add(3*time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancelling heartbeat err=%v, want ErrConflict", err)
	}
}

func TestAgentRunClaimWithCredentialPersistsSHAAndSingleStartedEvent(t *testing.T) {
	svc, run := newQueuedRun(t)
	now := time.Now()
	claimed, err := svc.ClaimWithCredential(run.SessionID, "owner-a", now, time.Minute, "current-credential-sha256")
	if err != nil {
		t.Fatal(err)
	}
	if claimed.CredentialSHA256 != "current-credential-sha256" {
		t.Fatalf("Claim 返回值缺少 credential SHA: %+v", claimed)
	}
	stored := readAgentRunRow(t, svc.db, run.ID)
	if stored.Status != "running" || stored.CredentialSHA256 != "current-credential-sha256" {
		t.Fatalf("ClaimWithCredential 持久化异常: %+v", stored)
	}
	events := agentRunEvents(t, svc.db, run.SessionID)
	var started []store.AgentEvent
	for _, event := range events {
		if event.Type == "run.started" {
			started = append(started, event)
		}
		if strings.Contains(event.PayloadJSON, stored.CredentialSHA256) {
			t.Fatalf("事件泄露 credential SHA: %s %s", event.Type, event.PayloadJSON)
		}
	}
	if len(started) != 1 {
		t.Fatalf("run.started=%d, want 1", len(started))
	}
}

func TestAgentRunConcurrentClaimHasSingleWinner(t *testing.T) {
	svc, run := newQueuedRun(t)
	const contenders = 8
	start := make(chan struct{})
	errs := make(chan error, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			claimed, err := svc.Claim(run.SessionID, fmt.Sprintf("owner-%d", i), time.Now(), time.Minute)
			if err == nil && claimed == nil {
				err = errors.New("成功 Claim 返回空 Run")
			}
			errs <- err
		}(i)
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
			t.Fatalf("并发 Claim 出现非冲突错误: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("并发 Claim 成功数=%d, want 1", successes)
	}
}

func TestAgentRunLeaseRecoveryAndUnexpiredProtection(t *testing.T) {
	svc, run := newQueuedRun(t)
	now := time.Now()
	claimed, err := svc.Claim(run.SessionID, "owner-a", now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := svc.RequeueExpired(now.Add(30 * time.Second)); err != nil || len(ids) != 0 {
		t.Fatalf("未过期租约被恢复: ids=%v err=%v", ids, err)
	}
	if _, err := svc.Claim(run.SessionID, "owner-b", now.Add(30*time.Second), time.Minute); !errors.Is(err, ErrConflict) {
		t.Fatalf("未过期租约可被抢占: %v", err)
	}
	ids, err := svc.RequeueExpired(now.Add(2 * time.Minute))
	if err != nil || len(ids) != 1 || ids[0] != run.ID {
		t.Fatalf("过期恢复 ids=%v err=%v", ids, err)
	}
	requeued := readAgentRunRow(t, svc.db, run.ID)
	if requeued.Status != "queued" || requeued.LeaseOwner != "" || requeued.LeaseExpiresAt != nil || requeued.FencingToken <= claimed.FencingToken {
		t.Fatalf("过期恢复字段异常: %+v", requeued)
	}
	if got := countRunEvents(t, svc.db, run.ID, "run.requeued"); got != 1 {
		t.Fatalf("run.requeued 事件数=%d, want 1", got)
	}
	if err := svc.Heartbeat(run.ID, "owner-a", claimed.FencingToken, now.Add(3*time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧 fencing heartbeat err=%v, want ErrConflict", err)
	}
}

func TestAgentRunRequeueForRecoveryRequeuesOnlyRunning(t *testing.T) {
	t.Run("running 未到期也恢复", func(t *testing.T) {
		svc, run := newQueuedRun(t)
		now := time.Now()
		claimed, err := svc.Claim(run.SessionID, "old-owner", now, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := svc.RequeueForRecovery("new-owner", now.Add(time.Second), 30*time.Second)
		if err != nil || len(ids) != 1 || ids[0] != run.ID {
			t.Fatalf("startup recovery ids=%v err=%v", ids, err)
		}
		stored := readAgentRunRow(t, svc.db, run.ID)
		if stored.Status != "queued" || stored.FencingToken != claimed.FencingToken+1 || stored.LeaseOwner != "" || stored.LeaseExpiresAt != nil {
			t.Fatalf("running 恢复字段异常: %+v", stored)
		}
		if got := countRunEvents(t, svc.db, run.ID, "run.requeued"); got != 1 {
			t.Fatalf("run.requeued=%d, want 1", got)
		}
	})
	for _, status := range []string{"waiting_approval", "cancelling", "succeeded"} {
		t.Run(status+" 不重跑", func(t *testing.T) {
			svc, run := newQueuedRun(t)
			now := time.Now()
			claimed, err := svc.Claim(run.SessionID, "old-owner", now, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if status == "cancelling" {
				if err := svc.Cancel(agentRunActor(), run.SessionID); err != nil {
					t.Fatal(err)
				}
			} else {
				updates := map[string]any{"status": status}
				if status == "succeeded" {
					updates["completed_at"] = now
				}
				if err := svc.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Updates(updates).Error; err != nil {
					t.Fatal(err)
				}
			}
			ids, err := svc.RequeueForRecovery("new-owner", now.Add(time.Second), 30*time.Second)
			if err != nil || len(ids) != 0 {
				t.Fatalf("%s startup recovery ids=%v err=%v", status, ids, err)
			}
			stored := readAgentRunRow(t, svc.db, run.ID)
			if stored.Status != status || stored.FencingToken != claimed.FencingToken {
				t.Fatalf("%s 被改写: %+v", status, stored)
			}
			if got := countRunEvents(t, svc.db, run.ID, "run.requeued"); got != 0 {
				t.Fatalf("%s run.requeued=%d, want 0", status, got)
			}
		})
	}
}

func TestAgentRunRequeueForRecoveryAdoptsWaitingApprovalLease(t *testing.T) {
	svc, run := newQueuedRun(t)
	now := time.Now()
	claimed, err := svc.Claim(run.SessionID, "old-owner", now, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Update("status", "waiting_approval").Error; err != nil {
		t.Fatal(err)
	}
	earliest := now.Add(10 * time.Minute)
	for i, expiresAt := range []time.Time{now.Add(15 * time.Minute), earliest} {
		action := store.PendingAction{
			RunID: run.ID, ToolCallID: fmt.Sprintf("waiting-%d", i), Revision: 1, ToolName: "propose_plan",
			ArgsJSON: `{"steps":[]}`, ArgsSHA256: fmt.Sprintf("waiting-sha-%d", i), Status: "pending",
			RequestSnapshotJSON: "{}", CreatedAt: now, ExpiresAt: &expiresAt,
		}
		if err := svc.db.Create(&action).Error; err != nil {
			t.Fatal(err)
		}
	}
	recoveryTime := now.Add(time.Second)
	ids, err := svc.RequeueForRecovery("new-owner", recoveryTime, 30*time.Second)
	if err != nil || len(ids) != 0 {
		t.Fatalf("waiting 被 requeue: ids=%v err=%v", ids, err)
	}
	stored := readAgentRunRow(t, svc.db, run.ID)
	if stored.Status != "waiting_approval" || stored.FencingToken != claimed.FencingToken || stored.LeaseOwner != "new-owner" ||
		stored.LeaseExpiresAt == nil || !stored.LeaseExpiresAt.Equal(earliest) || stored.HeartbeatAt == nil || !stored.HeartbeatAt.Equal(recoveryTime) {
		t.Fatalf("waiting 恢复租约异常: %+v, earliest=%v", stored, earliest)
	}
	if got := countRunEvents(t, svc.db, run.ID, "run.requeued"); got != 0 {
		t.Fatalf("waiting run.requeued=%d, want 0", got)
	}
}

func TestAgentRunHeartbeatRejectsExpiredLease(t *testing.T) {
	svc, run := newQueuedRun(t)
	now := time.Now()
	claimed, err := svc.Claim(run.SessionID, "owner-a", now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	before := readAgentRunRow(t, svc.db, run.ID)
	if before.LeaseExpiresAt == nil {
		t.Fatal("Claim 未持久化租约过期时间")
	}
	originalExpiry := *before.LeaseExpiresAt
	svc.now = func() time.Time { return now.Add(2 * time.Minute) }

	err = svc.Heartbeat(run.ID, "owner-a", claimed.FencingToken, now.Add(3*time.Minute))
	if !errors.Is(err, ErrConflict) {
		t.Errorf("过期租约 Heartbeat err=%v, want ErrConflict", err)
	}
	after := readAgentRunRow(t, svc.db, run.ID)
	if after.LeaseExpiresAt == nil || !after.LeaseExpiresAt.Equal(originalExpiry) {
		t.Errorf("过期 Heartbeat 延长了租约: before=%v after=%v", originalExpiry, after.LeaseExpiresAt)
	}
	ids, err := svc.RequeueExpired(now.Add(2 * time.Minute))
	if err != nil || len(ids) != 1 || ids[0] != run.ID {
		t.Fatalf("过期 Heartbeat 后恢复 ids=%v err=%v", ids, err)
	}
	requeued := readAgentRunRow(t, svc.db, run.ID)
	if requeued.FencingToken != claimed.FencingToken+1 {
		t.Fatalf("恢复后 fencing=%d, want %d", requeued.FencingToken, claimed.FencingToken+1)
	}
}

func TestStaleRunWriterCannotChangeProjection(t *testing.T) {
	svc, run := newQueuedRun(t)
	now := time.Now()
	claimed, err := svc.Claim(run.SessionID, "owner-a", now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RequeueExpired(now.Add(2 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	current, err := svc.Claim(run.SessionID, "owner-b", now.Add(3*time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if current.FencingToken <= claimed.FencingToken {
		t.Fatal("恢复未提升 fencing token")
	}
	res := svc.db.Model(&store.AgentRun{}).
		Where("id = ? AND fencing_token = ?", run.ID, claimed.FencingToken).
		Update("status", "succeeded")
	if res.Error != nil || res.RowsAffected != 0 {
		t.Fatalf("旧 writer rows=%d err=%v", res.RowsAffected, res.Error)
	}
	if got := readRunStatus(t, svc.db, run.ID); got != "running" {
		t.Fatalf("旧 writer 改变状态为 %s", got)
	}
}

func TestAgentRunCancelSurvivesRestart(t *testing.T) {
	svc, run := newQueuedRun(t)
	now := time.Now()
	if _, err := svc.Claim(run.SessionID, "owner-a", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := svc.Cancel(agentRunActor(), run.SessionID); err != nil {
		t.Fatal(err)
	}
	restarted := NewAgentRunService(svc.db)
	ids, err := restarted.RequeueExpired(now.Add(24 * time.Hour))
	if err != nil || len(ids) != 0 {
		t.Fatalf("重启后取消中的 Run 被重排队: ids=%v err=%v", ids, err)
	}
	stored := readAgentRunRow(t, restarted.db, run.ID)
	if stored.Status != "cancelling" || !stored.CancelRequested {
		t.Fatalf("重启后取消意图丢失: %+v", stored)
	}
	if got := readAgentSessionRow(t, restarted.db, run.SessionID).Status; got != "cancelling" {
		t.Fatalf("Session cancelling 投影=%q", got)
	}
	if got := countRunEvents(t, restarted.db, run.ID, "run.cancel_requested"); got != 1 {
		t.Fatalf("run.cancel_requested 事件数=%d, want 1", got)
	}
}

func TestAgentRunCancelClosesApprovedButUnexecuted(t *testing.T) {
	svc, run := newQueuedRun(t)
	actions := seedRunActions(t, svc.db, run.ID)
	if err := svc.Cancel(agentRunActor(), run.SessionID); err != nil {
		t.Fatal(err)
	}
	assertOnlyPendingAndApprovedSuperseded(t, svc.db, actions)
	assertApprovalSupersededEvents(t, svc.db, run.ID, actions)
	assertNoBusinessWrites(t, svc.db)
	stored := readAgentRunRow(t, svc.db, run.ID)
	if stored.Status != "cancelling" || !stored.CancelRequested {
		t.Fatalf("取消状态异常: %+v", stored)
	}
}

func TestAgentRunRevisionClosesApprovedButUnexecuted(t *testing.T) {
	svc, oldRun := newQueuedRun(t)
	actions := seedRunActions(t, svc.db, oldRun.ID)
	newRun, err := svc.Create(agentRunActor(), CreateAgentRunInput{
		SessionID: oldRun.SessionID, Input: "基于审批继续追问", ClientRequestID: "revision-request-0001",
		RevisionOfActionID: &actions[1].ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if newRun.Attempt != oldRun.Attempt+1 || newRun.Status != "queued" {
		t.Fatalf("追问 Run 异常: %+v", newRun)
	}
	if got := readRunStatus(t, svc.db, oldRun.ID); got != "superseded" {
		t.Fatalf("旧 Run status=%q, want superseded", got)
	}
	assertOnlyPendingAndApprovedSuperseded(t, svc.db, actions)
	assertApprovalSupersededEvents(t, svc.db, oldRun.ID, actions)
	assertNoBusinessWrites(t, svc.db)
	var input struct {
		RevisionOfActionID *int64 `json:"revision_of_action_id"`
	}
	if err := json.Unmarshal([]byte(newRun.InputJSON), &input); err != nil {
		t.Fatal(err)
	}
	if input.RevisionOfActionID == nil || *input.RevisionOfActionID != actions[1].ID {
		t.Fatalf("input_json 未保存来源 action: %s", newRun.InputJSON)
	}
	if got := countRunEvents(t, svc.db, oldRun.ID, "run.superseded"); got != 1 {
		t.Fatalf("run.superseded 事件数=%d, want 1", got)
	}
	if got := countRunEvents(t, svc.db, newRun.ID, "run.created"); got != 1 {
		t.Fatalf("新 run.created 事件数=%d, want 1", got)
	}
	storedSession := readAgentSessionRow(t, svc.db, oldRun.SessionID)
	if storedSession.LatestRunID == nil || *storedSession.LatestRunID != newRun.ID || storedSession.Status != "queued" {
		t.Fatalf("追问后的 Session 投影异常: %+v", storedSession)
	}
	beforeEvents := len(agentRunEvents(t, svc.db, oldRun.SessionID))
	retry, err := svc.Create(agentRunActor(), CreateAgentRunInput{
		SessionID: oldRun.SessionID, Input: "基于审批继续追问", ClientRequestID: "revision-request-0001",
		RevisionOfActionID: &actions[1].ID,
	})
	if err != nil || retry.ID != newRun.ID || len(agentRunEvents(t, svc.db, oldRun.SessionID)) != beforeEvents {
		t.Fatalf("追问幂等重试异常: retry=%+v err=%v", retry, err)
	}
}

func TestAgentRunRevisionRejectsCrossSessionAction(t *testing.T) {
	svc, first := newQueuedRun(t)
	secondSession := createAgentSessionForTest(t, NewAgentSessionService(svc.db), readAgentSessionRow(t, svc.db, first.SessionID).AgentID, nil, "run-session-request-0002")
	second := createQueuedRunForSession(t, svc, secondSession.ID, "run-request-other-0001", "另一个 Session")
	actions := seedRunActions(t, svc.db, second.ID)
	beforeFirst := readAgentRunRow(t, svc.db, first.ID)
	beforeEvents := len(agentRunEvents(t, svc.db, first.SessionID))
	_, err := svc.Create(agentRunActor(), CreateAgentRunInput{
		SessionID: first.SessionID, Input: "非法跨 Session 追问", ClientRequestID: "revision-cross-session-0001",
		RevisionOfActionID: &actions[0].ID,
	})
	if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("跨 Session 来源 err=%v, want NotFound/InvalidArgument", err)
	}
	afterFirst := readAgentRunRow(t, svc.db, first.ID)
	if afterFirst.Status != beforeFirst.Status || len(agentRunEvents(t, svc.db, first.SessionID)) != beforeEvents {
		t.Fatalf("非法追问改写了当前 Session: before=%+v after=%+v", beforeFirst, afterFirst)
	}
	if got := readRunStatus(t, svc.db, second.ID); got != "queued" {
		t.Fatalf("非法追问改写了来源 Run: %s", got)
	}
}

func TestTerminalAgentRunCannotCloseActions(t *testing.T) {
	svc, run := newQueuedRun(t)
	actions := seedRunActions(t, svc.db, run.ID)
	finishRunForTest(t, svc.db, run, "failed")
	beforeEvents := len(agentRunEvents(t, svc.db, run.SessionID))
	if err := svc.Cancel(agentRunActor(), run.SessionID); !errors.Is(err, ErrConflict) {
		t.Fatalf("终态 Run Cancel err=%v, want ErrConflict", err)
	}
	for _, original := range actions {
		var current store.PendingAction
		if err := svc.db.First(&current, original.ID).Error; err != nil {
			t.Fatal(err)
		}
		if current.Status != original.Status {
			t.Errorf("终态 Run 的 action %d 从 %q 改为 %q", original.ID, original.Status, current.Status)
		}
	}
	if got := len(agentRunEvents(t, svc.db, run.SessionID)); got != beforeEvents {
		t.Fatalf("终态 Cancel 写入事件: before=%d after=%d", beforeEvents, got)
	}
}
