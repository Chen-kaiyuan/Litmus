// 测试计划域（M3-1）：计划 = 用例库的引用快照（非复制），设计语义见 design-decisions.md §4。
// 权限（身份权限制，见 authz.go）：read=所有登录用户（身份门 plans:read 收窄）；
// write/delete（含执行结果提交）=身份门 plans:write / plans:delete；PAT scope 走 ResPlans。
//
// 快照语义：创建计划时逐用例固化当前内容进 test_plan_items.snapshot（case_no/title/precondition/
// priority/steps/tags），此后用例任何修改（含删除）不影响已建快照，执行全程读快照。
//
// 状态流转：创建=draft；首次提交任一 item 执行结果 → in_progress；全部 items 均有 result
// → completed。执行结果只增不删（无清空接口），状态不回退。
//
// 步骤结果：独立表逐步骤落库；item 级 result 由步骤结果按优先级汇总
// （任一 failed → failed，否则任一 blocked → blocked，否则任一 skipped → skipped，全 passed → passed）。
// 重复提交 = 整体覆盖旧步骤结果并重算（幂等），note 未提供时一并清空。
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 计划状态与步骤/汇总结果取值（与 OpenAPI 枚举一致）。
const (
	PlanStatusDraft      = "draft"
	PlanStatusInProgress = "in_progress"
	PlanStatusCompleted  = "completed"
)

// validStepResults 步骤结果枚举（与 OpenAPI StepResultValue 一致）。
var validStepResults = map[string]struct{}{
	"passed": {}, "failed": {}, "blocked": {}, "skipped": {},
}

// PlanService 测试计划服务。notify 飞书群通知（M5-3）：计划首次进入 completed 后异步
// 发「计划完成」汇总（降级/失败不阻断，见 notify.go 文件头；nil 时方法内防御性跳过）。
type PlanService struct {
	db     *gorm.DB
	notify *NotifyService
}

// NewPlanService 构造测试计划服务。
func NewPlanService(db *gorm.DB, notify *NotifyService) *PlanService {
	return &PlanService{db: db, notify: notify}
}

// authorizePlan 计划权限判定（资源 ResPlans；身份权限制见 authz.go）。
func (s *PlanService) authorizePlan(id *Identity, projectID int64, action string) error {
	return authorizeProjectResource(s.db, id, projectID, ResPlans, action)
}

// PlanInput 创建计划入参。CaseIDs 为用例 ID 列表（至少 1 条且均属本项目，重复项去重保序）。
type PlanInput struct {
	Name        string
	Description string
	CaseIDs     []int64
}

// PlanPatch 更新计划入参（nil 字段不修改；不限制状态，随时可改）。
type PlanPatch struct {
	Name        *string
	Description *string
}

// StepResultInput 单条步骤结果提交。
type StepResultInput struct {
	No     int
	Result string
	Actual *string
}

// SubmitResultInput 提交执行结果入参（Steps 至少 1 条；Note 未提供时清空旧备注）。
type SubmitResultInput struct {
	Steps []StepResultInput
	Note  *string
}

// PlanItemDetail 计划项详情（快照已反序列化 + 步骤结果按提交序）。
type PlanItemDetail struct {
	Item     store.TestPlanItem
	Snapshot store.PlanSnapshot
	Steps    []store.TestPlanStepResult
}

// PlanDetail 计划详情（items 按创建顺序）。
type PlanDetail struct {
	Plan  store.TestPlan
	Items []PlanItemDetail
}

// PlanSummary 列表元素：计划基本信息 + 执行进度统计（items_total / items_done）。
type PlanSummary struct {
	Plan       store.TestPlan
	ItemsTotal int64
	ItemsDone  int64
}

// itemStat 单计划进度统计（COUNT(*) / COUNT(result)，NULL 不计入 done）。
type itemStat struct {
	PlanID int64
	Total  int64
	Done   int64
}

