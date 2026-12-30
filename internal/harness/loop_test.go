package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/mcp"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func harnessRequestHasToolResult(request modelgateway.Request, callID string, wantContent string) bool {
	for _, message := range request.Messages {
		if message.Role == modelgateway.RoleTool && message.ToolResult != nil &&
			message.ToolResult.ToolCallID == callID && strings.Contains(message.ToolResult.Content, wantContent) {
			return true
		}
	}
	return false
}

func TestLoopContextSnapshotToolResultAndSemanticEventsAcrossRuns(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "read-prd", Name: "read_prd", Arguments: json.RawMessage(`{}`)}),
		harnessTextScript("第一次完成"),
		harnessTextScript("第二次复用上下文"),
	})
	first := f.newRun(t, "读取 PRD", false)
	if err := f.runner.Run(context.Background(), first.ID); err != nil {
		t.Fatalf("第一次 Run: %v", err)
	}
	if got := f.currentRun(t, first.ID); got.Status != "succeeded" {
		t.Fatalf("第一次 Run=%+v", got)
	}
	second := f.newRun(t, "复用上下文", false)
	if err := f.runner.Run(context.Background(), second.ID); err != nil {
		t.Fatalf("第二次 Run: %v", err)
	}
	if got := f.executor.ensureReads.Load(); got != 1 {
		t.Fatalf("跨两个 Run 上下文实际读取次数=%d, want 1", got)
	}
	requests := f.mock.Requests()
	if len(requests) != 3 {
		t.Fatalf("模型请求数=%d, want 3", len(requests))
	}
	if requests[0].Messages[0].Role != modelgateway.RoleSystem || requests[0].Messages[0].Content[0].Text != f.version.SystemPrompt {
		t.Fatalf("未使用钉版 prompt: %+v", requests[0].Messages)
	}
	if !harnessRequestHasToolResult(requests[1], "read-prd", `"tool":"read_prd"`) {
		t.Fatalf("工具结果未进入下一次 Request: %+v", requests[1].Messages)
	}
	var storedSession store.AgentSession
	if err := f.db.First(&storedSession, f.session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedSession.ContextSHA256 == "" || !strings.Contains(storedSession.ContextSnapshotJSON, "persisted PRD snapshot") {
		t.Fatalf("上下文快照未持久化: %+v", storedSession)
	}
	foundContext := false
	for _, message := range requests[2].Messages {
		for _, part := range message.Content {
			if strings.Contains(part.Text, "persisted PRD snapshot") {
				foundContext = true
			}
		}
	}
	if !foundContext {
		t.Fatal("后续 Run 未从持久快照重建 Messages")
	}
	for _, eventType := range []string{"run.started", "context.snapshotted", "assistant.message", "tool.completed", "run.succeeded"} {
		if got := harnessCountEvents(t, f.db, first.ID, eventType); got == 0 {
			t.Errorf("缺少语义事件 %s", eventType)
		}
	}
	if got := harnessCountEvents(t, f.db, first.ID, "assistant.delta"); got != 0 {
		t.Fatalf("assistant token delta 落库 %d 条", got)
	}
	storedRun := f.currentRun(t, first.ID)
	if got := harnessCountEvents(t, f.db, first.ID, "run.started"); got != 1 {
		t.Fatalf("完整启动 run.started=%d, want 1", got)
	}
	if storedRun.CredentialSHA256 != "current-credential-sha256" {
		t.Fatalf("run.started 未持久化当前 credential_sha256: %+v", storedRun)
	}
	var events []store.AgentEvent
	if err := f.db.Where("session_id = ?", f.session.ID).Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if strings.Contains(event.PayloadJSON, storedRun.CredentialSHA256) {
			t.Fatalf("事件发布 credential SHA: %s %s", event.Type, event.PayloadJSON)
		}
	}
}

