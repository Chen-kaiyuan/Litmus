// GitLab 双向同步服务（M4-3，M6 起多项目映射）：出向（平台缺陷动作 → GitLab
// issue/note/state_event）与入向（webhook 事件 → 本地缺陷/评论/状态）。
// 语义见 docs/design-decisions.md §5 与 docs/m4-plan.md §3。
//
// 多项目映射（M6）：projects.gitlab_project_id 列存各 litmus 项目的 GitLab 仓库映射
//（project_manager 经 PATCH projects 配置，NULL/0=未映射）。出向按缺陷所属项目取本列，
// 未映射项目跳过；入向按事件 project.id 反查本列定位 litmus 项目，未命中忽略 200。
// base_url/api_token 来自 settings 表（管理员经 PATCH /api/v1/integrations 维护，保存后
// 由 SettingsService 热重建 Holder 整体替换客户端实例，本服务每次出向时取当前值）；
// webhook secret 仍走 config gitlab 段（不入库）：为空时入向一律 401（页面只读提示）。
// 出向与入向独立启停：settings 配了 base_url+api_token → 出向可用；config 配了
// webhook_secret → 入向可用（组合语义取代旧「五项全配才整体启用」约定）。
//
// 出向（DefectService 在事务提交后挂钩，失败不阻断业务——WARN 日志 + 失败审计）：
//   - 建缺陷（含草稿转正式）→ POST issues（labels=severity+priority+影响端；description 尾部
//     追加 <!-- litmus-sync:defect-{id} --> 标记行，兼作入向自回流排除线索）→ iid 回填
//     defects.gitlab_issue_iid（iid 按 GitLab 项目内编号，入向查缺陷一律按
//     project_id + gitlab_issue_iid 定位，避免多项目 iid 撞号）
//   - 平台评论（source=web）→ POST notes，body 带 [litmus-sync] 前缀（入向按此前缀排除自回流）
//   - 状态 PATCH → 6 态→2 态映射（closed/verified → close；其余 → reopen，GitLab 对已 open 的
//     issue 发 reopen 幂等无副作用，即"若已 closed 才实际生效"）；状态变化均补一条 note
//     记录六态语义（同侧中间态如 open→confirmed 不发 state_event 仅补记）
//
// 入向（POST /api/v1/webhooks/gitlab，X-Gitlab-Token == webhook_secret，不走 session/PAT 鉴权）：
//   - issue created（外部创建）→ 建本地缺陷（title/description；tags 标记 gitlab；severity/
//     priority 缺省 S2/P2；created_by 挂映射项目管理员为代理）+ 回填 iid；iid 已被占用（同项目
//     内）或 description 带 litmus-sync 标记（自回流）→ 幂等忽略 200
//   - issue note（noteable_type=Issue）→ 回流平台评论（source=gitlab，author 为空；body 带
//     [litmus-sync] 前缀的 note 排除——自回流）；note_id 已存在（defect_comments.gitlab_note_id）
//     → 幂等忽略 200
//   - issue closed/reopened → 本地状态迁移（closed→closed；reopened→confirmed）；后写优先：
//     与本地状态不一致时比较本地 updated_at 与 GitLab 事件时间（新者胜），两种结果均落审计
//
// 审计动作：gitlab.sync.issue.create / note.create / state.update（出向），
// gitlab.sync.defect.create / comment.create / state.apply / state.skip（入向）；
// 失败审计的 status_code 记 GitLab 返回码（非 HTTP 错误记 500）。
package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// SyncTagPrefix 出向 note body 的统一前缀：入向按此排除自己发出的评论（自回流）。
const SyncTagPrefix = "[litmus-sync]"

// SyncTagMarker 出向 issue description 的标记行内容：入向 issue created 据此识别自回流。
const SyncTagMarker = "litmus-sync:"

// DefectCommentSourceGitlab 评论来源=GitLab 回流（枚举预留位落地，见 defects.go 文件头）。
const DefectCommentSourceGitlab = "gitlab"

// 审计动作（HTTP 层之外的业务级审计，UserID 为空=系统动作）。
const (
	auditGitlabIssueCreate   = "gitlab.sync.issue.create"
	auditGitlabNoteCreate    = "gitlab.sync.note.create"
	auditGitlabStateUpdate   = "gitlab.sync.state.update"
	auditGitlabDefectCreate  = "gitlab.sync.defect.create"
	auditGitlabCommentCreate = "gitlab.sync.comment.create"
	auditGitlabStateApply    = "gitlab.sync.state.apply"
	auditGitlabStateSkip     = "gitlab.sync.state.skip"
)

