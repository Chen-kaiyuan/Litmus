package harness

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/mcp"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestLoopInjectsQueuedInstructionAfterToolResult(t *testing.T) {
	f := newHarnessFixture(t, []modelgateway.Script{
		harnessToolScript(modelgateway.ToolCall{ID: "read-before-instruction", Name: "read_prd", Arguments: json.RawMessage(`{"session_id":"1"}`)}),
		harnessTextScript("已接收补充指令"),
	})
	run := f.newRun(t, "开始通用会话", false)
	instructions := service.NewAgentInstructionService(f.db)
	definition := f.runner.tools.definitions["read_prd"]
	originalRun := definition.Run
	definition.Run = func(ctx context.Context, identity *service.Identity, args mcp.ToolArgs) (any, error) {
		result, err := originalRun(ctx, identity, args)
		if _, queueErr := instructions.Queue(f.actor, f.session.ID, service.QueueAgentInstructionInput{Input: "工具返回后补充这条指令", ClientRequestID: "loop-instruction-001"}); queueErr != nil {
			t.Errorf("queue during tool execution: %v", queueErr)
		}
		return result, err
	}
	f.runner.tools.definitions["read_prd"] = definition
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatalf("run with queued instruction: %v", err)
	}
	requests := f.mock.Requests()
	if len(requests) != 2 {
		t.Fatalf("model requests=%d, want 2", len(requests))
	}
	toolIndex, instructionIndex := -1, -1
	for index, message := range requests[1].Messages {
		if message.Role == modelgateway.RoleTool && message.ToolResult != nil {
			toolIndex = index
		}
		for _, part := range message.Content {
			if message.Role == modelgateway.RoleUser && part.Text == "工具返回后补充这条指令" {
				instructionIndex = index
			}
		}
	}
	if toolIndex < 0 || instructionIndex <= toolIndex {
		t.Fatalf("instruction must be user.message after tool_result: tool=%d instruction=%d messages=%+v", toolIndex, instructionIndex, requests[1].Messages)
	}
	for _, eventType := range []string{"instruction.queued", "instruction.injected", "instruction.delivered"} {
		if got := harnessCountEvents(t, f.db, run.ID, eventType); got != 1 {
			t.Errorf("%s events=%d, want 1", eventType, got)
		}
	}
	var instruction store.AgentSessionInstruction
	if err := f.db.Where("run_id = ?", run.ID).First(&instruction).Error; err != nil {
		t.Fatal(err)
	}
	if instruction.Status != "delivered" || instruction.DeliveredAt == nil {
		t.Fatalf("instruction not delivered: %+v", instruction)
	}
}

func TestLoopPersistsToolRequestAndUsageEvents(t *testing.T) {
	first := harnessToolScript(modelgateway.ToolCall{ID: "tool-usage-contract", Name: "read_prd", Arguments: json.RawMessage(`{"session_id":"1"}`)})
	first.Events = append(first.Events, modelgateway.StreamEvent{Type: modelgateway.StreamUsage, Usage: &modelgateway.Usage{InputTokens: 11, OutputTokens: 3, TotalTokens: 14}})
	second := harnessTextScript("真实模型回答")
	second.Events = append(second.Events, modelgateway.StreamEvent{Type: modelgateway.StreamUsage, Usage: &modelgateway.Usage{InputTokens: 7, OutputTokens: 2, TotalTokens: 9}})
	f := newHarnessFixture(t, []modelgateway.Script{first, second})
	run := f.newRun(t, "检查工具与用量事件", false)
	if err := f.runner.Run(context.Background(), run.ID); err != nil {
		t.Fatalf("run tool/usage contract: %v", err)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "tool.requested"); got != 1 {
		t.Fatalf("tool.requested=%d, want 1", got)
	}
	if got := harnessCountEvents(t, f.db, run.ID, "usage.updated"); got != 2 {
		t.Fatalf("usage.updated=%d, want 2", got)
	}
	var requested, completed store.AgentEvent
	if err := f.db.Where("run_id = ? AND type = ?", run.ID, "tool.requested").First(&requested).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Where("run_id = ? AND type = ?", run.ID, "tool.completed").First(&completed).Error; err != nil {
		t.Fatal(err)
	}
	if requested.Seq >= completed.Seq {
		t.Fatalf("tool request must precede result: requested=%d completed=%d", requested.Seq, completed.Seq)
	}
}
