// 缺陷草稿域（M3-2）：由失败/阻塞的计划项一键生成预填草稿，M4 缺陷域落地后转正式缺陷。
// repro_steps 为拼装的 MD 全文（快照 + 步骤结果固化，此后计划/用例任何变化不影响草稿）：
//   ## 前置条件 / ## 复现步骤（表：序号|步骤|预期结果|实际结果|结果）/ ## 执行汇总
//   （item 汇总结果 + 所属计划名 + 用例编号）
// 附件：body 指定（须真实存在）或缺省自动取挂在该计划项上的全部附件；重复生成允许
// （每次新草稿，M4 转正式时再谈去重）。权限矩阵（业务数据矩阵，scope 走 ResExecutions）：
// 写=project_manager+tester；列表读=任意项目成员；非成员 404 不泄露存在性。
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// DefectDraftService 缺陷草稿服务。
type DefectDraftService struct {
	db *gorm.DB
}

// NewDefectDraftService 构造缺陷草稿服务。
func NewDefectDraftService(db *gorm.DB) *DefectDraftService { return &DefectDraftService{db: db} }

// DefectDraftInput 一键转草稿入参（AttachmentIDs 为空时自动取挂在该计划项上的附件）。
type DefectDraftInput struct {
	AttachmentIDs []int64
}

// CreateFromItem 由计划项生成缺陷草稿：
//  1. 前置校验：item 必须已有结果且为 failed/blocked（其余含未执行 → 409「仅失败/阻塞项可转缺陷」）
//  2. 拼装 repro_steps（快照 + 步骤结果 + 计划名/用例编号）
//  3. 附件：入参指定（校验存在）或自动取挂在该项上的附件
func (s *DefectDraftService) CreateFromItem(id *Identity, planID, itemID int64, in DefectDraftInput) (*store.DefectDraft, error) {
	plan, item, err := s.loadItemForAuth(id, planID, itemID)
	if err != nil {
		return nil, err
	}
	if item.Result == nil || (*item.Result != "failed" && *item.Result != "blocked") {
		return nil, fmt.Errorf("%w: 仅失败/阻塞项可转缺陷", ErrConflict)
	}
	var snapshot store.PlanSnapshot
	if err := json.Unmarshal([]byte(item.Snapshot), &snapshot); err != nil {
		return nil, fmt.Errorf("解析计划项快照: %w", err)
	}
	var steps []store.TestPlanStepResult
	if err := s.db.Where("plan_item_id = ?", item.ID).Order("no").Find(&steps).Error; err != nil {
		return nil, fmt.Errorf("查询步骤结果: %w", err)
	}

	// 附件：入参指定（去重保序 + 存在性校验）或自动取挂在该项上的全部附件
	attachmentIDs, err := s.resolveAttachmentIDs(item.ID, in.AttachmentIDs)
	if err != nil {
		return nil, err
	}

	draft := &store.DefectDraft{
		ProjectID:     plan.ProjectID,
		SourceItemID:  item.ID,
		Title:         snapshot.Title,
		ReproSteps:    buildReproSteps(plan, &snapshot, item, steps),
		AttachmentIDs: attachmentIDs,
		Status:        DefectDraftStatusOpen,
		CreatedBy:     id.UserID,
	}
	if err := s.db.Create(draft).Error; err != nil {
		return nil, fmt.Errorf("创建缺陷草稿: %w", err)
	}
	return draft, nil
}

// ListByProject 项目内草稿列表（按创建倒序；读=所有登录用户）。
func (s *DefectDraftService) ListByProject(id *Identity, projectID int64) ([]store.DefectDraft, error) {
	if err := authorizeProjectResource(s.db, id, projectID, ResExecutions, ScopeRead); err != nil {
		return nil, err
	}
	var drafts []store.DefectDraft
	if err := s.db.Where("project_id = ?", projectID).Order("id DESC").Find(&drafts).Error; err != nil {
		return nil, fmt.Errorf("查询缺陷草稿列表: %w", err)
	}
	return drafts, nil
}

