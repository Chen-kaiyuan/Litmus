// AI 生成会话全流程（M2-3）：会话即草稿容器，聚合 PRD 快照、测试计划行与用例草稿。
//
// 会话状态机（与迁移注释、接口测试同一份语义）：
//
//	draft ──(发起即同步生成计划)──▶ plan_review
//	   │                                │ 用户勾选计划行（adopted true/false）
//	   ▼                                ▼ POST generate-cases
//	 failed ◀──(计划生成失败)        generating ──(失败)──▶ failed（error 落库）
//	                                      │
//	                                      ▼
//	                                 cases_review ──(逐条采纳/拒绝草稿)──▶ adopted
//	   └── regenerate {target: plan|cases}（废弃旧产物重新生成；failed 的重试入口）
//	       plan → 回 plan_review（连带废弃草稿）；cases → 回 cases_review（仅废弃草稿）
//
// 规则要点：
//   - draft 为建而未生成的瞬时态：POST generations 建会话后立即同步生成计划，返回时已为
//     plan_review 或 failed（failed 时会话已落库、error 记录原因，可 regenerate 重试）
//   - 生成动作同步执行（内部工具量级），超时由 ai.Provider 内部控制（OpenAI 兼容客户端默认 120s）
//   - 草稿逐条采纳/拒绝，决策不可逆（已非 null 再改 409）；采纳内部复用 CaseService.CreateCase
//     （编号 3 位自增 + v1 版本快照，不旁路用例库逻辑），成功回填 adopted_case_id；
//     全部草稿决策完毕（非 null）→ 会话转 adopted（完成归档）
//   - 权限（业务数据矩阵）：写 = project_manager + tester；读 = 任意项目成员；非成员 404；
//     PAT scope 资源 generations（scope → 角色 → 存在性三层校验，见 authz.go）；
//     采纳建正式用例另需 cases:write（CreateCase 内部按用例矩阵复核）
//   - PRD 来源：text/upload 内容直通（content 必填，快照上限 200KB）；
//     feishu 拉正文落快照（凭据未配置 → 400；拉取失败 → 502，见 ErrFeishuFetch）
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/ai/prompts"
	"github.com/Chen-kaiyuan/Litmus/internal/feishu"
	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 会话状态常量（ai_generation_sessions.status 取值）。
const (
	GenStatusDraft       = "draft"        // 建而未生成（瞬时：发起即生成计划）
	GenStatusPlanReview  = "plan_review"  // 计划审阅：勾选计划行
	GenStatusGenerating  = "generating"   // AI 调用进行中（瞬时）
	GenStatusCasesReview = "cases_review" // 草稿审阅：逐条采纳/拒绝
	GenStatusAdopted     = "adopted"      // 全部草稿决策完毕（完成归档）
	GenStatusFailed      = "failed"       // 生成失败（error 落库，可 regenerate 重试）
)

// regenerate 目标取值。
const (
	RegenerateTargetPlan  = "plan"
	RegenerateTargetCases = "cases"
)

// maxPRDContent PRD 快照上限（200KB）。
const maxPRDContent = 200 << 10

// error 落库长度上限（防 Provider 超长错误文本塞爆 error 列）。
const maxSessionErrorRunes = 2048

// ErrFeishuFetch 飞书文档拉取失败（HTTP 502 由 handler 映射，与凭据未配置的 400 区分）。
var ErrFeishuFetch = errors.New("读取飞书文档失败")

// FeishuFetcher 飞书文档拉取函数（main 装配 feishu.Client.FetchDocument 注入；未配置凭据为 nil）。
type FeishuFetcher func(ctx context.Context, urlOrToken string) (string, error)

// GenerationService 生成会话服务。
type GenerationService struct {
	db *gorm.DB
	// ai AI 集成运行时容器（settings 保存后热替换；Provider nil=未配置，发起/重生成 400）
	ai *Holder[AIRuntime]
	// feishu 飞书文档拉取容器（settings 保存后热替换；内容 nil=未配置飞书凭据，
	// feishu 来源发起时返回 400 明确提示）
	feishu    *Holder[FeishuFetcher]
	figma     *Holder[figma.DesignFetcher]
	cases     *CaseService      // 采纳草稿复用 CreateCase（编号生成 + v1 快照）
	knowledge *KnowledgeService // RAG 注入：生成用例前检索项目知识库（nil=跳过注入）
}

// NewGenerationService 构造生成会话服务。ai/feishu 为集成容器（main 由
// SettingsService 挂载；测试注入 Mock 运行时/拉取桩）；knowledge 为 nil 时生成链路
// 跳过知识库 RAG 注入。可选 design 容器未传或内容为 nil 时，Figma 来源返回 MCP 不可用。
func NewGenerationService(db *gorm.DB, ai *Holder[AIRuntime], feishu *Holder[FeishuFetcher],
	cases *CaseService, knowledge *KnowledgeService, design ...*Holder[figma.DesignFetcher]) *GenerationService {
	var figmaHolder *Holder[figma.DesignFetcher]
	if len(design) > 0 {
		figmaHolder = design[0]
	}
	return &GenerationService{
		db: db, ai: ai, feishu: feishu, figma: figmaHolder, cases: cases, knowledge: knowledge,
	}
}