func TestLoopUsesPinnedSkillVersionContent(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("done")})
	skill := store.Skill{ID: store.NewID(), ProjectID: f.session.ProjectID, Name: "Review Skill", Origin: "manual", CurrentVersion: 2, CreatedBy: f.session.CreatedBy}
	if err := f.db.Create(&skill).Error; err != nil {
		t.Fatal(err)
	}
	v1 := store.SkillVersion{ID: store.NewID(), SkillID: skill.ID, Version: 1, ContentMD: "# Mounted skill v1", FilesJSON: "[]", CreatedBy: f.session.CreatedBy}
	v2 := store.SkillVersion{ID: store.NewID(), SkillID: skill.ID, Version: 2, ContentMD: "# Mounted skill v2", FilesJSON: "[]", CreatedBy: f.session.CreatedBy}
	if err := f.db.Create(&v1).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&v2).Error; err != nil {
		t.Fatal(err)
	}
	snapshot, err := json.Marshal([]service.AgentSessionSkillEntry{{SkillID: skill.ID, SkillVersionID: v1.ID, Name: skill.Name, Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&store.AgentSession{}).Where("id = ?", f.session.ID).Update("skill_snapshot_json", string(snapshot)).Error; err != nil {
		t.Fatal(err)
	}

	run := f.newRun(t, "use mounted skill", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatalf("Run with pinned Skill: %v", err)
	}
	requests := f.mock.Requests()
	if len(requests) != 1 {
		t.Fatalf("模型请求数=%d, want 1", len(requests))
	}
	foundV1 := false
	for _, message := range requests[0].Messages {
		for _, part := range message.Content {
			if strings.Contains(part.Text, "# Mounted skill v2") {
				t.Fatalf("会话漂移到了未钉住的 v2: %+v", requests[0].Messages)
			}
			if message.Role == modelgateway.RoleSystem && strings.Contains(part.Text, "# Mounted skill v1") {
				foundV1 = true
			}
		}
	}
	if !foundV1 {
		t.Fatalf("未把启动快照中的 SKILL.md 注入 system prompt: %+v", requests[0].Messages)
	}
}

func TestLoopRejectsCreateCaseWithoutPlan(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "unplanned-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"无计划","project_id":"1"}`)}),
		harnessTextScript("已告知需要计划"),
	})
	run := f.newRun(t, "直接创建", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	var actionCount int64
	if err := f.db.Model(&store.PendingAction{}).Count(&actionCount).Error; err != nil {
		t.Fatal(err)
	}
	if actionCount != 0 || harnessCountCases(t, f.db) != 0 {
		t.Fatalf("无计划 create_case 产生业务: actions=%d cases=%d", actionCount, harnessCountCases(t, f.db))
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.failed"); got != 1 {
		t.Fatalf("tool.failed=%d, want 1", got)
	}
	if got := f.executor.assertPlanCalls.Load(); got == 0 {
		t.Fatal("create_case Request 前未调用 AssertPlanApproved")
	}
	requests := f.mock.Requests()
	if len(requests) != 2 || !harnessRequestHasToolResult(requests[1], "unplanned-create", "plan") {
		t.Fatalf("计划门禁结果未送回模型: %+v", requests)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("拒绝工具后 Run status=%q", got)
	}
}

func TestLoopRejectsCreateCaseWithIncompleteExecutedPlan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		column string
		value  any
	}{
		{name: "缺少 completed_at", column: "completed_at", value: nil},
		{name: "缺少 decided_by", column: "decided_by", value: nil},
		{name: "缺少 decision principal", column: "decision_principal_json", value: nil},
		{name: "计划已 superseded", column: "status", value: "superseded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHarnessFixture(t, []modelgateway.Script{
				harnessToolScript(modelgateway.ToolCall{ID: "invalid-plan-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"拒绝","project_id":"1"}`)}),
				harnessTextScript("门禁已拒绝"),
			})
			run := f.newRun(t, "不完整计划", false)
			plan := f.seedExecutedPlan(t, run.ID)
			if err := f.db.Model(&store.PendingAction{}).Where("id = ?", plan.ID).Update(tc.column, tc.value).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.runner.Run(context.Background(), run.ID); err != nil {
				t.Fatal(err)
			}
			var creates int64
			if err := f.db.Model(&store.PendingAction{}).Where("run_id = ? AND tool_name = ?", run.ID, "create_case").Count(&creates).Error; err != nil {
				t.Fatal(err)
			}
			if creates != 0 || harnessCountCases(t, f.db) != 0 {
				t.Fatalf("不完整计划绕过门禁: create actions=%d cases=%d", creates, harnessCountCases(t, f.db))
			}
			if got := harnessCountEvents(t, f.db, run.ID, "tool.failed"); got != 1 {
				t.Fatalf("tool.failed=%d, want 1", got)
			}
			if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
				t.Fatalf("拒绝后 Run status=%q", got)
			}
		})
	}
}

func TestLoopDoesNotBypassPlanGateWhenPlanChangesAfterAssertion(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "raced-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"竞态拒绝","project_id":"1"}`)}),
		harnessTextScript("竞态门禁已拒绝"),
	})
	run := f.newRun(t, "门禁竞态", false)
	plan := f.seedExecutedPlan(t, run.ID)
	f.executor.afterAssert = func() {
		if err := f.db.Model(&store.PendingAction{}).Where("id = ?", plan.ID).Update("decided_by", nil).Error; err != nil {
			t.Errorf("撤销计划元数据: %v", err)
		}
	}
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	var creates int64
	if err := f.db.Model(&store.PendingAction{}).Where("run_id = ? AND tool_name = ?", run.ID, "create_case").Count(&creates).Error; err != nil {
		t.Fatal(err)
	}
	if creates != 0 || harnessCountCases(t, f.db) != 0 {
		t.Fatalf("Request 拒绝后被兼容分支绕过: create actions=%d cases=%d", creates, harnessCountCases(t, f.db))
	}
}

func TestLoopCreateCaseWithExecutedPlanWaitsForApproval(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessToolScript(modelgateway.ToolCall{
		ID: "create-pause", Name: "create_case", Arguments: json.RawMessage(`{"title":"核心暂停","project_id":"1"}`),
	})})
	run := f.newRun(t, "核心暂停", false)
	f.seedExecutedPlan(t, run.ID)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	stored := f.currentRun(t, run.ID)
	if stored.Status != "waiting_approval" {
		t.Fatalf("Run status=%q, want waiting_approval", stored.Status)
	}
	if got := harnessCountCases(t, f.db); got != 0 {
		t.Fatalf("审批前 test_cases=%d", got)
	}
	var pending int64
	if err := f.db.Model(&store.PendingAction{}).Where("run_id = ? AND status = ?", run.ID, "pending").Count(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("该 Run pending=%d, want 1", pending)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "approval.requested"); got != 1 {
		t.Fatalf("approval.requested=%d", got)
	}
}

