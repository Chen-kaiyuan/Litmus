package service

import (
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestUniversalSessionCreationDoesNotRequireCaseDesignerFlag(t *testing.T) {
	svc, _, agent := newAgentSessionFixture(t)
	if err := svc.db.Model(&store.Project{}).Where("id = ?", agent.ProjectID).Update("case_designer_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	created, err := svc.Create(agentAdminIdentity(), CreateAgentSessionInput{AgentID: agent.ID, ClientRequestID: "universal-session-0001", PRDSource: "text", PRDContent: "通用会话需求"})
	if err != nil {
		t.Fatalf("universal Agent should create a session without Case Designer flag: %v", err)
	}
	if created.Source != "agent" || created.AgentID != agent.ID || created.Status != "idle" {
		t.Fatalf("unexpected universal session: %+v", created)
	}
}

func TestUniversalAgentCatalogCreationDoesNotRequireCaseDesignerFlag(t *testing.T) {
	svc, project, model := newAgentServiceFixture(t)
	if err := svc.db.Model(&store.Project{}).Where("id = ?", project.ID).Update("case_designer_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	agent, err := svc.CreateAgent(agentAdminIdentity(), AgentInput{ProjectID: project.ID, Kind: "runner", Name: "Universal Runner", Version: validAgentVersionInput(model.ID)})
	if err != nil {
		t.Fatalf("universal Agent catalog should not require Case Designer flag: %v", err)
	}
	if agent.Kind != "runner" || agent.LatestVersion != 1 {
		t.Fatalf("unexpected agent: %+v", agent)
	}
}
