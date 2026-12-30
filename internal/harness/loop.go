package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type loopState struct {
	runner                *Runner
	run                   *store.AgentRun
	session               *store.AgentSession
	version               *store.AgentVersion
	actor                 *service.Identity
	principal             service.PrincipalRef
	runtime               modelgateway.ResolvedRuntime
	steps                 int
	pendingInstructionIDs []int64
}

type assistantEventPayload struct {
	Content   []modelgateway.ContentPart `json:"content"`
	ToolCalls []modelgateway.ToolCall    `json:"tool_calls,omitempty"`
}

type toolEventPayload struct {
	ToolCallID string                  `json:"tool_call_id"`
	ToolName   string                  `json:"tool_name"`
	ActionID   int64                   `json:"action_id,omitempty"`
	Result     modelgateway.ToolResult `json:"result"`
}

type toolRequestEventPayload struct {
	ToolCallID string          `json:"tool_call_id"`
	ToolName   string          `json:"tool_name"`
	Args       json.RawMessage `json:"args"`
}

type usageEventPayload struct {
	InputTokens       int64 `json:"input_tokens"`
	OutputTokens      int64 `json:"output_tokens"`
	TotalTokens       int64 `json:"total_tokens"`
	DeltaInputTokens  int64 `json:"delta_input_tokens"`
	DeltaOutputTokens int64 `json:"delta_output_tokens"`
}

type runInput struct {
	Input              string `json:"input"`
	DryRun             bool   `json:"dry_run"`
	RevisionOfActionID *int64 `json:"revision_of_action_id"`
}

func (s *loopState) execute(ctx context.Context) error {
	if err := s.runner.cases.EnsureContextSnapshot(ctx, s.session.ID, s.run.FencingToken); err != nil {
		return err
	}
	if err := s.runner.db.WithContext(ctx).First(s.session, s.session.ID).Error; err != nil {
		return err
	}
	var assistantMessages int64
	if err := s.runner.db.WithContext(ctx).Model(&store.AgentEvent{}).
		Where("run_id = ? AND type = ?", s.run.ID, "assistant.message").Count(&assistantMessages).Error; err != nil {
		return err
	}
	s.steps = int(assistantMessages)

	for {
		if err := s.validateActive(ctx); err != nil {
			return err
		}
		paused, err := s.reconcileLatestToolCalls(ctx)
		if err != nil {
			return err
		}
		if paused {
			return errWaitingApproval
		}
		if s.version.MaxSteps > 0 && s.steps >= s.version.MaxSteps {
			return errBudgetExceeded
		}
		s.pendingInstructionIDs = nil
		for {
			instruction, err := s.runner.instructionService().InjectNext(s.run.ID, s.run.FencingToken)
			if err != nil {
				return err
			}
			if instruction == nil {
				break
			}
			s.pendingInstructionIDs = append(s.pendingInstructionIDs, instruction.ID)
		}
		messages, err := s.rebuildMessages(ctx)
		if err != nil {
			return err
		}
		request := modelgateway.Request{
			Model: s.runtime.Snapshot.Model, Messages: messages, Tools: s.runner.tools.Specs(),
			ToolChoice: "auto", Temperature: s.runtime.Snapshot.Temperature, MaxTokens: s.version.MaxOutputTokens,
		}
		var text strings.Builder
		var calls []modelgateway.ToolCall
		var usage modelgateway.Usage
		err = s.runtime.Gateway.Stream(ctx, request, func(event modelgateway.StreamEvent) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			switch event.Type {
			case modelgateway.StreamTextDelta:
				text.WriteString(event.Text)
				s.runner.events.PublishDelta(service.AgentEventDelta{
					SessionID: s.session.ID, RunID: s.run.ID, Delta: event.Text, CreatedAt: time.Now(),
				})
			case modelgateway.StreamToolCall:
				if event.ToolCall == nil {
					return errors.New("harness: nil tool call")
				}
				call := *event.ToolCall
				call.Arguments = append(json.RawMessage(nil), event.ToolCall.Arguments...)
				calls = append(calls, call)
			case modelgateway.StreamUsage:
				if event.Usage == nil {
					return errors.New("harness: nil usage")
				}
				usage.InputTokens += event.Usage.InputTokens
				usage.OutputTokens += event.Usage.OutputTokens
				usage.TotalTokens += event.Usage.TotalTokens
			}
			return nil
		})
		if err != nil {
			if usage.InputTokens != 0 || usage.OutputTokens != 0 {
				_ = s.persistUsage(usage)
			}
			return err
		}
		if err := s.persistAssistant(text.String(), calls, usage); err != nil {
			return err
		}
		if err := s.runner.instructionService().MarkDelivered(s.run.ID, s.run.FencingToken, s.pendingInstructionIDs); err != nil {
			return err
		}
		s.pendingInstructionIDs = nil
		s.steps++
		if s.version.MaxInputTokens > 0 && s.run.InputTokens > int64(s.version.MaxInputTokens) {
			return errBudgetExceeded
		}
		if s.version.MaxOutputTokens > 0 && s.run.OutputTokens > int64(s.version.MaxOutputTokens) {
			return errBudgetExceeded
		}
		paused, err = s.processToolCalls(ctx, calls)
		if err != nil {
			return err
		}
		if paused {
			return errWaitingApproval
		}
		if len(calls) == 0 {
			instruction, err := s.runner.instructionService().InjectNext(s.run.ID, s.run.FencingToken)
			if err != nil {
				return err
			}
			if instruction != nil {
				continue
			}
			return nil
		}
	}
}

