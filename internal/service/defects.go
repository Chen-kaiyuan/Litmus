// 缺陷域（M4-1 + M4-2 + M4-3）：完整缺陷系统（常规字段 + 影响端枚举 + 缺陷↔用例双向关联 + 评论时间线）
// + 草稿转正式 + AI 缺陷分析 + GitLab 双向同步挂钩。设计语义见 docs/design-decisions.md §5 与 docs/m4-plan.md §3。
//
// 状态机（固定枚举 + 合法迁移表，非法 409；评论/系统操作不隐式改状态）：
//
//	open → confirmed / resolved / rejected
//	confirmed → resolved / rejected
//	resolved → verified / open（重开）
//	verified → closed
//	rejected → closed
//
// 权限（身份权限制，scope 走 ResDefects，见 authz.go 文件头）：
//   - 读：所有登录用户（身份门 defects:read 收窄）
//   - 创建 + 业务写（改字段/状态/关联/评论/草稿转正式/AI 分析触发）：身份门 defects:write
//   - 删除：身份门 defects:delete
//
// 影响端：defects.impact_ends 取值必须 ∈ 项目枚举 projects.impact_ends（非法 400）；
// 枚举管理走 PATCH projects（project_manager，至少留一端）。
//
// 草稿转正式（ConvertDraft）：title/description（=repro_steps MD，附件引用拼在尾部）带入，
// 来源计划项的 case_id 自动建 discovered 链接（项或用例已删除则不建）；转正式后草稿标记
// converted 并回填 converted_defect_id；重复转正式 409。事务提交后若 AI Provider 已配置，
// 同步自动预生成一次缺陷分析（M4-2）——失败不阻断转正式（WARN 日志 + 不落表）。
//
// AI 缺陷分析（M4-2）：输入=缺陷全文 + 关联用例当前内容（M5 前不做检索），输出 MD 四段直文
// （根因假设/复现步骤补全/影响面/回归建议，仅剥围栏容忍不做 JSON 解析）；产物落
// defect_ai_analyses 只增不改（MD 为存储源，HTML 渲染是前端的事）；触发=手动（缺陷详情按钮，
// 写权限同缺陷业务写，provider 未配置 400 明确提示）+ 转正式自动预生成；生成失败 500 带
// 错误摘要不落表（ErrDefectAnalysis）。详情接口附带 latest_analysis（最新一条全文）。
//
// 评论：web 源=平台界面（author=当前用户）；gitlab 源=issue 评论回流（M4-3，见 gitlabsync.go）；
// system 源为枚举预留。GitlabIssueIid 由 M4-3 双向同步回填（出向建 issue / 入向外部创建）。
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/ai/prompts"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 缺陷状态取值（与 OpenAPI DefectStatus 枚举一致）。
const (
	DefectStatusOpen      = "open"
	DefectStatusConfirmed = "confirmed"
	DefectStatusResolved  = "resolved"
	DefectStatusVerified  = "verified"
	DefectStatusRejected  = "rejected"
	DefectStatusClosed    = "closed"
)

// 缺陷草稿状态（migrations/000010 起；存量草稿回填 open）。
const (
	DefectDraftStatusOpen      = "open"
	DefectDraftStatusConverted = "converted"
)

// 草稿转正式的字段缺省值（请求未覆盖时使用，中档取值）。
const (
	DefectDefaultSeverity = "S2"
	DefectDefaultPriority = "P2"
)

// 评论来源取值（与 OpenAPI DefectCommentSource 枚举一致；本期只落 web）。
const DefectCommentSourceWeb = "web"

// 关联类型取值（与 OpenAPI DefectCaseLinkType 枚举一致）。
const (
	DefectLinkDiscovered = "discovered"
	DefectLinkRegression = "regression"
)

// 缺陷域字段长度上限（字符）。
const (
	MaxDefectTitleLen       = 256
	MaxDefectDescriptionLen = 65536
	MaxDefectMilestoneLen   = 128
	MaxDefectTagCount       = 32
	MaxDefectTagLen         = 64
	MaxDefectCommentLen     = 2048
)

// validDefectStatuses 状态枚举（与 OpenAPI DefectStatus 一致）。
var validDefectStatuses = map[string]struct{}{
	DefectStatusOpen: {}, DefectStatusConfirmed: {}, DefectStatusResolved: {},
	DefectStatusVerified: {}, DefectStatusRejected: {}, DefectStatusClosed: {},
}

// validDefectSeverities 严重级枚举（S0 最严重）。
var validDefectSeverities = map[string]struct{}{"S0": {}, "S1": {}, "S2": {}, "S3": {}}

// validDefectPriorities 优先级枚举。
var validDefectPriorities = map[string]struct{}{"P0": {}, "P1": {}, "P2": {}, "P3": {}}

// validDefectLinkTypes 关联类型枚举（discovered=发现自该用例 / regression=衍生回归用例）。
var validDefectLinkTypes = map[string]struct{}{
	DefectLinkDiscovered: {}, DefectLinkRegression: {},
}

// defectStatusTransitions 合法状态迁移表（不在表内的迁移一律 409）。
var defectStatusTransitions = map[string]map[string]struct{}{
	DefectStatusOpen:      {DefectStatusConfirmed: {}, DefectStatusResolved: {}, DefectStatusRejected: {}},
	DefectStatusConfirmed: {DefectStatusResolved: {}, DefectStatusRejected: {}},
	DefectStatusResolved:  {DefectStatusVerified: {}, DefectStatusOpen: {}}, // open 即重开（reopened）
	DefectStatusVerified:  {DefectStatusClosed: {}},
	DefectStatusRejected:  {DefectStatusClosed: {}},
}