// aiRuntime 取当前 AI 运行时（未挂载容器返回零值 = 未配置，降级同 provider nil 语义）。
func (s *GenerationService) aiRuntime() AIRuntime {
	if s.ai == nil {
		return AIRuntime{}
	}
	return s.ai.Get()
}

// feishuFetch 取当前飞书拉取函数（未挂载容器/未配置返回 nil）。
func (s *GenerationService) feishuFetch() FeishuFetcher {
	if s.feishu == nil {
		return nil
	}
	return s.feishu.Get()
}

// designFetch 取当前 Figma 快照拉取器（未配置返回 nil）。
func (s *GenerationService) designFetch() figma.DesignFetcher {
	if s.figma == nil {
		return nil
	}
	return s.figma.Get()
}

// GenerationInput 发起生成的入参。
type GenerationInput struct {
	Source    PRDSource
	Ref       string // feishu：链接/token（必填）；upload：文件名（可选）
	Content   string // text/upload：PRD 正文（必填）
	ModelID   int64  // 0=默认模型；非 0=显式选择的 registry 模型
	DesignRef string // 可选 Figma design frame/component URL（含 node-id）
}

// GenerationDetail 会话详情（会话 + 计划行 + 草稿 + 采纳后回填的正式用例编号）。
type GenerationDetail struct {
	Session    store.AIGenerationSession
	Design     *store.AIGenerationDesign
	PlanItems  []store.AIPlanItem
	CaseDrafts []store.AICaseDraft
	// CaseNos 草稿 ID → 采纳后创建的正式用例编号（仅已采纳草稿有条目）
	CaseNos map[int64]string
}

// DraftDecisionResult 草稿处理结果（草稿 + 采纳创建的正式用例编号）。
type DraftDecisionResult struct {
	Draft  store.AICaseDraft
	CaseNo string // 采纳后创建的正式用例编号（拒绝为空串）
}

// planItemOutput AI 计划输出的元素结构（宽松解析目标）。
type planItemOutput struct {
	ModuleName string `json:"module_name"`
	Scope      string `json:"scope"`
	Priority   string `json:"priority"`
	Notes      string `json:"notes"`
}

// caseDraftOutput AI 用例草稿输出的元素结构（plan_item_id 为 prompt 中的计划行编号 1..n）。
type caseDraftOutput struct {
	PlanItemID   int              `json:"plan_item_id"`
	Title        string           `json:"title"`
	Precondition string           `json:"precondition"`
	Priority     string           `json:"priority"`
	Steps        []store.CaseStep `json:"steps"`
	Tags         []string         `json:"tags"`
}

// authorize 生成会话权限判定（资源 ResGenerations；身份权限制见 authz.go）。
func (s *GenerationService) authorize(id *Identity, projectID int64, action string) error {
	return authorizeProjectResource(s.db, id, projectID, ResGenerations, action)
}

// loadSessionForAuth 加载会话并按其所属项目鉴权（不存在 → 404，不泄露存在性）。
func (s *GenerationService) loadSessionForAuth(id *Identity, sessionID int64, action string) (*store.AIGenerationSession, error) {
	var sess store.AIGenerationSession
	if err := s.db.First(&sess, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询生成会话: %w", err)
	}
	if err := s.authorize(id, sess.ProjectID, action); err != nil {
		return nil, err
	}
	return &sess, nil
}