func (s *loopState) validateActive(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var current store.AgentRun
	if err := s.runner.db.WithContext(ctx).First(&current, s.run.ID).Error; err != nil {
		return err
	}
	if current.CancelRequested || current.Status == "cancelling" {
		return errRunCancelled
	}
	if current.FencingToken != s.run.FencingToken || current.LeaseOwner != s.runner.ownerID() ||
		(current.Status != "running" && current.Status != "waiting_approval") ||
		current.LeaseExpiresAt == nil || !current.LeaseExpiresAt.After(time.Now()) {
		return fmt.Errorf("%w: 模型循环 Run fencing、状态或租约失效", service.ErrConflict)
	}
	*s.run = current
	return nil
}

func (s *loopState) reconcileLatestToolCalls(ctx context.Context) (bool, error) {
	var assistant store.AgentEvent
	err := s.runner.db.WithContext(ctx).Where("run_id = ? AND type = ?", s.run.ID, "assistant.message").
		Order("seq DESC").Take(&assistant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var payload assistantEventPayload
	if err := json.Unmarshal([]byte(assistant.PayloadJSON), &payload); err != nil {
		return false, fmt.Errorf("解析持久 assistant tool calls: %w", err)
	}
	if len(payload.ToolCalls) == 0 {
		return false, nil
	}
	var resultEvents []store.AgentEvent
	if err := s.runner.db.WithContext(ctx).
		Where("run_id = ? AND seq > ? AND type IN ?", s.run.ID, assistant.Seq, []string{"tool.completed", "tool.failed", "tool.simulated"}).
		Order("seq ASC").Find(&resultEvents).Error; err != nil {
		return false, err
	}
	results := make(map[string]int, len(resultEvents))
	for _, event := range resultEvents {
		var toolPayload toolEventPayload
		if err := json.Unmarshal([]byte(event.PayloadJSON), &toolPayload); err != nil {
			return false, fmt.Errorf("解析持久工具结果: %w", err)
		}
		results[toolPayload.Result.ToolCallID]++
	}
	var actions []store.PendingAction
	if err := s.runner.db.WithContext(ctx).Where("run_id = ?", s.run.ID).Order("id ASC").Find(&actions).Error; err != nil {
		return false, err
	}
	paused := false
	for _, call := range payload.ToolCalls {
		if results[call.ID] > 1 {
			return false, fmt.Errorf("%w: 工具调用 %s 有重复结果", service.ErrConflict, call.ID)
		}
		if results[call.ID] == 1 {
			continue
		}
		action := persistedActionForCall(actions, call.ID)
		if action == nil {
			callPaused, err := s.processToolCalls(ctx, []modelgateway.ToolCall{call})
			if err != nil {
				return false, err
			}
			paused = paused || callPaused
			continue
		}
		providerCallID, err := persistedProviderCallID(*action)
		if err != nil {
			return false, err
		}
		call.ID = providerCallID
		switch action.Status {
		case "pending":
			paused = true
			s.run.Status = "waiting_approval"
		case "approved":
			actionPaused, err := s.runner.resumeApproved(ctx, s.run, s.actor, action.ID)
			if err != nil && !errors.Is(err, errApprovedActionsRemain) {
				return false, err
			}
			paused = paused || actionPaused
		case "rejected":
			result := modelgateway.ToolResult{
				ToolCallID: providerCallID, IsError: true,
				Content: "approval rejected: " + action.DecisionReason,
			}
			if err := s.appendToolEvent("tool.failed", call, result); err != nil {
				return false, err
			}
		case "executed":
			exists, err := caseDesignerEventExists(s.runner.db, s.run.ID, action.ID, "tool.completed")
			if err != nil {
				return false, err
			}
			if exists {
				continue
			}
			result, err := s.rebuildExecutedResult(*action, providerCallID)
			if err != nil {
				return false, err
			}
			if action.ToolName == "propose_plan" {
				hasPlanEvent, err := s.hasPlanApprovedEvent(action.ID)
				if err != nil {
					return false, err
				}
				if !hasPlanEvent {
					if err := s.runner.appendResumedResult(s.run, *action, result, true); err != nil {
						return false, err
					}
					continue
				}
			}
			if err := s.appendToolEvent("tool.completed", call, result); err != nil {
				return false, err
			}
		default:
			return false, fmt.Errorf("%w: 工具调用 %s 的 action 状态 %s 无法恢复", service.ErrConflict, call.ID, action.Status)
		}
	}
	return paused, nil
}

func persistedActionForCall(actions []store.PendingAction, providerCallID string) *store.PendingAction {
	for i := len(actions) - 1; i >= 0; i-- {
		if actions[i].ToolCallID == providerCallID {
			return &actions[i]
		}
	}
	for i := len(actions) - 1; i >= 0; i-- {
		callID, err := persistedProviderCallID(actions[i])
		if err == nil && callID == providerCallID {
			return &actions[i]
		}
	}
	return nil
}

func persistedProviderCallID(action store.PendingAction) (string, error) {
	var snapshot service.ApprovalSnapshot
	if err := json.Unmarshal([]byte(action.RequestSnapshotJSON), &snapshot); err != nil {
		return "", fmt.Errorf("解析持久审批快照: %w", err)
	}
	if strings.TrimSpace(snapshot.ProviderToolCallID) == "" {
		return "", fmt.Errorf("%w: action %d 缺少 provider_tool_call_id", service.ErrConflict, action.ID)
	}
	return snapshot.ProviderToolCallID, nil
}

func (s *loopState) rebuildExecutedResult(action store.PendingAction, providerCallID string) (modelgateway.ToolResult, error) {
	result := modelgateway.ToolResult{ToolCallID: providerCallID}
	switch action.ToolName {
	case "propose_plan":
		var arguments json.RawMessage
		if err := json.Unmarshal([]byte(action.ArgsJSON), &arguments); err != nil {
			return result, fmt.Errorf("解析已执行计划参数: %w", err)
		}
		content, err := json.Marshal(map[string]any{"plan": "approved", "arguments": arguments})
		if err != nil {
			return result, err
		}
		result.Content = string(content)
		return result, nil
	case "create_case":
		var created store.TestCase
		if err := s.runner.db.Where("origin_pending_action_id = ?", action.ID).Take(&created).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return result, fmt.Errorf("%w: executed create_case 缺少唯一来源用例", service.ErrConflict)
			}
			return result, err
		}
		content, err := json.Marshal(map[string]any{"case_id": created.ID, "title": created.Title})
		if err != nil {
			return result, err
		}
		result.Content = string(content)
		return result, nil
	default:
		return result, fmt.Errorf("%w: 不支持重建 executed 工具 %s", service.ErrConflict, action.ToolName)
	}
}

