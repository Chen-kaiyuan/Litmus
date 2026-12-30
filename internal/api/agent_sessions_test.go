package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/harness"
	"github.com/Chen-kaiyuan/Litmus/internal/mcp"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func caseDesignerToolScript(id, name string, args any) modelgateway.Script {
	raw, _ := json.Marshal(args)
	return modelgateway.Script{Events: []modelgateway.StreamEvent{{Type: modelgateway.StreamToolCall, ToolCall: &modelgateway.ToolCall{ID: id, Name: name, Arguments: raw}}}}
}

func caseDesignerTextScript(text string) modelgateway.Script {
	return modelgateway.Script{Events: []modelgateway.StreamEvent{{Type: modelgateway.StreamTextDelta, Text: text}}}
}

func (f *caseDesignerAPIFixture) pendingActions(t *testing.T, sessionID Id) []PendingActionInfo {
	t.Helper()
	w := doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/agent-sessions/%d/pending-actions", sessionID), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("读取审批状态=%d body=%s", w.Code, w.Body.String())
	}
	var response []PendingActionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func (f *caseDesignerAPIFixture) decide(t *testing.T, action PendingActionInfo, decision string, draft bool) {
	t.Helper()
	resource := "pending-actions"
	if draft {
		resource = "case-drafts"
	}
	body := fmt.Sprintf(`{"decision":%q,"revision":%d,"args_sha256":%q}`, decision, action.Revision, action.ArgsSha256)
	w := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/%s/%d/decisions", resource, action.Id), body, cookieHeader(f.admin))
	if w.Code != http.StatusNoContent && w.Code != http.StatusOK {
		t.Fatalf("审批 %d 状态=%d body=%s", action.Id, w.Code, w.Body.String())
	}
}

func (f *caseDesignerAPIFixture) resume(t *testing.T, action PendingActionInfo) store.AgentRun {
	t.Helper()
	if err := f.runner.ResumeDecided(int64(action.Id)); err != nil {
		t.Fatalf("resume Run: %v", err)
	}
	var run store.AgentRun
	if err := f.db.First(&run, int64(action.RunId)).Error; err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *caseDesignerAPIFixture) onePending(t *testing.T, sessionID Id, toolName string, diag ...string) PendingActionInfo {
	t.Helper()
	actions := f.pendingActions(t, sessionID)
	for _, action := range actions {
		if action.ToolName == PendingActionInfoToolName(toolName) && action.Status == "pending" {
			return action
		}
	}
	t.Fatalf("没有 %s pending action: %+v %v", toolName, actions, diag)
	return PendingActionInfo{}
}

func TestCaseDesignerHTTPVerticalSliceAndRegistryRotation(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	createArgs := map[string]any{
		"project_id": fmt.Sprint(f.project.Id), "module_id": fmt.Sprint(f.module.ID), "title": "正确凭据登录成功",
		"priority": "P1", "steps": []map[string]any{{"step": "输入正确凭据并登录", "expected": "进入首页"}},
	}
	planArgs := map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"module_id": fmt.Sprint(f.module.ID), "scope": "登录"}}}
	f.gateway.SetScripts([]modelgateway.Script{
		caseDesignerToolScript("unplanned-create", "create_case", createArgs),
		caseDesignerToolScript("plan-one", "propose_plan", planArgs),
		caseDesignerToolScript("case-one", "create_case", createArgs),
		caseDesignerTextScript("第一份计划已完成"),
		caseDesignerToolScript("plan-two", "propose_plan", planArgs),
		caseDesignerTextScript("第二个 Run 已完成"),
	})
	run := f.createRun(t, session.Id, "生成登录用例", false, nil)
	stored := f.dispatch(t, run.Id)
	if stored.Status != "waiting_approval" {
		t.Fatalf("首次 Run 状态=%s error=%s", stored.Status, stored.ErrorMessage)
	}
	if actions := f.pendingActions(t, session.Id); len(actions) != 1 || actions[0].ToolName != "propose_plan" {
		t.Fatalf("无计划 create_case 不得留下写审批: %+v", actions)
	}
	var failedEvents, cases int64
	if err := f.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.Id, "tool.failed").Count(&failedEvents).Error; err != nil {
		t.Fatal(err)
	}
	if failedEvents != 1 {
		t.Fatalf("无计划 create_case tool.failed=%d, want 1", failedEvents)
	}
	plan := f.onePending(t, session.Id, "propose_plan")
	f.decide(t, plan, "approved", false)
	stored = f.resume(t, plan)
	if stored.Status != "waiting_approval" {
		t.Fatalf("批准计划后状态=%s error=%s", stored.Status, stored.ErrorMessage)
	}
	createAction := f.onePending(t, session.Id, "create_case")
	f.decide(t, createAction, "approved", true)
	stored = f.resume(t, createAction)
	if stored.Status != "succeeded" {
		t.Fatalf("建例完成后状态=%s error=%s", stored.Status, stored.ErrorMessage)
	}
	if err := f.db.Model(&store.TestCase{}).Where("project_id = ?", f.project.Id).Count(&cases).Error; err != nil {
		t.Fatal(err)
	}
	if cases != 1 {
		t.Fatalf("用例数=%d, want 1", cases)
	}
	var created store.TestCase
	if err := f.db.Where("project_id = ?", f.project.Id).First(&created).Error; err != nil {
		t.Fatal(err)
	}
	if created.Source == nil || *created.Source != "case_designer" || created.AgentSessionID == nil || *created.AgentSessionID != int64(session.Id) || created.AgentRunID == nil || *created.AgentRunID != int64(run.Id) || created.OriginPendingActionID == nil || *created.OriginPendingActionID != int64(createAction.Id) {
		t.Fatalf("用例来源不完整: %+v", created)
	}
	retried, err := f.designer.ExecuteApprovedCreate(context.Background(), int64(createAction.Id), stored.FencingToken)
	if err != nil || retried.ID != created.ID {
		t.Fatalf("执行重试未返回原用例: %+v err=%v", retried, err)
	}
	if err := f.db.Model(&store.TestCase{}).Where("origin_pending_action_id = ?", createAction.Id).Count(&cases).Error; err != nil || cases != 1 {
		t.Fatalf("重试产生重复用例 count=%d err=%v", cases, err)
	}
	for _, action := range []PendingActionInfo{plan, createAction} {
		var count int64
		if err := f.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ? AND json_extract(payload_json, '$.action_id') = ?", run.Id, "tool.completed", action.Id).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("action %d tool.completed=%d, want 1", action.Id, count)
		}
	}
	var artifacts int64
	if err := f.db.Model(&store.AgentSessionFile{}).Where("run_id = ? AND file_name = ?", run.Id, "case-review.json").Count(&artifacts).Error; err != nil || artifacts != 1 {
		t.Fatalf("case-review 产物=%d err=%v", artifacts, err)
	}

	newFormat, newModel, newURL, newKey := "openai-responses", "registry-model-v2", "https://new-models.example/v1", "key-two"
	identity := &service.Identity{UserID: adminUserID(t, f.db), IsAdmin: true, Source: service.SourceWeb}
	if _, err := f.settings.UpdateAIModel(identity, f.model.ID, service.AIModelPatch{APIFormat: &newFormat, ModelID: &newModel, BaseURL: &newURL, APIKey: &newKey}); err != nil {
		t.Fatalf("轮换 registry: %v", err)
	}
	second := f.createRun(t, session.Id, "继续检查", false, nil)
	secondStored := f.dispatch(t, second.Id)
	if secondStored.Status != "waiting_approval" {
		t.Fatalf("第二个 Run 状态=%s error=%s", secondStored.Status, secondStored.ErrorMessage)
	}
	if secondStored.ModelRuntimeSnapshot != stored.ModelRuntimeSnapshot {
		t.Fatalf("钉版模型快照被 registry 更新污染:\n%s\n%s", stored.ModelRuntimeSnapshot, secondStored.ModelRuntimeSnapshot)
	}
	if secondStored.CredentialSHA256 == "" || secondStored.CredentialSHA256 == stored.CredentialSHA256 {
		t.Fatalf("第二个 Run 未使用轮换后的 Key: old=%q new=%q", stored.CredentialSHA256, secondStored.CredentialSHA256)
	}
	secondPlan := f.onePending(t, session.Id, "propose_plan")
	f.decide(t, secondPlan, "approved", false)
	secondStored = f.resume(t, secondPlan)
	if secondStored.Status != "succeeded" {
		t.Fatalf("第二个 Run 最终状态=%s error=%s", secondStored.Status, secondStored.ErrorMessage)
	}
	if calls := f.figma.calls.Load(); calls != 1 {
		t.Fatalf("跨 Run Figma 读取次数=%d, want 1", calls)
	}
}

