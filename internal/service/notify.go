// 飞书群通知服务（M5-3）：缺陷创建/状态变更/指派变更 + 计划 completed 的事件通知，
// 设计语义见 docs/design-decisions.md §10 与 docs/m5-plan.md §3。
//
// 触发模式沿用 GitLab 出向同步（gitlabsync.go）：业务事务提交后挂钩，异步 goroutine 发送，
// 失败 WARN + 失败审计，绝不阻断业务（发送在独立 goroutine，业务请求不等结果）。
//
// 降级守卫（两层，任一不满足即静默跳过——启动时 main 对全局层 WARN 一次）：
//   - 全局：config feishu 段凭据未配置 → client 为 nil → 全部事件跳过；
//   - 项目：projects.feishu_chat_id 未配置 → 该项目事件跳过。
//
// 消息形态：msg_type=text 中文简文（一行或少量换行），不引富文本卡片——通知以到达为先，
// 卡片模板留后续增强。飞书群消息不回流平台（无 webhook 回路），无需自回流排除。
//
// 审计动作：feishu.notify.success / feishu.notify.failed（Path 记事件类型
// notify:defect.create 等；失败审计的 status_code 记 500——飞书侧错误无 HTTP 语义码时统一）。
package service

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/feishu"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 审计动作（HTTP 层之外的业务级审计，UserID 为空=系统动作）。
const (
	auditFeishuNotifySuccess = "feishu.notify.success"
	auditFeishuNotifyFailed  = "feishu.notify.failed"
)

// 通知事件类型（审计 Path 标识，区分通知来源事件）。
const (
	notifyEventDefectCreate   = "notify:defect.create"
	notifyEventDefectStatus   = "notify:defect.status"
	notifyEventDefectAssignee = "notify:defect.assignee"
	notifyEventPlanCompleted  = "notify:plan.completed"
)

// NotifyService 飞书群通知服务。feishu 为客户端容器（settings 保存后热替换，M6 起由
// SettingsService 挂载）；容器未挂载或内容 nil 表示全局凭据未配置（全部事件跳过，
// 降级守卫见文件头）；由 DefectService / PlanService 持有并在事务提交后调用。
type NotifyService struct {
	db     *gorm.DB
	feishu *Holder[*feishu.Client]
}

// NewNotifyService 构造通知服务；feishu 容器可为 nil 或内容为 nil（全局未配凭据，降级跳过）。
func NewNotifyService(db *gorm.DB, feishu *Holder[*feishu.Client]) *NotifyService {
	return &NotifyService{db: db, feishu: feishu}
}

// client 取当前飞书客户端（未挂载容器/未配置返回 nil）。
func (s *NotifyService) client() *feishu.Client {
	if s == nil || s.feishu == nil {
		return nil
	}
	return s.feishu.Get()
}

// NotifyDefectCreated 缺陷创建（含草稿转正式）事件：「【缺陷新建】标题/严重级/创建人」。
// creatorName 为创建人显示名（触发点从 Identity 取，空则回退用户名后传入）。
func (s *NotifyService) NotifyDefectCreated(defect *store.Defect, creatorName string) {
	if s == nil || defect == nil {
		return
	}
	text := fmt.Sprintf("【缺陷新建】%s｜严重级 %s｜创建人 %s", defect.Title, defect.Severity, creatorName)
	s.notifyAsync(notifyEventDefectCreate, defect.ProjectID, text)
}

// NotifyDefectStatus 缺陷状态变更事件：「【缺陷状态变更】标题：旧态 → 新态」。
func (s *NotifyService) NotifyDefectStatus(defect *store.Defect, oldStatus, newStatus string) {
	if s == nil || defect == nil {
		return
	}
	text := fmt.Sprintf("【缺陷状态变更】%s：%s → %s", defect.Title, oldStatus, newStatus)
	s.notifyAsync(notifyEventDefectStatus, defect.ProjectID, text)
}

// NotifyDefectAssignee 缺陷指派变更事件：assigneeID 为 nil 表示清空指派（取消指派）；
// 指派对象名按用户表解析（优先显示名，缺省用户名；查不到按 ID 兜底）。
func (s *NotifyService) NotifyDefectAssignee(defect *store.Defect, assigneeID *int64) {
	if s == nil || defect == nil {
		return
	}
	if assigneeID == nil || *assigneeID == 0 {
		s.notifyAsync(notifyEventDefectAssignee, defect.ProjectID,
			fmt.Sprintf("【缺陷指派】%s：取消指派", defect.Title))
		return
	}
	name := s.userName(*assigneeID)
	s.notifyAsync(notifyEventDefectAssignee, defect.ProjectID,
		fmt.Sprintf("【缺陷指派】%s：指派给 %s", defect.Title, name))
}