func TestLoopProposePlanApprovalThenCreateCase(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "plan-call", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"step"}]}`)}),
		harnessToolScript(modelgateway.ToolCall{ID: "create-call", Name: "create_case", Arguments: json.RawMessage(`{"title":"批准后创建","project_id":"1"}`)}),
		{Events: []modelgateway.StreamEvent{{Type: modelgateway.StreamTextDelta, Text: "创建完成"}, {Type: modelgateway.StreamUsage, Usage: &modelgateway.Usage{InputTokens: 5, OutputTokens: 2, TotalTokens: 7}}}},
	})
	run := f.newRun(t, "计划审批创建", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	plan := f.pendingByCall(t, run.ID, "plan-call")
	f.approve(t, &plan)
	if err := f.runner.ResumeDecided(plan.ID); err != nil {
		t.Fatalf("恢复计划: %v", err)
	}
	if got := f.pendingByCall(t, run.ID, "plan-call").Status; got != "executed" {
		t.Fatalf("计划 action status=%q", got)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "plan.approved"); got != 1 {
		t.Fatalf("plan.approved=%d", got)
	}
	create := f.pendingByCall(t, run.ID, "create-call")
	if create.Status != "pending" || f.currentRun(t, run.ID).Status != "waiting_approval" || harnessCountCases(t, f.db) != 0 {
		t.Fatalf("创建未进入二次暂停: action=%+v run=%+v", create, f.currentRun(t, run.ID))
	}
	instructions := service.NewAgentInstructionService(f.db)
	if _, err := instructions.Queue(f.actor, f.session.ID, service.QueueAgentInstructionInput{Input: "批准后补充边界场景", ClientRequestID: "e2e-follow-up-001"}); err != nil {
		t.Fatalf("queue follow-up during approval: %v", err)
	}
	f.approve(t, &create)
	if err := f.runner.ResumeDecided(create.ID); err != nil {
		t.Fatalf("恢复创建: %v", err)
	}
	if got := harnessCountCases(t, f.db); got != 1 {
		t.Fatalf("批准后 test_cases=%d, want 1", got)
	}
	if got := f.pendingByCall(t, run.ID, "create-call").Status; got != "executed" {
		t.Fatalf("create action status=%q", got)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("最终 Run status=%q", got)
	}
	requests := f.mock.Requests()
	if len(requests) != 3 || !harnessRequestHasToolResult(requests[1], "plan-call", "approved") ||
		!harnessRequestHasToolResult(requests[2], "create-call", "批准后创建") {
		t.Fatalf("批准工具结果未按序送回模型: %+v", requests)
	}
	var queued store.AgentSessionInstruction
	if err := f.db.Where("run_id = ? AND client_request_id = ?", run.ID, "e2e-follow-up-001").First(&queued).Error; err != nil {
		t.Fatal(err)
	}
	if queued.Status != "delivered" {
		t.Fatalf("follow-up status=%q, want delivered", queued.Status)
	}
	replayed, err := f.events.Replay(f.actor, f.session.ID, 0, 1000)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	for index, event := range replayed {
		if event.Seq != int64(index+1) {
			t.Fatalf("non-contiguous replay at %d: seq=%d", index, event.Seq)
		}
	}
	for _, eventType := range []string{"tool.requested", "tool.completed", "approval.requested", "instruction.injected", "usage.updated", "run.succeeded"} {
		found := false
		for _, event := range replayed {
			found = found || event.Type == eventType
		}
		if !found {
			t.Errorf("replay missing %s", eventType)
		}
	}
	var created store.TestCase
	if err := f.db.Where("origin_pending_action_id = ?", create.ID).First(&created).Error; err != nil {
		t.Fatal(err)
	}
	if created.Source == nil {
		t.Fatal("case source is nil")
	}
	if *created.Source != "agent" {
		t.Fatalf("case source mismatch: got=%q, want agent", *created.Source)
	}
	if created.AgentSessionID == nil || *created.AgentSessionID != f.session.ID {
		t.Fatalf("case session provenance mismatch: got=%v want=%d", created.AgentSessionID, f.session.ID)
	}
	if created.AgentRunID == nil || *created.AgentRunID != run.ID {
		t.Fatalf("case run provenance mismatch: got=%v want=%d", created.AgentRunID, run.ID)
	}
	// 产物编目由独立 session-files 测试覆盖；正式用例只保留来源，不重复伪造文件。
}

func TestRunnerMultiApprovalResumeWaitsForAllResults(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolsScript(
			modelgateway.ToolCall{ID: "multi-a", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"A"}]}`)},
			modelgateway.ToolCall{ID: "multi-b", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"B"}]}`)},
		),
		harnessTextScript("两个结果均已恢复"),
	})
	run := f.newRun(t, "多审批恢复", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	first := f.pendingByCall(t, run.ID, "multi-a")
	second := f.pendingByCall(t, run.ID, "multi-b")
	f.approve(t, &first)
	f.approve(t, &second)
	if got := f.currentRun(t, run.ID).Status; got != "running" {
		t.Fatalf("全部批准后 Run status=%q, want running", got)
	}
	if err := f.runner.ResumeDecided(first.ID); err != nil {
		t.Fatalf("恢复第一个 approved: %v", err)
	}
	if got := f.currentRun(t, run.ID).Status; got != "running" {
		t.Fatalf("尚有 approved 时 Run status=%q, want running", got)
	}
	if got := len(f.mock.Requests()); got != 1 {
		t.Fatalf("工具结果未齐就调用模型，请求数=%d", got)
	}
	if err := f.runner.ResumeDecided(second.ID); err != nil {
		t.Fatalf("恢复第二个 approved: %v", err)
	}
	requests := f.mock.Requests()
	if len(requests) != 2 || !harnessRequestHasToolResult(requests[1], "multi-a", "approved") ||
		!harnessRequestHasToolResult(requests[1], "multi-b", "approved") {
		t.Fatalf("下一 Request 未包含两个工具结果: %+v", requests)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("最终 Run status=%q", got)
	}
}

func TestRunnerRevisionResumeUsesNewProviderToolCallID(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "provider-A", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"A"}]}`)}),
		harnessToolScript(modelgateway.ToolCall{ID: "provider-B", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"B"}]}`)}),
		harnessTextScript("revision 完成"),
	})
	originalRun := f.newRun(t, "revision A", false)
	if err := f.runner.Run(context.Background(), originalRun.ID); err != nil {
		t.Fatal(err)
	}
	original := f.pendingByCall(t, originalRun.ID, "provider-A")
	revisedRun, err := f.runs.Create(f.actor, service.CreateAgentRunInput{
		SessionID: originalRun.SessionID, Input: "revision B", ClientRequestID: "harness-revision-provider-0001",
		RevisionOfActionID: &original.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runner.Run(context.Background(), revisedRun.ID); err != nil {
		t.Fatal(err)
	}
	revision := f.pendingByCall(t, revisedRun.ID, "provider-A")
	if revision.Revision != 2 || revision.ID == original.ID {
		t.Fatalf("revision 未创建 B: %+v", revision)
	}
	var snapshot service.ApprovalSnapshot
	if err := json.Unmarshal([]byte(revision.RequestSnapshotJSON), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.ProviderToolCallID != "provider-B" {
		t.Fatalf("审批快照 provider call ID=%q, want provider-B", snapshot.ProviderToolCallID)
	}
	f.approve(t, &revision)
	if err := f.runner.ResumeDecided(revision.ID); err != nil {
		t.Fatal(err)
	}
	requests := f.mock.Requests()
	if len(requests) != 3 || !harnessRequestHasToolResult(requests[2], "provider-B", "approved") ||
		harnessRequestHasToolResult(requests[2], "provider-A", "approved") {
		t.Fatalf("revision 工具结果关联错误: %+v", requests)
	}
	if got := f.currentRun(t, revisedRun.ID).Status; got != "succeeded" {
		t.Fatalf("revision Run status=%q", got)
	}
}

func TestRunnerRejectedApprovalWakesModelWithoutBusiness(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls []modelgateway.ToolCall
	}{
		{name: "唯一 ask", calls: []modelgateway.ToolCall{{ID: "reject-one", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}}},
		{name: "多个 ask 全拒绝", calls: []modelgateway.ToolCall{
			{ID: "reject-a", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"A"}]}`)},
			{ID: "reject-b", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"B"}]}`)},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHarnessFixture(t, []modelgateway.Script{harnessToolsScript(tc.calls...), harnessTextScript("拒绝后继续")})
			run := f.newRun(t, tc.name, false)
			if err := f.runner.Run(context.Background(), run.ID); err != nil {
				t.Fatal(err)
			}
			for _, call := range tc.calls {
				action := f.pendingByCall(t, run.ID, call.ID)
				f.reject(t, &action, "not needed")
			}
			for _, call := range tc.calls {
				action := f.pendingByCall(t, run.ID, call.ID)
				if err := f.runner.ResumeDecided(action.ID); err != nil {
					t.Fatalf("rejected 唤醒 %s: %v", call.ID, err)
				}
			}
			requests := f.mock.Requests()
			if len(requests) != 2 {
				t.Fatalf("拒绝后下一模型请求数=%d, want 2", len(requests))
			}
			for _, call := range tc.calls {
				if !harnessRequestHasToolResult(requests[1], call.ID, "not needed") {
					t.Fatalf("下一 Request 缺少 %s 的失败结果: %+v", call.ID, requests[1].Messages)
				}
			}
			if got := f.executor.planCalls.Load(); got != 0 {
				t.Fatalf("rejected 执行业务次数=%d", got)
			}
			if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
				t.Fatalf("拒绝恢复后 Run status=%q", got)
			}
		})
	}
}

func TestRunnerReconcilesRejectedMissingResultBeforeModel(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("崩溃拒绝恢复")})
	run := f.newRun(t, "rejected 缺结果", false)
	claimed, err := f.runs.ClaimWithCredential(run.SessionID, "old-owner", time.Now(), time.Hour, "credential")
	if err != nil {
		t.Fatal(err)
	}
	call := modelgateway.ToolCall{ID: "crash-rejected", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)}
	action, err := f.actions.Request(f.actor, *claimed, call, service.ApprovalSnapshot{
		AgentVersionID: f.version.ID, ModelSnapshot: f.version.ModelSnapshot, ToolPolicies: f.version.ToolPolicies,
		RequesterPrincipal: service.PrincipalRef{UserID: f.actor.UserID, Source: service.SourceWeb, SessionID: f.actor.SessionID},
		ProjectID:          f.session.ProjectID,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = f.db.Transaction(func(tx *gorm.DB) error {
		_, appendErr := f.events.Append(tx, service.AppendEventInput{
			SessionID: run.SessionID, RunID: &run.ID, Type: "assistant.message",
			Payload: assistantEventPayload{Content: []modelgateway.ContentPart{}, ToolCalls: []modelgateway.ToolCall{call}},
		})
		return appendErr
	})
	if err != nil {
		t.Fatal(err)
	}
	f.reject(t, action, "crash rejected")
	restarted := f.restartedRunner()
	if err := restarted.RecoverStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	harnessWaitRunStatus(t, f.db, run.ID, "succeeded")
	requests := f.mock.Requests()
	if len(requests) != 1 || !harnessRequestHasToolResult(requests[0], call.ID, "crash rejected") {
		t.Fatalf("rejected 缺结果未补齐就继续/未继续: %+v", requests)
	}
	if got := f.executor.planCalls.Load(); got != 0 {
		t.Fatalf("rejected 崩溃恢复执行业务=%d", got)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.failed"); got != 1 {
		t.Fatalf("tool.failed=%d, want 1", got)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("rejected 恢复后 Run status=%q", got)
	}
}

func TestRunnerRevisionDropsAllUnsettledCallsFromSupersededRun(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolsScript(
			modelgateway.ToolCall{ID: "revision-ask", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`)},
			modelgateway.ToolCall{ID: "revision-slow-read", Name: "read_prd", Arguments: json.RawMessage(`{}`)},
		),
		harnessTextScript("revision 新 Run 完成"),
	})
	readStarted := make(chan struct{})
	releaseRead := make(chan struct{})
	readDefinition := f.runner.tools.definitions["read_prd"]
	readDefinition.Run = func(ctx context.Context, actor *service.Identity, args mcp.ToolArgs) (any, error) {
		close(readStarted)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-releaseRead:
		}
		return map[string]any{"tool": "read_prd", "content": "slow persisted PRD"}, nil
	}
	f.runner.tools.definitions["read_prd"] = readDefinition
	oldRun := f.newRun(t, "ask 与慢 read", false)
	oldDone := make(chan error, 1)
	go func() { oldDone <- f.runner.Run(context.Background(), oldRun.ID) }()
	select {
	case <-readStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("慢 read 未开始执行")
	}
	action := f.pendingByCall(t, oldRun.ID, "revision-ask")
	if action.Status != "pending" {
		t.Fatalf("ask 未先登记 pending: %+v", action)
	}
	newRun, err := f.runs.Create(f.actor, service.CreateAgentRunInput{
		SessionID: oldRun.SessionID, Input: "revision 替代旧执行体", ClientRequestID: "harness-revision-slow-read-0001",
		RevisionOfActionID: &action.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = f.db.Transaction(func(tx *gorm.DB) error {
		completeCall := modelgateway.ToolCall{ID: "revision-complete-read", Name: "read_prd", Arguments: json.RawMessage(`{}`)}
		if _, appendErr := f.events.Append(tx, service.AppendEventInput{
			SessionID: oldRun.SessionID, RunID: &oldRun.ID, Type: "assistant.message",
			Payload: assistantEventPayload{
				Content:   []modelgateway.ContentPart{{Type: "text", Text: "旧 Run 文本应保留"}},
				ToolCalls: []modelgateway.ToolCall{completeCall},
			},
		}); appendErr != nil {
			return appendErr
		}
		result := modelgateway.ToolResult{ToolCallID: completeCall.ID, Content: `{"tool":"read_prd","content":"completed persisted PRD"}`}
		_, appendErr := f.events.Append(tx, service.AppendEventInput{
			SessionID: oldRun.SessionID, RunID: &oldRun.ID, Type: "tool.completed",
			Payload: toolEventPayload{ToolCallID: completeCall.ID, ToolName: completeCall.Name, Result: result},
		})
		return appendErr
	})
	if err != nil {
		t.Fatal(err)
	}
	oldStored := f.currentRun(t, oldRun.ID)
	oldAction := f.pendingByCall(t, oldRun.ID, "revision-ask")
	if oldStored.Status != "superseded" || oldAction.Status != "superseded" {
		t.Fatalf("revision 未 supersede 旧 Run/action: run=%+v action=%+v", oldStored, oldAction)
	}
	close(releaseRead)
	select {
	case <-oldDone:
	case <-time.After(2 * time.Second):
		t.Fatal("旧执行体未退出")
	}
	if got := harnessCountEvents(t, f.db, oldRun.ID, "tool.completed"); got != 1 {
		t.Fatalf("旧执行体在 supersede 后写入额外自动工具结果，总 tool.completed=%d, want 1 个已有完整结果", got)
	}
	if err := f.runner.Run(context.Background(), newRun.ID); err != nil {
		t.Fatalf("新 Run 首次 Request: %v", err)
	}
	requests := f.mock.Requests()
	if len(requests) != 2 {
		t.Fatalf("模型请求数=%d, want 2", len(requests))
	}
	foundOldText := false
	foundCompletedRead := false
	for _, message := range requests[1].Messages {
		for _, part := range message.Content {
			if strings.Contains(part.Text, "旧 Run 文本应保留") {
				foundOldText = true
			}
		}
		for _, call := range message.ToolCalls {
			if call.ID == "revision-slow-read" || call.ID == "revision-ask" {
				t.Fatalf("新 Run 首次 Request 含旧未结清 call %s: %+v", call.ID, requests[1].Messages)
			}
			if call.ID == "revision-complete-read" {
				foundCompletedRead = true
			}
		}
		if message.Role == modelgateway.RoleTool && message.ToolResult != nil && message.ToolResult.ToolCallID == "revision-complete-read" {
			if !strings.Contains(message.ToolResult.Content, "completed persisted PRD") {
				t.Fatalf("完整 read 结果被改写: %+v", message.ToolResult)
			}
		} else if message.Role == modelgateway.RoleTool && message.ToolResult != nil {
			t.Fatalf("新 Run 首次 Request 含旧未完成结果: %+v", message.ToolResult)
		}
	}
	if !foundOldText || !foundCompletedRead || !harnessRequestHasToolResult(requests[1], "revision-complete-read", "completed persisted PRD") {
		t.Fatalf("旧 Run 合法文本或完整调用未保留: text=%v complete=%v messages=%+v", foundOldText, foundCompletedRead, requests[1].Messages)
	}
	harnessAssertToolMessageProtocol(t, requests[1])
	if got := f.executor.planCalls.Load(); got != 0 || harnessCountCases(t, f.db) != 0 {
		t.Fatalf("旧业务被重复执行: planCalls=%d cases=%d", got, harnessCountCases(t, f.db))
	}
	if got := f.currentRun(t, newRun.ID).Status; got != "succeeded" {
		t.Fatalf("新 Run status=%q", got)
	}
}

func TestRunnerRevisionFirstRequestHasNoDanglingToolCalls(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "revision-old-A", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"A"}]}`)}),
		harnessTextScript("revision 首次请求完成"),
	})
	oldRun := f.newRun(t, "revision A", false)
	if err := f.runner.Run(context.Background(), oldRun.ID); err != nil {
		t.Fatal(err)
	}
	oldAction := f.pendingByCall(t, oldRun.ID, "revision-old-A")
	newRun, err := f.runs.Create(f.actor, service.CreateAgentRunInput{
		SessionID: oldRun.SessionID, Input: "改为 revision B", ClientRequestID: "harness-revision-strict-0001",
		RevisionOfActionID: &oldAction.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runner.Run(context.Background(), newRun.ID); err != nil {
		t.Fatal(err)
	}
	requests := f.mock.Requests()
	if len(requests) != 2 {
		t.Fatalf("模型请求数=%d, want 2", len(requests))
	}
	harnessAssertToolMessageProtocol(t, requests[1])
	for _, message := range requests[1].Messages {
		for _, call := range message.ToolCalls {
			if call.ID == "revision-old-A" {
				t.Fatalf("revision 首次 Request 仍含旧悬空 call: %+v", requests[1].Messages)
			}
		}
	}
	if got := f.executor.planCalls.Load(); got != 0 {
		t.Fatalf("revision 重建执行旧业务次数=%d", got)
	}
}

func harnessAssertToolMessageProtocol(t *testing.T, request modelgateway.Request) {
	t.Helper()
	pending := map[string]bool{}
	for i, message := range request.Messages {
		if message.Role == modelgateway.RoleAssistant && len(message.ToolCalls) > 0 {
			if len(pending) > 0 {
				t.Fatalf("assistant tool calls 前仍有未结清调用 %v: message %d", pending, i)
			}
			for _, call := range message.ToolCalls {
				if call.ID == "" || pending[call.ID] {
					t.Fatalf("空或重复 tool call %q: message %d", call.ID, i)
				}
				pending[call.ID] = true
			}
		}
		if message.Role == modelgateway.RoleTool {
			if message.ToolResult == nil || !pending[message.ToolResult.ToolCallID] {
				t.Fatalf("tool result 无对应未完成 call: message %d %+v", i, message.ToolResult)
			}
			delete(pending, message.ToolResult.ToolCallID)
		}
	}
	if len(pending) > 0 {
		t.Fatalf("Request 末尾存在悬空 tool calls %v: %+v", pending, request.Messages)
	}
}

func TestRunnerReconcilesCrashedToolCallsBeforeModel(t *testing.T) {
	t.Run("assistant 已提交 approval 前崩溃", func(t *testing.T) {
		f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("崩溃续跑完成")})
		run := f.newRun(t, "assistant 后崩溃", false)
		call := modelgateway.ToolCall{ID: "crash-before-approval", Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[{"title":"persisted"}]}`)}
		err := f.db.Transaction(func(tx *gorm.DB) error {
			_, eventErr := f.events.Append(tx, service.AppendEventInput{
				SessionID: run.SessionID, RunID: &run.ID, Type: "assistant.message",
				Payload: assistantEventPayload{Content: []modelgateway.ContentPart{}, ToolCalls: []modelgateway.ToolCall{call}},
			})
			return eventErr
		})
		if err != nil {
			t.Fatal(err)
		}
		restarted := f.restartedRunner()
		if err := restarted.Run(context.Background(), run.ID); err != nil {
			t.Fatal(err)
		}
		if got := len(f.mock.Requests()); got != 0 {
			t.Fatalf("未审批工具结果缺失却请求模型，请求数=%d", got)
		}
		action := f.pendingByCall(t, run.ID, call.ID)
		if action.Status != "pending" || f.currentRun(t, run.ID).Status != "waiting_approval" {
			t.Fatalf("持久 assistant 未续跑原 call: action=%+v run=%+v", action, f.currentRun(t, run.ID))
		}
		if got := harnessCountEvents(t, f.db, run.ID, "approval.requested"); got != 1 {
			t.Fatalf("approval.requested=%d, want 1", got)
		}
		f.approve(t, &action)
		if err := restarted.ResumeDecided(action.ID); err != nil {
			t.Fatal(err)
		}
		if got := f.executor.planCalls.Load(); got != 1 {
			t.Fatalf("plan 执行次数=%d, want 1", got)
		}
		requests := f.mock.Requests()
		if len(requests) != 1 || !harnessRequestHasToolResult(requests[0], call.ID, "approved") {
			t.Fatalf("结果补齐前调用模型或结果错误: %+v", requests)
		}
		if got := harnessCountEvents(t, f.db, run.ID, "tool.completed"); got != 1 {
			t.Fatalf("tool.completed=%d, want 1", got)
		}
	})

	for _, tc := range []struct {
		name     string
		toolName string
		callID   string
	}{
		{name: "plan 执行后崩溃", toolName: "propose_plan", callID: "crash-after-plan"},
		{name: "create 执行后崩溃", toolName: "create_case", callID: "crash-after-create"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHarnessFixture(t, []modelgateway.Script{harnessTextScript("业务提交后恢复")})
			run := f.newRun(t, tc.name, false)
			if tc.toolName == "create_case" {
				f.seedExecutedPlan(t, run.ID)
			}
			claimed, err := f.runs.ClaimWithCredential(run.SessionID, "old-owner", time.Now(), time.Hour, "credential")
			if err != nil {
				t.Fatal(err)
			}
			call := modelgateway.ToolCall{ID: tc.callID, Name: tc.toolName, Arguments: json.RawMessage(`{"steps":[],"title":"仅创建一次","project_id":"1"}`)}
			action, err := f.actions.Request(f.actor, *claimed, call, service.ApprovalSnapshot{
				AgentVersionID: f.version.ID, ModelSnapshot: f.version.ModelSnapshot, ToolPolicies: f.version.ToolPolicies,
				RequesterPrincipal: service.PrincipalRef{UserID: f.actor.UserID, Source: service.SourceWeb, SessionID: f.actor.SessionID},
				ProjectID:          f.session.ProjectID,
			})
			if err != nil {
				t.Fatal(err)
			}
			err = f.db.Transaction(func(tx *gorm.DB) error {
				var appendErr error
				_, appendErr = f.events.Append(tx, service.AppendEventInput{
					SessionID: run.SessionID, RunID: &run.ID, Type: "assistant.message",
					Payload: assistantEventPayload{Content: []modelgateway.ContentPart{}, ToolCalls: []modelgateway.ToolCall{call}},
				})
				return appendErr
			})
			if err != nil {
				t.Fatal(err)
			}
			f.approve(t, action)
			if tc.toolName == "propose_plan" {
				if _, err := f.executor.ExecuteApprovedPlan(context.Background(), action.ID, claimed.FencingToken); err != nil {
					t.Fatal(err)
				}
			} else if _, err := f.executor.ExecuteApprovedCreate(context.Background(), action.ID, claimed.FencingToken); err != nil {
				t.Fatal(err)
			}
			beforePlans, beforeCreates := f.executor.planCalls.Load(), f.executor.createCalls.Load()
			restarted := f.restartedRunner()
			if err := restarted.RecoverStartup(context.Background()); err != nil {
				t.Fatal(err)
			}
			harnessWaitRunStatus(t, f.db, run.ID, "succeeded")
			if got := f.executor.planCalls.Load(); got != beforePlans {
				t.Fatalf("已执行 plan 被重复执行: before=%d after=%d", beforePlans, got)
			}
			if got := f.executor.createCalls.Load(); got != beforeCreates {
				t.Fatalf("已执行 create 被重复执行: before=%d after=%d", beforeCreates, got)
			}
			if tc.toolName == "create_case" && harnessCountCases(t, f.db) != 1 {
				t.Fatalf("create 业务数=%d, want 1", harnessCountCases(t, f.db))
			}
			if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
				t.Fatalf("恢复未成功，Run=%+v", f.currentRun(t, run.ID))
			}
			if got := harnessCountEvents(t, f.db, run.ID, "tool.completed"); got != 1 {
				t.Fatalf("重建 tool.completed=%d, want 1", got)
			}
			requests := f.mock.Requests()
			wantContent := "approved"
			if tc.toolName == "create_case" {
				wantContent = "仅创建一次"
			}
			if len(requests) != 1 || !harnessRequestHasToolResult(requests[0], tc.callID, wantContent) {
				t.Fatalf("恢复 Request 未使用持久重建结果: %+v", requests)
			}
			if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
				t.Fatalf("恢复后 Run status=%q", got)
			}
		})
	}
}