// ErrDefectAnalysis AI 缺陷分析生成失败（HTTP 500 由 handler 映射，带错误摘要；不落表）。
var ErrDefectAnalysis = errors.New("AI 缺陷分析生成失败")

// DefectService 缺陷域服务。ai 为 AI 集成运行时容器（settings 保存后热替换；
// Provider nil=未配置——分析手动触发返回 400 明确提示，转正式自动预生成跳过，降级守卫
// 同 generation 语义）；Type/Model 供分析落库记录。
// gitlabSync 为 nil 表示 GitLab 同步未装配（M4-3：建缺陷/评论/状态变更不触发出向）；
// 装配后出向是否触发由 settings 快照与项目级映射决定（见 gitlabsync.go 文件头）。
// 出向在事务提交后执行，失败不阻断业务（WARN + 审计）。
// notify 飞书群通知（M5-3）：建缺陷/状态变更/指派变更后异步发群消息，降级与失败语义
// 见 notify.go 文件头（notify 为 nil 时跳过——由调用方保证非 nil，防御性跳过在方法内）。
type DefectService struct {
	db         *gorm.DB
	ai         *Holder[AIRuntime]
	gitlabSync *GitlabSyncService
	notify     *NotifyService
}

// NewDefectService 构造缺陷域服务（ai 容器由 main 经 SettingsService 挂载，测试注入
// Mock 运行时；nil 容器按未配置处理）。
func NewDefectService(db *gorm.DB, ai *Holder[AIRuntime], gitlabSync *GitlabSyncService, notify *NotifyService) *DefectService {
	return &DefectService{db: db, ai: ai, gitlabSync: gitlabSync, notify: notify}
}

// aiRuntime 取当前 AI 运行时（未挂载容器返回零值 = 未配置）。
func (s *DefectService) aiRuntime() AIRuntime {
	if s.ai == nil {
		return AIRuntime{}
	}
	return s.ai.Get()
}

// DefectInput 创建缺陷入参。DiscoveredCaseID 提供时创建 discovered 链接
//（用例须存在且属本项目，否则 400）。
type DefectInput struct {
	Title            string
	Description      string
	Severity         string
	Priority         string
	AssigneeID       *int64
	Milestone        string
	Tags             []string
	ImpactEnds       []string
	DiscoveredCaseID *int64
}

// DefectPatch 更新缺陷入参（nil 字段不修改）。Assignee/AssigneeSet 表达 assignee_id 三态：
// 缺省不改 / 显式 null 清空 / 传值指派。Tags/ImpactEnds 非 nil 即整体替换（空数组=清空）。
type DefectPatch struct {
	Title         *string
	Description   *string
	Severity      *string
	Priority      *string
	Status        *string
	Milestone     *string
	Tags          []string
	ImpactEnds    []string
	Assignee      *int64
	AssigneeSet   bool
}

// DefectListQuery 列表过滤与分页（keyword 匹配标题）。
type DefectListQuery struct {
	Status     string
	Severity   string
	Keyword    string
	AssigneeID *int64
	Limit      int
	Offset     int
}

// DefectCaseLinkView 关联链接视图（含用例编号/标题，供前端展示）。
type DefectCaseLinkView struct {
	Link      store.DefectCaseLink
	CaseNo    string
	CaseTitle string
}

// DefectCommentView 评论视图（含作者名；author_id 为空时作者名为空串）。
type DefectCommentView struct {
	Comment    store.DefectComment
	AuthorName string
}

// DefectDetail 缺陷详情（关联用例链接 + 评论时间线 + 最新 AI 分析全文；M4-2）。
type DefectDetail struct {
	Defect         store.Defect
	Links          []DefectCaseLinkView
	Comments       []DefectCommentView
	LatestAnalysis *store.DefectAIAnalysis // 最新一条分析全文（从未生成过为 nil）
}

// DefectDraftConvertInput 草稿转正式入参（severity/priority 缺省 S2/P2；字段可覆盖）。
type DefectDraftConvertInput struct {
	Severity   string
	Priority   string
	AssigneeID *int64
	ImpactEnds []string
}