func caseDesignerPendingPlanFixture(t *testing.T) (*caseDesignerAPIFixture, AgentSessionInfo, RunInfo, PendingActionInfo) {
	t.Helper()
	f := newCaseDesignerAPIFixture(t, nil)
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	planArgs := map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"module_id": fmt.Sprint(f.module.ID), "scope": "登录"}}}
	f.gateway.SetScripts([]modelgateway.Script{caseDesignerToolScript("lifecycle-plan", "propose_plan", planArgs)})
	run := f.createRun(t, session.Id, "生命周期", false, nil)
	f.dispatch(t, run.Id)
	return f, session, run, f.onePending(t, session.Id, "propose_plan")
}

func TestCaseDesignerRevisionSupersedesPendingAndApprovedActions(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	planArgs := map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"module_id": fmt.Sprint(f.module.ID), "scope": "登录"}}}
	createArgs := map[string]any{"project_id": fmt.Sprint(f.project.Id), "module_id": fmt.Sprint(f.module.ID), "title": "修订前用例", "priority": "P1", "steps": []map[string]any{{"step": "登录", "expected": "成功"}}}
	planScript := caseDesignerToolScript("revision-plan", "propose_plan", planArgs)
	createA := caseDesignerToolScript("revision-create-a", "create_case", createArgs)
	createB := caseDesignerToolScript("revision-create-b", "create_case", createArgs)
	combined := modelgateway.Script{Events: append(append([]modelgateway.StreamEvent{}, createA.Events...), createB.Events...)}
	f.gateway.SetScripts([]modelgateway.Script{planScript, combined, caseDesignerToolScript("revision-create-c", "create_case", createArgs), caseDesignerTextScript("修订完成")})
	oldRun := f.createRun(t, session.Id, "初稿", false, nil)
	f.dispatch(t, oldRun.Id)
	plan := f.onePending(t, session.Id, "propose_plan")
	f.decide(t, plan, "approved", false)
	f.resume(t, plan)
	actions := f.pendingActions(t, session.Id)
	var drafts []PendingActionInfo
	for _, action := range actions {
		if action.ToolName == "create_case" && action.Status == "pending" {
			drafts = append(drafts, action)
		}
	}
	if len(drafts) != 2 {
		t.Fatalf("预期两个待审批草稿, got %+v", actions)
	}
	f.decide(t, drafts[0], "approved", true)
	revision := f.createRun(t, session.Id, "请修改用例", false, &drafts[0].Id)
	for _, old := range []PendingActionInfo{drafts[0], drafts[1]} {
		var action store.PendingAction
		if err := f.db.First(&action, old.Id).Error; err != nil {
			t.Fatal(err)
		}
		if action.Status != "superseded" {
			t.Fatalf("旧 action %d 状态=%s, want superseded", old.Id, action.Status)
		}
	}
	newStored := f.dispatch(t, revision.Id)
	if newStored.Status != "waiting_approval" {
		var events []store.AgentEvent
		if err := f.db.Where("run_id = ?", revision.Id).Order("seq ASC").Find(&events).Error; err != nil {
			t.Fatal(err)
		}
		t.Fatalf("revision Run 状态=%s error=%s actions=%+v model_requests=%d events=%+v", newStored.Status, newStored.ErrorMessage, f.pendingActions(t, session.Id), len(f.gateway.Requests()), events)
	}
	newDraft := f.onePending(t, session.Id, "create_case")
	if newDraft.Revision != 2 || newDraft.RunId != revision.Id {
		t.Fatalf("追问 action revision=%d run=%d, want 2/%d", newDraft.Revision, newDraft.RunId, revision.Id)
	}
	f.decide(t, newDraft, "approved", true)
	newStored = f.resume(t, newDraft)
	if newStored.Status != "succeeded" {
		t.Fatalf("revision 最终状态=%s error=%s", newStored.Status, newStored.ErrorMessage)
	}
}