// CreatePlan 创建计划：校验通过后事务内逐用例固化快照（创建时刻的当前内容）。
// 计划初始状态 draft；用例不存在或不属于本项目 → 400。
func (s *PlanService) CreatePlan(id *Identity, projectID int64, in PlanInput) (*PlanDetail, error) {
	if err := s.authorizePlan(id, projectID, ScopeWrite); err != nil {
		return nil, err
	}
	if in.Name == "" {
		return nil, fmt.Errorf("%w: 计划名不能为空", ErrInvalidArgument)
	}
	if len([]rune(in.Name)) > 256 {
		return nil, fmt.Errorf("%w: 计划名不能超过 256 字符", ErrInvalidArgument)
	}
	if len([]rune(in.Description)) > 2048 {
		return nil, fmt.Errorf("%w: 计划描述不能超过 2048 字符", ErrInvalidArgument)
	}
	caseIDs := dedupeIDs(in.CaseIDs)
	if len(caseIDs) == 0 {
		return nil, fmt.Errorf("%w: case_ids 至少需要 1 条用例", ErrInvalidArgument)
	}
	var plan store.TestPlan
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 逐用例加载并校验归属（不存在或不属于本项目 → 400，与撞号类冲突区分）
		cases := make([]store.TestCase, 0, len(caseIDs))
		if err := tx.Where("project_id = ? AND id IN ?", projectID, caseIDs).Order("id").Find(&cases).Error; err != nil {
			return fmt.Errorf("查询用例: %w", err)
		}
		if len(cases) != len(caseIDs) {
			return fmt.Errorf("%w: case_ids 包含不存在或不属于本项目的用例", ErrInvalidArgument)
		}
		plan = store.TestPlan{
			ProjectID: projectID, Name: in.Name, Description: in.Description,
			Status: PlanStatusDraft, CreatedBy: id.UserID,
		}
		if err := tx.Create(&plan).Error; err != nil {
			return fmt.Errorf("创建计划: %w", err)
		}
		for i := range cases {
			if _, err := itemFromCase(tx, plan.ID, &cases[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetPlan(id, plan.ID)
}

// ListPlans 项目内计划列表（按创建倒序）+ 各计划执行进度统计。
func (s *PlanService) ListPlans(id *Identity, projectID int64) ([]PlanSummary, error) {
	if err := s.authorizePlan(id, projectID, ScopeRead); err != nil {
		return nil, err
	}
	var plans []store.TestPlan
	if err := s.db.Where("project_id = ?", projectID).Order("id DESC").Find(&plans).Error; err != nil {
		return nil, fmt.Errorf("查询计划列表: %w", err)
	}
	stats := map[int64]itemStat{}
	if len(plans) > 0 {
		ids := make([]int64, 0, len(plans))
		for _, p := range plans {
			ids = append(ids, p.ID)
		}
		var rows []itemStat
		if err := s.db.Model(&store.TestPlanItem{}).
			Select("plan_id, COUNT(*) AS total, COUNT(result) AS done").
			Where("plan_id IN ?", ids).Group("plan_id").Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("统计计划进度: %w", err)
		}
		for _, r := range rows {
			stats[r.PlanID] = r
		}
	}
	out := make([]PlanSummary, 0, len(plans))
	for i := range plans {
		st := stats[plans[i].ID]
		out = append(out, PlanSummary{Plan: plans[i], ItemsTotal: st.Total, ItemsDone: st.Done})
	}
	return out, nil
}

// GetPlan 计划详情：计划 + items（快照 + 当前 result/note + 各步骤结果）。
func (s *PlanService) GetPlan(id *Identity, planID int64) (*PlanDetail, error) {
	plan, err := s.loadPlanForAuth(id, planID, ScopeRead)
	if err != nil {
		return nil, err
	}
	return s.detail(plan)
}

// UpdatePlan 修改计划名/描述（不限制状态，随时可改；至少提供其一）。
func (s *PlanService) UpdatePlan(id *Identity, planID int64, p PlanPatch) (*PlanDetail, error) {
	if _, err := s.loadPlanForAuth(id, planID, ScopeWrite); err != nil {
		return nil, err
	}
	if p.Name == nil && p.Description == nil {
		return nil, fmt.Errorf("%w: 未提供任何要修改的字段", ErrInvalidArgument)
	}
	if p.Name != nil {
		if *p.Name == "" || len([]rune(*p.Name)) > 256 {
			return nil, fmt.Errorf("%w: 计划名非法（非空且不超过 256 字符）", ErrInvalidArgument)
		}
	}
	if p.Description != nil && len([]rune(*p.Description)) > 2048 {
		return nil, fmt.Errorf("%w: 计划描述不能超过 2048 字符", ErrInvalidArgument)
	}
	updates := map[string]any{"updated_at": time.Now()}
	if p.Name != nil {
		updates["name"] = *p.Name
	}
	if p.Description != nil {
		updates["description"] = *p.Description
	}
	if err := s.db.Model(&store.TestPlan{}).Where("id = ?", planID).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("更新计划: %w", err)
	}
	return s.GetPlan(id, planID)
}

// DeletePlan 删除计划（同一事务级联删除 items 与步骤结果；库级外键级联兜底）。
func (s *PlanService) DeletePlan(id *Identity, planID int64) error {
	plan, err := s.loadPlanForAuth(id, planID, ScopeDelete)
	if err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("plan_item_id IN (?)",
			tx.Model(&store.TestPlanItem{}).Select("id").Where("plan_id = ?", plan.ID),
		).Delete(&store.TestPlanStepResult{}).Error; err != nil {
			return fmt.Errorf("级联删除步骤结果: %w", err)
		}
		if err := tx.Where("plan_id = ?", plan.ID).Delete(&store.TestPlanItem{}).Error; err != nil {
			return fmt.Errorf("级联删除计划项: %w", err)
		}
		res := tx.Delete(&store.TestPlan{}, plan.ID)
		if res.Error != nil {
			return fmt.Errorf("删除计划: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// SubmitItemResult 提交计划项执行结果（M3-1 核心）：
//   - steps 逐步骤落 step_results（no 必须命中快照步骤序号，未知 → 400；重复提交整体覆盖重算）
//   - item 级 result 按优先级汇总：failed > blocked > skipped > passed
//   - 状态流转：计划 draft → in_progress（首次提交结果）；全部 items 均有 result → completed
//   - 幂等：同一请求重复提交结果一致；note 未提供时清空（整体替换语义）
func (s *PlanService) SubmitItemResult(id *Identity, planID, itemID int64, in SubmitResultInput) (*PlanDetail, error) {
	plan, item, err := s.loadItemForAuth(id, planID, itemID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	var snapshot store.PlanSnapshot
	if err := json.Unmarshal([]byte(item.Snapshot), &snapshot); err != nil {
		return nil, fmt.Errorf("解析计划项快照: %w", err)
	}
	if len(in.Steps) == 0 {
		return nil, fmt.Errorf("%w: steps 至少需要 1 条", ErrInvalidArgument)
	}
	validNos := make(map[int]struct{}, len(snapshot.Steps))
	for _, st := range snapshot.Steps {
		validNos[st.No] = struct{}{}
	}
	seen := make(map[int]struct{}, len(in.Steps))
	for i, st := range in.Steps {
		if _, ok := validNos[st.No]; !ok {
			return nil, fmt.Errorf("%w: 第 %d 条步骤序号 %d 未命中快照步骤（共 %d 条）",
				ErrInvalidArgument, i+1, st.No, len(snapshot.Steps))
		}
		if _, dup := seen[st.No]; dup {
			return nil, fmt.Errorf("%w: 步骤序号 %d 重复提交", ErrInvalidArgument, st.No)
		}
		seen[st.No] = struct{}{}
		if _, ok := validStepResults[st.Result]; !ok {
			return nil, fmt.Errorf("%w: 第 %d 条步骤结果 %q 非法（passed/failed/blocked/skipped）",
				ErrInvalidArgument, i+1, st.Result)
		}
		if st.Actual != nil && len([]rune(*st.Actual)) > 2048 {
			return nil, fmt.Errorf("%w: 第 %d 条步骤的 actual 不能超过 2048 字符", ErrInvalidArgument, i+1)
		}
	}
	if in.Note != nil && len([]rune(*in.Note)) > 2048 {
		return nil, fmt.Errorf("%w: note 不能超过 2048 字符", ErrInvalidArgument)
	}

	now := time.Now()
	summary := summarizeStepResults(in.Steps)
	newlyCompleted := false // 本次提交使计划首次进入 completed（事务后触发通知用）
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// 覆盖式重写：先清旧步骤结果，再按提交序落新行
		if err := tx.Where("plan_item_id = ?", item.ID).Delete(&store.TestPlanStepResult{}).Error; err != nil {
			return fmt.Errorf("清除旧步骤结果: %w", err)
		}
		for _, st := range in.Steps {
			row := store.TestPlanStepResult{PlanItemID: item.ID, No: st.No, Result: st.Result, Actual: st.Actual, CreatedAt: now}
			if err := tx.Create(&row).Error; err != nil {
				return fmt.Errorf("写入步骤结果: %w", err)
			}
		}
		if err := tx.Model(&store.TestPlanItem{}).Where("id = ?", item.ID).Updates(map[string]any{
			"result": summary, "note": in.Note, "executed_by": id.UserID, "executed_at": now,
		}).Error; err != nil {
			return fmt.Errorf("更新计划项结果: %w", err)
		}
		// 状态流转：draft → in_progress；全部 items 有 result → completed（结果只增不删，不回退）
		var pending int64
		if err := tx.Model(&store.TestPlanItem{}).
			Where("plan_id = ? AND result IS NULL", plan.ID).Count(&pending).Error; err != nil {
			return fmt.Errorf("统计未执行项: %w", err)
		}
		status := plan.Status
		if status == PlanStatusDraft {
			status = PlanStatusInProgress
		}
		if pending == 0 {
			status = PlanStatusCompleted
		}
		if status == PlanStatusCompleted && plan.Status != PlanStatusCompleted {
			newlyCompleted = true
		}
		if status != plan.Status {
			if err := tx.Model(&store.TestPlan{}).Where("id = ?", plan.ID).
				Updates(map[string]any{"status": status, "updated_at": now}).Error; err != nil {
				return fmt.Errorf("更新计划状态: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 飞书群通知（M5-3）：首次进入 completed（旧态非 completed）时异步发「计划完成」汇总
	// ——重复提交最后一项结果不重复通知（结果只增不删/状态不回退语义天然防重）
	if newlyCompleted {
		s.notify.NotifyPlanCompleted(plan.ID)
	}
	return s.GetPlan(id, planID)
}

// loadPlanForAuth 加载计划并做权限判定（不存在 → 404）。
func (s *PlanService) loadPlanForAuth(id *Identity, planID int64, action string) (*store.TestPlan, error) {
	var plan store.TestPlan
	if err := s.db.First(&plan, planID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询计划: %w", err)
	}
	if err := s.authorizePlan(id, plan.ProjectID, action); err != nil {
		return nil, err
	}
	return &plan, nil
}

// loadItemForAuth 加载计划项并校验归属（item 不属于该计划 → 404），随后按计划项目做权限判定。
func (s *PlanService) loadItemForAuth(id *Identity, planID, itemID int64, action string) (*store.TestPlan, *store.TestPlanItem, error) {
	plan, err := s.loadPlanForAuth(id, planID, action)
	if err != nil {
		return nil, nil, err
	}
	var item store.TestPlanItem
	if err := s.db.Where("id = ? AND plan_id = ?", itemID, planID).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("查询计划项: %w", err)
	}
	return plan, &item, nil
}

// detail 组装计划详情（items 按创建顺序；快照反序列化 + 步骤结果按序号）。
func (s *PlanService) detail(plan *store.TestPlan) (*PlanDetail, error) {
	var items []store.TestPlanItem
	if err := s.db.Where("plan_id = ?", plan.ID).Order("id").Find(&items).Error; err != nil {
		return nil, fmt.Errorf("查询计划项: %w", err)
	}
	out := &PlanDetail{Plan: *plan, Items: make([]PlanItemDetail, 0, len(items))}
	for i := range items {
		d := PlanItemDetail{Item: items[i], Steps: []store.TestPlanStepResult{}}
		if err := json.Unmarshal([]byte(items[i].Snapshot), &d.Snapshot); err != nil {
			return nil, fmt.Errorf("解析计划项快照: %w", err)
		}
		var steps []store.TestPlanStepResult
		if err := s.db.Where("plan_item_id = ?", items[i].ID).Order("no").Find(&steps).Error; err != nil {
			return nil, fmt.Errorf("查询步骤结果: %w", err)
		}
		if steps != nil {
			d.Steps = steps
		}
		out.Items = append(out.Items, d)
	}
	return out, nil
}

// itemFromCase 固化单个用例的计划项快照（当前最新内容；Steps/Tags 已保证非 nil）。
func itemFromCase(tx *gorm.DB, planID int64, c *store.TestCase) (*store.TestPlanItem, error) {
	raw, err := json.Marshal(store.PlanSnapshotOf(c))
	if err != nil {
		return nil, fmt.Errorf("序列化计划快照: %w", err)
	}
	item := store.TestPlanItem{PlanID: planID, CaseID: c.ID, Snapshot: string(raw)}
	if err := tx.Create(&item).Error; err != nil {
		return nil, fmt.Errorf("创建计划项: %w", err)
	}
	return &item, nil
}

// summarizeStepResults 汇总 item 级结果（优先级 failed > blocked > skipped > passed；
// 调用方已保证 steps 非空且值合法）。
func summarizeStepResults(steps []StepResultInput) string {
	var hasFailed, hasBlocked, hasSkipped bool
	for _, st := range steps {
		switch st.Result {
		case "failed":
			hasFailed = true
		case "blocked":
			hasBlocked = true
		case "skipped":
			hasSkipped = true
		}
	}
	switch {
	case hasFailed:
		return "failed"
	case hasBlocked:
		return "blocked"
	case hasSkipped:
		return "skipped"
	default:
		return "passed"
	}
}

// dedupeIDs 去重保序（创建计划勾选用例时容忍重复勾选，重复项只落一条计划项）。
func dedupeIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