// CreateDefect 创建缺陷（写=defects:write 身份门，见文件头权限语义）：
// 校验通过后事务内建缺陷，DiscoveredCaseID 提供时一并建 discovered 链接。
func (s *DefectService) CreateDefect(id *Identity, projectID int64, in DefectInput) (*DefectDetail, error) {
	if err := authorizeProjectResource(s.db, id, projectID, ResDefects, ScopeWrite); err != nil {
		return nil, err
	}
	if in.Title == "" || len([]rune(in.Title)) > MaxDefectTitleLen {
		return nil, fmt.Errorf("%w: 缺陷标题非法（非空且不超过 %d 字符）", ErrInvalidArgument, MaxDefectTitleLen)
	}
	if len([]rune(in.Description)) > MaxDefectDescriptionLen {
		return nil, fmt.Errorf("%w: 缺陷描述不能超过 %d 字符", ErrInvalidArgument, MaxDefectDescriptionLen)
	}
	if _, ok := validDefectSeverities[in.Severity]; !ok {
		return nil, fmt.Errorf("%w: 严重级 %q 非法（S0~S3）", ErrInvalidArgument, in.Severity)
	}
	if _, ok := validDefectPriorities[in.Priority]; !ok {
		return nil, fmt.Errorf("%w: 优先级 %q 非法（P0~P3）", ErrInvalidArgument, in.Priority)
	}
	if len([]rune(in.Milestone)) > MaxDefectMilestoneLen {
		return nil, fmt.Errorf("%w: milestone 不能超过 %d 字符", ErrInvalidArgument, MaxDefectMilestoneLen)
	}
	if err := validateTags(in.Tags); err != nil {
		return nil, err
	}
	project, err := s.loadProject(projectID)
	if err != nil {
		return nil, err
	}
	if err := validateImpactEnds(in.ImpactEnds, &project); err != nil {
		return nil, err
	}
	if in.AssigneeID != nil {
		if err := s.validateAssignee(projectID, *in.AssigneeID); err != nil {
			return nil, err
		}
	}
	if in.DiscoveredCaseID != nil {
		if err := s.validateCaseInProject(*in.DiscoveredCaseID, projectID); err != nil {
			return nil, err
		}
	}

	defect := &store.Defect{
		ProjectID: projectID, Title: in.Title, Description: in.Description,
		Severity: in.Severity, Priority: in.Priority, Status: DefectStatusOpen,
		AssigneeID: in.AssigneeID, Milestone: in.Milestone,
		Tags: in.Tags, ImpactEnds: in.ImpactEnds, CreatedBy: id.UserID,
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(defect).Error; err != nil {
			return fmt.Errorf("创建缺陷: %w", err)
		}
		if in.DiscoveredCaseID != nil {
			link := store.DefectCaseLink{
				DefectID: defect.ID, CaseID: *in.DiscoveredCaseID,
				LinkType: DefectLinkDiscovered, CreatedBy: id.UserID,
			}
			if err := tx.Create(&link).Error; err != nil {
				return fmt.Errorf("创建 discovered 关联: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// GitLab 出向：事务提交后建 issue 并回填 iid（未配置/失败不阻断，见文件头）
	if s.gitlabSync != nil {
		s.gitlabSync.SyncDefectCreated(defect)
	}
	// 飞书群通知（M5-3）：事务提交后异步发「缺陷新建」（降级/失败不阻断，见 notify.go 文件头）
	s.notify.NotifyDefectCreated(defect, actorName(id))
	return s.defectDetail(defect)
}

// ListDefects 项目内缺陷分页列表（按创建倒序）+ 过滤（status/severity/keyword/assignee_id）。
// 读=所有登录用户。
func (s *DefectService) ListDefects(id *Identity, projectID int64, q DefectListQuery) ([]store.Defect, int64, error) {
	if err := authorizeProjectResource(s.db, id, projectID, ResDefects, ScopeRead); err != nil {
		return nil, 0, err
	}
	base := s.db.Model(&store.Defect{}).Where("project_id = ?", projectID)
	if q.Status != "" {
		base = base.Where("status = ?", q.Status)
	}
	if q.Severity != "" {
		base = base.Where("severity = ?", q.Severity)
	}
	if q.Keyword != "" {
		base = base.Where("title LIKE ? ESCAPE '\\'", likePattern(q.Keyword))
	}
	if q.AssigneeID != nil {
		base = base.Where("assignee_id = ?", *q.AssigneeID)
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("统计缺陷数: %w", err)
	}
	if q.Limit <= 0 {
		q.Limit = 20
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	var defects []store.Defect
	if err := base.Order("id DESC").Limit(q.Limit).Offset(q.Offset).Find(&defects).Error; err != nil {
		return nil, 0, fmt.Errorf("查询缺陷列表: %w", err)
	}
	return defects, total, nil
}

// GetDefect 缺陷详情（基本信息 + 关联用例链接 + 评论时间线）。
func (s *DefectService) GetDefect(id *Identity, defectID int64) (*DefectDetail, error) {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeRead)
	if err != nil {
		return nil, err
	}
	return s.defectDetail(defect)
}

// UpdateDefect 修改缺陷字段（写=manager+tester，developer 其余字段 403）：
// 状态走合法迁移表（非法 409）；severity/priority 枚举 400；impact_ends ∈ 项目枚举；
// assignee 三态（缺省不改 / null 清空 / 传值须为项目成员）。
func (s *DefectService) UpdateDefect(id *Identity, defectID int64, p DefectPatch) (*DefectDetail, error) {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	empty := p.Title == nil && p.Description == nil && p.Severity == nil && p.Priority == nil &&
		p.Status == nil && p.Milestone == nil && p.Tags == nil && p.ImpactEnds == nil && !p.AssigneeSet
	if empty {
		return nil, fmt.Errorf("%w: 未提供任何要修改的字段", ErrInvalidArgument)
	}
	if p.Title != nil && (*p.Title == "" || len([]rune(*p.Title)) > MaxDefectTitleLen) {
		return nil, fmt.Errorf("%w: 缺陷标题非法（非空且不超过 %d 字符）", ErrInvalidArgument, MaxDefectTitleLen)
	}
	if p.Description != nil && len([]rune(*p.Description)) > MaxDefectDescriptionLen {
		return nil, fmt.Errorf("%w: 缺陷描述不能超过 %d 字符", ErrInvalidArgument, MaxDefectDescriptionLen)
	}
	if p.Milestone != nil && len([]rune(*p.Milestone)) > MaxDefectMilestoneLen {
		return nil, fmt.Errorf("%w: milestone 不能超过 %d 字符", ErrInvalidArgument, MaxDefectMilestoneLen)
	}
	if p.Severity != nil {
		if _, ok := validDefectSeverities[*p.Severity]; !ok {
			return nil, fmt.Errorf("%w: 严重级 %q 非法（S0~S3）", ErrInvalidArgument, *p.Severity)
		}
	}
	if p.Priority != nil {
		if _, ok := validDefectPriorities[*p.Priority]; !ok {
			return nil, fmt.Errorf("%w: 优先级 %q 非法（P0~P3）", ErrInvalidArgument, *p.Priority)
		}
	}
	if p.Tags != nil {
		if err := validateTags(p.Tags); err != nil {
			return nil, err
		}
	}
	var project store.Project
	if p.ImpactEnds != nil {
		project, err = s.loadProject(defect.ProjectID)
		if err != nil {
			return nil, err
		}
		if err := validateImpactEnds(p.ImpactEnds, &project); err != nil {
			return nil, err
		}
	}
	if p.AssigneeSet && p.Assignee != nil {
		if err := s.validateAssignee(defect.ProjectID, *p.Assignee); err != nil {
			return nil, err
		}
	}
	newStatus := defect.Status
	if p.Status != nil {
		if _, ok := validDefectStatuses[*p.Status]; !ok {
			return nil, fmt.Errorf("%w: 状态 %q 非法（open/confirmed/resolved/verified/rejected/closed）",
				ErrInvalidArgument, *p.Status)
		}
		if !validStatusTransition(defect.Status, *p.Status) {
			return nil, fmt.Errorf("%w: 非法状态迁移 %s → %s（当前 %s 仅可迁移至 %s）",
				ErrConflict, defect.Status, *p.Status, defect.Status, joinStatusTargets(defect.Status))
		}
		newStatus = *p.Status
	}

	updates := map[string]any{"updated_at": time.Now()}
	if p.Title != nil {
		updates["title"] = *p.Title
	}
	if p.Description != nil {
		updates["description"] = *p.Description
	}
	if p.Severity != nil {
		updates["severity"] = *p.Severity
	}
	if p.Priority != nil {
		updates["priority"] = *p.Priority
	}
	if p.Status != nil {
		updates["status"] = newStatus
	}
	if p.Milestone != nil {
		updates["milestone"] = *p.Milestone
	}
	if p.Tags != nil {
		updates["tags"] = store.TagList(p.Tags) // 包 Valuer 类型：裸 []string 会被拼成 SQL 行值
	}
	if p.ImpactEnds != nil {
		updates["impact_ends"] = store.ImpactEndList(p.ImpactEnds)
	}
	if p.AssigneeSet {
		updates["assignee_id"] = p.Assignee
	}
	if err := s.db.Model(&store.Defect{}).Where("id = ?", defectID).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("更新缺陷: %w", err)
	}
	// 重读组装（Updates 不回写指针/列表字段）
	var updated store.Defect
	if err := s.db.First(&updated, defectID).Error; err != nil {
		return nil, fmt.Errorf("重读缺陷: %w", err)
	}
	// GitLab 出向：状态变化同步（未配置/失败不阻断，见文件头）
	if s.gitlabSync != nil && p.Status != nil {
		s.gitlabSync.SyncState(&updated, defect.Status, newStatus)
	}
	// 飞书群通知（M5-3）：状态变更与指派变更各自通知（同一请求可同时触发两条；
	// 降级/失败不阻断，见 notify.go 文件头）
	if p.Status != nil {
		s.notify.NotifyDefectStatus(&updated, defect.Status, newStatus)
	}
	if p.AssigneeSet {
		s.notify.NotifyDefectAssignee(&updated, p.Assignee)
	}
	return s.defectDetail(&updated)
}

// DeleteDefect 删除缺陷（仅 project_manager）：同一事务级联删关联链接/评论/AI 分析；
// 库级 ON DELETE CASCADE 兜底。
func (s *DefectService) DeleteDefect(id *Identity, defectID int64) error {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeDelete)
	if err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("defect_id = ?", defect.ID).Delete(&store.DefectCaseLink{}).Error; err != nil {
			return fmt.Errorf("级联删除关联用例: %w", err)
		}
		if err := tx.Where("defect_id = ?", defect.ID).Delete(&store.DefectComment{}).Error; err != nil {
			return fmt.Errorf("级联删除评论: %w", err)
		}
		if err := tx.Where("defect_id = ?", defect.ID).Delete(&store.DefectAIAnalysis{}).Error; err != nil {
			return fmt.Errorf("级联删除 AI 分析: %w", err)
		}
		res := tx.Delete(&store.Defect{}, defect.ID)
		if res.Error != nil {
			return fmt.Errorf("删除缺陷: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// CreateComment 创建缺陷评论（写=defects:write 身份门，见文件头权限语义；
// source=web，author=当前用户；gitlab/system 源为 M4-3 预留）。
func (s *DefectService) CreateComment(id *Identity, defectID int64, content string) (*DefectCommentView, error) {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if content == "" || len([]rune(content)) > MaxDefectCommentLen {
		return nil, fmt.Errorf("%w: 评论内容非法（非空且不超过 %d 字符）", ErrInvalidArgument, MaxDefectCommentLen)
	}
	authorID := id.UserID
	comment := store.DefectComment{
		DefectID: defect.ID, AuthorID: &authorID,
		Source: DefectCommentSourceWeb, Content: content,
	}
	if err := s.db.Create(&comment).Error; err != nil {
		return nil, fmt.Errorf("创建缺陷评论: %w", err)
	}
	name := id.DisplayName
	if name == "" {
		name = id.Username
	}
	// GitLab 出向：平台评论同步为 issue note（未配置/失败不阻断，见文件头）
	if s.gitlabSync != nil {
		s.gitlabSync.SyncComment(defect, name, content)
	}
	return &DefectCommentView{Comment: comment, AuthorName: name}, nil
}

// ListComments 缺陷评论列表（按创建顺序，时间线展示；读=所有登录用户）。
func (s *DefectService) ListComments(id *Identity, defectID int64) ([]DefectCommentView, error) {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeRead)
	if err != nil {
		return nil, err
	}
	return s.listComments(defect.ID)
}

// CreateCaseLink 建立缺陷↔用例关联（写=defects:write 身份门）：
// link_type ∈ discovered/regression；用例须存在且与缺陷同项目（否则 400）；
// 同一 defect+case+type 唯一（重复 409，库级唯一索引兜底）。
func (s *DefectService) CreateCaseLink(id *Identity, defectID, caseID int64, linkType string) (*DefectCaseLinkView, error) {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if _, ok := validDefectLinkTypes[linkType]; !ok {
		return nil, fmt.Errorf("%w: link_type %q 非法（discovered/regression）", ErrInvalidArgument, linkType)
	}
	var c store.TestCase
	err = s.db.Where("id = ? AND project_id = ?", caseID, defect.ProjectID).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("%w: 用例不存在或不属于缺陷所在项目", ErrInvalidArgument)
	}
	if err != nil {
		return nil, fmt.Errorf("查询用例: %w", err)
	}
	var count int64
	if err := s.db.Model(&store.DefectCaseLink{}).
		Where("defect_id = ? AND case_id = ? AND link_type = ?", defectID, caseID, linkType).
		Count(&count).Error; err != nil {
		return nil, fmt.Errorf("查询关联唯一性: %w", err)
	}
	if count > 0 {
		return nil, fmt.Errorf("%w: 缺陷与用例 %s 已存在 %s 关联", ErrConflict, c.CaseNo, linkType)
	}
	link := store.DefectCaseLink{
		DefectID: defect.ID, CaseID: caseID, LinkType: linkType, CreatedBy: id.UserID,
	}
	if err := s.db.Create(&link).Error; err != nil {
		if isDuplicateError(err) {
			return nil, fmt.Errorf("%w: 缺陷与用例 %s 已存在 %s 关联", ErrConflict, c.CaseNo, linkType)
		}
		return nil, fmt.Errorf("创建关联: %w", err)
	}
	return &DefectCaseLinkView{Link: link, CaseNo: c.CaseNo, CaseTitle: c.Title}, nil
}

// DeleteCaseLink 删除缺陷与用例的关联（写=defects:write 身份门；链接不存在或不属于该缺陷 404）。
func (s *DefectService) DeleteCaseLink(id *Identity, defectID, linkID int64) error {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeWrite)
	if err != nil {
		return err
	}
	res := s.db.Where("id = ? AND defect_id = ?", linkID, defect.ID).Delete(&store.DefectCaseLink{})
	if res.Error != nil {
		return fmt.Errorf("删除关联: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// ConvertDraft 草稿转正式缺陷（写=defects:write 身份门，见文件头权限语义）：
//   - 草稿须未转正式（已转换 → 409）；权限按草稿所属项目判定（非成员 404）
//   - title/description 带入（description = repro_steps MD，附件引用拼在尾部）
//   - 来源计划项的 case_id 自动建 discovered 链接（项或用例已删除则不建链接）
//   - 请求可覆盖 severity/priority（缺省 S2/P2）/assignee_id/impact_ends
//   - 同一事务内：建缺陷 + 建链接 + 草稿标记 converted 并回填 converted_defect_id
//   - 事务提交后 AI Provider 已配置时同步自动预生成一次缺陷分析（M4-2）：失败不阻断转正式
//     （WARN 日志 + 不落表）；provider 未配置跳过。ctx 透传 Provider 控制超时
func (s *DefectService) ConvertDraft(ctx context.Context, id *Identity, draftID int64, in DefectDraftConvertInput) (*DefectDetail, error) {
	var draft store.DefectDraft
	if err := s.db.First(&draft, draftID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询缺陷草稿: %w", err)
	}
	if err := authorizeProjectResource(s.db, id, draft.ProjectID, ResDefects, ScopeWrite); err != nil {
		return nil, err
	}
	if draft.Status == DefectDraftStatusConverted {
		return nil, fmt.Errorf("%w: 草稿已转正式（defect_id=%s）", ErrConflict, store.ID(*draft.ConvertedDefectID))
	}
	severity, priority := in.Severity, in.Priority
	if severity == "" {
		severity = DefectDefaultSeverity
	}
	if priority == "" {
		priority = DefectDefaultPriority
	}
	if _, ok := validDefectSeverities[severity]; !ok {
		return nil, fmt.Errorf("%w: 严重级 %q 非法（S0~S3）", ErrInvalidArgument, severity)
	}
	if _, ok := validDefectPriorities[priority]; !ok {
		return nil, fmt.Errorf("%w: 优先级 %q 非法（P0~P3）", ErrInvalidArgument, priority)
	}
	project, err := s.loadProject(draft.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := validateImpactEnds(in.ImpactEnds, &project); err != nil {
		return nil, err
	}
	if in.AssigneeID != nil {
		if err := s.validateAssignee(draft.ProjectID, *in.AssigneeID); err != nil {
			return nil, err
		}
	}

	// discovered 链接的用例：回溯来源计划项的 case_id（项或用例已删除则不建链接）
	discoveredCaseID := int64(0)
	if item, err := loadPlanItem(s.db, draft.SourceItemID); err == nil && item.CaseID != 0 {
		var c store.TestCase
		if err := s.db.First(&c, item.CaseID).Error; err == nil {
			discoveredCaseID = c.ID
		}
	}
	description := draft.ReproSteps
	if extra := s.appendAttachmentRefs(draft.AttachmentIDs); extra != "" {
		description += extra
	}

	defect := &store.Defect{
		ProjectID: draft.ProjectID, Title: draft.Title, Description: description,
		Severity: severity, Priority: priority, Status: DefectStatusOpen,
		AssigneeID: in.AssigneeID, ImpactEnds: in.ImpactEnds, CreatedBy: id.UserID,
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(defect).Error; err != nil {
			return fmt.Errorf("创建缺陷: %w", err)
		}
		if discoveredCaseID != 0 {
			link := store.DefectCaseLink{
				DefectID: defect.ID, CaseID: discoveredCaseID,
				LinkType: DefectLinkDiscovered, CreatedBy: id.UserID,
			}
			if err := tx.Create(&link).Error; err != nil {
				return fmt.Errorf("建立 discovered 关联: %w", err)
			}
		}
		if err := tx.Model(&store.DefectDraft{}).Where("id = ?", draft.ID).Updates(map[string]any{
			"status": DefectDraftStatusConverted, "converted_defect_id": defect.ID,
		}).Error; err != nil {
			return fmt.Errorf("标记草稿已转正式: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 转正式自动预生成（事务提交后执行，失败不阻断转正式——详见文件头）
	if s.aiRuntime().Provider != nil {
		if _, aerr := s.generateAnalysis(ctx, defect, id.UserID); aerr != nil {
			slog.Warn("转正式自动预生成缺陷分析失败（不阻断转正式）",
				"defect_id", store.ID(defect.ID), "err", aerr)
		}
	}
	// GitLab 出向：事务提交后建 issue 并回填 iid（未配置/失败不阻断，见文件头）
	if s.gitlabSync != nil {
		s.gitlabSync.SyncDefectCreated(defect)
	}
	// 飞书群通知（M5-3）：转正式等同缺陷新建（降级/失败不阻断，见 notify.go 文件头）
	s.notify.NotifyDefectCreated(defect, actorName(id))
	return s.defectDetail(defect)
}

// AnalyzeDefect 手动触发 AI 缺陷分析（写=manager+tester，同缺陷业务写——触发即调 LLM 产生消耗，
// 不放开 developer；非成员 404）：prompt（缺陷全文 + 关联用例当前内容）→ Provider → 剥围栏 →
// 落 defect_ai_analyses（只增不改）。Provider 未配置 → 400 明确提示（降级守卫文案同 generation）；
// 生成失败 → ErrDefectAnalysis（handler 映射 500 带错误摘要，不落表）。
func (s *DefectService) AnalyzeDefect(ctx context.Context, id *Identity, defectID int64) (*store.DefectAIAnalysis, error) {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if s.aiRuntime().Provider == nil {
		return nil, fmt.Errorf("%w: AI Provider 未配置，无法生成缺陷分析（config.yaml 配置 ai 段后启用）", ErrInvalidArgument)
	}
	return s.generateAnalysis(ctx, defect, id.UserID)
}

// ListAnalyses 缺陷 AI 分析历史列表（按创建倒序，含全文；读=任意项目成员）。
func (s *DefectService) ListAnalyses(id *Identity, defectID int64) ([]store.DefectAIAnalysis, error) {
	defect, err := s.loadDefectForAuth(id, defectID, ScopeRead)
	if err != nil {
		return nil, err
	}
	var items []store.DefectAIAnalysis
	if err := s.db.Where("defect_id = ?", defect.ID).Order("id DESC").Find(&items).Error; err != nil {
		return nil, fmt.Errorf("查询缺陷 AI 分析历史: %w", err)
	}
	return items, nil
}

// generateAnalysis 生成缺陷分析并落库（手动触发与转正式自动预生成共用；权限已由调用方判定）。
func (s *DefectService) generateAnalysis(ctx context.Context, defect *store.Defect, userID int64) (*store.DefectAIAnalysis, error) {
	cases, err := s.linkedCasesForPrompt(defect.ID)
	if err != nil {
		return nil, err
	}
	messages, err := prompts.DefectMessages(prompts.DefectPrompt{
		Title: defect.Title, Description: defect.Description,
		Severity: defect.Severity, Priority: defect.Priority, Status: defect.Status,
		ImpactEnds: strings.Join(defect.ImpactEnds, "、"), Cases: cases,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrDefectAnalysis, truncateRunes(err.Error(), maxSessionErrorRunes))
	}
	rt := s.aiRuntime()
	if rt.Provider == nil {
		return nil, fmt.Errorf("%w: AI Provider 未配置（分析中配置被清空）", ErrDefectAnalysis)
	}
	raw, err := rt.Provider.ChatCompletion(ctx, messages)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrDefectAnalysis, truncateRunes(err.Error(), maxSessionErrorRunes))
	}
	content := ai.StripCodeFences(raw)
	if content == "" {
		return nil, fmt.Errorf("%w: 模型输出为空", ErrDefectAnalysis)
	}
	analysis := &store.DefectAIAnalysis{
		DefectID: defect.ID, ContentMD: content,
		ProviderType: rt.Type, Model: rt.Model, CreatedBy: userID,
	}
	if err := s.db.Create(analysis).Error; err != nil {
		return nil, fmt.Errorf("落库缺陷 AI 分析: %w", err)
	}
	return analysis, nil
}

// linkedCasesForPrompt 取缺陷关联用例的当前内容（含步骤，按链接创建顺序；M4-1 的 case_links——
// 用例删除时链接已级联清理，防御性跳过未命中行）。
func (s *DefectService) linkedCasesForPrompt(defectID int64) ([]prompts.DefectPromptCase, error) {
	var links []store.DefectCaseLink
	if err := s.db.Where("defect_id = ?", defectID).Order("id").Find(&links).Error; err != nil {
		return nil, fmt.Errorf("查询缺陷关联用例链接: %w", err)
	}
	if len(links) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(links))
	for _, l := range links {
		ids = append(ids, l.CaseID)
	}
	var cases []store.TestCase
	if err := s.db.Where("id IN ?", ids).Find(&cases).Error; err != nil {
		return nil, fmt.Errorf("查询关联用例内容: %w", err)
	}
	caseByID := make(map[int64]store.TestCase, len(cases))
	for i := range cases {
		caseByID[cases[i].ID] = cases[i]
	}
	out := make([]prompts.DefectPromptCase, 0, len(links))
	for _, l := range links {
		c, ok := caseByID[l.CaseID]
		if !ok {
			continue
		}
		steps := make([]prompts.DefectPromptStep, 0, len(c.Steps))
		for _, st := range c.Steps {
			steps = append(steps, prompts.DefectPromptStep{No: st.No, Step: st.Step, Expected: st.Expected})
		}
		out = append(out, prompts.DefectPromptCase{
			LinkType: l.LinkType, CaseNo: c.CaseNo, Title: c.Title,
			Precondition: c.Precondition, Priority: c.Priority, Steps: steps,
		})
	}
	return out, nil
}

// latestAnalysis 取缺陷最新一条 AI 分析（无记录返回 nil；详情接口 latest_analysis 用）。
func (s *DefectService) latestAnalysis(defectID int64) (*store.DefectAIAnalysis, error) {
	var a store.DefectAIAnalysis
	err := s.db.Where("defect_id = ?", defectID).Order("id DESC").First(&a).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询最新 AI 分析: %w", err)
	}
	return &a, nil
}

// loadDefectForAuth 加载缺陷并按其所属项目做权限判定（不存在 → 404；权限语义见 authz.go）。
func (s *DefectService) loadDefectForAuth(id *Identity, defectID int64, action string) (*store.Defect, error) {
	var defect store.Defect
	if err := s.db.First(&defect, defectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询缺陷: %w", err)
	}
	if err := authorizeProjectResource(s.db, id, defect.ProjectID, ResDefects, action); err != nil {
		return nil, err
	}
	return &defect, nil
}

// defectDetail 组装缺陷详情（链接含用例编号/标题；评论含作者名；最新 AI 分析全文；权限已由
// 调用方判定，写操作后的响应组装不走 GetDefect 再判一次读权限——同 envs 的 envDetail 模式）。
func (s *DefectService) defectDetail(defect *store.Defect) (*DefectDetail, error) {
	links, err := s.listCaseLinks(defect.ID)
	if err != nil {
		return nil, err
	}
	comments, err := s.listComments(defect.ID)
	if err != nil {
		return nil, err
	}
	analysis, err := s.latestAnalysis(defect.ID)
	if err != nil {
		return nil, err
	}
	return &DefectDetail{Defect: *defect, Links: links, Comments: comments, LatestAnalysis: analysis}, nil
}

// listCaseLinks 查询缺陷的关联用例链接（含用例编号/标题，按创建顺序；权限已判定）。
func (s *DefectService) listCaseLinks(defectID int64) ([]DefectCaseLinkView, error) {
	var rows []struct {
		store.DefectCaseLink
		CaseNo    string `gorm:"column:case_no"`
		CaseTitle string `gorm:"column:case_title"`
	}
	err := s.db.Table("defect_case_links").
		Select("defect_case_links.id AS id, defect_case_links.defect_id AS defect_id, "+
			"defect_case_links.case_id AS case_id, defect_case_links.link_type AS link_type, "+
			"defect_case_links.created_by AS created_by, defect_case_links.created_at AS created_at, "+
			"test_cases.case_no AS case_no, test_cases.title AS case_title").
		Joins("JOIN test_cases ON test_cases.id = defect_case_links.case_id").
		Where("defect_case_links.defect_id = ?", defectID).
		Order("defect_case_links.id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("查询缺陷关联用例: %w", err)
	}
	out := make([]DefectCaseLinkView, 0, len(rows))
	for _, r := range rows {
		out = append(out, DefectCaseLinkView{Link: r.DefectCaseLink, CaseNo: r.CaseNo, CaseTitle: r.CaseTitle})
	}
	return out, nil
}

// listComments 查询缺陷评论（含作者名：优先显示名、缺省用户名；author_id 为空时空串）。
func (s *DefectService) listComments(defectID int64) ([]DefectCommentView, error) {
	var rows []struct {
		store.DefectComment
		DisplayName string `gorm:"column:display_name"`
		Username    string `gorm:"column:username"`
	}
	err := s.db.Table("defect_comments").
		Select("defect_comments.id AS id, defect_comments.defect_id AS defect_id, "+
			"defect_comments.author_id AS author_id, defect_comments.source AS source, "+
			"defect_comments.content AS content, defect_comments.gitlab_note_id AS gitlab_note_id, "+
			"defect_comments.created_at AS created_at, "+
			"users.display_name AS display_name, users.username AS username").
		Joins("LEFT JOIN users ON users.id = defect_comments.author_id").
		Where("defect_comments.defect_id = ?", defectID).
		Order("defect_comments.id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("查询缺陷评论: %w", err)
	}
	out := make([]DefectCommentView, 0, len(rows))
	for _, r := range rows {
		name := ""
		if r.AuthorID != nil {
			name = r.DisplayName
			if name == "" {
				name = r.Username
			}
		}
		out = append(out, DefectCommentView{Comment: r.DefectComment, AuthorName: name})
	}
	return out, nil
}

// loadProject 加载项目（不存在 → 404；调用方已过权限判定，仅取枚举用）。
func (s *DefectService) loadProject(projectID int64) (store.Project, error) {
	var project store.Project
	if err := s.db.First(&project, projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return project, ErrNotFound
		}
		return project, fmt.Errorf("查询项目: %w", err)
	}
	return project, nil
}

// validateAssignee 校验指派人须为存在用户（身份权限制：项目成员制退役，指派不再限项目内
// 成员，全部登录用户可见全部项目；不存在 → 400）。
func (s *DefectService) validateAssignee(_ int64, userID int64) error {
	var count int64
	if err := s.db.Model(&store.User{}).
		Where("id = ?", userID).Count(&count).Error; err != nil {
		return fmt.Errorf("查询指派人: %w", err)
	}
	if count == 0 {
		return fmt.Errorf("%w: assignee_id 用户不存在", ErrInvalidArgument)
	}
	return nil
}

// validateCaseInProject 校验用例存在且属指定项目（否则 400，创建带 discovered_case_id 用）。
func (s *DefectService) validateCaseInProject(caseID, projectID int64) error {
	var count int64
	if err := s.db.Model(&store.TestCase{}).
		Where("id = ? AND project_id = ?", caseID, projectID).Count(&count).Error; err != nil {
		return fmt.Errorf("查询用例: %w", err)
	}
	if count == 0 {
		return fmt.Errorf("%w: discovered_case_id 不存在或不属于本项目", ErrInvalidArgument)
	}
	return nil
}

// appendAttachmentRefs 草稿附件引用拼装（追加到 description 尾部的 MD 段落）：
// 附件已不存在的条目跳过（附件本体不随草稿删除，通常仍在）。
func (s *DefectService) appendAttachmentRefs(ids store.IDList) string {
	if len(ids) == 0 {
		return ""
	}
	values := make([]int64, 0, len(ids))
	for _, v := range ids {
		values = append(values, int64(v))
	}
	var atts []store.Attachment
	if err := s.db.Where("id IN ?", values).Order("id").Find(&atts).Error; err != nil {
		// 附件引用仅为展示便利，查询失败不阻断转正式
		return ""
	}
	if len(atts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n## 附件\n\n")
	for _, a := range atts {
		fmt.Fprintf(&b, "- [%s](/api/v1/attachments/%s)\n", a.FileName, store.ID(a.ID))
	}
	return b.String()
}

// loadPlanItem 加载计划项（不存在返回错误；转正式回溯用例用）。
func loadPlanItem(db *gorm.DB, itemID int64) (*store.TestPlanItem, error) {
	var item store.TestPlanItem
	if err := db.First(&item, itemID).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// validateImpactEnds 校验缺陷影响端取值 ∈ 项目枚举（枚举来自 projects.impact_ends；
// 空列表合法=未勾选；任一不在枚举内 → 400）。
func validateImpactEnds(ends []string, project *store.Project) error {
	enum := map[string]struct{}{}
	for _, e := range project.ImpactEnds {
		enum[e] = struct{}{}
	}
	for _, e := range ends {
		if _, ok := enum[e]; !ok {
			return fmt.Errorf("%w: 影响端 %q 不在项目枚举内（可选值：%s）",
				ErrInvalidArgument, e, strings.Join(project.ImpactEnds, "、"))
		}
	}
	return nil
}

// validateTags 校验缺陷标签（≤32 个，每个 ≤64 字符，去重保序）。
func validateTags(tags []string) error {
	if len(tags) > MaxDefectTagCount {
		return fmt.Errorf("%w: 标签不能超过 %d 个", ErrInvalidArgument, MaxDefectTagCount)
	}
	for _, t := range tags {
		if t == "" || len([]rune(t)) > MaxDefectTagLen {
			return fmt.Errorf("%w: 标签非法（非空且不超过 %d 字符）", ErrInvalidArgument, MaxDefectTagLen)
		}
	}
	return nil
}

// validStatusTransition 状态迁移合法性（合法迁移表见 defectStatusTransitions）。
func validStatusTransition(from, to string) bool {
	targets, ok := defectStatusTransitions[from]
	if !ok {
		return false
	}
	_, ok = targets[to]
	return ok
}

// joinStatusTargets 拼接当前状态的合法目标集（409 错误信息用；终态显示"无"）。
func joinStatusTargets(from string) string {
	targets := defectStatusTransitions[from]
	if len(targets) == 0 {
		return "无（终态）"
	}
	out := make([]string, 0, len(targets))
	for t := range targets {
		out = append(out, t)
	}
	return strings.Join(out, "/")
}
