package service

import (
	"errors"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestSessionInstructionQueueOrderingIdempotencyAndCancellation(t *testing.T) {
	sessions, _, agent := newAgentSessionFixture(t)
	actor := agentAdminIdentity()
	actor.SessionID = "instruction-test-session"
	session, err := sessions.Create(actor, CreateAgentSessionInput{AgentID: agent.ID, ClientRequestID: "instruction-session-001", PRDSource: "text", PRDContent: "通用任务"})
	if err != nil {
		t.Fatal(err)
	}
	runs := NewAgentRunService(sessions.db)
	run, err := runs.Create(actor, CreateAgentRunInput{SessionID: session.ID, Input: "开始任务", ClientRequestID: "instruction-run-0001"})
	if err != nil {
		t.Fatal(err)
	}
	instructions := NewAgentInstructionService(sessions.db)
	first, err := instructions.Queue(actor, session.ID, QueueAgentInstructionInput{Input: "第一条补充", ClientRequestID: "instruction-0001"})
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := instructions.Queue(actor, session.ID, QueueAgentInstructionInput{Input: "第一条补充", ClientRequestID: "instruction-0001"})
	if err != nil || duplicate.ID != first.ID {
		t.Fatalf("idempotency=%+v err=%v", duplicate, err)
	}
	if _, err := instructions.Queue(actor, session.ID, QueueAgentInstructionInput{Input: "不同输入", ClientRequestID: "instruction-0001"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("same key with different input must conflict: %v", err)
	}
	second, err := instructions.Queue(actor, session.ID, QueueAgentInstructionInput{Input: "第二条补充", ClientRequestID: "instruction-0002"})
	if err != nil {
		t.Fatal(err)
	}
	injected, err := instructions.InjectNext(run.ID, run.FencingToken)
	if err != nil || injected == nil || injected.ID != first.ID || injected.Status != "injected" {
		t.Fatalf("first injection=%+v err=%v", injected, err)
	}
	if err := instructions.MarkDelivered(run.ID, run.FencingToken, []int64{first.ID}); err != nil {
		t.Fatal(err)
	}
	injected, err = instructions.InjectNext(run.ID, run.FencingToken)
	if err != nil || injected == nil || injected.ID != second.ID {
		t.Fatalf("second injection=%+v err=%v", injected, err)
	}
	third, err := instructions.Queue(actor, session.ID, QueueAgentInstructionInput{Input: "取消前补充", ClientRequestID: "instruction-0003"})
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.Cancel(actor, session.ID); err != nil {
		t.Fatal(err)
	}
	var cancelled store.AgentSessionInstruction
	if err := sessions.db.First(&cancelled, third.ID).Error; err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != "cancelled" || cancelled.CancelledAt == nil {
		t.Fatalf("queued instruction must be invalidated on cancel: %+v", cancelled)
	}
	if _, err := instructions.Queue(actor, session.ID, QueueAgentInstructionInput{Input: "取消后补充", ClientRequestID: "instruction-0004"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancelling run must reject new queued instruction: %v", err)
	}
}