// CreateGeneration 发起生成：解析并固化 PRD/Figma 快照 → 同事务建会话与快照 → 同步生成计划。
// 所有外部内容读取均在建会话前完成；读取失败不创建会话。AI 失败沿用 failed/retry 语义。
func (s *GenerationService) CreateGeneration(ctx context.Context, id *Identity, projectID int64, in GenerationInput) (*GenerationDetail, error) {
	if err := s.authorize(id, projectID, ScopeWrite); err != nil {
		return nil, err
	}

	var (
		ref        *string
		content    string
		designRef  *figma.DesignRef
		rawDesign  = strings.TrimSpace(in.DesignRef)
		feishuText bool
	)
	switch in.Source {
	case PRDSourceNone:
		if rawDesign == "" {
			return nil, fmt.Errorf("%w: source=none 时 design_ref 必填（PRD 与设计至少提供一种）", ErrInvalidArgument)
		}
	case PRDSourceText, PRDSourceUpload:
		if strings.TrimSpace(in.Content) == "" {
			return nil, fmt.Errorf("%w: source=%s 时 content 必填", ErrInvalidArgument, in.Source)
		}
		if len(in.Content) > maxPRDContent {
			return nil, fmt.Errorf("%w: PRD 内容超过 %d KB 上限", ErrInvalidArgument, maxPRDContent>>10)
		}
		content = in.Content
		if r := strings.TrimSpace(in.Ref); r != "" {
			if len(r) > 512 {
				return nil, fmt.Errorf("%w: ref 不能超过 512 字符", ErrInvalidArgument)
			}
			ref = &r
		}
	case PRDSourceFeishu:
		if strings.TrimSpace(in.Ref) == "" {
			return nil, fmt.Errorf("%w: source=feishu 时 ref（文档链接或 token）必填", ErrInvalidArgument)
		}
		r := strings.TrimSpace(in.Ref)
		ref = &r
		feishuText = true
	default:
		return nil, fmt.Errorf("%w: source 取值非法（可选 feishu/upload/text/none）", ErrInvalidArgument)
	}
	if rawDesign != "" {
		parsed, err := figma.ParseDesignURL(rawDesign)
		if err != nil {
			return nil, err
		}
		designRef = &parsed
	}

	selected, err := s.aiRuntime().Resolve(in.ModelID)
	if err != nil {
		return nil, err
	}
	if selected.Provider == nil {
		return nil, fmt.Errorf("%w: AI Provider 未配置，无法发起生成（config.yaml 配置 ai 段后启用）", ErrInvalidArgument)
	}
	if designRef != nil && !selected.Vision {
		return nil, fmt.Errorf("%w: 所选模型未启用视觉能力，不能使用 Figma 设计截图", ErrInvalidArgument)
	}

	if feishuText {
		fetch := s.feishuFetch()
		if fetch == nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidArgument, feishu.ErrNotConfigured)
		}
		text, err := fetch(ctx, *ref)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrFeishuFetch, err)
		}
		if strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("%w: 飞书文档内容为空", ErrInvalidArgument)
		}
		if len(text) > maxPRDContent {
			return nil, fmt.Errorf("%w: 飞书文档内容超过 %d KB 上限", ErrInvalidArgument, maxPRDContent>>10)
		}
		content = text
	}

	var design *store.AIGenerationDesign
	if designRef != nil {
		fetch := s.designFetch()
		if fetch == nil {
			return nil, fmt.Errorf("%w: 未配置 Figma MCP", figma.ErrMCPUnavailable)
		}
		snapshot, err := fetch.FetchSnapshot(ctx, *designRef)
		if err != nil {
			return nil, fmt.Errorf("读取 Figma 设计快照: %w", err)
		}
		if snapshot == nil || strings.TrimSpace(snapshot.Content) == "" || len(snapshot.Screenshot) == 0 || strings.TrimSpace(snapshot.ScreenshotMIME) == "" {
			return nil, fmt.Errorf("%w: 设计上下文或截图内容为空", figma.ErrInvalidDesign)
		}
		design = &store.AIGenerationDesign{
			DesignRef: designRef.URL, FileKey: designRef.FileKey, NodeID: designRef.NodeID,
			Content: snapshot.Content, Screenshot: snapshot.Screenshot, ScreenshotMIME: snapshot.ScreenshotMIME,
		}
	}

	var modelID *int64
	if selected.ID != 0 {
		value := selected.ID
		modelID = &value
	}
	sess := store.AIGenerationSession{
		ProjectID: projectID, CreatedBy: id.UserID,
		PRDSource: string(in.Source), PRDRef: ref, PRDContent: content,
		Status: GenStatusDraft, ProviderType: selected.Type, Model: selected.Model, ModelID: modelID,
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&sess).Error; err != nil {
			return fmt.Errorf("创建生成会话: %w", err)
		}
		if design != nil {
			design.SessionID = sess.ID
			if err := tx.Create(design).Error; err != nil {
				return fmt.Errorf("创建设计快照: %w", err)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// 发起即生成计划（同步执行，ctx 透传 Provider 控制超时）。
	_ = s.generatePlan(ctx, &sess, design, selected)
	return s.detailWithDesign(&sess, design)
}

// ListGenerations 项目内会话列表（读 = 任意项目成员；按创建时间倒序）。
func (s *GenerationService) ListGenerations(id *Identity, projectID int64) ([]store.AIGenerationSession, error) {
	if err := s.authorize(id, projectID, ScopeRead); err != nil {
		return nil, err
	}
	var items []store.AIGenerationSession
	if err := s.db.Where("project_id = ?", projectID).Order("id DESC").Find(&items).Error; err != nil {
		return nil, fmt.Errorf("查询会话列表: %w", err)
	}
	return items, nil
}

// GetGeneration 会话详情（计划行 + 草稿；读 = 任意项目成员）。
func (s *GenerationService) GetGeneration(id *Identity, sessionID int64) (*GenerationDetail, error) {
	sess, err := s.loadSessionForAuth(id, sessionID, ScopeRead)
	if err != nil {
		return nil, err
	}
	return s.detail(sess)
}

// UpdatePlanItem 勾选计划行（adopted true/false）。允许在 plan_review 与 cases_review 状态
// 操作（后者供用户回头调整勾选后 regenerate cases）。
func (s *GenerationService) UpdatePlanItem(id *Identity, sessionID, itemID int64, adopted bool) (*store.AIPlanItem, error) {
	sess, err := s.loadSessionForAuth(id, sessionID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if sess.Status != GenStatusPlanReview && sess.Status != GenStatusCasesReview {
		return nil, fmt.Errorf("%w: 会话状态 %s 不允许勾选计划行", ErrConflict, sess.Status)
	}
	item, err := s.loadPlanItem(sessionID, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.db.Model(&store.AIPlanItem{}).Where("id = ?", item.ID).
		Update("adopted", adopted).Error; err != nil {
		return nil, fmt.Errorf("更新计划行: %w", err)
	}
	item.Adopted = &adopted
	return item, nil
}

// GenerateCases 基于已采纳计划行生成用例草稿：plan_review → generating → cases_review / failed。
func (s *GenerationService) GenerateCases(ctx context.Context, id *Identity, sessionID int64) (*GenerationDetail, error) {
	sess, err := s.loadSessionForAuth(id, sessionID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if sess.Status != GenStatusPlanReview {
		return nil, fmt.Errorf("%w: 会话状态 %s 不能生成用例（需在计划审阅状态勾选计划行）", ErrConflict, sess.Status)
	}
	design, err := s.loadGenerationDesign(sess.ID)
	if err != nil {
		return nil, err
	}
	selected, err := s.resolveGenerationRuntime(sess, design)
	if err != nil {
		return nil, err
	}
	if err := s.recordGenerationRuntime(sess, selected); err != nil {
		return nil, err
	}
	if err := s.generateCaseDrafts(ctx, sess, design, selected); err != nil {
		return nil, err
	}
	return s.detailWithDesign(sess, design)
}

// DraftDecision 草稿采纳决策。
type DraftDecision struct {
	Adopted  bool
	ModuleID int64 // adopted=true 时必填（正式用例归属模块）
}

// UpdateCaseDraft 处理一条草稿：采纳 = 复用 CaseService.CreateCase 建正式用例
// （编号生成 + v1 快照）并回填 adopted_case_id；拒绝 = 仅标记。决策不可逆（再改 409）。
// 全部草稿决策完毕（adopted 均非 null）→ 会话转 adopted（完成归档）。
//
// 事务边界说明：CreateCase 先独立执行（其内部事务与草稿回填事务分离——SQLite 单写者下
// 外层事务持锁期间经另一连接写入会锁等待），回填失败时已创建的用例保留（编号不回收，
// 人工可删；发生概率仅限库级异常）。
func (s *GenerationService) UpdateCaseDraft(id *Identity, sessionID, draftID int64, dec DraftDecision) (*DraftDecisionResult, error) {
	sess, err := s.loadSessionForAuth(id, sessionID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if sess.Status != GenStatusCasesReview {
		return nil, fmt.Errorf("%w: 会话状态 %s 不允许处理草稿", ErrConflict, sess.Status)
	}
	var draft store.AICaseDraft
	if err := s.db.Where("id = ? AND session_id = ?", draftID, sessionID).First(&draft).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: 草稿不存在或不属于该会话", ErrNotFound)
		}
		return nil, fmt.Errorf("查询草稿: %w", err)
	}
	if draft.Adopted != nil {
		return nil, fmt.Errorf("%w: 草稿已处理过，决策不可逆", ErrConflict)
	}

	adopted := dec.Adopted
	var caseID *int64
	if adopted {
		if dec.ModuleID == 0 {
			return nil, fmt.Errorf("%w: 采纳草稿时 module_id 必填（正式用例需归属模块）", ErrInvalidArgument)
		}
		// 复用既有 CreateCase（权限、字段校验、编号 3 位自增、v1 版本快照全走既有链路，不旁路）
		tc, err := s.cases.CreateCase(id, sess.ProjectID, CaseInput{
			ModuleID: dec.ModuleID, Title: draft.Title, Precondition: draft.Precondition,
			Priority: draft.Priority, Tags: []string(draft.Tags), Steps: []store.CaseStep(draft.Steps),
		})
		if err != nil {
			return nil, err
		}
		caseID = &tc.ID
	}

	now := time.Now()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{"adopted": adopted}
		if caseID != nil {
			updates["adopted_case_id"] = *caseID
		}
		if err := tx.Model(&store.AICaseDraft{}).Where("id = ?", draft.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新草稿: %w", err)
		}
		return touchSessionIfAllDecided(tx, sessionID, now)
	})
	if err != nil {
		return nil, err
	}
	draft.Adopted = &adopted
	draft.AdoptedCaseID = caseID
	caseNo := ""
	if caseID != nil {
		var tc store.TestCase
		if err := s.db.Select("case_no").First(&tc, *caseID).Error; err != nil {
			return nil, fmt.Errorf("查询已采纳用例编号: %w", err)
		}
		caseNo = tc.CaseNo
	}
	return &DraftDecisionResult{Draft: draft, CaseNo: caseNo}, nil
}

// touchSessionIfAllDecided 会话内草稿全部决策完毕（adopted 均非 null）→ 状态转 adopted。
func touchSessionIfAllDecided(tx *gorm.DB, sessionID int64, now time.Time) error {
	var pending int64
	if err := tx.Model(&store.AICaseDraft{}).
		Where("session_id = ? AND adopted IS NULL", sessionID).Count(&pending).Error; err != nil {
		return fmt.Errorf("统计未决策草稿: %w", err)
	}
	status := GenStatusCasesReview
	if pending == 0 {
		status = GenStatusAdopted
	}
	if err := tx.Model(&store.AIGenerationSession{}).Where("id = ?", sessionID).
		Updates(map[string]any{"status": status, "updated_at": now}).Error; err != nil {
		return fmt.Errorf("更新会话状态: %w", err)
	}
	return nil
}

// Regenerate 整批重生成：废弃旧产物（删除旧计划行/草稿）后重新生成。
//   - target=plan：允许 plan_review / cases_review / failed → 废弃计划行与草稿，重新生成计划（回 plan_review）
//   - target=cases：允许 cases_review / failed → 废弃草稿，按当前已采纳计划行重新生成（回 cases_review）
func (s *GenerationService) Regenerate(ctx context.Context, id *Identity, sessionID int64, target string) (*GenerationDetail, error) {
	sess, err := s.loadSessionForAuth(id, sessionID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	switch target {
	case RegenerateTargetPlan:
		switch sess.Status {
		case GenStatusPlanReview, GenStatusCasesReview, GenStatusFailed:
		default:
			return nil, fmt.Errorf("%w: 会话状态 %s 不能重生成计划", ErrConflict, sess.Status)
		}
		design, err := s.loadGenerationDesign(sess.ID)
		if err != nil {
			return nil, err
		}
		selected, err := s.resolveGenerationRuntime(sess, design)
		if err != nil {
			return nil, err
		}
		if err := s.recordGenerationRuntime(sess, selected); err != nil {
			return nil, err
		}
		// 先废弃旧产物并置 generating（AI 失败则留 failed，重试继续废弃式重建）
		err = s.db.Transaction(func(tx *gorm.DB) error {
			if err := discardSessionProducts(tx, sess.ID, true, true); err != nil {
				return err
			}
			return updateSessionStatus(tx, sess.ID, GenStatusGenerating, time.Now())
		})
		if err != nil {
			return nil, err
		}
		_ = s.generatePlan(ctx, sess, design, selected) // 成功置 plan_review，失败置 failed（error 落库）
		return s.detailWithDesign(sess, design)
	case RegenerateTargetCases:
		switch sess.Status {
		case GenStatusCasesReview, GenStatusFailed:
		default:
			return nil, fmt.Errorf("%w: 会话状态 %s 不能重生成用例（请在草稿审阅状态操作，或先勾选计划行生成）", ErrConflict, sess.Status)
		}
		design, err := s.loadGenerationDesign(sess.ID)
		if err != nil {
			return nil, err
		}
		selected, err := s.resolveGenerationRuntime(sess, design)
		if err != nil {
			return nil, err
		}
		if err := s.recordGenerationRuntime(sess, selected); err != nil {
			return nil, err
		}
		if err := s.generateCaseDrafts(ctx, sess, design, selected); err != nil {
			return nil, err
		}
		return s.detailWithDesign(sess, design)
	default:
		return nil, fmt.Errorf("%w: target 取值非法（可选 plan/cases）", ErrInvalidArgument)
	}
}

// DeleteGeneration 删除会话（事务级联删除计划行与草稿；删除 = project_manager + tester）。
func (s *GenerationService) DeleteGeneration(id *Identity, sessionID int64) error {
	sess, err := s.loadSessionForAuth(id, sessionID, ScopeDelete)
	if err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := discardSessionProducts(tx, sess.ID, true, true); err != nil {
			return err
		}
		if err := tx.Where("session_id = ?", sess.ID).Delete(&store.AIGenerationDesign{}).Error; err != nil {
			return fmt.Errorf("删除设计快照: %w", err)
		}
		res := tx.Delete(&store.AIGenerationSession{}, sess.ID)
		if res.Error != nil {
			return fmt.Errorf("删除生成会话: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// loadGenerationDesign 只从数据库读取创建时固化的设计快照，不访问 MCP。
func (s *GenerationService) loadGenerationDesign(sessionID int64) (*store.AIGenerationDesign, error) {
	var design store.AIGenerationDesign
	if err := s.db.Where("session_id = ?", sessionID).First(&design).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("查询设计快照: %w", err)
	}
	return &design, nil
}

// resolveGenerationRuntime 按会话固化的模型选择解析运行时；legacy NULL 才跟随当前默认。
func (s *GenerationService) resolveGenerationRuntime(sess *store.AIGenerationSession, design *store.AIGenerationDesign) (AIModelRuntime, error) {
	var modelID int64
	if sess.ModelID != nil {
		modelID = *sess.ModelID
	}
	selected, err := s.aiRuntime().Resolve(modelID)
	if err != nil {
		return AIModelRuntime{}, err
	}
	if selected.Provider == nil {
		return AIModelRuntime{}, fmt.Errorf("%w: AI Provider 未配置，无法生成（config.yaml 配置 ai 段后启用）", ErrInvalidArgument)
	}
	if design != nil && !selected.Vision {
		return AIModelRuntime{}, fmt.Errorf("%w: 会话包含 Figma 截图，但所选模型未启用视觉能力", ErrInvalidArgument)
	}
	return selected, nil
}

// recordGenerationRuntime 记录本次实际使用的 Provider/模型；legacy 会话的 model_id 保持 NULL。
func (s *GenerationService) recordGenerationRuntime(sess *store.AIGenerationSession, selected AIModelRuntime) error {
	if err := s.db.Model(&store.AIGenerationSession{}).Where("id = ?", sess.ID).
		Updates(map[string]any{"provider_type": selected.Type, "model": selected.Model}).Error; err != nil {
		return fmt.Errorf("更新会话模型记录: %w", err)
	}
	sess.ProviderType, sess.Model = selected.Type, selected.Model
	return nil
}

func generationDesignPrompt(design *store.AIGenerationDesign) *prompts.DesignPrompt {
	if design == nil {
		return nil
	}
	return &prompts.DesignPrompt{
		Text:  design.Content,
		Image: ai.Image{MIMEType: design.ScreenshotMIME, Data: design.Screenshot},
	}
}

// generatePlan 生成测试计划：prompt（可选 PRD + 设计快照）→ Provider → 宽松解析 → 校验 →
// 事务落库（清旧计划行与草稿、插入新行、状态置 plan_review）。失败 → 会话 failed + error 落库。
func (s *GenerationService) generatePlan(ctx context.Context, sess *store.AIGenerationSession, design *store.AIGenerationDesign, selected AIModelRuntime) error {
	messages, err := prompts.PlanMessages(sess.PRDContent, generationDesignPrompt(design))
	if err != nil {
		return s.markFailed(sess, err)
	}
	if selected.Provider == nil {
		return s.markFailed(sess, fmt.Errorf("AI Provider 未配置（发起后配置被清空）"))
	}
	raw, err := selected.Provider.ChatCompletion(ctx, messages)
	if err != nil {
		return s.markFailed(sess, fmt.Errorf("AI 生成计划失败: %w", err))
	}
	outputs, err := ai.ParseJSONArray[planItemOutput](raw)
	if err != nil {
		return s.markFailed(sess, err)
	}
	rows, err := buildPlanRows(sess.ID, outputs)
	if err != nil {
		return s.markFailed(sess, err)
	}
	now := time.Now()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := discardSessionProducts(tx, sess.ID, true, true); err != nil {
			return err
		}
		for i := range rows {
			if err := tx.Create(&rows[i]).Error; err != nil {
				return fmt.Errorf("写入计划行: %w", err)
			}
		}
		return updateSessionStatus(tx, sess.ID, GenStatusPlanReview, now)
	})
	if err != nil {
		return s.markFailed(sess, fmt.Errorf("计划落库失败: %w", err))
	}
	sess.Status, sess.Error = GenStatusPlanReview, nil
	sess.UpdatedAt = now
	return nil
}

// buildPlanRows 校验 AI 计划输出并构造计划行（module_name 非空 ≤128、priority P0-P3、
// scope/notes ≤2048；任何一行非法即整批失败——人工 regenerate 重试兜底）。
func buildPlanRows(sessionID int64, outputs []planItemOutput) ([]store.AIPlanItem, error) {
	if len(outputs) == 0 {
		return nil, errors.New("生成的计划为空")
	}
	rows := make([]store.AIPlanItem, 0, len(outputs))
	for i, it := range outputs {
		name := strings.TrimSpace(it.ModuleName)
		if name == "" {
			return nil, fmt.Errorf("第 %d 行 module_name 不能为空", i+1)
		}
		if len([]rune(name)) > 128 {
			return nil, fmt.Errorf("第 %d 行 module_name 超过 128 字符", i+1)
		}
		if err := validatePriority(it.Priority); err != nil {
			return nil, fmt.Errorf("第 %d 行 priority 非法（%q）", i+1, it.Priority)
		}
		if len([]rune(it.Scope)) > 2048 || len([]rune(it.Notes)) > 2048 {
			return nil, fmt.Errorf("第 %d 行 scope/notes 超过 2048 字符", i+1)
		}
		rows = append(rows, store.AIPlanItem{
			SessionID: sessionID, ModuleName: name, Scope: strings.TrimSpace(it.Scope),
			Priority: it.Priority, Notes: strings.TrimSpace(it.Notes),
		})
	}
	return rows, nil
}

// generateCaseDrafts 生成用例草稿：已采纳计划行 + 模块样本（最小 RAG）→ Provider →
// 宽松解析 → 校验 → 事务落库（清旧草稿、插入新草稿、状态置 cases_review）。
// 无已采纳计划行为调用方输入问题（400，不改状态）；AI/解析失败 → 会话 failed + error。
func (s *GenerationService) generateCaseDrafts(ctx context.Context, sess *store.AIGenerationSession, design *store.AIGenerationDesign, selected AIModelRuntime) error {
	var adopted []store.AIPlanItem
	if err := s.db.Where("session_id = ? AND adopted = ?", sess.ID, true).
		Order("id").Find(&adopted).Error; err != nil {
		return fmt.Errorf("查询已采纳计划行: %w", err)
	}
	if len(adopted) == 0 {
		return fmt.Errorf("%w: 没有已采纳的计划行，请先勾选", ErrInvalidArgument)
	}

	items, err := s.buildPlanPrompts(sess.ProjectID, adopted)
	if err != nil {
		return err
	}
	// RAG 注入（M5-1）：PRD 与设计文本分别提取关键词并公平合并；无命中仍跳过知识库段。
	knowledge := ""
	if s.knowledge != nil {
		if design == nil {
			knowledge = s.knowledge.RAGContext(sess.ProjectID, sess.PRDContent)
		} else {
			knowledge = s.knowledge.ragContextForSources(sess.ProjectID, sess.PRDContent, design.Content)
		}
	}
	messages, err := prompts.CaseMessages(sess.PRDContent, generationDesignPrompt(design), items, knowledge)
	if err != nil {
		return s.markFailed(sess, err)
	}

	// 进入 generating（同步执行下失败路径的前置可见状态）
	if err := updateSessionStatus(s.db, sess.ID, GenStatusGenerating, time.Now()); err != nil {
		return err
	}
	sess.Status = GenStatusGenerating

	if selected.Provider == nil {
		return s.markFailed(sess, fmt.Errorf("AI Provider 未配置（生成中配置被清空）"))
	}
	raw, err := selected.Provider.ChatCompletion(ctx, messages)
	if err != nil {
		return s.markFailed(sess, fmt.Errorf("AI 生成用例失败: %w", err))
	}
	outputs, err := ai.ParseJSONArray[caseDraftOutput](raw)
	if err != nil {
		return s.markFailed(sess, err)
	}
	rows, err := buildDraftRows(sess.ID, adopted, outputs)
	if err != nil {
		return s.markFailed(sess, err)
	}

	now := time.Now()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := discardSessionProducts(tx, sess.ID, false, true); err != nil {
			return err
		}
		for i := range rows {
			if err := tx.Create(&rows[i]).Error; err != nil {
				return fmt.Errorf("写入用例草稿: %w", err)
			}
		}
		return updateSessionStatus(tx, sess.ID, GenStatusCasesReview, now)
	})
	if err != nil {
		return s.markFailed(sess, fmt.Errorf("草稿落库失败: %w", err))
	}
	sess.Status, sess.Error = GenStatusCasesReview, nil
	sess.UpdatedAt = now
	return nil
}