func (s *loopState) hasPlanApprovedEvent(actionID int64) (bool, error) {
	var events []store.AgentEvent
	if err := s.runner.db.Where("run_id = ? AND type = ?", s.run.ID, "plan.approved").Find(&events).Error; err != nil {
		return false, err
	}
	for _, event := range events {
		var payload struct {
			ActionID int64 `json:"action_id"`
		}
		if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
			return false, err
		}
		if payload.ActionID == actionID {
			return true, nil
		}
	}
	return false, nil
}

func (s *loopState) rebuildMessages(ctx context.Context) ([]modelgateway.Message, error) {
	messages := []modelgateway.Message{
		{Role: modelgateway.RoleSystem, Content: []modelgateway.ContentPart{{Type: "text", Text: s.version.SystemPrompt}}},
	}
	if s.session.SkillSnapshotJSON != "" && s.session.SkillSnapshotJSON != "[]" {
		var snapshot []service.AgentSessionSkillEntry
		if err := json.Unmarshal([]byte(s.session.SkillSnapshotJSON), &snapshot); err != nil {
			return nil, fmt.Errorf("解析 Skill 启动快照: %w", err)
		}
		ids := make([]int64, 0, len(snapshot))
		for _, entry := range snapshot {
			ids = append(ids, entry.SkillVersionID)
		}
		var versions []store.SkillVersion
		if len(ids) > 0 {
			if err := s.runner.db.WithContext(ctx).Where("id IN ?", ids).Find(&versions).Error; err != nil {
				return nil, fmt.Errorf("加载 Skill 启动快照: %w", err)
			}
		}
		byID := make(map[int64]store.SkillVersion, len(versions))
		for _, version := range versions {
			byID[version.ID] = version
		}
		for _, entry := range snapshot {
			version, ok := byID[entry.SkillVersionID]
			if !ok || version.SkillID != entry.SkillID || version.Version != entry.Version {
				return nil, fmt.Errorf("%w: Skill 启动快照版本不可用", service.ErrNotFound)
			}
			messages = append(messages, modelgateway.Message{
				Role:    modelgateway.RoleSystem,
				Content: []modelgateway.ContentPart{{Type: "text", Text: fmt.Sprintf("# Skill: %s (v%d)\n\n%s", entry.Name, entry.Version, version.ContentMD)}},
			})
		}
	}
	if s.session.ContextSnapshotJSON != "" && s.session.ContextSnapshotJSON != "{}" {
		messages = append(messages, modelgateway.Message{
			Role:    modelgateway.RoleSystem,
			Content: []modelgateway.ContentPart{{Type: "text", Text: s.session.ContextSnapshotJSON}},
		})
	}
	var events []store.AgentEvent
	if err := s.runner.db.WithContext(ctx).Where("session_id = ?", s.session.ID).Order("seq ASC").Find(&events).Error; err != nil {
		return nil, err
	}
	resolvedCalls := make(map[string]bool)
	for _, event := range events {
		if event.Type != "tool.completed" && event.Type != "tool.failed" && event.Type != "tool.simulated" {
			continue
		}
		var payload toolEventPayload
		if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
			return nil, fmt.Errorf("解析历史工具结果: %w", err)
		}
		resolvedCalls[payload.Result.ToolCallID] = true
	}
	var historicalRuns []store.AgentRun
	if err := s.runner.db.WithContext(ctx).Select("id", "status").Where("session_id = ?", s.session.ID).Find(&historicalRuns).Error; err != nil {
		return nil, err
	}
	supersededRuns := make(map[int64]bool)
	for _, run := range historicalRuns {
		if run.Status == "superseded" {
			supersededRuns[run.ID] = true
		}
	}
	var actions []store.PendingAction
	if err := s.runner.db.WithContext(ctx).Model(&store.PendingAction{}).
		Joins("JOIN agent_runs ON agent_runs.id = pending_actions.run_id").
		Where("agent_runs.session_id = ?", s.session.ID).Find(&actions).Error; err != nil {
		return nil, err
	}
	supersededCalls := make(map[string]bool)
	for _, action := range actions {
		if action.Status != "superseded" {
			continue
		}
		supersededCalls[action.ToolCallID] = true
		if providerCallID, err := persistedProviderCallID(action); err == nil {
			supersededCalls[providerCallID] = true
		}
	}
	for _, event := range events {
		switch event.Type {
		case "message.user":
			var input runInput
			if err := json.Unmarshal([]byte(event.PayloadJSON), &input); err != nil {
				return nil, fmt.Errorf("重建用户消息: %w", err)
			}
			if input.Input != "" {
				messages = append(messages, modelgateway.Message{
					Role: modelgateway.RoleUser, Content: []modelgateway.ContentPart{{Type: "text", Text: input.Input}},
				})
			}
		case "instruction.injected":
			var payload struct {
				Input string `json:"input"`
			}
			if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
				return nil, fmt.Errorf("重建补充指令: %w", err)
			}
			messages = append(messages, modelgateway.Message{Role: modelgateway.RoleUser, Content: []modelgateway.ContentPart{{Type: "text", Text: payload.Input}}})
		case "assistant.message":
			var payload assistantEventPayload
			if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
				return nil, fmt.Errorf("重建助手消息: %w", err)
			}
			calls := make([]modelgateway.ToolCall, 0, len(payload.ToolCalls))
			for _, call := range payload.ToolCalls {
				oldRunCall := event.RunID != nil && *event.RunID != s.run.ID
				if oldRunCall && !resolvedCalls[call.ID] && event.RunID != nil && supersededRuns[*event.RunID] {
					continue
				}
				calls = append(calls, call)
			}
			if len(payload.Content) == 0 && len(calls) == 0 {
				continue
			}
			messages = append(messages, modelgateway.Message{
				Role: modelgateway.RoleAssistant, Content: payload.Content, ToolCalls: calls,
			})
		case "tool.completed", "tool.failed", "tool.simulated":
			var payload toolEventPayload
			if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
				return nil, fmt.Errorf("重建工具结果: %w", err)
			}
			result := payload.Result
			messages = append(messages, modelgateway.Message{Role: modelgateway.RoleTool, ToolResult: &result})
		}
	}
	if err := validateToolMessageProtocol(messages); err != nil {
		return nil, err
	}
	return messages, nil
}

