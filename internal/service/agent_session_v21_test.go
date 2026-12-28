package service

import (
	"errors"
	"testing"
)

func TestAgentV21NewSessionRespectsEnabledAndArchivedEnv(t *testing.T) {
	agents, project, model := newAgentServiceFixture(t)
	actor := agentAdminIdentity()
	agent, err := agents.CreateAgent(actor, AgentInput{ProjectID: project.ID, Name: "lifecycle", Version: validAgentVersionInput(model.ID)})
	if err != nil {
		t.Fatal(err)
	}
	sessions := NewAgentSessionService(agents.db)
	input := CreateAgentSessionInput{AgentID: agent.ID, ClientRequestID: "session-active-1", PRDSource: "text", PRDContent: "demo"}
	if _, err := sessions.Create(actor, input); err != nil {
		t.Fatalf("active session: %v", err)
	}
	if err := agents.SetAgentEnabled(actor, agent.ID, false); err != nil {
		t.Fatal(err)
	}
	input.ClientRequestID = "session-disabled-1"
	if _, err := sessions.Create(actor, input); !errors.Is(err, ErrConflict) {
		t.Fatalf("disabled agent accepted: %v", err)
	}
	if err := agents.SetAgentEnabled(actor, agent.ID, true); err != nil {
		t.Fatal(err)
	}

	env, err := agents.CreateEnv(actor, ExecutionEnvInput{ProjectID: project.ID, Name: "archive-me", EnvType: "ssh", Host: "localhost", ExecutorType: "ssh"})
	if err != nil {
		t.Fatal(err)
	}
	input = CreateAgentSessionInput{AgentID: agent.ID, TestEnvID: &env.ID, ClientRequestID: "session-env-1", PRDSource: "none"}
	created, err := sessions.Create(actor, input)
	if err != nil || created.TestEnvID == nil || *created.TestEnvID != env.ID {
		t.Fatalf("env session: %+v %v", created, err)
	}
	if _, err := agents.SetEnvArchived(actor, env.ID, true); err != nil {
		t.Fatal(err)
	}
	input.ClientRequestID = "session-env-archived"
	if _, err := sessions.Create(actor, input); !errors.Is(err, ErrConflict) {
		t.Fatalf("archived env accepted: %v", err)
	}
	historical, err := sessions.Get(actor, created.ID)
	if err != nil || historical.ID != created.ID {
		t.Fatalf("historical session affected: %+v %v", historical, err)
	}
}