// buildPlanPrompts 构造用例 prompt 的计划行参数：每行按 module_name 精确匹配项目模块
// 取直挂用例样本 ≤3 条（无匹配模块或模块下无挂例时兜底取项目任意用例），
// 序列化为样本 JSON（复用版本快照结构，字段命名与既有用例一致）。
func (s *GenerationService) buildPlanPrompts(projectID int64, adopted []store.AIPlanItem) ([]prompts.PlanItemPrompt, error) {
	items := make([]prompts.PlanItemPrompt, 0, len(adopted))
	for i, row := range adopted {
		samples, err := s.sampleCases(projectID, row.ModuleName)
		if err != nil {
			return nil, err
		}
		samplesJSON := ""
		if len(samples) > 0 {
			b, err := json.Marshal(sampleSnapshots(samples))
			if err != nil {
				return nil, fmt.Errorf("序列化样本用例: %w", err)
			}
			samplesJSON = string(b)
		}
		items = append(items, prompts.PlanItemPrompt{
			Seq: i + 1, ModuleName: row.ModuleName, Scope: row.Scope,
			Priority: row.Priority, Notes: row.Notes, SamplesJSON: samplesJSON,
		})
	}
	return items, nil
}

// sampleCases 取风格对齐样本（最小 RAG）：模块名精确匹配项目模块时取该模块直挂用例，
// 否则取项目任意用例（均为最新创建的 ≤3 条）。
func (s *GenerationService) sampleCases(projectID int64, moduleName string) ([]store.TestCase, error) {
	base := s.db.Model(&store.TestCase{}).Where("project_id = ?", projectID)
	var mod store.Module
	err := s.db.Where("project_id = ? AND name = ?", projectID, moduleName).First(&mod).Error
	if err == nil {
		base = base.Where("module_id = ?", mod.ID)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("查询样本模块: %w", err)
	}
	var out []store.TestCase
	if err := base.Order("id DESC").Limit(3).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("查询样本用例: %w", err)
	}
	return out, nil
}