func validateToolMessageProtocol(messages []modelgateway.Message) error {
	pending := make(map[string]bool)
	for _, message := range messages {
		if message.Role == modelgateway.RoleAssistant && len(message.ToolCalls) > 0 {
			if len(pending) > 0 {
				return fmt.Errorf("%w: 历史 assistant tool calls 尚未结清", service.ErrConflict)
			}
			for _, call := range message.ToolCalls {
				if call.ID == "" || pending[call.ID] {
					return fmt.Errorf("%w: 历史 tool call ID 为空或重复", service.ErrConflict)
				}
				pending[call.ID] = true
			}
		}
		if message.Role == modelgateway.RoleTool {
			if message.ToolResult == nil || !pending[message.ToolResult.ToolCallID] {
				return fmt.Errorf("%w: 历史 tool result 没有对应未完成 call", service.ErrConflict)
			}
			delete(pending, message.ToolResult.ToolCallID)
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("%w: 实际发送历史仍有悬空 tool calls", service.ErrConflict)
	}
	return nil
}

func (s *loopState) persistAssistant(text string, calls []modelgateway.ToolCall, usage modelgateway.Usage) error {
	content := []modelgateway.ContentPart{}
	if text != "" {
		content = append(content, modelgateway.ContentPart{Type: "text", Text: text})
	}
	var committed, usageCommitted *store.AgentEvent
	err := s.runner.db.Transaction(func(tx *gorm.DB) error {
		if err := validateRunForEvent(tx, s.run); err != nil {
			return err
		}
		inputTokens := s.run.InputTokens + int64(usage.InputTokens)
		outputTokens := s.run.OutputTokens + int64(usage.OutputTokens)
		result := tx.Model(&store.AgentRun{}).
			Where("id = ? AND fencing_token = ? AND lease_owner = ? AND status IN ?", s.run.ID, s.run.FencingToken, s.run.LeaseOwner, []string{"running", "waiting_approval"}).
			Updates(map[string]any{"input_tokens": inputTokens, "output_tokens": outputTokens, "updated_at": time.Now()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: usage 写入时 Run 已变化", service.ErrConflict)
		}
		runID := s.run.ID
		var err error
		committed, err = s.runner.events.Append(tx, service.AppendEventInput{
			SessionID: s.session.ID, RunID: &runID, Type: "assistant.message",
			Payload: assistantEventPayload{Content: content, ToolCalls: calls},
		})
		if err == nil && (usage.InputTokens != 0 || usage.OutputTokens != 0 || usage.TotalTokens != 0) {
			usageCommitted, err = s.appendUsageEvent(tx, usage, inputTokens, outputTokens)
		}
		if err == nil {
			s.run.InputTokens = inputTokens
			s.run.OutputTokens = outputTokens
		}
		return err
	})
	if err == nil {
		s.runner.events.PublishCommitted(committed)
		if usageCommitted != nil {
			s.runner.events.PublishCommitted(usageCommitted)
		}
	}
	return err
}

func (s *loopState) persistUsage(usage modelgateway.Usage) error {
	var committed *store.AgentEvent
	err := s.runner.db.Transaction(func(tx *gorm.DB) error {
		if err := validateRunForEvent(tx, s.run); err != nil {
			return err
		}
		inputTokens := s.run.InputTokens + int64(usage.InputTokens)
		outputTokens := s.run.OutputTokens + int64(usage.OutputTokens)
		result := tx.Model(&store.AgentRun{}).
			Where("id = ? AND fencing_token = ? AND lease_owner = ? AND status IN ?", s.run.ID, s.run.FencingToken, s.run.LeaseOwner, []string{"running", "waiting_approval"}).
			Updates(map[string]any{"input_tokens": inputTokens, "output_tokens": outputTokens})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return service.ErrConflict
		}
		var err error
		committed, err = s.appendUsageEvent(tx, usage, inputTokens, outputTokens)
		if err == nil {
			s.run.InputTokens = inputTokens
			s.run.OutputTokens = outputTokens
		}
		return err
	})
	if err == nil {
		s.runner.events.PublishCommitted(committed)
	}
	return err
}

func (s *loopState) appendUsageEvent(tx *gorm.DB, usage modelgateway.Usage, inputTokens, outputTokens int64) (*store.AgentEvent, error) {
	runID := s.run.ID
	return s.runner.events.Append(tx, service.AppendEventInput{
		SessionID: s.session.ID, RunID: &runID, Type: "usage.updated",
		Payload: usageEventPayload{InputTokens: inputTokens, OutputTokens: outputTokens, TotalTokens: inputTokens + outputTokens, DeltaInputTokens: int64(usage.InputTokens), DeltaOutputTokens: int64(usage.OutputTokens)},
	})
}

func validateRunForEvent(tx *gorm.DB, run *store.AgentRun) error {
	return validateRunnerWriteScope(tx, run)
}

func (s *loopState) appendToolEvent(eventType string, call modelgateway.ToolCall, result modelgateway.ToolResult) error {
	var committed *store.AgentEvent
	err := s.runner.db.Transaction(func(tx *gorm.DB) error {
		if err := validateRunForEvent(tx, s.run); err != nil {
			return err
		}
		runID := s.run.ID
		var err error
		committed, err = s.runner.events.Append(tx, service.AppendEventInput{
			SessionID: s.session.ID, RunID: &runID, Type: eventType,
			Payload: toolEventPayload{ToolCallID: call.ID, ToolName: call.Name, Result: result},
		})
		return err
	})
	if err == nil {
		s.runner.events.PublishCommitted(committed)
	}
	return err
}

func (s *loopState) appendToolRequest(call modelgateway.ToolCall) error {
	var existing []store.AgentEvent
	if err := s.runner.db.Where("run_id = ? AND type = ?", s.run.ID, "tool.requested").Find(&existing).Error; err != nil {
		return err
	}
	for _, event := range existing {
		var payload toolRequestEventPayload
		if json.Unmarshal([]byte(event.PayloadJSON), &payload) == nil && payload.ToolCallID == call.ID {
			return nil
		}
	}
	var committed *store.AgentEvent
	err := s.runner.db.Transaction(func(tx *gorm.DB) error {
		if err := validateRunForEvent(tx, s.run); err != nil {
			return err
		}
		runID := s.run.ID
		var err error
		committed, err = s.runner.events.Append(tx, service.AppendEventInput{
			SessionID: s.session.ID, RunID: &runID, Type: "tool.requested",
			Payload: toolRequestEventPayload{ToolCallID: call.ID, ToolName: call.Name, Args: call.Arguments},
		})
		return err
	})
	if err == nil {
		s.runner.events.PublishCommitted(committed)
	}
	return err
}

func (s *loopState) policy(name string) service.ToolPolicy {
	policy := s.runner.tools.Policy(name)
	var pinned map[string]service.ToolPolicy
	if err := json.Unmarshal([]byte(s.version.ToolPolicies), &pinned); err == nil {
		if configured, ok := pinned[name]; ok {
			policy = configured
		}
	}
	return policy
}

func (s *loopState) processToolCalls(ctx context.Context, calls []modelgateway.ToolCall) (bool, error) {
	paused := false
	for _, call := range calls {
		if err := s.validateActive(ctx); err != nil {
			return false, err
		}
		if err := s.appendToolRequest(call); err != nil {
			return false, err
		}
		if call.Name == "propose_plan" || call.Name == "create_case" {
			scoped, err := scopeCreateCall(call, s.session.ProjectID)
			if err != nil {
				result := modelgateway.ToolResult{ToolCallID: call.ID, IsError: true, Content: errorMessage(err)}
				if eventErr := s.appendToolEvent("tool.failed", call, result); eventErr != nil {
					return false, eventErr
				}
				continue
			}
			call = scoped
		}
		policy := s.policy(call.Name)
		if policy == service.PolicyDeny {
			result := modelgateway.ToolResult{
				ToolCallID: call.ID, IsError: true,
				Content: fmt.Sprintf("Agent 策略已拒绝工具 %s", call.Name),
			}
			if err := s.appendToolEvent("tool.failed", call, result); err != nil {
				return false, err
			}
			continue
		}
		if policy == service.PolicyAsk && !s.run.DryRun {
			if call.Name == "create_case" {
				if err := s.runner.cases.AssertPlanApproved(ctx, s.session.ID); err != nil {
					result := modelgateway.ToolResult{
						ToolCallID: call.ID, IsError: true,
						Content: "create_case requires an executed propose_plan: " + errorMessage(err),
					}
					if err := s.appendToolEvent("tool.failed", call, result); err != nil {
						return false, err
					}
					continue
				}
			}
			action, err := s.requestApproval(ctx, call)
			if err != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				result := modelgateway.ToolResult{ToolCallID: call.ID, IsError: true, Content: errorMessage(err)}
				if eventErr := s.appendToolEvent("tool.failed", call, result); eventErr != nil {
					return false, eventErr
				}
				continue
			}
			if action != nil {
				paused = true
				s.run.Status = "waiting_approval"
			}
			continue
		}

		result, err := s.runner.tools.Execute(ctx, CallContext{
			Principal: s.principal, SessionID: s.session.ID, RunID: s.run.ID, DryRun: s.run.DryRun,
		}, call)
		if err := s.validateActive(ctx); err != nil {
			return false, err
		}
		eventType := "tool.completed"
		if err != nil || result.IsError {
			eventType = "tool.failed"
			result.IsError = true
			if result.ToolCallID == "" {
				result.ToolCallID = call.ID
			}
			if result.Content == "" {
				result.Content = errorMessage(err)
			}
		} else if result.Simulated {
			eventType = "tool.simulated"
		}
		if err := s.appendToolEvent(eventType, call, result); err != nil {
			return false, err
		}
	}
	return paused, nil
}