func TestCaseDesignerExpiredPlanAndCreateCannotExecute(t *testing.T) {
	t.Run("plan", func(t *testing.T) {
		f, session, run, plan := caseDesignerPendingPlanFixture(t)
		if err := f.actions.ExpirePending(time.Now().Add(2 * time.Hour)); err != nil {
			t.Fatal(err)
		}
		var action store.PendingAction
		if err := f.db.First(&action, plan.Id).Error; err != nil {
			t.Fatal(err)
		}
		if action.Status != "expired" {
			t.Fatalf("计划审批状态=%s, want expired", action.Status)
		}
		if _, err := f.designer.ExecuteApprovedPlan(context.Background(), int64(plan.Id), 1); err == nil {
			t.Fatal("expired 计划仍能执行")
		}
		var cases int64
		if err := f.db.Model(&store.TestCase{}).Where("project_id = ?", f.project.Id).Count(&cases).Error; err != nil || cases != 0 {
			t.Fatalf("expired 计划产生用例=%d err=%v session=%d run=%d", cases, err, session.Id, run.Id)
		}
	})
	t.Run("create", func(t *testing.T) {
		f, session, run, plan := caseDesignerPendingPlanFixture(t)
		createArgs := map[string]any{"project_id": fmt.Sprint(f.project.Id), "module_id": fmt.Sprint(f.module.ID), "title": "到期用例", "priority": "P1", "steps": []map[string]any{{"step": "登录", "expected": "成功"}}}
		f.gateway.SetScripts([]modelgateway.Script{caseDesignerToolScript("lifecycle-create", "create_case", createArgs)})
		f.decide(t, plan, "approved", false)
		f.resume(t, plan)
		create := f.onePending(t, session.Id, "create_case")
		var storedRun store.AgentRun
		if err := f.db.First(&storedRun, run.Id).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.actions.ExpirePending(time.Now().Add(2 * time.Hour)); err != nil {
			t.Fatal(err)
		}
		var action store.PendingAction
		if err := f.db.First(&action, create.Id).Error; err != nil {
			t.Fatal(err)
		}
		if action.Status != "expired" {
			t.Fatalf("建例审批状态=%s, want expired", action.Status)
		}
		if _, err := f.designer.ExecuteApprovedCreate(context.Background(), int64(create.Id), storedRun.FencingToken); err == nil {
			t.Fatal("expired 建例仍能执行")
		}
		var cases int64
		if err := f.db.Model(&store.TestCase{}).Where("project_id = ?", f.project.Id).Count(&cases).Error; err != nil || cases != 0 {
			t.Fatalf("expired 建例产生用例=%d err=%v", cases, err)
		}
	})
}

func TestCaseDesignerCancelClosesApprovedUnexecutedAction(t *testing.T) {
	f, session, _, plan := caseDesignerPendingPlanFixture(t)
	f.decide(t, plan, "approved", false)
	w := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/agent-sessions/%d/cancel", session.Id), `{}`, cookieHeader(f.admin))
	if w.Code != http.StatusAccepted {
		t.Fatalf("取消 Run 状态=%d body=%s", w.Code, w.Body.String())
	}
	var cancelled RunInfo
	if err := json.Unmarshal(w.Body.Bytes(), &cancelled); err != nil || !cancelled.CancelRequested {
		t.Fatalf("取消响应错误: %+v err=%v", cancelled, err)
	}
	var action store.PendingAction
	if err := f.db.First(&action, plan.Id).Error; err != nil {
		t.Fatal(err)
	}
	if action.Status == "approved" || action.Status == "pending" || action.Status == "executed" {
		t.Fatalf("取消未关闭 approved action: %s", action.Status)
	}
	if _, err := f.designer.ExecuteApprovedPlan(context.Background(), int64(plan.Id), 1); err == nil {
		t.Fatal("取消后的 approved action 仍能执行")
	}
}