// sampleSnapshots 样本用例的全量内容（供 prompt 内 JSON 展示）。
func sampleSnapshots(samples []store.TestCase) []store.CaseSnapshot {
	snaps := make([]store.CaseSnapshot, 0, len(samples))
	for i := range samples {
		snaps = append(snaps, store.SnapshotOf(&samples[i]))
	}
	return snaps
}

// buildDraftRows 校验 AI 草稿输出并构造草稿行：plan_item_id 必须命中计划行编号 1..n、
// title/priority/steps 沿用用例库同款校验、precondition ≤2048、tags ≤16 条且每条 ≤64 字符。
func buildDraftRows(sessionID int64, adopted []store.AIPlanItem, outputs []caseDraftOutput) ([]store.AICaseDraft, error) {
	if len(outputs) == 0 {
		return nil, errors.New("生成的用例草稿为空")
	}
	rows := make([]store.AICaseDraft, 0, len(outputs))
	for i, out := range outputs {
		if out.PlanItemID < 1 || out.PlanItemID > len(adopted) {
			return nil, fmt.Errorf("第 %d 条草稿 plan_item_id=%d 未命中计划行编号（1~%d）", i+1, out.PlanItemID, len(adopted))
		}
		title := strings.TrimSpace(out.Title)
		if err := validateTitle(title); err != nil {
			return nil, fmt.Errorf("第 %d 条草稿 %w", i+1, err)
		}
		if err := validatePriority(out.Priority); err != nil {
			return nil, fmt.Errorf("第 %d 条草稿 priority 非法（%q）", i+1, out.Priority)
		}
		if len([]rune(out.Precondition)) > 2048 {
			return nil, fmt.Errorf("第 %d 条草稿 precondition 超过 2048 字符", i+1)
		}
		if err := validateSteps(out.Steps); err != nil {
			return nil, fmt.Errorf("第 %d 条草稿 %w", i+1, err)
		}
		if len(out.Tags) > 16 {
			return nil, fmt.Errorf("第 %d 条草稿 tags 超过 16 个", i+1)
		}
		for _, tag := range out.Tags {
			if len([]rune(tag)) > 64 {
				return nil, fmt.Errorf("第 %d 条草稿存在超过 64 字符的 tag", i+1)
			}
		}
		rows = append(rows, store.AICaseDraft{
			SessionID: sessionID, PlanItemID: adopted[out.PlanItemID-1].ID,
			Title: title, Precondition: strings.TrimSpace(out.Precondition),
			Priority: out.Priority, Tags: store.TagList(out.Tags), Steps: store.StepList(out.Steps),
		})
	}
	return rows, nil
}

