package service

import (
	"errors"
	"strings"
	"testing"
)

func TestSkillMarketInstallAndUpgrade(t *testing.T) {
	f := newSkillServiceFixture(t)
	entries, err := f.svc.ListSkillMarket(f.actor, f.project.ID, "")
	if err != nil || len(entries) < 2 {
		t.Fatalf("市场列表 = %+v, err=%v", entries, err)
	}
	entry, err := f.svc.GetSkillMarketVersion(f.actor, f.project.ID, 900001, 1)
	if err != nil {
		t.Fatal(err)
	}
	if entry.EntryID != 900001 || entry.Version != 1 || !strings.Contains(entry.ContentMD, "Requirement Review") || len(entry.Permissions) == 0 {
		t.Fatalf("市场版本异常: %+v", entry)
	}

	installed, err := f.svc.InstallSkillMarket(f.actor, f.project.ID, 900001, 1)
	if err != nil {
		t.Fatal(err)
	}
	if installed.Origin != "market" || installed.MarketEntryID == nil || *installed.MarketEntryID != 900001 || installed.MarketVersion != 1 || installed.CurrentVersion != 1 {
		t.Fatalf("市场安装异常: %+v", installed)
	}
	if _, err := f.svc.InstallSkillMarket(f.actor, f.project.ID, 900001, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("同版本重复安装应返回 ErrConflict, err=%v", err)
	}
	unchanged, err := f.svc.GetSkill(f.actor, f.project.ID, installed.ID)
	if err != nil || unchanged.CurrentVersion != 1 || unchanged.MarketVersion != 1 {
		t.Fatalf("同版本重复安装不应改写本地 Skill: %+v, err=%v", unchanged, err)
	}
	upgraded, err := f.svc.InstallSkillMarket(f.actor, f.project.ID, 900001, 0)
	if err != nil {
		t.Fatal(err)
	}
	if upgraded.ID != installed.ID || upgraded.MarketVersion != 2 || upgraded.CurrentVersion != 2 {
		t.Fatalf("市场升级应复用本地 Skill: before=%+v after=%+v", installed, upgraded)
	}
	oldVersion, err := f.svc.GetSkillVersion(f.actor, f.project.ID, installed.ID, 1)
	if err != nil || oldVersion.ContentMD != entry.ContentMD {
		t.Fatalf("升级改写了旧版本: %+v err=%v", oldVersion, err)
	}
	versions, err := f.svc.ListSkillVersions(f.actor, f.project.ID, installed.ID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("升级版本历史 = %+v, err=%v", versions, err)
	}

	other, err := f.svc.InstallSkillMarket(f.actor, f.otherProject.ID, 900001, 0)
	if err != nil {
		t.Fatal(err)
	}
	if other.ID == installed.ID || other.ProjectID != f.otherProject.ID {
		t.Fatalf("跨项目安装未隔离: %+v", other)
	}
	if _, err := f.svc.InstallSkillMarket(f.actor, f.project.ID, 900001, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在市场版本 err=%v", err)
	}
	readOnly := &Identity{UserID: f.user.ID, Source: SourceWeb, JobRolePermissions: []string{"knowledge:write"}}
	if _, err := f.svc.InstallSkillMarket(readOnly, f.project.ID, 900002, 0); !errors.Is(err, ErrIdentityForbidden) {
		t.Fatalf("缺 cases:write 安装 err=%v", err)
	}
}