func TestUniversalSessionIgnoresCaseDesignerSwitchAndKeepsHistory(t *testing.T) {
	f, session, _, _ := caseDesignerPendingPlanFixture(t)
	w := doJSON(t, f.engine, http.MethodPatch, fmt.Sprintf("/api/v1/projects/%d", f.project.Id), `{"case_designer_enabled":false}`, cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("关闭开关状态=%d body=%s", w.Code, w.Body.String())
	}
	var storedSession store.AgentSession
	if err := f.db.First(&storedSession, int64(session.Id)).Error; err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"agent_id":"%d","client_request_id":"disabled-session","prd_source":"none"}`, storedSession.AgentID)
	w = doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/agent-sessions", f.project.Id), body, cookieHeader(f.admin))
	if w.Code != http.StatusCreated {
		t.Fatalf("通用 Session 不应受 Case Designer 开关限制: %d %s", w.Code, w.Body.String())
	}
	var universalSession AgentSessionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &universalSession); err != nil {
		t.Fatal(err)
	}
	body = `{"client_request_id":"disabled-run","input":"通用运行","dry_run":false}`
	w = doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/agent-sessions/%d/runs", universalSession.Id), body, cookieHeader(f.admin))
	if w.Code != http.StatusAccepted {
		t.Fatalf("通用 Run 不应受 Case Designer 开关限制: %d %s", w.Code, w.Body.String())
	}
	w = doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/agent-sessions/%d", session.Id), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("关闭后历史 Session 不可读: %d %s", w.Code, w.Body.String())
	}
}

func TestCaseDesignerRestoreApprovedAfterPATRevokedMakesNoDomainWrites(t *testing.T) {
	for _, mode := range []string{"recover-startup", "resume-decided"} {
		t.Run(mode, func(t *testing.T) {
			f := newCaseDesignerAPIFixture(t, nil)
			agent := f.createAgent(t)
			session := f.createSession(t, agent.Id)
			planArgs := map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"module_id": fmt.Sprint(f.module.ID), "scope": "登录"}}}
			f.gateway.SetScripts([]modelgateway.Script{caseDesignerToolScript("pat-plan", "propose_plan", planArgs)})
			auth := service.New(f.db)
			userID := adminUserID(t, f.db)
			pat, rawToken, err := auth.CreatePAT(userID, "case-designer-run", []string{"cases:write", "knowledge:read"})
			if err != nil || rawToken == "" {
				t.Fatalf("创建 PAT: %v", err)
			}
			principal := service.PrincipalRef{Source: service.SourceAPI, UserID: userID, PATID: pat.ID}
			patIdentity, err := f.identities.Resolve(context.Background(), principal)
			if err != nil {
				t.Fatal(err)
			}
			run, err := f.runs.Create(patIdentity, service.CreateAgentRunInput{SessionID: int64(session.Id), Input: "PAT 发起运行", ClientRequestID: "pat-run-restart"})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.runner.Run(context.Background(), run.ID); err != nil {
				t.Fatal(err)
			}
			pending := f.onePending(t, session.Id, "propose_plan")
			f.decide(t, pending, "approved", false)
			beforeModelCalls := len(f.gateway.Requests())
			if err := auth.RevokePAT(userID, pat.ID); err != nil {
				t.Fatal(err)
			}
			if mode == "recover-startup" {
				restarted := f.restartedRunner(t)
				defer func() {
					cctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
					defer stop()
					_ = restarted.Close(cctx)
				}()
				if err := restarted.RecoverStartup(context.Background()); err != nil {
					t.Fatalf("全新 Runner 启动恢复: %v", err)
				}
			} else {
				restarted, err := harness.NewRunner(harness.RunnerConfig{
					DB: f.db, Gateways: caseDesignerMockResolver{factory: f.factory, gateway: f.gateway}, Identities: f.identities,
					Tools: runnerToolsForFixture(t, f), Actions: f.actions, Cases: f.designer, Events: f.events, Runs: f.runs,
					OwnerID: "pat-restart-owner",
				})
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					cctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
					defer stop()
					_ = restarted.Close(cctx)
				}()
				// 仅将持久租约转交给新 Runner 实例，不预先关闭任何 Action，再单独调用 ResumeDecided。
				if err := f.db.Model(&store.AgentRun{}).Where("id = ?", run.ID).Update("lease_owner", "pat-restart-owner").Error; err != nil {
					t.Fatal(err)
				}
				_ = restarted.ResumeDecided(int64(pending.Id))
			}
			var storedRun store.AgentRun
			var storedAction store.PendingAction
			if err := f.db.First(&storedRun, run.ID).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.db.First(&storedAction, pending.Id).Error; err != nil {
				t.Fatal(err)
			}
			if storedRun.Status != "failed" || storedAction.Status != "failed" {
				t.Fatalf("PAT 撤销后未安全失败关闭 run=%s action=%s", storedRun.Status, storedAction.Status)
			}
			var cases, artifacts int64
			if err := f.db.Model(&store.TestCase{}).Where("project_id = ?", f.project.Id).Count(&cases).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.db.Model(&store.AgentSessionFile{}).Where("session_id = ? AND kind = ?", session.Id, "artifact").Count(&artifacts).Error; err != nil {
				t.Fatal(err)
			}
			if cases != 0 || artifacts != 0 {
				t.Fatalf("恢复产生业务写入 cases=%d artifacts=%d", cases, artifacts)
			}
			if after := len(f.gateway.Requests()); after != beforeModelCalls {
				t.Fatalf("身份恢复拒绝后仍调用外部模型 before=%d after=%d", beforeModelCalls, after)
			}
		})
	}
}

func TestCaseDesignerProjectSwitchRequiresGlobalAdmin(t *testing.T) {
	f, _, _, _ := caseDesignerPendingPlanFixture(t)
	createUserAs(t, f.engine, f.admin, "designer-member", "普通成员")
	member := login(t, f.engine, "designer-member", userPassword)
	w := doJSON(t, f.engine, http.MethodPatch, fmt.Sprintf("/api/v1/projects/%d", f.project.Id), `{"case_designer_enabled":false}`, cookieHeader(member))
	if w.Code != http.StatusForbidden {
		t.Fatalf("普通成员修改开关状态=%d body=%s", w.Code, w.Body.String())
	}
	var enabled bool
	if err := f.db.Table("projects").Where("id = ?", f.project.Id).Select("case_designer_enabled").Scan(&enabled).Error; err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Fatal("普通成员的失败请求仍修改了项目开关")
	}
}

func TestCaseDesignerListAgentSessionsLegacyAndStatusFilter(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	f.gateway.SetScripts([]modelgateway.Script{caseDesignerTextScript("Agent Session 完成")})
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	run := f.createRun(t, session.Id, "生成完成", false, nil)
	stored := f.dispatch(t, run.Id)
	if stored.Status != "succeeded" {
		t.Fatalf("Run 状态=%s error=%s", stored.Status, stored.ErrorMessage)
	}

	legacyGen := store.AIGenerationSession{
		ProjectID: int64(f.project.Id), CreatedBy: adminUserID(t, f.db),
		PRDSource: "text", PRDContent: "历史 PRD", Status: service.GenStatusPlanReview,
		ProviderType: "mock", Model: "mock",
	}
	if err := f.db.Create(&legacyGen).Error; err != nil {
		t.Fatal(err)
	}
	legacyAnalysis := store.CodeAnalysis{
		ProjectID: int64(f.project.Id), CreatedBy: adminUserID(t, f.db),
		MRTitle: "历史代码分析", Status: service.AnalysisStatusDone,
	}
	if err := f.db.Create(&legacyAnalysis).Error; err != nil {
		t.Fatal(err)
	}

	w := doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/projects/%d/agent-sessions", f.project.Id), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("列表状态=%d body=%s", w.Code, w.Body.String())
	}
	var listBody struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	bySource := map[string][]map[string]any{}
	for _, item := range listBody.Items {
		source, ok := item["source"].(string)
		if !ok || source == "" {
			t.Fatalf("列表项 source 缺失或 null: %+v", item)
		}
		bySource[source] = append(bySource[source], item)
	}
	if len(bySource["generation"]) != 1 || bySource["generation"][0]["legacy_id"] == nil {
		t.Fatalf("缺少 generation Legacy 项: %+v", bySource)
	}
	if bySource["generation"][0]["source"] != "generation" {
		t.Fatalf("generation 判别字段错误: %+v", bySource["generation"][0])
	}
	if len(bySource["code_analysis"]) != 1 || bySource["code_analysis"][0]["legacy_id"] == nil {
		t.Fatalf("缺少 code_analysis Legacy 项: %+v", bySource)
	}
	if bySource["code_analysis"][0]["source"] != "code_analysis" {
		t.Fatalf("code_analysis 判别字段错误: %+v", bySource["code_analysis"][0])
	}

	// include_legacy=false 只保留 Agent Session。
	w = doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/projects/%d/agent-sessions?include_legacy=false", f.project.Id), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("include_legacy=false 状态=%d", w.Code)
	}
	listBody.Items = nil
	if err := json.Unmarshal(w.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	for _, item := range listBody.Items {
		if item["source"] != "agent" {
			t.Fatalf("include_legacy=false 混入非 agent 项: %+v", item)
		}
	}

	// status=completed 能查到刚成功的 Agent Session，且响应状态为 completed。
	w = doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/projects/%d/agent-sessions?status=completed", f.project.Id), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("status=completed 状态=%d body=%s", w.Code, w.Body.String())
	}
	listBody.Items = nil
	if err := json.Unmarshal(w.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	foundAgent := false
	for _, item := range listBody.Items {
		if item["source"] == "agent" {
			foundAgent = true
			if item["status"] != "completed" {
				t.Fatalf("Agent Session status=%v, want completed", item["status"])
			}
			if item["agent_name"] != "Case Designer" || item["title"] == "" || item["model"] == "" {
				t.Fatalf("工作台列表缺少 Agent/标题/模型摘要: %+v", item)
			}
			if count, ok := item["message_count"].(float64); !ok || count < 1 {
				t.Fatalf("工作台列表缺少真实消息数: %+v", item)
			}
		}
	}
	if !foundAgent {
		t.Fatalf("status=completed 未找到刚成功的 Agent Session: %+v", listBody.Items)
	}

	// 详情接口对成功 Session 也应返回 completed。
	w = doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/agent-sessions/%d", session.Id), "", cookieHeader(f.admin))
	var detail AgentSessionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if string(detail.Status) != "completed" {
		t.Fatalf("详情 Session status=%s, want completed", detail.Status)
	}
}

func TestCaseDesignerRunInfoUsesRunStartedEventAndSanitizesDrafts(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	f.gateway.SetScripts([]modelgateway.Script{caseDesignerTextScript("ok")})
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	run := f.createRun(t, session.Id, "started_at 验证", false, nil)
	// queued Run 未启动，started_at 应为 nil。
	var queuedRow store.AgentRun
	if err := f.db.First(&queuedRow, run.Id).Error; err != nil {
		t.Fatal(err)
	}
	queuedInfo, err := f.srv.runInfoOf(&queuedRow)
	if err != nil {
		t.Fatal(err)
	}
	if queuedInfo.StartedAt != nil {
		t.Fatalf("queued 未启动 Run 的 started_at 应为 nil, got %v", queuedInfo.StartedAt)
	}
	stored := f.dispatch(t, run.Id)
	info, err := f.srv.runInfoOf(&stored)
	if err != nil {
		t.Fatal(err)
	}
	var startedEvent store.AgentEvent
	if err := f.db.Where("run_id = ? AND type = ?", run.Id, "run.started").Order("seq ASC").First(&startedEvent).Error; err != nil {
		t.Fatal(err)
	}
	if info.StartedAt == nil || !info.StartedAt.Equal(startedEvent.CreatedAt) {
		t.Fatalf("started_at=%v, want 最早 run.started created_at=%v", info.StartedAt, startedEvent.CreatedAt)
	}

	// M4：caseDraftViewOf 解析失败返回错误而不是零值草稿。
	badDraft := store.PendingAction{ArgsJSON: "{broken-json"}
	if _, err := caseDraftViewOf(service.CaseDraftView{Action: badDraft}); err == nil {
		t.Fatal("损坏 args_json 的草稿应返回错误")
	}
}

func TestCaseDesignerLegacyDetailRemainsOnV1(t *testing.T) {
	engine, _, _, _, tester, _, _, _, project := genFixture(t, []string{testPlanFenced}, nil, nil)
	legacy := startGeneration(t, engine, tester, project.Id, "Legacy PRD 仍走 V1")
	detail := getGenerationDetail(t, engine, tester, legacy.Id)
	if detail.Id != legacy.Id {
		t.Fatalf("Legacy 详情 ID=%s, want %s", detail.Id, legacy.Id)
	}
}

func uploadCaseDesignerFile(t *testing.T, engine *gin.Engine, sessionID Id, cookie *http.Cookie, name string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/agent-sessions/%d/files", sessionID), &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.AddCookie(cookie)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, req)
	return response
}

func startFixtureDispatcher(t *testing.T, runner *harness.Runner) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	runner.StartDispatcher(ctx)
	t.Cleanup(func() {
		cancel()
		closeCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = runner.Close(closeCtx)
	})
}

func wireFixtureRunnerCallbacks(f *caseDesignerAPIFixture) {
	f.srv.OnActionDecided = f.runner.NotifyDecided
	f.srv.OnRunCancel = f.runner.CancelRun
	f.srv.OnRunCreated = func(runID int64) {
		_ = f.runner.Start(runID)
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, description string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("超时未满足条件: %s", description)
}

func TestCaseDesignerHTTPApproveAndRejectWithRealDispatcher(t *testing.T) {
	for _, tc := range []struct {
		name     string
		decision string
	}{
		{name: "approve", decision: "approved"},
		{name: "reject", decision: "rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCaseDesignerAPIFixture(t, nil)
			f.gateway.SetScripts([]modelgateway.Script{
				caseDesignerToolScript("disp-plan-"+tc.name, "propose_plan", map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"scope": "登录"}}}),
				caseDesignerTextScript("调度器恢复已完成"),
			})
			wireFixtureRunnerCallbacks(f)
			startFixtureDispatcher(t, f.runner)
			agent := f.createAgent(t)
			session := f.createSession(t, agent.Id)
			run := f.createRun(t, session.Id, "通过 HTTP 创建并自动调度", false, nil)
			waitForCondition(t, 5*time.Second, "出现 pending 计划审批", func() bool {
				for _, action := range f.pendingActions(t, session.Id) {
					if action.Status == "pending" {
						return true
					}
				}
				return false
			})
			action := f.onePending(t, session.Id, "propose_plan")
			f.decide(t, action, tc.decision, false)
			waitForCondition(t, 5*time.Second, "Run 到达 succeeded", func() bool {
				var stored store.AgentRun
				return f.db.First(&stored, run.Id).Error == nil && stored.Status == "succeeded"
			})
			var sessionRow store.AgentSession
			if err := f.db.First(&sessionRow, session.Id).Error; err != nil {
				t.Fatal(err)
			}
			if sessionRow.Status != "completed" {
				t.Fatalf("Session 投影状态=%s, want completed", sessionRow.Status)
			}
			if got := len(f.gateway.Requests()); got != 2 {
				t.Fatalf("模型调用次数=%d, want 2（初始 + 恢复各一次）", got)
			}
			if got := f.figma.calls.Load(); got != 1 {
				t.Fatalf("Figma 上下文读取次数=%d, want 1", got)
			}
		})
	}
}

func TestCaseDesignerRejectedDecisionCrashRecoveredByStartupReconcileAndDispatcher(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	f.gateway.SetScripts([]modelgateway.Script{
		caseDesignerToolScript("crash-reject-plan", "propose_plan", map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"scope": "登录"}}}),
		caseDesignerTextScript("崩溃兜底恢复完成"),
	})
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	run := f.createRun(t, session.Id, "原 Runner 等待审批", false, nil)
	f.dispatch(t, run.Id)
	action := f.onePending(t, session.Id, "propose_plan")
	actor, err := f.identities.Resolve(context.Background(), service.PrincipalRef{
		Source: service.SourceWeb, UserID: adminUserID(t, f.db), SessionID: sessionIDOfAdmin(t, f.db),
	})
	if err != nil {
		t.Fatal(err)
	}
	// 直接提交 Decide 而不发送 NotifyDecided，模拟进程在提交后、通知前崩溃。
	if err := f.actions.Decide(actor, int64(action.Id), service.DecisionInput{
		Decision: "rejected", Revision: action.Revision, ArgsSHA256: action.ArgsSha256,
	}); err != nil {
		t.Fatal(err)
	}
	closeCtx, stopClose := context.WithTimeout(context.Background(), 3*time.Second)
	_ = f.runner.Close(closeCtx)
	stopClose()
	if before := len(f.gateway.Requests()); before != 1 {
		t.Fatalf("原 Runner 关闭前模型调用=%d, want 1", before)
	}

	restarted := f.restartedRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		cctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = restarted.Close(cctx)
	}()
	if err := restarted.ReconcileStartup(context.Background()); err != nil {
		t.Fatal(err)
	}
	restarted.StartDispatcher(ctx)
	waitForCondition(t, 5*time.Second, "新 Runner 启动接管后 dispatcher 兜底恢复 rejected Run", func() bool {
		var stored store.AgentRun
		return f.db.First(&stored, run.Id).Error == nil && stored.Status == "succeeded"
	})
	// 再经过多个扫描周期，确认不会重复触发模型。
	time.Sleep(1200 * time.Millisecond)
	if got := len(f.gateway.Requests()); got != 2 {
		t.Fatalf("模型调用次数=%d, want 2（仅兜底恢复一次）", got)
	}
	var failedCount int64
	if err := f.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.Id, "tool.failed").Count(&failedCount).Error; err != nil {
		t.Fatal(err)
	}
	if failedCount != 1 {
		t.Fatalf("rejected tool.failed 事件=%d, want 1", failedCount)
	}
}

func sessionIDOfAdmin(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var s store.Session
	if err := db.Where("user_id = ?", adminUserID(t, db)).First(&s).Error; err != nil {
		t.Fatal(err)
	}
	return s.ID
}

func TestCaseDesignerHTTPRejectDoesNotRepeatModelAfterResult(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	f.gateway.SetScripts([]modelgateway.Script{
		caseDesignerToolScript("rej-old", "propose_plan", map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"scope": "A"}}}),
		caseDesignerToolScript("rej-second", "propose_plan", map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"scope": "B"}}}),
		caseDesignerTextScript("第二轮处理"),
	})
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	run := f.createRun(t, session.Id, "拒绝后再次等待", false, nil)
	f.dispatch(t, run.Id)
	oldAction := f.onePending(t, session.Id, "propose_plan")
	actor, err := f.identities.Resolve(context.Background(), service.PrincipalRef{
		Source: service.SourceWeb, UserID: adminUserID(t, f.db), SessionID: sessionIDOfAdmin(t, f.db),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.actions.Decide(actor, int64(oldAction.Id), service.DecisionInput{Decision: "rejected", Revision: 1, ArgsSHA256: oldAction.ArgsSha256}); err != nil {
		t.Fatal(err)
	}
	if err := f.runner.ResumeDecided(int64(oldAction.Id)); err != nil {
		t.Fatal(err)
	}
	second := f.onePending(t, session.Id, "propose_plan", func() string {
		var ev []store.AgentEvent
		f.db.Where("run_id = ?", run.Id).Find(&ev)
		return fmt.Sprintf("%v", ev)
	}())
	if second.ToolCallId == oldAction.ToolCallId {
		t.Fatalf("应产生新的审批调用: old=%s second=%s", oldAction.ToolCallId, second.ToolCallId)
	}
	// 再次通知旧的 rejected action：此时它已有结果事件且 Run 有新 pending，绝不能唤醒模型。
	f.runner.NotifyDecided(int64(oldAction.Id))
	time.Sleep(300 * time.Millisecond)
	if got := len(f.gateway.Requests()); got != 2 {
		t.Fatalf("旧 rejected 通知导致模型重复调用: %d, want 2", got)
	}
}

type httpBlockingGateway struct {
	started  chan struct{}
	emitDone chan struct{}
	once     sync.Once
}

func (g *httpBlockingGateway) Stream(ctx context.Context, req modelgateway.Request, emit func(modelgateway.StreamEvent) error) error {
	g.once.Do(func() { close(g.started) })
	if err := emit(modelgateway.StreamEvent{Type: modelgateway.StreamTextDelta, Text: "在途首段"}); err != nil {
		return err
	}
	<-ctx.Done()
	_ = emit(modelgateway.StreamEvent{Type: modelgateway.StreamTextDelta, Text: "取消后增量"})
	close(g.emitDone)
	return ctx.Err()
}

func TestCaseDesignerHTTPCancelInflightStreamReturnsExactRun(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	gw := &httpBlockingGateway{started: make(chan struct{}), emitDone: make(chan struct{})}
	// 替换 Runner 的 GatewayResolver 以使用可控在途流 Gateway。
	runner, err := harness.NewRunner(harness.RunnerConfig{
		DB: f.db, Gateways: staticGatewayResolver{gw: gw}, Identities: f.identities, Tools: runnerToolsForFixture(t, f),
		Actions: f.actions, Cases: f.designer, Events: f.events, Runs: f.runs,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.runner = runner
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	// 快照固化发生在第一次模型调用前，构造真实 Runner 不含 MockResolver 包装，因此 gateway Stream 第一次就会进入阻塞。
	// 使用 subscribe 监听 session delta。
	liveSub := f.events.Subscribe(int64(session.Id), 32)
	defer f.events.Unsubscribe(liveSub)

	wireFixtureRunnerCallbacks(f)
	startFixtureDispatcher(t, f.runner)
	run := f.createRun(t, session.Id, "取消在途流", false, nil)
	select {
	case <-gw.started:
	case <-time.After(3 * time.Second):
		t.Fatal("模型流未启动")
	}
	w := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/agent-sessions/%d/cancel", session.Id), `{}`, cookieHeader(f.admin))
	if w.Code != http.StatusAccepted {
		t.Fatalf("HTTP 取消状态=%d body=%s", w.Code, w.Body.String())
	}
	var cancelled RunInfo
	if err := json.Unmarshal(w.Body.Bytes(), &cancelled); err != nil {
		t.Fatal(err)
	}
	if cancelled.Id != run.Id || !cancelled.CancelRequested {
		t.Fatalf("取消响应未返回刚取消的 Run: got=%+v want run=%d", cancelled, run.Id)
	}
	select {
	case <-gw.emitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP 取消未取消在途模型 Stream 的 context")
	}
	drainUntil := time.After(150 * time.Millisecond)
drain:
	for {
		select {
		case msg := <-liveSub.Events:
			if msg.Delta != nil && strings.Contains(msg.Delta.Delta, "取消后增量") {
				t.Fatalf("取消后仍发布 delta: %q", msg.Delta.Delta)
			}
		case <-drainUntil:
			break drain
		}
	}
	waitForCondition(t, 5*time.Second, "取消后 Run 到 cancelled", func() bool {
		var stored store.AgentRun
		return f.db.First(&stored, run.Id).Error == nil && stored.Status == "cancelled"
	})
}

type staticGatewayResolver struct {
	gw interface {
		Stream(context.Context, modelgateway.Request, func(modelgateway.StreamEvent) error) error
	}
}

func (r staticGatewayResolver) ResolvePinned(snapshot modelgateway.RuntimeSnapshot) (modelgateway.ResolvedRuntime, error) {
	return modelgateway.ResolvedRuntime{Gateway: r.gw, Snapshot: snapshot, CredentialSHA256: "static-cred"}, nil
}

func runnerToolsForFixture(t *testing.T, f *caseDesignerAPIFixture) *harness.ToolRegistry {
	t.Helper()
	projects := service.NewProjectService(f.db)
	catalog := mcp.New(projects, service.NewModuleService(f.db), service.NewCaseService(f.db), service.NewPlanService(f.db, nil), service.NewDefectService(f.db, service.NewHolder(service.AIRuntime{}), nil, nil), service.NewKnowledgeService(f.db), service.NewEnvService(f.db, config.SecurityConfig{}), service.NewDashboardService(f.db), mcp.AgentToolConfig{DB: f.db, Feishu: f.holders.FeishuFetch, Figma: f.holders.Figma})
	tools, err := harness.NewToolRegistryWithOptions(catalog.Definitions(), harness.ToolRegistryOptions{Identities: f.identities, Context: f.designer})
	if err != nil {
		t.Fatal(err)
	}
	return tools
}

func TestCaseDesignerSessionFileHTTPValidatesAndDownloads(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	invalid := uploadCaseDesignerFile(t, f.engine, session.Id, f.admin, "escape.exe", []byte("bad"))
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("非法文件名状态=%d body=%s", invalid.Code, invalid.Body.String())
	}
	content := []byte("session note")
	uploaded := uploadCaseDesignerFile(t, f.engine, session.Id, f.admin, "notes.txt", content)
	if uploaded.Code != http.StatusCreated {
		t.Fatalf("上传 Session 文件状态=%d body=%s", uploaded.Code, uploaded.Body.String())
	}
	if bytes.Contains(uploaded.Body.Bytes(), []byte("storage_path")) {
		t.Fatalf("上传响应泄露存储路径: %s", uploaded.Body.String())
	}
	var file SessionFileInfo
	if err := json.Unmarshal(uploaded.Body.Bytes(), &file); err != nil {
		t.Fatal(err)
	}
	w := doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/session-files/%d/content", file.Id), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), content) {
		t.Fatalf("下载状态=%d body=%q", w.Code, w.Body.Bytes())
	}
	w = doJSON(t, f.engine, http.MethodGet, fmt.Sprintf("/api/v1/agent-sessions/%d/files", session.Id), "", cookieHeader(f.admin))
	if w.Code != http.StatusOK || bytes.Contains(w.Body.Bytes(), []byte("storage_path")) {
		t.Fatalf("文件列表状态=%d body=%s", w.Code, w.Body.String())
	}
	var files []SessionFileInfo
	if err := json.Unmarshal(w.Body.Bytes(), &files); err != nil || len(files) != 1 {
		t.Fatalf("文件列表=%+v err=%v", files, err)
	}
}

func TestCaseDesignerHTTPDryRunHasNoDomainWrites(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	planArgs := map[string]any{"project_id": fmt.Sprint(f.project.Id), "modules": []map[string]any{{"module_id": fmt.Sprint(f.module.ID), "scope": "登录"}}}
	createArgs := map[string]any{"project_id": fmt.Sprint(f.project.Id), "module_id": fmt.Sprint(f.module.ID), "title": "演练用例", "priority": "P1", "steps": []map[string]any{{"step": "登录", "expected": "成功"}}}
	planScript := caseDesignerToolScript("dry-plan", "propose_plan", planArgs)
	createScript := caseDesignerToolScript("dry-create", "create_case", createArgs)
	f.gateway.SetScripts([]modelgateway.Script{
		caseDesignerToolScript("dry-prd", "read_prd", map[string]any{}),
		planScript,
		createScript,
		caseDesignerTextScript("dry-run 完成"),
	})
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	run := f.createRun(t, session.Id, "只演练", true, nil)
	stored := f.dispatch(t, run.Id)
	if stored.Status != "succeeded" {
		t.Fatalf("dry-run 状态=%s error=%s", stored.Status, stored.ErrorMessage)
	}
	var simulated int64
	if err := f.db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", run.Id, "tool.simulated").Count(&simulated).Error; err != nil {
		t.Fatal(err)
	}
	if simulated < 2 {
		t.Fatalf("dry-run 写工具 tool.simulated=%d, want >=2", simulated)
	}
	for _, table := range []string{"test_cases", "pending_actions", "agent_session_files"} {
		var count int64
		query := f.db.Table(table)
		switch table {
		case "test_cases":
			query = query.Where("project_id = ?", f.project.Id)
		case "pending_actions":
			query = query.Where("run_id = ?", run.Id)
		case "agent_session_files":
			query = query.Where("session_id = ?", session.Id)
		}
		if err := query.Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("dry-run %s 写入数=%d, want 0", table, count)
		}
	}
}

func TestCaseDesignerPRDSourceNoneCompletesWithAndWithoutDesign(t *testing.T) {
	for _, withDesign := range []bool{false, true} {
		t.Run(fmt.Sprintf("design=%t", withDesign), func(t *testing.T) {
			f := newCaseDesignerAPIFixture(t, nil)
			f.gateway.SetScripts([]modelgateway.Script{
				caseDesignerToolScript("none-read-prd", "read_prd", map[string]any{}),
				caseDesignerTextScript("基于现有输入完成设计分析"),
			})
			agent := f.createAgent(t)
			design := ""
			if withDesign {
				design = `"https://www.figma.com/design/abc123/Login?node-id=1-2"`
			} else {
				design = `null`
			}
			body := fmt.Sprintf(`{"agent_id":"%d","client_request_id":"none-session-%t","prd_source":"none","design_ref":%s}`, agent.Id, withDesign, design)
			w := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/agent-sessions", f.project.Id), body, cookieHeader(f.admin))
			if w.Code != http.StatusCreated {
				t.Fatalf("创建 none Session 状态=%d body=%s", w.Code, w.Body.String())
			}
			var session AgentSessionInfo
			if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
				t.Fatal(err)
			}
			run := f.createRun(t, session.Id, "仅根据设计/文字生成", false, nil)
			stored := f.dispatch(t, run.Id)
			if stored.Status != "succeeded" {
				t.Fatalf("prd_source=none Run 状态=%s error=%s", stored.Status, stored.ErrorMessage)
			}
			if got := f.figma.calls.Load(); withDesign && got != 1 {
				t.Fatalf("带 design_ref 时 Figma 读取次数=%d, want 1", got)
			}
		})
	}
}