// loadPlanItem 加载属于指定会话的计划行（不存在或不属于该会话 → 404）。
func (s *GenerationService) loadPlanItem(sessionID, itemID int64) (*store.AIPlanItem, error) {
	var item store.AIPlanItem
	err := s.db.Where("id = ? AND session_id = ?", itemID, sessionID).First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("%w: 计划行不存在或不属于该会话", ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("查询计划行: %w", err)
	}
	return &item, nil
}

// detail 加载设计快照并组装会话详情。
func (s *GenerationService) detail(sess *store.AIGenerationSession) (*GenerationDetail, error) {
	design, err := s.loadGenerationDesign(sess.ID)
	if err != nil {
		return nil, err
	}
	return s.detailWithDesign(sess, design)
}

// detailWithDesign 复用已加载的设计快照组装详情（计划行 + 草稿按创建顺序；已采纳草稿附带正式用例编号）。
func (s *GenerationService) detailWithDesign(sess *store.AIGenerationSession, design *store.AIGenerationDesign) (*GenerationDetail, error) {
	var planItems []store.AIPlanItem
	if err := s.db.Where("session_id = ?", sess.ID).Order("id").Find(&planItems).Error; err != nil {
		return nil, fmt.Errorf("查询计划行: %w", err)
	}
	var drafts []store.AICaseDraft
	if err := s.db.Where("session_id = ?", sess.ID).Order("id").Find(&drafts).Error; err != nil {
		return nil, fmt.Errorf("查询草稿: %w", err)
	}
	caseIDs := make([]int64, 0, len(drafts))
	for _, d := range drafts {
		if d.AdoptedCaseID != nil {
			caseIDs = append(caseIDs, *d.AdoptedCaseID)
		}
	}
	caseNos := make(map[int64]string, len(caseIDs))
	if len(caseIDs) > 0 {
		var rows []store.TestCase
		if err := s.db.Select("id", "case_no").Where("id IN ?", caseIDs).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("查询已采纳用例: %w", err)
		}
		for _, r := range rows {
			caseNos[r.ID] = r.CaseNo
		}
	}
	return &GenerationDetail{Session: *sess, Design: design, PlanItems: planItems, CaseDrafts: drafts, CaseNos: caseNos}, nil
}