// GitlabSyncService GitLab 双向同步服务。由 DefectService 持有（出向挂钩，nil=整体关闭）
// 与 webhook handler 调用（入向）；clients 持有当前客户端（settings 保存后热替换），
// nil/内容 nil 表示出向未配置；出向请求超时由 client 的 http.Client 统一控制。
type GitlabSyncService struct {
	db *gorm.DB
	// clients 出向客户端容器（settings 快照构建；nil=测试降级装配，出向跳过）
	clients *Holder[*gitlab.Client]
	// webhookSecret 入向校验用 secret（config gitlab 段，不入库；空=入向一律 401）
	webhookSecret string
}

// NewGitlabSyncService 构造同步服务：不绑定项目（映射逐事件查 projects 行）；
// clients 内容为 nil（settings 未配 base_url+api_token）时仅入向可用（webhookSecret
// 非空时），出向各钩子静默跳过。
func NewGitlabSyncService(db *gorm.DB, clients *Holder[*gitlab.Client], webhookSecret string) *GitlabSyncService {
	return &GitlabSyncService{db: db, clients: clients, webhookSecret: webhookSecret}
}

// client 取当前出向客户端（未配置/未挂载返回 nil）。
func (s *GitlabSyncService) client() *gitlab.Client {
	if s == nil || s.clients == nil {
		return nil
	}
	return s.clients.Get()
}

// WebhookAuthorized 校验 X-Gitlab-Token（恒定时间比较）。secret 未配置（空串）时
// handler 直接 401，不会走到这里。
func (s *GitlabSyncService) WebhookAuthorized(token string) bool {
	if token == "" || s.webhookSecret == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.webhookSecret)) == 1
}

// gitlabProjectIDOf 查 litmus 项目的 GitLab 映射（未找到行/未映射返回 nil）。
func (s *GitlabSyncService) gitlabProjectIDOf(litmusProjectID int64) (*int64, error) {
	var project store.Project
	err := s.db.Select("id", "gitlab_project_id").First(&project, litmusProjectID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询项目 GitLab 映射: %w", err)
	}
	return project.GitlabProjectID, nil
}

// SyncDefectCreated 出向：建缺陷（含草稿转正式）→ 建 issue 并回填 iid（defect 就地更新）。
// 已有 iid（防重复）、出向未配置（settings）或缺陷所属项目未映射 → 跳过；
// 失败 WARN + 失败审计，不返回错误。
func (s *GitlabSyncService) SyncDefectCreated(defect *store.Defect) {
	if s == nil || defect == nil || defect.GitlabIssueIid != nil {
		return
	}
	client := s.client()
	if client == nil {
		return // 出向未配置：整体关闭（启动时已 WARN）
	}
	gitlabProjectID, err := s.gitlabProjectIDOf(defect.ProjectID)
	if err != nil {
		slog.Error("GitLab 出向查询项目映射失败（不阻断缺陷创建）", "defect_id", store.ID(defect.ID), "err", err)
		return
	}
	if gitlabProjectID == nil || *gitlabProjectID == 0 {
		return // 项目未配置 GitLab 映射：跳过
	}
	labels := make([]string, 0, 2+len(defect.ImpactEnds))
	labels = append(labels, defect.Severity, defect.Priority)
	labels = append(labels, defect.ImpactEnds...)
	description := defect.Description + fmt.Sprintf("\n\n<!-- %sdefect-%s -->", SyncTagMarker, store.ID(defect.ID))
	iid, err := client.CreateIssue(context.Background(),
		*gitlabProjectID, defect.Title, description, labels)
	if err != nil {
		s.auditOutbound(auditGitlabIssueCreate, http.MethodPost, s.issueAuditPath(*gitlabProjectID), err)
		slog.Warn("GitLab 出向建 issue 失败（不阻断缺陷创建）", "defect_id", store.ID(defect.ID), "err", err)
		return
	}
	if err := s.db.Model(&store.Defect{}).Where("id = ?", defect.ID).
		Update("gitlab_issue_iid", iid).Error; err != nil {
		slog.Error("回填 gitlab_issue_iid 失败", "defect_id", store.ID(defect.ID), "iid", iid, "err", err)
		return
	}
	v := iid
	defect.GitlabIssueIid = &v
	s.audit(auditGitlabIssueCreate, http.MethodPost, s.issueAuditPath(*gitlabProjectID), http.StatusOK)
}

