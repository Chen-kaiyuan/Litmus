package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func caseDesignerApprovedFixture(t *testing.T, toolName string) (*identityResolverFixture, *CaseDesignerService, *AgentRunService, *store.AgentRun, *store.PendingAction) {
	t.Helper()
	fixture, session, runs, run := newCaseDesignerContextFixture(t)
	actor, err := NewIdentityResolver(fixture.db).Resolve(context.Background(), fixture.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	module, err := NewModuleService(fixture.db).CreateModule(actor, session.ProjectID, "登录模块", nil)
	if err != nil {
		t.Fatal(err)
	}
	designer := NewCaseDesignerService(fixture.db, NewCaseService(fixture.db), NewPendingActionService(fixture.db), NewAgentEventService(fixture.db), NewSessionFileService(fixture.db, t.TempDir()), NewIdentityResolver(fixture.db), &caseDesignerContextStub{})
	var version store.AgentVersion
	if err := fixture.db.First(&version, session.AgentVersionID).Error; err != nil {
		t.Fatal(err)
	}
	actions := NewPendingActionService(fixture.db)
	call := modelgateway.ToolCall{ID: "call-plan", Name: toolName}
	if toolName == "propose_plan" {
		call.Arguments = []byte(`{"summary":"登录功能测试计划","items":[{"title":"正常登录"}]}`)
	} else {
		call.Arguments = []byte(`{"project_id":"` + idString(session.ProjectID) + `","module_id":"` + idString(module.ID) + `","title":"登录成功用例","priority":"P1","steps":[{"step":"输入正确凭据并登录","expected":"登录成功"}]}`)
	}
	action, err := actions.Request(actor, *run, call, ApprovalSnapshot{AgentVersionID: session.AgentVersionID, ModelSnapshot: run.ModelRuntimeSnapshot, ToolPolicies: version.ToolPolicies, RequesterPrincipal: fixture.apiRef(), ProjectID: session.ProjectID, ProviderToolCallID: call.ID})
	if err != nil {
		t.Fatalf("创建审批: %v", err)
	}
	if err := actions.Decide(actor, action.ID, DecisionInput{Decision: "approved", Revision: 1, ArgsSHA256: action.ArgsSHA256}); err != nil {
		t.Fatalf("批准审批: %v", err)
	}
	if err := fixture.db.First(action, action.ID).Error; err != nil {
		t.Fatal(err)
	}
	return fixture, designer, runs, run, action
}

func idString(id int64) string {
	return store.ID(id).String()
}

func TestCaseDesignerExecuteApprovedPlanIsAtomicAndIdempotent(t *testing.T) {
	fixture, designer, _, run, action := caseDesignerApprovedFixture(t, "propose_plan")
	result, err := designer.ExecuteApprovedPlan(context.Background(), action.ID, run.FencingToken)
	if err != nil {
		t.Fatalf("执行已批准计划: %v", err)
	}
	if result.ToolCallID != "call-plan" || result.IsError {
		t.Fatalf("计划工具结果错误: %+v", result)
	}
	for _, eventType := range []string{"plan.approved", "tool.completed"} {
		var count int64
		if err := fixture.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.ID, eventType).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("%s 事件数=%d, want 1", eventType, count)
		}
	}
	if _, err := designer.ExecuteApprovedPlan(context.Background(), action.ID, run.FencingToken); err != nil {
		t.Fatalf("幂等重试: %v", err)
	}
	var eventCount int64
	if err := fixture.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.ID, "plan.approved").Count(&eventCount).Error; err != nil {
		t.Fatal(err)
	}
	if eventCount != 1 {
		t.Fatalf("幂等重试新增事件: %d", eventCount)
	}
}