// markFailed 会话置 failed 并落 error（按 rune 截断防超长；同时同步内存对象）。
func (s *GenerationService) markFailed(sess *store.AIGenerationSession, cause error) error {
	msg := truncateRunes(cause.Error(), maxSessionErrorRunes)
	now := time.Now()
	if err := s.db.Model(&store.AIGenerationSession{}).Where("id = ?", sess.ID).
		Updates(map[string]any{"status": GenStatusFailed, "error": msg, "updated_at": now}).Error; err != nil {
		return fmt.Errorf("落库会话失败状态: %w", err)
	}
	sess.Status, sess.Error = GenStatusFailed, &msg
	sess.UpdatedAt = now
	return cause
}

// discardSessionProducts 删除会话产物（与 DeleteCase/DeleteProject 同款应用层级联，
// 不依赖数据库外键的跨库差异）：plans=true 删计划行，drafts=true 删草稿
// （计划行与草稿独立删除，regenerate cases 只清草稿、保留计划行勾选）。
func discardSessionProducts(tx *gorm.DB, sessionID int64, plans, drafts bool) error {
	if drafts {
		if err := tx.Where("session_id = ?", sessionID).Delete(&store.AICaseDraft{}).Error; err != nil {
			return fmt.Errorf("删除旧草稿: %w", err)
		}
	}
	if plans {
		if err := tx.Where("session_id = ?", sessionID).Delete(&store.AIPlanItem{}).Error; err != nil {
			return fmt.Errorf("删除旧计划行: %w", err)
		}
	}
	return nil
}

// updateSessionStatus 更新会话状态与时间戳（error 清空——离开 failed 态即复位）。
func updateSessionStatus(tx *gorm.DB, sessionID int64, status string, now time.Time) error {
	if err := tx.Model(&store.AIGenerationSession{}).Where("id = ?", sessionID).
		Updates(map[string]any{"status": status, "error": nil, "updated_at": now}).Error; err != nil {
		return fmt.Errorf("更新会话状态: %w", err)
	}
	return nil
}

// truncateRunes 按 rune 截断文本（超长追加省略标记）。
func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…（截断）"
}