func TestLoopStepAndTokenBudgets(t *testing.T) {
	t.Run("超步数", func(t *testing.T) {
		f := newHarnessFixture(t, []modelgateway.Script{
			harnessToolScript(modelgateway.ToolCall{ID: "budget-read", Name: "read_prd", Arguments: json.RawMessage(`{}`)}),
			harnessTextScript("不应到达"),
		})
		if err := f.db.Model(&store.AgentVersion{}).Where("id = ?", f.version.ID).Update("max_steps", 1).Error; err != nil {
			t.Fatal(err)
		}
		run := f.newRun(t, "步数预算", false)
		if err := f.runner.Run(context.Background(), run.ID); err != nil {
			t.Fatal(err)
		}
		stored := f.currentRun(t, run.ID)
		if stored.Status != "failed" || stored.ErrorCode != "budget_exceeded" {
			t.Fatalf("超步数 Run=%+v", stored)
		}
		if got := len(f.mock.Requests()); got != 1 {
			t.Fatalf("超步数后仍发起模型请求，总数=%d", got)
		}
	})
	for _, tc := range []struct {
		name  string
		field string
		usage modelgateway.Usage
	}{
		{name: "输入 token", field: "max_input_tokens", usage: modelgateway.Usage{InputTokens: 11, OutputTokens: 1}},
		{name: "输出 token", field: "max_output_tokens", usage: modelgateway.Usage{InputTokens: 1, OutputTokens: 11}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := harnessTextScript("预算检查")
			script.Events = append(script.Events, modelgateway.StreamEvent{Type: modelgateway.StreamUsage, Usage: &tc.usage})
			f := newHarnessFixture(t, []modelgateway.Script{script})
			if err := f.db.Model(&store.AgentVersion{}).Where("id = ?", f.version.ID).Updates(map[string]any{tc.field: 10}).Error; err != nil {
				t.Fatal(err)
			}
			run := f.newRun(t, "token 预算", false)
			if err := f.runner.Run(context.Background(), run.ID); err != nil {
				t.Fatal(err)
			}
			stored := f.currentRun(t, run.ID)
			if stored.Status != "failed" || stored.ErrorCode != "budget_exceeded" ||
				stored.InputTokens != int64(tc.usage.InputTokens) || stored.OutputTokens != int64(tc.usage.OutputTokens) {
				t.Fatalf("token 预算 Run=%+v", stored)
			}
		})
	}
}

