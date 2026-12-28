package store

import (
	"path/filepath"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

func TestSkillsMigrationAndModels(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "skills.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}

	var marketCount int64
	if err := db.Model(&SkillMarketEntry{}).Count(&marketCount).Error; err != nil {
		t.Fatal(err)
	}
	if marketCount < 2 {
		t.Fatalf("内置市场条目 = %d, 期望至少 2", marketCount)
	}
	var entry SkillMarketEntry
	if err := db.Where("slug = ?", "requirement-review").Take(&entry).Error; err != nil {
		t.Fatalf("读取内置市场条目: %v", err)
	}
	var marketVersion SkillMarketVersion
	if err := db.Where("entry_id = ? AND version = ?", entry.ID, entry.LatestVersion).Take(&marketVersion).Error; err != nil {
		t.Fatalf("读取内置市场版本: %v", err)
	}
	if marketVersion.ContentMD == "" || entry.Publisher == "" || len(entry.Permissions) == 0 {
		t.Fatalf("市场元数据不完整: entry=%+v version=%+v", entry, marketVersion)
	}

	user := User{Username: "skill-owner", PasswordHash: "x", DisplayName: "Skill Owner"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	project := Project{Name: "Skills", Code: "SKILLS", CreatedBy: user.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	skill := Skill{ProjectID: project.ID, Name: "评审", Origin: "manual", CurrentVersion: 1, CreatedBy: user.ID}
	if err := db.Create(&skill).Error; err != nil {
		t.Fatal(err)
	}
	if skill.ID == 0 {
		t.Fatal("Skill 必须使用应用层稳定 ID")
	}
	version := SkillVersion{SkillID: skill.ID, Version: 1, ContentMD: "# Review", FilesJSON: "[]", CreatedBy: user.ID}
	if err := db.Create(&version).Error; err != nil {
		t.Fatal(err)
	}
	duplicateVersion := SkillVersion{SkillID: skill.ID, Version: 1, ContentMD: "# Changed", FilesJSON: "[]", CreatedBy: user.ID}
	requireUniqueViolation(t, db.Create(&duplicateVersion).Error, "skill_versions.skill_id, skill_versions.version")

	agent := Agent{ProjectID: project.ID, Name: "Designer", LatestVersion: 1, CreatedBy: user.ID}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	mount := AgentSkillMount{ProjectID: project.ID, AgentID: agent.ID, SkillID: skill.ID, CreatedBy: user.ID}
	if err := db.Create(&mount).Error; err != nil {
		t.Fatal(err)
	}
	duplicateMount := AgentSkillMount{ProjectID: project.ID, AgentID: agent.ID, SkillID: skill.ID, CreatedBy: user.ID}
	requireUniqueViolation(t, db.Create(&duplicateMount).Error, "agent_skill_mounts.agent_id, agent_skill_mounts.skill_id")

	var installed Skill
	if err := db.Where("project_id = ? AND market_entry_id = ?", project.ID, entry.ID).Take(&installed).Error; err == nil {
		t.Fatal("仅迁移不应自动安装市场 Skill")
	}
}
