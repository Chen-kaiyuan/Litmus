package service

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentSessionPinsMountedSkillVersions(t *testing.T) {
	svc, _, agent := newAgentSessionFixture(t)
	skills := NewSkillsService(svc.db)
	skill, err := skills.CreateSkill(agentAdminIdentity(), agent.ProjectID, SkillInput{Name: "session-skill", ContentMD: "v1 body"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := skills.MountSkill(agentAdminIdentity(), agent.ProjectID, agent.ID, skill.ID); err != nil {
		t.Fatal(err)
	}
	created := createAgentSessionForTest(t, svc, agent.ID, nil, "request-skill-v1")
	if len(created.SkillSnapshot) != 1 || created.SkillSnapshot[0].SkillID != skill.ID || created.SkillSnapshot[0].Version != 1 || created.SkillSnapshot[0].SkillVersionID == 0 {
		t.Fatalf("新会话未钉住挂载版本: %+v", created.SkillSnapshot)
	}
	raw := readAgentSessionRow(t, svc.db, created.ID).SkillSnapshotJSON
	if strings.Contains(raw, "v1 body") || strings.Contains(raw, "contentMd") {
		t.Fatalf("会话快照不应复制正文或秘密: %s", raw)
	}

	if _, err := skills.CreateSkillVersion(agentAdminIdentity(), agent.ProjectID, skill.ID, SkillVersionInput{ContentMD: "v2 body"}); err != nil {
		t.Fatal(err)
	}
	if err := skills.UnmountSkill(agentAdminIdentity(), agent.ProjectID, agent.ID, skill.ID); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(agentAdminIdentity(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.SkillSnapshot) != 1 || got.SkillSnapshot[0].Version != 1 || got.SkillSnapshot[0].SkillVersionID != created.SkillSnapshot[0].SkillVersionID {
		t.Fatalf("在跑会话快照发生漂移: before=%+v after=%+v", created.SkillSnapshot, got.SkillSnapshot)
	}
	var decoded []AgentSessionSkillEntry
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || len(decoded) != 1 {
		t.Fatalf("存储快照不可解码: %s err=%v", raw, err)
	}

	newSession := createAgentSessionForTest(t, svc, agent.ID, nil, "request-skill-unmounted")
	if newSession.SkillSnapshot == nil || len(newSession.SkillSnapshot) != 0 {
		t.Fatalf("卸载后的新会话仍带旧 Skill: %+v", newSession.SkillSnapshot)
	}
}