// SyncComment 出向：平台评论 → issue note（body 带 [litmus-sync] 前缀防自回流）。
// 缺陷无 iid（未同步）、出向未配置或缺陷所属项目未映射 → 跳过；失败 WARN + 失败审计。
func (s *GitlabSyncService) SyncComment(defect *store.Defect, authorName, content string) {
	if s == nil || defect == nil || defect.GitlabIssueIid == nil {
		return
	}
	client := s.client()
	if client == nil {
		return
	}
	gitlabProjectID, err := s.gitlabProjectIDOf(defect.ProjectID)
	if err != nil {
		slog.Error("GitLab 出向查询项目映射失败（不阻断评论创建）", "defect_id", store.ID(defect.ID), "err", err)
		return
	}
	if gitlabProjectID == nil || *gitlabProjectID == 0 {
		return
	}
	body := fmt.Sprintf("%s 平台评论（%s）：%s", SyncTagPrefix, authorName, content)
	if err := client.CreateIssueNote(context.Background(),
		*gitlabProjectID, *defect.GitlabIssueIid, body); err != nil {
		s.auditOutbound(auditGitlabNoteCreate, http.MethodPost, s.noteAuditPath(*gitlabProjectID), err)
		slog.Warn("GitLab 出向评论失败（不阻断评论创建）", "defect_id", store.ID(defect.ID), "err", err)
		return
	}
	s.audit(auditGitlabNoteCreate, http.MethodPost, s.noteAuditPath(*gitlabProjectID), http.StatusOK)
}

// SyncState 出向：状态 PATCH → 6 态→2 态映射 + 状态 note 补记：
//   - 新旧状态异侧（close 侧 ↔ open 侧）→ 发 state_event（closed/verified → close；
//     其余 → reopen，对已 open 的 issue 幂等，即"若已 closed 才实际生效"）
//   - 同侧变化（如 open→confirmed）→ 不发 state_event，仅补 note
//   - 每次状态变化均补一条 note，六态语义在 GitLab 侧可追溯
//
// 缺陷无 iid、出向未配置或缺陷所属项目未映射 → 跳过；失败 WARN + 失败审计。
func (s *GitlabSyncService) SyncState(defect *store.Defect, oldStatus, newStatus string) {
	if s == nil || defect == nil || defect.GitlabIssueIid == nil {
		return
	}
	client := s.client()
	if client == nil {
		return
	}
	gitlabProjectID, err := s.gitlabProjectIDOf(defect.ProjectID)
	if err != nil {
		slog.Error("GitLab 出向查询项目映射失败（不阻断状态变更）", "defect_id", store.ID(defect.ID), "err", err)
		return
	}
	if gitlabProjectID == nil || *gitlabProjectID == 0 {
		return
	}
	if defectClosedSide(newStatus) != defectClosedSide(oldStatus) {
		stateEvent := "reopen"
		if defectClosedSide(newStatus) {
			stateEvent = "close"
		}
		if err := client.UpdateIssueState(context.Background(),
			*gitlabProjectID, *defect.GitlabIssueIid, stateEvent); err != nil {
			s.auditOutbound(auditGitlabStateUpdate, http.MethodPut, s.issueAuditPath(*gitlabProjectID), err)
			slog.Warn("GitLab 出向状态同步失败（不阻断状态变更）", "defect_id", store.ID(defect.ID), "err", err)
			return
		}
		s.audit(auditGitlabStateUpdate, http.MethodPut, s.issueAuditPath(*gitlabProjectID), http.StatusOK)
	}
	note := fmt.Sprintf("%s 状态变为 %s（原 %s）", SyncTagPrefix, newStatus, oldStatus)
	if err := client.CreateIssueNote(context.Background(),
		*gitlabProjectID, *defect.GitlabIssueIid, note); err != nil {
		s.auditOutbound(auditGitlabNoteCreate, http.MethodPost, s.noteAuditPath(*gitlabProjectID), err)
		slog.Warn("GitLab 出向状态补记评论失败（不阻断状态变更）", "defect_id", store.ID(defect.ID), "err", err)
		return
	}
	s.audit(auditGitlabNoteCreate, http.MethodPost, s.noteAuditPath(*gitlabProjectID), http.StatusOK)
}

// HandleEvent 入向：处理 webhook 事件（issue/note；其余忽略）。业务级忽略（幂等跳过、
// 非映射项目、自回流）返回 nil（handler 200）；数据库错误返回 error（handler 500，GitLab 会重试）。
func (s *GitlabSyncService) HandleEvent(ev *gitlab.WebhookEvent) error {
	switch ev.ObjectKind {
	case "issue":
		return s.handleIssueEvent(ev)
	case "note":
		return s.handleNoteEvent(ev)
	default:
		return nil // 未知事件类型：正常接收不处理
	}
}