func TestLoopDryRunSkipsPlanApprovalAndBusinessAssets(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "dry-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"dry","project_id":"1"}`)}),
		harnessTextScript("dry-run 完成"),
	})
	run := f.newRun(t, "模拟创建", true)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	var actions int64
	if err := f.db.Model(&store.PendingAction{}).Count(&actions).Error; err != nil {
		t.Fatal(err)
	}
	if actions != 0 || harnessCountCases(t, f.db) != 0 || f.executor.assertPlanCalls.Load() != 0 {
		t.Fatalf("dry-run 产生业务或计划门禁: actions=%d cases=%d asserts=%d", actions, harnessCountCases(t, f.db), f.executor.assertPlanCalls.Load())
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.simulated"); got != 1 {
		t.Fatalf("tool.simulated=%d", got)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("dry-run Run status=%q", got)
	}
}

func TestLoopDeniedToolPersistsFailure(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "denied-read", Name: "read_prd", Arguments: json.RawMessage(`{}`)}),
		harnessTextScript("拒绝完成"),
	})
	var policies map[string]service.ToolPolicy
	if err := json.Unmarshal([]byte(f.version.ToolPolicies), &policies); err != nil {
		t.Fatal(err)
	}
	policies["read_prd"] = service.PolicyDeny
	encoded, err := json.Marshal(policies)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&store.AgentVersion{}).Where("id = ?", f.version.ID).Update("tool_policies", string(encoded)).Error; err != nil {
		t.Fatal(err)
	}
	run := f.newRun(t, "deny", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.failed"); got != 1 {
		t.Fatalf("deny tool.failed=%d", got)
	}
	if got := f.currentRun(t, run.ID).Status; got != "succeeded" {
		t.Fatalf("deny 后 Run status=%q", got)
	}
}

func TestLoopCancellationTakesPrecedenceOverToolExecution(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{harnessToolScript(modelgateway.ToolCall{
		ID: "cancelled-create", Name: "create_case", Arguments: json.RawMessage(`{"title":"cancel","project_id":"1"}`),
	})})
	run := f.newRun(t, "工具前取消", false)
	f.seedExecutedPlan(t, run.ID)
	if err := f.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Updates(map[string]any{"cancel_requested": true, "status": "cancelling"}).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = f.runner.Run(ctx, run.ID)
	if got := harnessCountCases(t, f.db); got != 0 {
		t.Fatalf("取消 Run 写入 test_cases=%d", got)
	}
	if len(f.mock.Requests()) != 0 {
		t.Fatal("取消 Run 仍调用模型")
	}
}