func (s *loopState) requestApproval(ctx context.Context, call modelgateway.ToolCall) (*store.PendingAction, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var input runInput
	if err := json.Unmarshal([]byte(s.run.InputJSON), &input); err != nil {
		return nil, err
	}
	if input.RevisionOfActionID != nil {
		var oldAction store.PendingAction
		if err := s.runner.db.WithContext(ctx).First(&oldAction, *input.RevisionOfActionID).Error; err == nil {
			var snapshot service.ApprovalSnapshot
			_ = json.Unmarshal([]byte(oldAction.RequestSnapshotJSON), &snapshot)
			var createdCount int64
			countErr := s.runner.db.WithContext(ctx).Model(&store.PendingAction{}).
				Where("run_id = ? AND tool_call_id = ?", s.run.ID, oldAction.ToolCallID).Count(&createdCount).Error
			if countErr == nil && createdCount == 0 && call.Name == oldAction.ToolName && snapshot.RequesterPrincipal == s.principal {
				return s.runner.actions.Revise(s.actor, *input.RevisionOfActionID, *s.run, call)
			}
		}
	}
	snapshot := service.ApprovalSnapshot{
		AgentVersionID: s.version.ID, ModelSnapshot: s.version.ModelSnapshot,
		ToolPolicies: s.version.ToolPolicies, RequesterPrincipal: s.principal, ProjectID: s.session.ProjectID,
	}
	return s.runner.actions.Request(s.actor, *s.run, call, snapshot)
}