func TestCaseDesignerExecuteApprovedCreateWritesProvenanceAndArtifactOnce(t *testing.T) {
	fixture, designer, _, run, action := caseDesignerApprovedFixture(t, "propose_plan")
	if _, err := designer.ExecuteApprovedPlan(context.Background(), action.ID, run.FencingToken); err != nil {
		t.Fatal(err)
	}
	actor, err := NewIdentityResolver(fixture.db).Resolve(context.Background(), fixture.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	var session store.AgentSession
	if err := fixture.db.First(&session, run.SessionID).Error; err != nil {
		t.Fatal(err)
	}
	var module store.Module
	if err := fixture.db.Where("project_id = ?", session.ProjectID).First(&module).Error; err != nil {
		t.Fatal(err)
	}
	var version store.AgentVersion
	if err := fixture.db.First(&version, session.AgentVersionID).Error; err != nil {
		t.Fatal(err)
	}
	actions := NewPendingActionService(fixture.db)
	call := modelgateway.ToolCall{ID: "call-case", Name: "create_case", Arguments: []byte(`{"project_id":"` + idString(session.ProjectID) + `","module_id":"` + idString(module.ID) + `","title":"登录成功用例","priority":"P1","steps":[{"step":"输入正确凭据并登录","expected":"登录成功"}]}`)}
	createAction, err := actions.Request(actor, *run, call, ApprovalSnapshot{AgentVersionID: session.AgentVersionID, ModelSnapshot: run.ModelRuntimeSnapshot, ToolPolicies: version.ToolPolicies, RequesterPrincipal: fixture.apiRef(), ProjectID: session.ProjectID, ProviderToolCallID: call.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := actions.Decide(actor, createAction.ID, DecisionInput{Decision: "approved", Revision: 1, ArgsSHA256: createAction.ArgsSHA256}); err != nil {
		t.Fatal(err)
	}
	created, err := designer.ExecuteApprovedCreate(context.Background(), createAction.ID, run.FencingToken)
	if err != nil {
		t.Fatalf("执行建用例: %v", err)
	}
	if created.Source == nil || *created.Source != "case_designer" || created.AgentSessionID == nil || *created.AgentSessionID != session.ID || created.AgentRunID == nil || *created.AgentRunID != run.ID || created.OriginPendingActionID == nil || *created.OriginPendingActionID != createAction.ID {
		t.Fatalf("用例 provenance 错误: %+v", created)
	}
	again, err := designer.ExecuteApprovedCreate(context.Background(), createAction.ID, run.FencingToken)
	if err != nil || again.ID != created.ID {
		t.Fatalf("幂等重试用例=%+v err=%v", again, err)
	}
	var cases, files, versions int64
	if err := fixture.db.Model(&store.TestCase{}).Where("origin_pending_action_id = ?", createAction.ID).Count(&cases).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&store.AgentSessionFile{}).Where("run_id = ? AND file_name = ?", run.ID, "case-review.json").Count(&files).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&store.TestCaseVersion{}).Where("case_id = ?", created.ID).Count(&versions).Error; err != nil {
		t.Fatal(err)
	}
	if cases != 1 || files != 1 || versions != 1 {
		t.Fatalf("cases=%d files=%d versions=%d, want 1/1/1", cases, files, versions)
	}
	for _, eventType := range []string{"case.created", "tool.completed", "session.file_added"} {
		var count int64
		query := fixture.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.ID, eventType)
		if eventType != "session.file_added" {
			query = query.Where("json_extract(payload_json, '$.action_id') = ?", createAction.ID)
		}
		if err := query.Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("%s 事件数=%d, want 1", eventType, count)
		}
	}
}

