package store

import (
	"time"

	"gorm.io/gorm"
)

// Skill 是项目内可被 Agent 挂载的技能包。正文只能通过 SkillVersion 追加，
// CurrentVersion 指向最新版本；MarketEntryID/MarketVersion 记录市场安装来源。
type Skill struct {
	ID               int64 `gorm:"primaryKey"`
	ProjectID        int64
	Name             string
	Description      string
	Origin           string
	From             string
	SourceDocumentID *int64
	CurrentVersion   int
	MarketEntryID    *int64
	MarketVersion    int
	CreatedBy        int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (Skill) TableName() string { return "skills" }

func (s *Skill) BeforeCreate(tx *gorm.DB) error {
	if s.ID == 0 {
		s.ID = NewID()
	}
	return nil
}

// SkillVersion 是不可变正文版本。FilesJSON 保存可选附加文件的 JSON 数组，
// 内容大小与文件数限制由 service 在写入前统一校验。
type SkillVersion struct {
	ID        int64 `gorm:"primaryKey"`
	SkillID   int64
	Version   int
	ContentMD string `gorm:"column:content_md"`
	FilesJSON string `gorm:"column:files_json"`
	CreatedBy int64
	CreatedAt time.Time
}

func (SkillVersion) TableName() string { return "skill_versions" }

func (v *SkillVersion) BeforeCreate(tx *gorm.DB) error {
	if v.ID == 0 {
		v.ID = NewID()
	}
	return nil
}

// AgentSkillMount 使用稳定 Agent/Skill ID；新会话在启动时解析当前版本。
type AgentSkillMount struct {
	ID        int64 `gorm:"primaryKey"`
	ProjectID int64
	AgentID   int64
	SkillID   int64
	CreatedBy int64
	CreatedAt time.Time
}

func (AgentSkillMount) TableName() string { return "agent_skill_mounts" }

func (m *AgentSkillMount) BeforeCreate(tx *gorm.DB) error {
	if m.ID == 0 {
		m.ID = NewID()
	}
	return nil
}

// SkillMarketEntry 是全局只读市场目录；安装后仅复制到当前项目。
type SkillMarketEntry struct {
	ID            int64 `gorm:"primaryKey"`
	Slug          string
	Name          string
	Publisher     string
	Description   string
	Permissions   PermList `gorm:"column:permissions_json;type:text"`
	LatestVersion int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (SkillMarketEntry) TableName() string { return "skill_market_entries" }

// SkillMarketVersion 是市场发布者说明与不可变正文版本。
type SkillMarketVersion struct {
	ID        int64 `gorm:"primaryKey"`
	EntryID   int64
	Version   int
	Changelog string
	ContentMD string `gorm:"column:content_md"`
	FilesJSON string `gorm:"column:files_json"`
	CreatedAt time.Time
}

func (SkillMarketVersion) TableName() string { return "skill_market_versions" }