func scopeCreateCall(call modelgateway.ToolCall, projectID int64) (modelgateway.ToolCall, error) {
	canonical, _, err := service.CanonicalArguments(call.Arguments)
	if err != nil {
		return call, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(canonical)))
	decoder.UseNumber()
	var arguments map[string]any
	if err := decoder.Decode(&arguments); err != nil {
		return call, err
	}
	arguments["project_id"] = strconv.FormatInt(projectID, 10)
	encoded, err := json.Marshal(arguments)
	if err != nil {
		return call, err
	}
	call.Arguments = encoded
	return call, nil
}

func (r *Runner) resumeApproved(ctx context.Context, run *store.AgentRun, actor *service.Identity, actionID int64) (bool, error) {
	var action store.PendingAction
	if err := r.db.WithContext(ctx).First(&action, actionID).Error; err != nil {
		return false, err
	}
	if action.Status != "approved" {
		return false, nil
	}
	if actor == nil {
		return false, fmt.Errorf("%w: 原请求者不可用", service.ErrUnauthenticated)
	}
	var snapshot service.ApprovalSnapshot
	if err := json.Unmarshal([]byte(action.RequestSnapshotJSON), &snapshot); err != nil {
		return false, fmt.Errorf("解析已审批工具快照: %w", err)
	}
	providerCallID := strings.TrimSpace(snapshot.ProviderToolCallID)
	if providerCallID == "" {
		return false, fmt.Errorf("%w: 已审批工具缺少 provider_tool_call_id", service.ErrConflict)
	}
	var result modelgateway.ToolResult
	var planApproved bool
	switch action.ToolName {
	case "propose_plan":
		var err error
		result, err = r.cases.ExecuteApprovedPlan(ctx, action.ID, run.FencingToken)
		if err != nil {
			return false, err
		}
		planApproved = true
	case "create_case":
		created, err := r.cases.ExecuteApprovedCreate(ctx, action.ID, run.FencingToken)
		if err != nil {
			return false, err
		}
		result = modelgateway.ToolResult{ToolCallID: action.ToolCallID}
		if created != nil {
			content, err := json.Marshal(map[string]any{"case_id": created.ID, "title": created.Title})
			if err != nil {
				return false, err
			}
			result.Content = string(content)
		}
	default:
		return false, fmt.Errorf("%w: 未知已审批工具 %s", service.ErrConflict, action.ToolName)
	}
	result.ToolCallID = providerCallID
	if err := r.appendResumedResult(run, action, result, planApproved); err != nil {
		return false, err
	}
	var pending int64
	if err := r.db.WithContext(ctx).Model(&store.PendingAction{}).
		Where("run_id = ? AND status = ?", run.ID, "pending").Count(&pending).Error; err != nil {
		return false, err
	}
	if pending > 0 {
		return true, nil
	}
	var approved int64
	if err := r.db.WithContext(ctx).Model(&store.PendingAction{}).
		Where("run_id = ? AND status = ?", run.ID, "approved").Count(&approved).Error; err != nil {
		return false, err
	}
	if approved > 0 {
		return false, errApprovedActionsRemain
	}
	return false, nil
}