func TestCaseDesignerExecutionRechecksRequesterAndApprover(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{name: "requester", want: ErrUnauthenticated},
		{name: "approver", want: ErrUnauthenticated},
		{name: "requester_scopes", want: ErrForbidden},
		{name: "approver_identity", want: ErrIdentityForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			revoked := tc.name
			fixture, designer, _, run, action := caseDesignerApprovedFixture(t, "propose_plan")
			now := time.Now().Add(time.Hour)
			approver := store.User{ID: 2, Username: "approver", DisplayName: "审批者", PasswordHash: "hash"}
			if err := fixture.db.Create(&approver).Error; err != nil {
				t.Fatal(err)
			}
			if err := fixture.db.Create(&store.Session{ID: "approver-session", UserID: 2, ExpiresAt: now}).Error; err != nil {
				t.Fatal(err)
			}
			if revoked == "approver_identity" {
				role := store.JobRole{Name: "read-only-approver", Permissions: store.PermList{"cases:read"}}
				if err := fixture.db.Create(&role).Error; err != nil {
					t.Fatal(err)
				}
				if err := fixture.db.Model(&store.User{}).Where("id = ?", approver.ID).Update("job_role", role.Name).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := fixture.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Updates(map[string]any{"decided_by": int64(2), "decision_principal_json": `{"source":"web","user_id":2,"session_id":"approver-session"}`}).Error; err != nil {
				t.Fatal(err)
			}
			if revoked == "requester" {
				if err := fixture.db.Model(&store.PersonalAccessToken{}).Where("id = ?", fixture.pat.ID).Update("revoked_at", time.Now()).Error; err != nil {
					t.Fatal(err)
				}
			} else if revoked == "requester_scopes" {
				if err := fixture.db.Model(&store.PersonalAccessToken{}).Where("id = ?", fixture.pat.ID).Update("scopes", `["cases:read"]`).Error; err != nil {
					t.Fatal(err)
				}
			} else if revoked == "approver" {
				if err := fixture.db.Model(&store.Session{}).Where("id = ?", "approver-session").Update("expires_at", time.Now().Add(-time.Minute)).Error; err != nil {
					t.Fatal(err)
				}
			}
			var session store.AgentSession
			if err := fixture.db.First(&session, run.SessionID).Error; err != nil {
				t.Fatal(err)
			}
			if err := fixture.db.Model(&store.Project{}).Where("id = ?", session.ProjectID).Update("case_designer_enabled", false).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := designer.ExecuteApprovedPlan(context.Background(), action.ID, run.FencingToken); !errors.Is(err, tc.want) || errors.Is(err, ErrConflict) {
				t.Fatalf("关闭开关后身份/权限撤销错误=%v, want %v", err, tc.want)
			}
			var storedAction store.PendingAction
			var storedRun store.AgentRun
			if err := fixture.db.First(&storedAction, action.ID).Error; err != nil {
				t.Fatal(err)
			}
			if err := fixture.db.First(&storedRun, run.ID).Error; err != nil {
				t.Fatal(err)
			}
			if storedAction.Status != "failed" || storedRun.Status != "failed" {
				t.Fatalf("安全关闭失败 action=%s run=%s", storedAction.Status, storedRun.Status)
			}
			var business int64
			if err := fixture.db.Model(&store.TestCase{}).Count(&business).Error; err != nil {
				t.Fatal(err)
			}
			if business != 0 {
				t.Fatalf("身份撤销后有业务写入 %d", business)
			}
		})
	}
}

func TestCaseDesignerPendingActionRejectsNonWriteTools(t *testing.T) {
	fixture, session, _, run := newCaseDesignerContextFixture(t)
	actor, err := NewIdentityResolver(fixture.db).Resolve(context.Background(), fixture.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	actions := NewPendingActionService(fixture.db)
	snapshot := ApprovalSnapshot{
		AgentVersionID: session.AgentVersionID, ModelSnapshot: run.ModelRuntimeSnapshot, ToolPolicies: `{}`,
		RequesterPrincipal: fixture.apiRef(), ProjectID: session.ProjectID,
	}
	for _, toolName := range []string{"read_prd", "search_knowledge", "list_cases"} {
		call := modelgateway.ToolCall{ID: "bad-" + toolName, Name: toolName, Arguments: []byte(`{}`)}
		if _, err := actions.Request(actor, *run, call, snapshot); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("Request(%s) err=%v, want ErrInvalidArgument", toolName, err)
		}
		if _, err := actions.Revise(actor, run.ID, *run, call); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("Revise(%s) err=%v, want ErrInvalidArgument", toolName, err)
		}
	}
}