// NotifyPlanCompleted 计划 completed 事件（全部 items 均有结果，首次进入 completed 时触发）：
// 「【计划完成】名称/总数/通过/失败/阻塞/跳过」汇总（统计由本方法按计划项现查）。
func (s *NotifyService) NotifyPlanCompleted(planID int64) {
	if s == nil {
		return
	}
	var plan store.TestPlan
	if err := s.db.First(&plan, planID).Error; err != nil {
		slog.Warn("通知计划完成：查询计划失败（跳过通知）", "plan_id", store.ID(planID), "err", err)
		return
	}
	var total int64
	if err := s.db.Model(&store.TestPlanItem{}).
		Where("plan_id = ?", planID).Count(&total).Error; err != nil {
		slog.Warn("通知计划完成：统计计划项数失败（跳过通知）", "plan_id", store.ID(planID), "err", err)
		return
	}
	var rows []struct {
		Result string `gorm:"column:result"`
		N      int64  `gorm:"column:n"`
	}
	if err := s.db.Model(&store.TestPlanItem{}).
		Select("result, COUNT(*) AS n").
		Where("plan_id = ?", planID).
		Group("result").
		Scan(&rows).Error; err != nil {
		slog.Warn("通知计划完成：统计计划项结果失败（跳过通知）", "plan_id", store.ID(planID), "err", err)
		return
	}
	counts := map[string]int64{}
	for _, r := range rows {
		counts[r.Result] = r.N
	}
	text := fmt.Sprintf("【计划完成】%s｜共 %d 项｜通过 %d｜失败 %d｜阻塞 %d｜跳过 %d",
		plan.Name, total, counts["passed"], counts["failed"], counts["blocked"], counts["skipped"])
	s.notifyAsync(notifyEventPlanCompleted, plan.ProjectID, text)
}

// notifyAsync 统一发送入口：降级守卫（client nil / 项目未配 chat_id）→ 跳过；
// 否则异步 goroutine 发送（业务请求不等结果），失败 WARN + 失败审计，成功留成功审计。
func (s *NotifyService) notifyAsync(event string, projectID int64, text string) {
	if s == nil {
		return
	}
	client := s.client()
	if client == nil {
		return // 全局凭据未配置：整体关闭（main 启动时已 WARN）
	}
	var project store.Project
	err := s.db.First(&project, projectID).Error
	if err != nil {
		slog.Warn("飞书通知：查询项目失败（跳过）", "project_id", store.ID(projectID), "err", err)
		return
	}
	if project.FeishuChatID == nil || *project.FeishuChatID == "" {
		return // 项目未配通知目标：跳过（不刷 WARN——未开通知是常态而非异常）
	}
	chatID := *project.FeishuChatID
	go func() {
		if err := client.SendGroupMessage(context.Background(), chatID, text); err != nil {
			slog.Warn("飞书群通知发送失败（不阻断业务）",
				"event", event, "project_id", store.ID(projectID), "chat_id", chatID, "err", err)
			s.audit(auditFeishuNotifyFailed, event, http.StatusInternalServerError)
			return
		}
		s.audit(auditFeishuNotifySuccess, event, http.StatusOK)
	}()
}

// userName 解析用户名（优先显示名，缺省用户名；查不到按 ID 兜底——通知文案尽力而为）。
func (s *NotifyService) userName(userID int64) string {
	var u store.User
	if err := s.db.First(&u, userID).Error; err != nil {
		return store.ID(userID).String()
	}
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

// actorName 触发通知的操作者名（优先显示名，缺省用户名；触发点从 Identity 取）。
func actorName(id *Identity) string {
	if id.DisplayName != "" {
		return id.DisplayName
	}
	return id.Username
}

// audit 落一条通知业务审计（UserID 为空=系统动作；Path 标识事件类型）。
func (s *NotifyService) audit(action, event string, statusCode int) {
	entry := store.AuditLog{
		Method: http.MethodPost, Path: event, Action: action, StatusCode: statusCode,
	}
	if err := s.db.Create(&entry).Error; err != nil {
		slog.Error("写入飞书通知审计失败", "err", err, "action", action, "event", event)
	}
}
