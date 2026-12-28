package service

import (
	"errors"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestSkillMountLifecycleAndProjectIsolation(t *testing.T) {
	f := newSkillServiceFixture(t)
	skill, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{Name: "mountable", ContentMD: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	agent := store.Agent{ID: store.NewID(), ProjectID: f.project.ID, Kind: "case_designer", Name: "Mounter", LatestVersion: 1, CreatedBy: f.user.ID}
	if err := f.db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	mount, err := f.svc.MountSkill(f.actor, f.project.ID, agent.ID, skill.ID)
	if err != nil {
		t.Fatal(err)
	}
	if mount.ID == 0 || mount.AgentID != agent.ID || mount.SkillID != skill.ID || mount.SkillName != skill.Name {
		t.Fatalf("挂载投影异常: %+v", mount)
	}
	if _, err := f.svc.MountSkill(f.actor, f.project.ID, agent.ID, skill.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("重复挂载 err=%v, want ErrConflict", err)
	}
	mounts, err := f.svc.ListSkillMounts(f.actor, f.project.ID)
	if err != nil || len(mounts) != 1 {
		t.Fatalf("挂载列表 = %+v, err=%v", mounts, err)
	}
	if err := f.svc.UnmountSkill(f.actor, f.project.ID, agent.ID, skill.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.UnmountSkill(f.actor, f.project.ID, agent.ID, skill.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复卸载 err=%v", err)
	}

	otherAgent := store.Agent{ID: store.NewID(), ProjectID: f.otherProject.ID, Kind: "case_designer", Name: "Other", LatestVersion: 1, CreatedBy: f.user.ID}
	if err := f.db.Create(&otherAgent).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MountSkill(f.actor, f.project.ID, otherAgent.ID, skill.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("跨项目 Agent 挂载 err=%v", err)
	}
	readOnly := &Identity{UserID: f.user.ID, Source: SourceWeb, JobRolePermissions: []string{"cases:read"}}
	if _, err := f.svc.MountSkill(readOnly, f.project.ID, agent.ID, skill.ID); !errors.Is(err, ErrIdentityForbidden) {
		t.Fatalf("只读挂载 err=%v", err)
	}
}