// loadItemForAuth 加载计划与计划项（不存在或不属于该计划 → 404），随后按计划项目做写权限判定。
func (s *DefectDraftService) loadItemForAuth(id *Identity, planID, itemID int64) (*store.TestPlan, *store.TestPlanItem, error) {
	var plan store.TestPlan
	if err := s.db.First(&plan, planID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("查询计划: %w", err)
	}
	var item store.TestPlanItem
	if err := s.db.Where("id = ? AND plan_id = ?", itemID, planID).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("查询计划项: %w", err)
	}
	if err := authorizeProjectResource(s.db, id, plan.ProjectID, ResExecutions, ScopeWrite); err != nil {
		return nil, nil, err
	}
	return &plan, &item, nil
}

// resolveAttachmentIDs 解析草稿关联附件：入参为空 → 自动取挂在该计划项上的全部附件（按上传序）；
// 非空 → 去重保序并校验全部存在（不存在 → 400）。草稿仅存 ID 引用，不复制附件本体。
func (s *DefectDraftService) resolveAttachmentIDs(itemID int64, requested []int64) (store.IDList, error) {
	if len(requested) == 0 {
		var atts []store.Attachment
		if err := s.db.Where("plan_item_id = ?", itemID).Order("id").Find(&atts).Error; err != nil {
			return nil, fmt.Errorf("查询计划项附件: %w", err)
		}
		ids := make(store.IDList, 0, len(atts))
		for _, a := range atts {
			ids = append(ids, store.ID(a.ID))
		}
		return ids, nil
	}
	seen := make(map[int64]struct{}, len(requested))
	ids := make([]int64, 0, len(requested))
	for _, v := range requested {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		ids = append(ids, v)
	}
	var count int64
	if err := s.db.Model(&store.Attachment{}).Where("id IN ?", ids).Count(&count).Error; err != nil {
		return nil, fmt.Errorf("校验附件存在性: %w", err)
	}
	if count != int64(len(ids)) {
		return nil, fmt.Errorf("%w: attachment_ids 包含不存在的附件", ErrInvalidArgument)
	}
	out := make(store.IDList, 0, len(ids))
	for _, v := range ids {
		out = append(out, store.ID(v))
	}
	return out, nil
}

// buildReproSteps 拼装复现步骤 MD 全文：前置条件 + 步骤表（各步骤结果与实际结果）+
// 执行汇总（item 汇总结果 + 计划名 + 用例编号）。步骤行取快照步骤（含未提交结果的行，
// 显示"未执行"），actual 未填写显示"—"。
func buildReproSteps(plan *store.TestPlan, snapshot *store.PlanSnapshot, item *store.TestPlanItem, steps []store.TestPlanStepResult) string {
	var b strings.Builder
	if snapshot.Precondition != "" {
		b.WriteString("## 前置条件\n\n")
		b.WriteString(snapshot.Precondition)
		b.WriteString("\n\n")
	}
	b.WriteString("## 复现步骤\n\n")
	b.WriteString("| 序号 | 步骤 | 预期结果 | 实际结果 | 结果 |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	resultByNo := make(map[int]store.TestPlanStepResult, len(steps))
	for _, st := range steps {
		resultByNo[st.No] = st
	}
	for _, ss := range snapshot.Steps {
		actual, result := "—", "未执行"
		if st, ok := resultByNo[ss.No]; ok {
			result = st.Result
			if st.Actual != nil && *st.Actual != "" {
				actual = *st.Actual
			}
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", ss.No,
			mdCell(ss.Step), mdCell(ss.Expected), mdCell(actual), mdCell(result))
	}
	b.WriteString("\n## 执行汇总\n\n")
	fmt.Fprintf(&b, "- 汇总结果：%s\n", mdCell(*item.Result))
	fmt.Fprintf(&b, "- 所属计划：%s\n", mdCell(plan.Name))
	fmt.Fprintf(&b, "- 用例编号：%s\n", mdCell(snapshot.CaseNo))
	return b.String()
}

// mdCell MD 表格单元格转义：竖线与换行会破坏表格结构，分别转义为 \| 与 <br>。
func mdCell(s string) string {
	r := strings.NewReplacer("|", `\|`, "\n", "<br>")
	return r.Replace(s)
}