func caseDesignerEventExists(tx *gorm.DB, runID, actionID int64, eventType string) (bool, error) {
	var events []store.AgentEvent
	if err := tx.Select("payload_json").Where("run_id = ? AND type = ?", runID, eventType).Find(&events).Error; err != nil {
		return false, err
	}
	for _, event := range events {
		var payload struct {
			ActionID int64 `json:"action_id"`
		}
		if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
			return false, err
		}
		if payload.ActionID == actionID {
			return true, nil
		}
	}
	return false, nil
}

func (r *Runner) appendResumedResult(run *store.AgentRun, action store.PendingAction, result modelgateway.ToolResult, planApproved bool) error {
	var committed []*store.AgentEvent
	err := r.db.Transaction(func(tx *gorm.DB) error {
		committed = nil
		if err := validateRunForEvent(tx, run); err != nil {
			return err
		}
		runID := run.ID
		if planApproved {
			exists, err := caseDesignerEventExists(tx, run.ID, action.ID, "plan.approved")
			if err != nil {
				return err
			}
			if exists {
				return nil
			}
			event, err := r.events.Append(tx, service.AppendEventInput{
				SessionID: run.SessionID, RunID: &runID, Type: "plan.approved",
				Payload: map[string]any{"action_id": action.ID, "tool_call_id": result.ToolCallID},
			})
			if err != nil {
				return err
			}
			committed = append(committed, event)
		}
		exists, err := caseDesignerEventExists(tx, run.ID, action.ID, "tool.completed")
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		event, err := r.events.Append(tx, service.AppendEventInput{
			SessionID: run.SessionID, RunID: &runID, Type: "tool.completed",
			Payload: toolEventPayload{ToolCallID: result.ToolCallID, ToolName: action.ToolName, Result: result},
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