// handleIssueEvent issue 事件：action 取顶层与 object_attributes.action 两者（GitLab 版本差异）；
// 事件项目反查 litmus 项目（gitlab_project_id 映射），未命中忽略。
func (s *GitlabSyncService) handleIssueEvent(ev *gitlab.WebhookEvent) error {
	project, err := s.projectByGitlabID(ev.Project.ID)
	if err != nil {
		return err
	}
	if project == nil {
		return nil // 非映射项目：忽略
	}
	action := ev.Action
	if action == "" {
		action = ev.ObjectAttributes.Action
	}
	switch action {
	case "open":
		return s.handleIssueCreated(ev, project)
	case "close":
		return s.applyInboundState(ev, project, DefectStatusClosed)
	case "reopen":
		return s.applyInboundState(ev, project, DefectStatusConfirmed)
	default:
		return nil // update 等其他动作：忽略
	}
}

// handleIssueCreated issue created（外部创建）→ 建本地缺陷 + 回填 iid。
// iid 已被同项目占用（出向回流/重复投递）或 description 带 litmus-sync 标记（自回流）
// → 幂等忽略。
func (s *GitlabSyncService) handleIssueCreated(ev *gitlab.WebhookEvent, project *store.Project) error {
	attr := ev.ObjectAttributes
	var count int64
	if err := s.db.Model(&store.Defect{}).
		Where("gitlab_issue_iid = ? AND project_id = ?", attr.IID, project.ID).
		Count(&count).Error; err != nil {
		return fmt.Errorf("查询 iid 占用: %w", err)
	}
	if count > 0 || strings.Contains(attr.Description, SyncTagMarker) {
		return nil // 幂等：出向建的 issue 事件回流 / 重复投递
	}
	iid := attr.IID
	defect := &store.Defect{
		ProjectID:      project.ID,
		Title:          truncateRunes(attr.Title, MaxDefectTitleLen),
		Description:    truncateRunes(attr.Description, MaxDefectDescriptionLen),
		Severity:       DefectDefaultSeverity,
		Priority:       DefectDefaultPriority,
		Status:         DefectStatusOpen,
		Tags:           store.TagList{"gitlab"},
		GitlabIssueIid: &iid,
		CreatedBy:      s.inboundCreatorID(project.ID), // 代理创建者（defects.created_by 有 users 外键）
	}
	if err := s.db.Create(defect).Error; err != nil {
		return fmt.Errorf("入向创建缺陷: %w", err)
	}
	s.audit(auditGitlabDefectCreate, http.MethodPost, webhookAuditPath, http.StatusOK)
	return nil
}

// inboundCreatorID 入向建缺陷的代理创建者：defects.created_by 带 users 外键（NOT NULL），
// 外部事件无平台用户，挂到项目创建者（无则全局管理员）。真实创建者
//（GitLab user）由 tags=gitlab 标记与 iid 可追溯。
func (s *GitlabSyncService) inboundCreatorID(projectID int64) int64 {
	var project store.Project
	if err := s.db.Select("created_by").First(&project, projectID).Error; err == nil {
		return project.CreatedBy
	}
	var admin store.User
	if err := s.db.Where("is_admin = ?", true).Order("id").First(&admin).Error; err == nil {
		return admin.ID
	}
	return 0
}

// handleNoteEvent issue note → 回流平台评论（source=gitlab）。
// 非 Issue 评论 / body 带 [litmus-sync] 前缀（自回流）/ 事件项目未映射 / 关联缺陷未同步
//（同项目无 iid）→ 忽略；note_id 已存在（defect_comments.gitlab_note_id）→ 幂等忽略。
func (s *GitlabSyncService) handleNoteEvent(ev *gitlab.WebhookEvent) error {
	if ev.ObjectAttributes.NoteableType != "Issue" {
		return nil
	}
	if strings.HasPrefix(strings.TrimSpace(ev.ObjectAttributes.Note), SyncTagPrefix) {
		return nil // 自回流：平台出向发的 note 不再回流
	}
	project, err := s.projectByGitlabID(ev.Project.ID)
	if err != nil {
		return err
	}
	if project == nil {
		return nil // 非映射项目：忽略
	}
	content := truncateRunes(strings.TrimSpace(ev.ObjectAttributes.Note), MaxDefectCommentLen)
	if content == "" {
		return nil
	}
	var defect store.Defect
	err = s.db.Where("gitlab_issue_iid = ? AND project_id = ?", ev.Issue.IID, project.ID).
		First(&defect).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil // 未同步的 issue（非映射缺陷）：忽略
	}
	if err != nil {
		return fmt.Errorf("查询回流目标缺陷: %w", err)
	}
	noteID := ev.ObjectAttributes.ID
	var count int64
	if err := s.db.Model(&store.DefectComment{}).Where("gitlab_note_id = ?", noteID).
		Count(&count).Error; err != nil {
		return fmt.Errorf("查询 note 幂等: %w", err)
	}
	if count > 0 {
		return nil // 幂等：GitLab 重放 / 重复投递
	}
	comment := store.DefectComment{
		DefectID: defect.ID, Source: DefectCommentSourceGitlab,
		Content: content, GitlabNoteID: &noteID,
	}
	if err := s.db.Create(&comment).Error; err != nil {
		return fmt.Errorf("回流 GitLab 评论: %w", err)
	}
	s.audit(auditGitlabCommentCreate, http.MethodPost, webhookAuditPath, http.StatusOK)
	return nil
}

