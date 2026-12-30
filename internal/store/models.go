// Package store 封装数据访问：GORM 模型与通用主键生成。
package store

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// User 用户表模型（表结构由 migrations/000001 与 000002 建立）。
// JobRole 用户身份（migrations/000013 起，可空自由文本：产品/研发/测试/设计/运维/其他），
// 由全局管理员经 PATCH /users 维护，/auth/me 与成员列表透出。
// LarkOpenID Lark OAuth 绑定（migrations/000021 起，可空；唯一索引，库层由迁移 SQL 建立）。
type User struct {
	ID           int64 `gorm:"primaryKey"`
	Username     string
	PasswordHash string
	DisplayName  string
	JobRole      *string
	IsAdmin      bool
	LarkOpenID   *string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// BeforeCreate 应用层生成 int64 主键（迁移不使用数据库自增，保证 SQLite/PG 行为一致）。
func (u *User) BeforeCreate(tx *gorm.DB) error {
	if u.ID == 0 {
		u.ID = NewID()
	}
	return nil
}

// JobRole 身份字典（表结构由 migrations/000014 建立）：users.job_role 的合法取值集（严格模式，
// 创建/更新用户时由 service 层校验命中）。由全局管理员经 /api/v1/job-roles 维护；改名同步引用
// 用户的 job_role，被引用项禁删。CreatedBy 为种子写入时预留（当前恒 NULL，种子不记创建者）。
// Permissions 身份权限列表（migrations/000015 起，JSON 文本列，元素形如 cases:write / *）：
// 生效权限 = 项目角色允许 ∧ 身份允许（交集收窄）——NULL/空数组 = 不限制；配置后仅放行命中项。
// 全局管理员不受身份限制；users.job_role 为 NULL 的用户不受限（判定见 service/scopes.go）。
type JobRole struct {
	ID          int64 `gorm:"primaryKey"`
	Name        string
	Permissions PermList `gorm:"type:text"`
	CreatedBy   *int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (j *JobRole) BeforeCreate(tx *gorm.DB) error {
	if j.ID == 0 {
		j.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（与迁移一致，同 Env 模式）。
func (JobRole) TableName() string { return "job_roles" }

// Session 服务端会话：ID 为会话 token 的 SHA-256 十六进制（不存明文），存库保证重启不丢。
type Session struct {
	ID        string `gorm:"primaryKey;size:64"`
	UserID    int64  `gorm:"index"`
	ExpiresAt time.Time
	CreatedAt time.Time
}

// PersonalAccessToken 个人访问令牌：TokenHash 为明文 token 的 SHA-256 十六进制；Scopes 为 JSON 字符串数组。
type PersonalAccessToken struct {
	ID         int64 `gorm:"primaryKey"`
	UserID     int64 `gorm:"index"`
	Name       string
	TokenHash  string `gorm:"uniqueIndex;size:64"`
	Scopes     ScopeList
	LastUsedAt *time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (p *PersonalAccessToken) BeforeCreate(tx *gorm.DB) error {
	if p.ID == 0 {
		p.ID = NewID()
	}
	return nil
}

// AuditLog 审计日志：UserID 可空（匿名请求）；Source：web=session / api=PAT / 空=匿名。
type AuditLog struct {
	ID         int64 `gorm:"primaryKey"`
	UserID     *int64
	Source     string `gorm:"size:16"`
	Method     string `gorm:"size:8"`
	Path       string `gorm:"size:512"`
	Action     string `gorm:"size:64"`
	StatusCode int
	ProjectID  *int64
	RequestID  string `gorm:"size:128;not null;default:''"`
	IP         string `gorm:"size:64"`
	UserAgent  string `gorm:"size:512"`
	CreatedAt  time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (a *AuditLog) BeforeCreate(tx *gorm.DB) error {
	if a.ID == 0 {
		a.ID = NewID()
	}
	return nil
}

// Project 项目（表结构由 migrations/000003 与 000004 建立）。name 不做全局唯一，引用一律走 id。
// Code 项目短码（全局唯一，大写字母+数字），用作用例编号前缀；空串仅为迁移回填前的瞬时态。
// ImpactEnds 项目自定义影响端枚举（migrations/000010 起，缺省预置五端；管理走 PATCH projects，
// 仅 project_manager）——缺陷的 impact_ends 取值必须 ∈ 本枚举。
// FeishuChatID 飞书群通知目标群 chat_id（migrations/000012 起，可空；project_manager 经
// PATCH projects 配置，非空须 oc_ 前缀——通知触发点据此决定发/不发，见 service/notify.go）。
// GitlabProjectID 项目级 GitLab 仓库映射（migrations/000017 起，可空；project_manager 经
// PATCH projects 配置——GitLab 双向同步据此路由：出向按缺陷项目取本列，入向按事件
// project.id 反查本列，见 service/gitlabsync.go）。
type Project struct {
	ID                  int64 `gorm:"primaryKey"`
	Name                string
	Description         string
	Code                string
	ImpactEnds          ImpactEndList
	FeishuChatID        *string
	GitlabProjectID     *int64
	CaseDesignerEnabled bool  `gorm:"column:case_designer_enabled"`
	CreatedBy           int64 `gorm:"index"`
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (p *Project) BeforeCreate(tx *gorm.DB) error {
	if p.ID == 0 {
		p.ID = NewID()
	}
	return nil
}

// ScopeList 以 JSON 字符串数组形式存库的 scope 列表（列类型 TEXT，兼容 SQLite/PG）。
type ScopeList []string

// Value 实现 driver.Valuer：写入库时序列化为 JSON 文本。
func (s ScopeList) Value() (driver.Value, error) {
	if s == nil {
		return "[]", nil
	}
	b, err := json.Marshal([]string(s))
	if err != nil {
		return nil, fmt.Errorf("序列化 scope 列表: %w", err)
	}
	return string(b), nil
}

// Scan 实现 sql.Scanner：从库中读出 JSON 文本并反序列化。
func (s *ScopeList) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*s = nil
		return nil
	case []byte:
		return s.unmarshal(string(v))
	case string:
		return s.unmarshal(v)
	default:
		return fmt.Errorf("无法从 %T 反序列化 scope 列表", src)
	}
}

func (s *ScopeList) unmarshal(data string) error {
	if data == "" {
		*s = nil
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(data), &out); err != nil {
		return fmt.Errorf("反序列化 scope 列表 %q: %w", data, err)
	}
	*s = out
	return nil
}

// Module 模块树节点（表结构由 migrations/000004 建立）：parent_id + 物化路径 path。
// 根模块 ParentID 为 NULL；path 为根到本节点名称以 "." 连接的展示串，组树/父子判定一律走 parent_id
// （模块名允许包含 "."，故不做字符串前缀匹配）。同 parent 下 name 唯一由应用层校验。
type Module struct {
	ID        int64  `gorm:"primaryKey"`
	ProjectID int64  `gorm:"index"`
	ParentID  *int64 `gorm:"index"`
	Name      string
	Path      string
	CreatedBy int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (m *Module) BeforeCreate(tx *gorm.DB) error {
	if m.ID == 0 {
		m.ID = NewID()
	}
	return nil
}

// CaseStep 用例步骤（test_cases.steps JSON 数组的元素）。
// 同时经 OpenAPI x-go-type 作为 API 层的 CaseStep 类型复用，字段命名与 spec 一致（snake_case）。
// No 由服务端按数组顺序重编（1..n），客户端传入值不作为依据。
type CaseStep struct {
	No       int    `json:"no"`
	Step     string `json:"step"`
	Expected string `json:"expected"`
}

// TestCase 测试用例（表结构由 migrations/000004 与 000005 建立）。
// CaseNo 业务编号 {项目code}-TC-{序号}，项目内唯一、可编辑（撞号 409）；
// 所有关联关系走内部 ID（module_id/project_id），编号调整不破坏引用。
// Tags/Steps 为 JSON 文本列，禁用 PG jsonb 以保持跨库一致。
// Version 当前版本号（乐观锁基准）：创建即 1，每次保存成功 +1；迁移前的存量用例为 0
// （尚未进入版本链，首次保存时由应用层补写 v1 快照——见 migrations/000005）。
type TestCase struct {
	ID                    int64  `gorm:"primaryKey"`
	ProjectID             int64  `gorm:"uniqueIndex:idx_test_cases_project_no,priority:1;index"`
	ModuleID              int64  `gorm:"index"`
	CaseNo                string `gorm:"uniqueIndex:idx_test_cases_project_no,priority:2"`
	Title                 string
	Precondition          string
	Priority              string
	Tags                  TagList
	Requirement           string
	Steps                 StepList
	Version               int
	Source                *string
	SourceAgentID         *int64
	AgentSessionID        *int64
	AgentRunID            *int64
	OriginPendingActionID *int64
	CreatedBy             int64 `gorm:"index"`
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (t *TestCase) BeforeCreate(tx *gorm.DB) error {
	if t.ID == 0 {
		t.ID = NewID()
	}
	return nil
}

// TestCaseVersion 用例版本快照（表结构由 migrations/000005 建立）。
// 每次保存（创建/更新/回滚）各写一行，历史只增不改；case_id + version 唯一。
// Snapshot 为 JSON 文本（CaseSnapshot 序列化）；删除用例时随 case_id 级联删除。
type TestCaseVersion struct {
	ID        int64 `gorm:"primaryKey"`
	CaseID    int64 `gorm:"uniqueIndex:idx_test_case_versions_case_version,priority:1;index"`
	Version   int   `gorm:"uniqueIndex:idx_test_case_versions_case_version,priority:2"`
	Snapshot  string
	CreatedBy int64
	CreatedAt time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (v *TestCaseVersion) BeforeCreate(tx *gorm.DB) error {
	if v.ID == 0 {
		v.ID = NewID()
	}
	return nil
}

// CaseSnapshot 版本快照内容（TestCaseVersion.Snapshot 的 JSON 结构）：保存时刻的用例全量字段，
// 回滚即以此内容生成新版本。经 OpenAPI x-go-type 作为 API 层的 CaseSnapshot 类型复用（同 CaseStep
// 模式）；module_id 沿用 store.ID 字符串化（JSON 中为带引号十进制串，防 JS Number 精度丢失）。
type CaseSnapshot struct {
	ModuleID     ID         `json:"module_id"`
	CaseNo       string     `json:"case_no"`
	Title        string     `json:"title"`
	Precondition string     `json:"precondition"`
	Priority     string     `json:"priority"`
	Tags         []string   `json:"tags"`
	Requirement  string     `json:"requirement"`
	Steps        []CaseStep `json:"steps"`
}

// SnapshotOf 取用例当前内容的全量快照（Tags/Steps 保证非 nil，避免 JSON 序列化出 null）。
func SnapshotOf(c *TestCase) CaseSnapshot {
	tags := []string(c.Tags)
	if tags == nil {
		tags = []string{}
	}
	steps := []CaseStep(c.Steps)
	if steps == nil {
		steps = []CaseStep{}
	}
	return CaseSnapshot{
		ModuleID: ID(c.ModuleID), CaseNo: c.CaseNo, Title: c.Title,
		Precondition: c.Precondition, Priority: c.Priority,
		Tags: tags, Requirement: c.Requirement, Steps: steps,
	}
}

// AIModel 自定义 AI 模型（表结构由 migrations/000023 建立）。
// API Key 仅以 AES-256-GCM 密文持久化；主键由应用层生成，保持 SQLite/PG 行为一致。
type AIModel struct {
	ID               int64 `gorm:"primaryKey"`
	APIFormat        string
	ModelID          string
	DisplayName      string
	BaseURL          string
	APIKeyCiphertext string
	Temperature      float64
	VisionEnabled    bool
	Enabled          bool
	IsDefault        bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (m *AIModel) BeforeCreate(tx *gorm.DB) error {
	if m.ID == 0 {
		m.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（AI 前缀的默认命名会拆错，见 AIGenerationSession.TableName）。
func (AIModel) TableName() string { return "ai_models" }

// AIGenerationSession AI 生成会话主表（表结构由 migrations/000006 建立）。
// 会话即草稿容器（计划行 + 用例草稿），状态机与流转规则见 service 层 generation.go 文件头。
// PRDContent 为发起时刻的 PRD 快照（feishu 拉取或直传内容），重生成一律以此为准；
// ProviderType/Model 记录发起时装配的 Provider（mock / openai-compatible）与模型名。
// Error 仅 failed 状态使用；PRDRef 为链接或文件名（可空）。
type AIGenerationSession struct {
	ID           int64  `gorm:"primaryKey"`
	ProjectID    int64  `gorm:"index"`
	CreatedBy    int64  `gorm:"index"`
	PRDSource    string `gorm:"column:prd_source"`
	PRDRef       *string
	PRDContent   string `gorm:"column:prd_content"`
	Status       string
	ProviderType string
	Model        string
	ModelID      *int64
	Error        *string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (g *AIGenerationSession) BeforeCreate(tx *gorm.DB) error {
	if g.ID == 0 {
		g.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名：AI 前缀不在 GORM 常见缩写清单内，默认命名会拆成
// a_i_generation_sessions 之类的错误表名（与迁移建的表名不一致）。
func (AIGenerationSession) TableName() string { return "ai_generation_sessions" }

// AIGenerationDesign 生成会话的 Figma 设计快照（表结构由 migrations/000024 建立）。
// 文本与截图仅在创建会话时读取一次；计划、用例与重生成均消费此快照。
type AIGenerationDesign struct {
	SessionID      int64 `gorm:"primaryKey"`
	DesignRef      string
	FileKey        string
	NodeID         string
	Content        string
	Screenshot     []byte
	ScreenshotMIME string `gorm:"column:screenshot_mime"`
	CreatedAt      time.Time
}

// TableName 显式指定表名（AI 前缀的默认命名会拆错）。
func (AIGenerationDesign) TableName() string { return "ai_generation_designs" }

// AIPlanItem AI 生成的测试计划行（表结构由 migrations/000006 建立）。
// ModuleName 为 AI 建议文本（非绑定 modules.id，归属模块在采纳草稿时由用户指定）；
// Adopted 三态：nil=未处理 / true=采纳 / false=拒绝，generate-cases 仅消费采纳行。
type AIPlanItem struct {
	ID         int64 `gorm:"primaryKey"`
	SessionID  int64 `gorm:"index"`
	ModuleName string
	Scope      string
	Priority   string
	Notes      string
	Adopted    *bool
	CreatedAt  time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (p *AIPlanItem) BeforeCreate(tx *gorm.DB) error {
	if p.ID == 0 {
		p.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（AI 前缀的默认命名会拆错，见 AIGenerationSession.TableName）。
func (AIPlanItem) TableName() string { return "ai_plan_items" }

// AICaseDraft AI 生成的用例草稿（表结构由 migrations/000006 建立）。
// PlanItemID 关联生成所依据的计划行（regenerate plan 级联删除计划行时草稿一并清除）；
// Steps/Tags 结构与 test_cases 一致（JSON 文本列）；Adopted 三态同计划行；
// AdoptedCaseID 在采纳（adopted=true）后回填正式用例 ID。
type AICaseDraft struct {
	ID            int64 `gorm:"primaryKey"`
	SessionID     int64 `gorm:"index"`
	PlanItemID    int64 `gorm:"index"`
	Title         string
	Precondition  string
	Priority      string
	Tags          TagList
	Steps         StepList
	Adopted       *bool
	AdoptedCaseID *int64
	CreatedAt     time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (d *AICaseDraft) BeforeCreate(tx *gorm.DB) error {
	if d.ID == 0 {
		d.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（AI 前缀的默认命名会拆错，见 AIGenerationSession.TableName）。
func (AICaseDraft) TableName() string { return "ai_case_drafts" }

// TestPlan 测试计划（表结构由 migrations/000007 建立）。
// 计划 = 用例引用快照的容器：创建时逐用例固化快照进 TestPlanItem，执行全程读快照（见 §4 设计）。
// Status 状态机：draft（创建）→ in_progress（首次提交任一 item 执行结果）→ completed（全部 items
// 均有 result）；执行结果只增不删，状态不回退。删除计划级联删除 items 与步骤结果。
type TestPlan struct {
	ID          int64 `gorm:"primaryKey"`
	ProjectID   int64 `gorm:"index"`
	TestEnvID   *int64
	Name        string
	Description string
	Status      string
	CreatedBy   int64 `gorm:"index"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (p *TestPlan) BeforeCreate(tx *gorm.DB) error {
	if p.ID == 0 {
		p.ID = NewID()
	}
	return nil
}

// TestPlanItem 计划的用例实例行（表结构由 migrations/000007 建立）。
// CaseID 仅记录创建时引用的用例（无外键——用例删除后快照仍保留，执行读快照不受影响）。
// Snapshot 为 PlanSnapshot 的 JSON 文本；Result 为 nil/passed/failed/blocked/skipped（nil=未执行）。
// 重复提交执行结果 = 整体覆盖旧步骤结果并重算（幂等），ExecutedBy/ExecutedAt 记录最近一次提交。
type TestPlanItem struct {
	ID         int64 `gorm:"primaryKey"`
	PlanID     int64 `gorm:"index"`
	CaseID     int64
	Snapshot   string
	Result     *string
	Note       *string
	ExecutedBy *int64
	ExecutedAt *time.Time
	CreatedAt  time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (i *TestPlanItem) BeforeCreate(tx *gorm.DB) error {
	if i.ID == 0 {
		i.ID = NewID()
	}
	return nil
}

// TestPlanStepResult item 的步骤级执行结果（表结构由 migrations/000007 建立）。
// No 对应快照步骤序号（提交时由服务端校验必须命中快照步骤，未知序号 400）；
// Actual 为实际结果文本（可空）。
type TestPlanStepResult struct {
	ID         int64 `gorm:"primaryKey"`
	PlanItemID int64 `gorm:"index"`
	No         int
	Result     string
	Actual     *string
	CreatedAt  time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (r *TestPlanStepResult) BeforeCreate(tx *gorm.DB) error {
	if r.ID == 0 {
		r.ID = NewID()
	}
	return nil
}

// PlanSnapshot 计划项快照（TestPlanItem.Snapshot 的 JSON 结构）：创建计划时刻的用例内容固化，
// 此后用例任何修改不影响本快照。经 OpenAPI x-go-type 作为 API 层类型复用（同 CaseSnapshot 模式）。
type PlanSnapshot struct {
	CaseNo       string     `json:"case_no"`
	Title        string     `json:"title"`
	Precondition string     `json:"precondition"`
	Priority     string     `json:"priority"`
	Steps        []CaseStep `json:"steps"`
	Tags         []string   `json:"tags"`
}

// PlanSnapshotOf 取用例当前内容的计划快照（Steps/Tags 保证非 nil，避免 JSON 序列化出 null）。
func PlanSnapshotOf(c *TestCase) PlanSnapshot {
	tags := []string(c.Tags)
	if tags == nil {
		tags = []string{}
	}
	steps := []CaseStep(c.Steps)
	if steps == nil {
		steps = []CaseStep{}
	}
	return PlanSnapshot{
		CaseNo: c.CaseNo, Title: c.Title, Precondition: c.Precondition,
		Priority: c.Priority, Steps: steps, Tags: tags,
	}
}

// Attachment 附件元数据（表结构由 migrations/000008 建立）。
// 本地磁盘存储（storage_path 相对服务运行目录，默认 data/attachments/）：磁盘文件名用生成的
// ID + 白名单扩展名（防路径穿越，扩展名已校验仅 png/jpg/jpeg/webp/gif/txt/log/json），
// FileName 仅作展示与下载时的 Content-Disposition。PlanItemID 为 nil 时表示未挂载的通用附件；
// 挂载后计划项删除时由库级 ON DELETE SET NULL 自动摘挂（附件本体保留）。
// ContentType 按扩展名由服务端推导记录（宽松策略，不信任客户端声明）。
type Attachment struct {
	ID          int64 `gorm:"primaryKey"`
	PlanItemID  *int64
	FileName    string
	StoragePath string
	Size        int64
	ContentType string
	UploadedBy  int64 `gorm:"index"`
	CreatedAt   time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (a *Attachment) BeforeCreate(tx *gorm.DB) error {
	if a.ID == 0 {
		a.ID = NewID()
	}
	return nil
}

// DefectDraft 缺陷草稿（表结构由 migrations/000008 与 000010 建立）：由失败/阻塞的计划项一键生成的
// 预填草稿，M4 缺陷域落地后转正式缺陷。Title 取快照标题；ReproSteps 为拼装的 MD 全文
// （前置条件 + 步骤表含各步骤结果与实际结果 + 汇总结果 + 计划名/用例编号），已固化全文，
// 此后计划/用例任何变化不影响草稿。SourceItemID 仅记录来源（无外键——计划删除后草稿保留，
// 转正式时据此回溯用例建 discovered 链接，项已删除则不建链接）。AttachmentIDs 为 JSON 文本列
// （ID 字符串数组）。重复生成允许（每次新草稿）。
// Status：open=待转正式 / converted=已转正式（ConvertedDefectID 回填正式缺陷）；重复转正式 409。
type DefectDraft struct {
	ID                int64 `gorm:"primaryKey"`
	ProjectID         int64 `gorm:"index"`
	SourceItemID      int64 `gorm:"index"`
	Title             string
	ReproSteps        string
	AttachmentIDs     IDList
	Status            string
	ConvertedDefectID *int64
	CreatedBy         int64 `gorm:"index"`
	CreatedAt         time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (d *DefectDraft) BeforeCreate(tx *gorm.DB) error {
	if d.ID == 0 {
		d.ID = NewID()
	}
	return nil
}

// Defect 缺陷主表（表结构由 migrations/000010 建立）。
// Description 为 MD 全文（含复现步骤，草稿转正式时附件引用拼在尾部）；Title/Description 语义同
// 草稿固化内容。Severity（S0~S3）/Priority（P0~P3）/Status 取值与 OpenAPI 枚举一致；状态流转
// 由 service 层合法迁移表 enforcement（非法 409），库内仅存值。AssigneeID 可空（未指派）；
// Tags/ImpactEnds 为 JSON 文本列；ImpactEnds 取值必须 ∈ 项目枚举 projects.impact_ends。
// GitlabIssueIid 为双向同步（M4-3）回填位，本里程碑仅落列不同步。
type Defect struct {
	ID             int64 `gorm:"primaryKey"`
	ProjectID      int64 `gorm:"index"`
	Title          string
	Description    string
	Severity       string
	Priority       string
	Status         string
	AssigneeID     *int64 `gorm:"index"`
	Milestone      string
	Tags           TagList
	ImpactEnds     ImpactEndList
	GitlabIssueIid *int64
	CreatedBy      int64 `gorm:"index"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (d *Defect) BeforeCreate(tx *gorm.DB) error {
	if d.ID == 0 {
		d.ID = NewID()
	}
	return nil
}

// DefectCaseLink 缺陷↔用例双向关联（表结构由 migrations/000010 建立）。
// LinkType：discovered=缺陷发现自该用例 / regression=缺陷衍生的回归用例；
// defect+case+type 三元唯一（重复 409，库级唯一索引兜底）。用例删除时链接级联消失
// （关联语义随被关联方消失，用例侧无需感知缺陷）。
type DefectCaseLink struct {
	ID        int64  `gorm:"primaryKey"`
	DefectID  int64  `gorm:"uniqueIndex:idx_defect_case_links_triple,priority:1;index"`
	CaseID    int64  `gorm:"uniqueIndex:idx_defect_case_links_triple,priority:2"`
	LinkType  string `gorm:"uniqueIndex:idx_defect_case_links_triple,priority:3"`
	CreatedBy int64
	CreatedAt time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (l *DefectCaseLink) BeforeCreate(tx *gorm.DB) error {
	if l.ID == 0 {
		l.ID = NewID()
	}
	return nil
}

// DefectComment 缺陷评论时间线（表结构由 migrations/000010 建立）。
// Source：web=平台界面（AuthorID=当前用户）/ gitlab=issue 评论回流（M4-3）/ system=系统
// 动作补记；AuthorID 可空（gitlab/system 源无对应用户，不设外键）。GitlabNoteID 为回流
// 评论幂等键（M4-3 使用）。本里程碑只落 web 源，gitlab/system 仅为查询兼容。
type DefectComment struct {
	ID           int64 `gorm:"primaryKey"`
	DefectID     int64 `gorm:"index"`
	AuthorID     *int64
	Source       string
	Content      string
	GitlabNoteID *int64
	CreatedAt    time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (cm *DefectComment) BeforeCreate(tx *gorm.DB) error {
	if cm.ID == 0 {
		cm.ID = NewID()
	}
	return nil
}

// DefectAIAnalysis AI 缺陷分析历史（表结构由 migrations/000010 建立，API 于 M4-2 接入）：
// ContentMD 为 MD 存储源（平台内渲染 HTML），详情接口返回最新一条；分析只增不改。
type DefectAIAnalysis struct {
	ID           int64  `gorm:"primaryKey"`
	DefectID     int64  `gorm:"index"`
	ContentMD    string `gorm:"column:content_md"`
	ProviderType string
	Model        string
	CreatedBy    int64
	CreatedAt    time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (a *DefectAIAnalysis) BeforeCreate(tx *gorm.DB) error {
	if a.ID == 0 {
		a.ID = NewID()
	}
	return nil
}

// Env 环境（表结构由 migrations/000009 建立）：跨项目共享的变量容器，经 EnvProject 关联
// 多个项目。Status 取值 enabled/disabled，仅作标识（M4 执行时引用检查用，本期不做强约束）；
// name 全局唯一（撞名 409）。可见性走 env_projects（关联项目成员可读）+ 创建者兜底
// （未关联任何项目时创建者可管理，否则新环境无法关联第一个项目）。
type Env struct {
	ID          int64 `gorm:"primaryKey"`
	Name        string
	Description string
	Status      string
	CreatedBy   int64 `gorm:"index"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (e *Env) BeforeCreate(tx *gorm.DB) error {
	if e.ID == 0 {
		e.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（与迁移一致）。
func (Env) TableName() string { return "envs" }

// EnvProject 环境与项目的关联（表结构由 migrations/000009 建立）：env_id + project_id 唯一
// （重复关联 409）；env 删除时由库级 ON DELETE CASCADE 级联解除关联。
type EnvProject struct {
	ID        int64 `gorm:"primaryKey"`
	EnvID     int64 `gorm:"uniqueIndex:idx_env_projects_env_project,priority:1;index"`
	ProjectID int64 `gorm:"uniqueIndex:idx_env_projects_env_project,priority:2;index"`
	CreatedAt time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (p *EnvProject) BeforeCreate(tx *gorm.DB) error {
	if p.ID == 0 {
		p.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（与迁移一致）。
func (EnvProject) TableName() string { return "env_projects" }

// EnvVar 环境变量（表结构由 migrations/000009 建立）：env_id + key 唯一（重复 409）。
// ValueCipher 的语义按 IsSensitive 二分（见 migrations/000009 文件头）：
//   - 敏感：base64(nonce||AES-256-GCM 密文)，密钥零入库，读接口恒脱敏 ****（无明文回读）
//   - 非敏感：明文原文，读接口原样返回
//
// 修改变量 = 删旧建新（无 PATCH 端点）。Remark 仅备注用途。
type EnvVar struct {
	ID          int64  `gorm:"primaryKey"`
	EnvID       int64  `gorm:"uniqueIndex:idx_env_vars_env_key,priority:1;index"`
	Key         string `gorm:"uniqueIndex:idx_env_vars_env_key,priority:2"`
	ValueCipher string
	IsSensitive bool
	Remark      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (v *EnvVar) BeforeCreate(tx *gorm.DB) error {
	if v.ID == 0 {
		v.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（与迁移一致）。
func (EnvVar) TableName() string { return "env_vars" }

// KnowledgeNode 知识库目录树节点（表结构由 migrations/000011 建立）：语义与 Module 完全
// 一致（parent_id + 物化路径 path，名称以 "." 连接仅展示，组树/父子判定一律走 parent_id；
// 根节点 ParentID 为 NULL；同 parent 下 name 唯一由应用层校验，重名 409）。
type KnowledgeNode struct {
	ID        int64  `gorm:"primaryKey"`
	ProjectID int64  `gorm:"index"`
	ParentID  *int64 `gorm:"index"`
	Name      string
	Path      string
	CreatedBy int64 `gorm:"index"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// BeforeCreate 应用层生成主键（同 Module）。
func (n *KnowledgeNode) BeforeCreate(tx *gorm.DB) error {
	if n.ID == 0 {
		n.ID = NewID()
	}
	return nil
}

// KnowledgeDoc 知识库 MD 文档（表结构由 migrations/000011 建立）。NodeID 可空
// （NULL=未归类）；内容更新即覆盖，同时各写一行版本快照（KnowledgeDocVersion，
// 历史只增不改，见 migrations/000016）。
// ContentMd 为 MD 全文（≤200KB，应用层校验）；检索走 store 层 FTS5/ILIKE 抽象
// （internal/store/search.go）。
type KnowledgeDoc struct {
	ID        int64  `gorm:"primaryKey"`
	ProjectID int64  `gorm:"index"`
	NodeID    *int64 `gorm:"index"`
	Title     string
	ContentMd string `gorm:"column:content_md"`
	// CurrentVersion 由 knowledge_doc_versions 的最新版本派生；禁止迁移成第二份可写状态。
	CurrentVersion int   `gorm:"-"`
	CreatedBy      int64 `gorm:"index"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// BeforeCreate 应用层生成主键（同 Module）。
func (d *KnowledgeDoc) BeforeCreate(tx *gorm.DB) error {
	if d.ID == 0 {
		d.ID = NewID()
	}
	return nil
}

// KnowledgeDocVersion 知识库文档版本快照（表结构由 migrations/000016 建立）。
// 每次保存（创建/更新/恢复）各写一行（Content 存保存后的新值，最新版本=文档当前内容），
// 历史只增不改；doc_id + version 唯一；删除文档时随 doc_id 级联删除。
type KnowledgeDocVersion struct {
	ID        int64 `gorm:"primaryKey"`
	DocID     int64 `gorm:"uniqueIndex:idx_knowledge_doc_versions_doc_version,priority:1;index"`
	Version   int   `gorm:"uniqueIndex:idx_knowledge_doc_versions_doc_version,priority:2"`
	Content   string
	CreatedBy int64
	CreatedAt time.Time
}

// BeforeCreate 应用层生成主键（同 KnowledgeDoc）。
func (v *KnowledgeDocVersion) BeforeCreate(tx *gorm.DB) error {
	if v.ID == 0 {
		v.ID = NewID()
	}
	return nil
}

// Setting 运行时可变平台配置 KV（表结构由 migrations/000017 建立）：系统集成凭据等
// 运行期可变的配置。Value 语义按 Encrypted 二分：敏感项存 base64(nonce||AES-256-GCM 密文)
// （密钥来自 config security.encryption_key，零密钥入库，加解密见 service/settings.go）；
// 非敏感项明文。Key 为 TEXT 主键（业务命名如 ai.base_url，雪花 ID 不适用，BeforeCreate 不加）。
// 首启种子由 SettingsService.EnsureSettings 从 config.yaml 幂等导入（DB 有值不覆盖）。
type Setting struct {
	Key       string `gorm:"primaryKey;size:64"`
	Value     string
	Encrypted bool
	// UpdatedBy 最近一次修改者（users.id；种子写入时为 NULL）
	UpdatedBy *int64
	UpdatedAt time.Time
}

// TableName 显式指定表名（与迁移一致）。
func (Setting) TableName() string { return "settings" }

// CodeAnalysis AI 代码分析记录（表结构由 migrations/000018 与 000019 建立）：一次 MR
// 或分支分析一行，同一 MR/分支重复分析/重新分析 = 新记录（历史保留，报告页可回溯）。
// GitlabProjectID/GitlabMRIID 为分析时解析出的 GitLab 仓库与 MR 编号（URL 可指向任意仓库，
// 不依赖项目绑定映射；纯 IID 输入时用绑定值）；MR 元信息（标题/作者/分支）在异步执行拉取
// MR 详情后回填。Branch 为分支输入形态的目标分支名（000019 起，分支 URL 发起时记录；
// MR 模式为空串——与 GitlabMRIID=0 组合标记分支形态，分析语义 = 分支 vs 基线分支自
// merge-base 起的变更）。BaseBranch 为分支形态的对比基线（空串 = 仓库默认分支；版本线
// 仓库如 version/x.y.z 平行体系与 main 无共同历史时，可指定上一版本分支为基线）。
// Dimensions 为维度快照（字典改动不破坏历史）；Status 状态机
// pending → running → done / failed（Error 落列截断 2048）；Findings 为结构化问题清单；
// DiffFiles/DiffLines/Truncated 为 diff 拉取统计与截断标记（存在被安全上限截断/丢弃
// 未送审的内容时置位；diff 全量分块审查，无总行数封顶）。
type CodeAnalysis struct {
	ID              int64 `gorm:"primaryKey"`
	ProjectID       int64 `gorm:"index:idx_code_analyses_gitlab_mr"`
	GitlabProjectID *int64
	// GitlabPath 发起时从 URL 解析的 GitLab 项目路径（group/proj；纯 IID 输入为空串）。
	// 重新分析时无数字项目 ID 的记录（SSH 通道不回填 project_id）凭它复用。
	GitlabPath   string `gorm:"column:gitlab_path"`
	GitlabMRIID  int64  `gorm:"column:gitlab_mr_iid;index:idx_code_analyses_gitlab_mr"`
	Branch       string
	BaseBranch   string
	MRTitle      string
	MRAuthor     string
	SourceBranch string
	TargetBranch string
	Dimensions   DimensionList
	Status       string `gorm:"index"`
	Error        *string
	SummaryMD    string `gorm:"column:summary_md"`
	Findings     FindingList
	ProviderType string
	Model        string
	DiffFiles    int
	DiffLines    int
	Truncated    bool
	CreatedBy    int64 `gorm:"index"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (a *CodeAnalysis) BeforeCreate(tx *gorm.DB) error {
	if a.ID == 0 {
		a.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（与迁移一致）。
func (CodeAnalysis) TableName() string { return "code_analyses" }

// AnalysisDimension 代码分析维度字典（表结构由 migrations/000018 建立，页面设置维护）：
// key 全局唯一（发起分析的维度引用与列表筛选用）；label 展示名；sort 排序（小者在前）；
// Options 为枚举值（如 客户端[android/iOS/RD]、版本[1.1.6/1.1.8]）。分析记录存维度快照，
// 删维度不断历史（无外键）。由全局管理员经 /api/v1/code/dimensions 维护。
type AnalysisDimension struct {
	ID        int64 `gorm:"primaryKey"`
	Key       string
	Label     string
	Sort      int
	Options   DimensionOptionList
	CreatedBy *int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

// BeforeCreate 应用层生成主键（同 User）。
func (d *AnalysisDimension) BeforeCreate(tx *gorm.DB) error {
	if d.ID == 0 {
		d.ID = NewID()
	}
	return nil
}

// TableName 显式指定表名（与迁移一致）。
func (AnalysisDimension) TableName() string { return "analysis_dimensions" }

// Finding AI 代码审查的问题清单条目（CodeAnalysis.Findings 的 JSON 元素）。
// 同时经 OpenAPI x-go-type 作为 API 层的 CodeFinding 类型复用（字段命名与 spec 一致）。
// Severity 取值 P0~P3（P0 最严重：阻塞性缺陷 / P1 重要 / P2 一般 / P3 建议级）；
// Category 为问题类别（正确性/边界/安全/性能/规范/测试影响等，模型自由短语）。
type Finding struct {
	Severity    string `json:"severity"`
	File        string `json:"file"`
	Line        int    `json:"line"`
	Category    string `json:"category"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Suggestion  string `json:"suggestion"`
}

// DimensionSnapshot 分析记录的维度快照（CodeAnalysis.Dimensions 的 JSON 元素）：
// 发起时刻的 {key,label,value}，字典后续改动不影响历史报告。value 为用户选择的枚举值
// （未选为空串）。
type DimensionSnapshot struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// DimensionOption 维度字典的枚举值（AnalysisDimension.Options 的 JSON 元素）：
// value 为取值（如 android），sort 为选项内排序（小者在前，缺省 0）。
type DimensionOption struct {
	Value string `json:"value"`
	Sort  int    `json:"sort"`
}

// FindingList 问题清单列表（code_analyses.findings JSON 文本列）。
type FindingList = jsonList[Finding]

// DimensionList 维度快照列表（code_analyses.dimensions JSON 文本列）。
type DimensionList = jsonList[DimensionSnapshot]

// DimensionOptionList 维度枚举值列表（analysis_dimensions.options JSON 文本列）。
type DimensionOptionList = jsonList[DimensionOption]

// IDList 以 JSON 文本存库的 ID 列表（元素序列化为带引号十进制字符串，防 JS Number 精度丢失）。
type IDList = jsonList[ID]

// jsonList 以 JSON 文本存库的列表列（Valuer/Scanner，SQLite/PG 通用）。
type jsonList[T any] []T

// TagList 用例标签列表。
type TagList = jsonList[string]

// ImpactEndList 影响端列表（项目枚举与缺陷取值共用：projects.impact_ends / defects.impact_ends）。
type ImpactEndList = jsonList[string]

// StepList 用例步骤列表。
type StepList = jsonList[CaseStep]

// PermList 身份权限列表（job_roles.permissions 的 JSON 文本列，nil=未配置不限制）。
type PermList = jsonList[string]

// Value 实现 driver.Valuer：写入库时序列化为 JSON 文本（nil 存 "[]"）。
func (j jsonList[T]) Value() (driver.Value, error) {
	if j == nil {
		return "[]", nil
	}
	b, err := json.Marshal([]T(j))
	if err != nil {
		return nil, fmt.Errorf("序列化 JSON 列: %w", err)
	}
	return string(b), nil
}

// Scan 实现 sql.Scanner：从库中读出 JSON 文本并反序列化。
func (j *jsonList[T]) Scan(src any) error {
	var data string
	switch v := src.(type) {
	case nil:
		*j = nil
		return nil
	case []byte:
		data = string(v)
	case string:
		data = v
	default:
		return fmt.Errorf("无法从 %T 反序列化 JSON 列", src)
	}
	if data == "" {
		*j = nil
		return nil
	}
	var out []T
	if err := json.Unmarshal([]byte(data), &out); err != nil {
		return fmt.Errorf("反序列化 JSON 列 %q: %w", data, err)
	}
	*j = out
	return nil
}