func TestCaseDesignerTransactionRetriesAndRollsBack(t *testing.T) {
	fixture, _, _, _ := newCaseDesignerContextFixture(t)
	designer := NewCaseDesignerService(fixture.db, nil, nil, nil, nil, nil, nil)
	var project store.Project
	if err := fixture.db.First(&project).Error; err != nil {
		t.Fatal(err)
	}
	attempts := 0
	err := designer.transaction(func(tx *gorm.DB) error {
		attempts++
		if err := tx.Create(&store.Module{ID: store.NewID(), ProjectID: project.ID, CreatedBy: project.CreatedBy, Name: fmt.Sprintf("临时模块-%d", attempts), Path: fmt.Sprintf("/tmp-module-%d", attempts)}).Error; err != nil {
			return err
		}
		if attempts < 3 {
			return errors.New("ERROR: could not serialize access (SQLSTATE 40001)")
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("事务重试 attempts=%d err=%v", attempts, err)
	}
	var modules int64
	if err := fixture.db.Model(&store.Module{}).Where("name LIKE ?", "临时模块-%").Count(&modules).Error; err != nil {
		t.Fatal(err)
	}
	if modules != 1 {
		t.Fatalf("重试回滚未生效，模块数=%d, want 1", modules)
	}

	calls := 0
	err = designer.transaction(func(tx *gorm.DB) error {
		calls++
		return errors.New("database table is locked")
	})
	if calls != 3 || !errors.Is(err, ErrConflict) {
		t.Fatalf("重试耗尽 calls=%d err=%v, want 3 次且归一化为 ErrConflict", calls, err)
	}
}

func TestCaseDesignerTransactionRetryRecognizesSerializationAndBusy(t *testing.T) {
	for _, raw := range []string{
		"ERROR: could not serialize access (SQLSTATE 40001)",
		"ERROR: deadlock detected (SQLSTATE 40P01)",
		"database is locked", "database table is locked", "SQLITE_BUSY",
	} {
		if !caseDesignerRetryableTransactionError(errors.New(raw)) {
			t.Fatalf("应识别可重试事务并发错误: %s", raw)
		}
	}
	if caseDesignerRetryableTransactionError(ErrInvalidArgument) || caseDesignerRetryableTransactionError(ErrConflict) {
		t.Fatal("业务校验/冲突错误不得当作事务重试错误")
	}
}

func caseDesignerApprovedCreateFixture(t *testing.T) (*identityResolverFixture, *CaseDesignerService, *store.AgentRun, *store.PendingAction) {
	t.Helper()
	fixture, designer, _, run, plan := caseDesignerApprovedFixture(t, "propose_plan")
	if _, err := designer.ExecuteApprovedPlan(context.Background(), plan.ID, run.FencingToken); err != nil {
		t.Fatal(err)
	}
	actor, err := NewIdentityResolver(fixture.db).Resolve(context.Background(), fixture.apiRef())
	if err != nil {
		t.Fatal(err)
	}
	var session store.AgentSession
	if err := fixture.db.First(&session, run.SessionID).Error; err != nil {
		t.Fatal(err)
	}
	var module store.Module
	if err := fixture.db.Where("project_id = ?", session.ProjectID).First(&module).Error; err != nil {
		t.Fatal(err)
	}
	var version store.AgentVersion
	if err := fixture.db.First(&version, session.AgentVersionID).Error; err != nil {
		t.Fatal(err)
	}
	actions := NewPendingActionService(fixture.db)
	call := modelgateway.ToolCall{ID: "call-approved-create", Name: "create_case", Arguments: []byte(`{"project_id":"` + idString(session.ProjectID) + `","module_id":"` + idString(module.ID) + `","title":"批准后到期用例","priority":"P1","steps":[{"step":"登录","expected":"成功"}]}`)}
	action, err := actions.Request(actor, *run, call, ApprovalSnapshot{AgentVersionID: session.AgentVersionID, ModelSnapshot: run.ModelRuntimeSnapshot, ToolPolicies: version.ToolPolicies, RequesterPrincipal: fixture.apiRef(), ProjectID: session.ProjectID, ProviderToolCallID: call.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := actions.Decide(actor, action.ID, DecisionInput{Decision: "approved", Revision: 1, ArgsSHA256: action.ArgsSHA256}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.First(action, action.ID).Error; err != nil {
		t.Fatal(err)
	}
	return fixture, designer, run, action
}

func injectCaseNoTaken(t *testing.T, db *gorm.DB, failures int) *int {
	t.Helper()
	attempts := 0
	name := fmt.Sprintf("test:case_no_taken_%d", store.NewID())
	if err := db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "test_cases" {
			attempts++
			if attempts <= failures {
				tx.Error = errCaseNoTaken
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Create().Remove(name) })
	return &attempts
}

func TestCaseDesignerExecuteApprovedCreateRetriesWholeTransactionOnCaseNoConflict(t *testing.T) {
	fixture, designer, run, action := caseDesignerApprovedCreateFixture(t)
	attempts := injectCaseNoTaken(t, fixture.db, 2)
	created, err := designer.ExecuteApprovedCreate(context.Background(), action.ID, run.FencingToken)
	if err != nil {
		t.Fatalf("前两次编号冲突后应重试成功: %v", err)
	}
	if created == nil || *attempts != 3 {
		t.Fatalf("编号冲突整事务重试次数=%d created=%+v, want 3", *attempts, created)
	}
	var storedAction store.PendingAction
	if err := fixture.db.First(&storedAction, action.ID).Error; err != nil {
		t.Fatal(err)
	}
	var cases, artifacts int64
	if err := fixture.db.Model(&store.TestCase{}).Where("origin_pending_action_id = ?", action.ID).Count(&cases).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&store.AgentSessionFile{}).Where("run_id = ? AND kind = ?", run.ID, "artifact").Count(&artifacts).Error; err != nil {
		t.Fatal(err)
	}
	if storedAction.Status != "executed" || cases != 1 || artifacts != 1 {
		t.Fatalf("重试成功提交异常: action=%s cases=%d artifacts=%d", storedAction.Status, cases, artifacts)
	}
}

func TestCaseDesignerExecuteApprovedCreateCaseNoConflictExhaustionClosesRunAndAction(t *testing.T) {
	fixture, designer, run, action := caseDesignerApprovedCreateFixture(t)
	attempts := injectCaseNoTaken(t, fixture.db, 100)
	_, err := designer.ExecuteApprovedCreate(context.Background(), action.ID, run.FencingToken)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("编号冲突耗尽 err=%v, want ErrConflict", err)
	}
	if *attempts != 3 {
		t.Fatalf("编号冲突重试次数=%d, want 3", *attempts)
	}
	var storedAction store.PendingAction
	var storedRun store.AgentRun
	if err := fixture.db.First(&storedAction, action.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.First(&storedRun, run.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedRun.Status != "failed" || storedRun.ErrorCode != "case_no_conflict" || storedAction.Status != "failed" || storedAction.CompletedAt == nil {
		t.Fatalf("编号冲突耗尽未一致关闭: run=%+v action=%+v", storedRun, storedAction)
	}
	var cases, artifacts int64
	if err := fixture.db.Model(&store.TestCase{}).Count(&cases).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&store.AgentSessionFile{}).Where("kind = ?", "artifact").Count(&artifacts).Error; err != nil {
		t.Fatal(err)
	}
	if cases != 0 || artifacts != 0 {
		t.Fatalf("编号冲突耗尽遗留业务写入: cases=%d artifacts=%d", cases, artifacts)
	}
	var failedEvents int64
	if err := fixture.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.ID, "run.failed").Count(&failedEvents).Error; err != nil {
		t.Fatal(err)
	}
	if failedEvents != 1 {
		t.Fatalf("run.failed=%d, want 1", failedEvents)
	}
}

func TestCaseDesignerExpirePendingClosesApprovedOnlyRun(t *testing.T) {
	fixture, _, _, run, action := caseDesignerApprovedFixture(t, "propose_plan")
	var actionCount int64
	if err := fixture.db.Model(&store.PendingAction{}).Where("run_id = ?", run.ID).Count(&actionCount).Error; err != nil {
		t.Fatal(err)
	}
	if actionCount != 1 {
		t.Fatalf("测试必须只有 approved action, got %d", actionCount)
	}
	expiresAt := time.Now().Add(-time.Minute)
	if err := fixture.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Update("expires_at", expiresAt).Error; err != nil {
		t.Fatal(err)
	}
	if err := NewPendingActionService(fixture.db).ExpirePending(time.Now()); err != nil {
		t.Fatal(err)
	}
	var storedAction store.PendingAction
	var storedRun store.AgentRun
	if err := fixture.db.First(&storedAction, action.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.First(&storedRun, run.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedAction.Status != "expired" || storedRun.Status != "failed" || storedRun.ErrorCode != "approval_timeout" {
		t.Fatalf("approved-only 到期未关闭 action=%s run=%s error=%s", storedAction.Status, storedRun.Status, storedRun.ErrorCode)
	}
}

func TestCaseDesignerExpiredApprovedActionCannotExecuteBeforeCleanup(t *testing.T) {
	t.Run("plan", func(t *testing.T) {
		fixture, designer, _, run, action := caseDesignerApprovedFixture(t, "propose_plan")
		expiresAt := time.Now().Add(-time.Minute)
		if err := fixture.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Update("expires_at", expiresAt).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := designer.ExecuteApprovedPlan(context.Background(), action.ID, run.FencingToken); err != nil {
			t.Fatalf("到期 plan 应完成幂等关闭: %v", err)
		}
		var storedAction store.PendingAction
		var storedRun store.AgentRun
		if err := fixture.db.First(&storedAction, action.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.First(&storedRun, run.ID).Error; err != nil {
			t.Fatal(err)
		}
		if storedAction.Status != "expired" || storedRun.Status != "failed" || storedRun.ErrorCode != "approval_timeout" {
			t.Fatalf("到期 plan 关闭错误 action=%s run=%s error=%s", storedAction.Status, storedRun.Status, storedRun.ErrorCode)
		}
		var completed int64
		if err := fixture.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type IN ?", run.ID, []string{"plan.approved", "tool.completed"}).Count(&completed).Error; err != nil {
			t.Fatal(err)
		}
		if completed != 0 {
			t.Fatalf("到期 plan 写入结果事件=%d", completed)
		}
	})
	t.Run("create", func(t *testing.T) {
		fixture, designer, run, action := caseDesignerApprovedCreateFixture(t)
		expiresAt := time.Now().Add(-time.Minute)
		if err := fixture.db.Model(&store.PendingAction{}).Where("id = ?", action.ID).Update("expires_at", expiresAt).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := designer.ExecuteApprovedCreate(context.Background(), action.ID, run.FencingToken); err != nil {
			t.Fatalf("到期 create 应完成幂等关闭: %v", err)
		}
		var storedAction store.PendingAction
		var storedRun store.AgentRun
		if err := fixture.db.First(&storedAction, action.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.First(&storedRun, run.ID).Error; err != nil {
			t.Fatal(err)
		}
		if storedAction.Status != "expired" || storedRun.Status != "failed" || storedRun.ErrorCode != "approval_timeout" {
			t.Fatalf("到期 create 关闭错误 action=%s run=%s error=%s", storedAction.Status, storedRun.Status, storedRun.ErrorCode)
		}
		var cases, artifacts int64
		if err := fixture.db.Model(&store.TestCase{}).Count(&cases).Error; err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.Model(&store.AgentSessionFile{}).Where("kind = ?", "artifact").Count(&artifacts).Error; err != nil {
			t.Fatal(err)
		}
		if cases != 0 || artifacts != 0 {
			t.Fatalf("到期 create 产生业务写入 cases=%d artifacts=%d", cases, artifacts)
		}
	})
}

func TestCaseDesignerProjectSwitchDoesNotBlockApprovedExecution(t *testing.T) {
	t.Run("plan", func(t *testing.T) {
		fixture, designer, _, run, action := caseDesignerApprovedFixture(t, "propose_plan")
		var session store.AgentSession
		if err := fixture.db.First(&session, run.SessionID).Error; err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.Model(&store.Project{}).Where("id = ?", session.ProjectID).Update("case_designer_enabled", false).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := designer.ExecuteApprovedPlan(context.Background(), action.ID, run.FencingToken); err != nil {
			t.Fatalf("项目关闭不应拒绝 approved plan: %v", err)
		}
		var completed int64
		if err := fixture.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type IN ?", run.ID, []string{"plan.approved", "tool.completed"}).Count(&completed).Error; err != nil {
			t.Fatal(err)
		}
		if completed != 2 {
			t.Fatalf("项目关闭后 approved plan 结果事件=%d, want 2", completed)
		}
		if err := fixture.db.Model(&store.JobRole{}).Where("name = ?", *fixture.user.JobRole).Update("permissions", store.PermList{"cases:read", "cases:write"}).Error; err != nil {
			t.Fatal(err)
		}
		reader, err := NewIdentityResolver(fixture.db).Resolve(context.Background(), fixture.webRef())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := designer.ListCaseDrafts(reader, session.ID); err != nil {
			t.Fatalf("项目关闭后历史读取被拒绝: %v", err)
		}
	})
	t.Run("create", func(t *testing.T) {
		fixture, designer, run, action := caseDesignerApprovedCreateFixture(t)
		var session store.AgentSession
		if err := fixture.db.First(&session, run.SessionID).Error; err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.Model(&store.Project{}).Where("id = ?", session.ProjectID).Update("case_designer_enabled", false).Error; err != nil {
			t.Fatal(err)
		}
		created, err := designer.ExecuteApprovedCreate(context.Background(), action.ID, run.FencingToken)
		if err != nil {
			t.Fatalf("项目关闭不应拒绝 approved create: %v", err)
		}
		again, err := designer.ExecuteApprovedCreate(context.Background(), action.ID, run.FencingToken)
		if err != nil || again.ID != created.ID {
			t.Fatalf("项目关闭后 approved create 幂等重试失败: again=%+v err=%v", again, err)
		}
		var cases, artifacts int64
		if err := fixture.db.Model(&store.TestCase{}).Count(&cases).Error; err != nil {
			t.Fatal(err)
		}
		if err := fixture.db.Model(&store.AgentSessionFile{}).Where("kind = ?", "artifact").Count(&artifacts).Error; err != nil {
			t.Fatal(err)
		}
		if cases != 1 || artifacts != 1 {
			t.Fatalf("项目关闭后 approved create 应只创建一个用例/产物 cases=%d artifacts=%d", cases, artifacts)
		}
	})
}

func TestCaseDesignerTerminalRunNeverExecutesAction(t *testing.T) {
	fixture, designer, _, run, action := caseDesignerApprovedFixture(t, "propose_plan")
	if err := fixture.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Update("status", "cancelled").Error; err != nil {
		t.Fatal(err)
	}
	_, err := designer.ExecuteApprovedPlan(context.Background(), action.ID, run.FencingToken)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("终态 Run 执行错误=%v, want ErrConflict", err)
	}
	var stored store.PendingAction
	if err := fixture.db.First(&stored, action.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != "approved" {
		t.Fatalf("终态 Run action=%s, want approved 未执行", stored.Status)
	}
}