// applyInboundState 入向状态迁移（后写优先）：目标态与本地不一致时比较本地 updated_at 与
// GitLab 事件时间（object_attributes.updated_at），新者胜；事件零值时间（缺失）视为事件侧新
//（事件驱动默认）。两种结果均落审计（apply=覆盖生效 / skip=本地新保持）。
func (s *GitlabSyncService) applyInboundState(ev *gitlab.WebhookEvent, project *store.Project, target string) error {
	var defect store.Defect
	err := s.db.Where("gitlab_issue_iid = ? AND project_id = ?", ev.ObjectAttributes.IID, project.ID).
		First(&defect).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil // 未同步的 issue：忽略
	}
	if err != nil {
		return fmt.Errorf("查询入向状态目标缺陷: %w", err)
	}
	if defect.Status == target {
		return nil // 已一致：幂等
	}
	if ev.ObjectAttributes.UpdatedAt.IsZero() || !ev.ObjectAttributes.UpdatedAt.Before(defect.UpdatedAt) {
		if err := s.db.Model(&store.Defect{}).Where("id = ?", defect.ID).Updates(map[string]any{
			"status": target, "updated_at": time.Now(),
		}).Error; err != nil {
			return fmt.Errorf("入向状态覆盖: %w", err)
		}
		s.audit(auditGitlabStateApply, http.MethodPost, webhookAuditPath, http.StatusOK)
		return nil
	}
	s.audit(auditGitlabStateSkip, http.MethodPost, webhookAuditPath, http.StatusOK)
	return nil
}

// projectByGitlabID 按 gitlab_project_id 反查映射的 litmus 项目（未命中返回 nil）。
func (s *GitlabSyncService) projectByGitlabID(gitlabProjectID int64) (*store.Project, error) {
	if gitlabProjectID == 0 {
		return nil, nil
	}
	var project store.Project
	err := s.db.Where("gitlab_project_id = ?", gitlabProjectID).First(&project).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("反查 GitLab 映射项目: %w", err)
	}
	return &project, nil
}

// defectClosedSide 六态→二态判定：closed/verified → 关闭侧；其余（open/confirmed/resolved/
// rejected）→ 打开侧。
func defectClosedSide(status string) bool {
	return status == DefectStatusClosed || status == DefectStatusVerified
}

// webhookAuditPath 入向审计的 Path 标识（区别于出向的 GitLab 接口相对路径）。
const webhookAuditPath = "webhook:gitlab"

// issueAuditPath 出向 issues 接口相对路径（含目标项目 ID）。
func (s *GitlabSyncService) issueAuditPath(gitlabProjectID int64) string {
	return fmt.Sprintf("/api/v4/projects/%d/issues", gitlabProjectID)
}

// noteAuditPath 出向 notes 接口相对路径（含目标项目 ID）。
func (s *GitlabSyncService) noteAuditPath(gitlabProjectID int64) string {
	return s.issueAuditPath(gitlabProjectID) + "/notes"
}

// auditOutbound 出向失败审计：status_code 记 GitLab 返回码（HTTPError），非 HTTP 错误记 500。
func (s *GitlabSyncService) auditOutbound(action, method, path string, err error) {
	status := http.StatusInternalServerError
	var httpErr *gitlab.HTTPError
	if errors.As(err, &httpErr) {
		status = httpErr.StatusCode
	}
	s.audit(action, method, path, status)
}

// audit 落一条同步业务审计（UserID 为空=系统动作；Path 标识动作目标）。
func (s *GitlabSyncService) audit(action, method, path string, statusCode int) {
	entry := store.AuditLog{
		Method: method, Path: path, Action: action, StatusCode: statusCode,
	}
	if err := s.db.Create(&entry).Error; err != nil {
		slog.Error("写入 GitLab 同步审计失败", "err", err, "action", action)
	}
}
