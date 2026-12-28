// 项目服务：项目 CRUD 与设置。身份权限制（MR-12）：项目成员制退役，
// 项目管理（建/改/删项目、设置）= 全局管理员专属；项目业务数据对全部登录用户可见
// （read 走身份门收窄），业务数据写/删走各域 authorizeProjectResource（见 authz.go）。
package service

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// DefaultProjectImpactEnds 项目影响端缺省枚举（migrations/000010 起存量回填同值；
// 新建项目由应用层写入——GORM Create 显式列值会绕过列 DEFAULT）。
var DefaultProjectImpactEnds = []string{"Android", "iOS", "Web", "后端", "小程序"}

// 项目影响端枚举管理约束（PATCH projects 扩展字段，仅全局管理员）。
const (
	MaxProjectImpactEndsCount = 32
	MaxProjectImpactEndLen    = 64
)

// feishuChatIDRe 飞书群 chat_id 格式（M5-3 通知目标，PATCH projects 扩展字段）：
// oc_ 前缀 + 字母数字/下划线/短横线，总长 ≤64。
var feishuChatIDRe = regexp.MustCompile(`^oc_[A-Za-z0-9_-]{1,61}$`)

// validateFeishuChatID 校验飞书群 chat_id（须 oc_ 前缀且格式合法；清空走 feishuChatIDClear，
// 空串一律 400——null 才是清空语义）。
func validateFeishuChatID(chatID string) error {
	if chatID == "" {
		return fmt.Errorf("%w: feishu_chat_id 不能为空串（关闭通知请显式传 null）", ErrInvalidArgument)
	}
	if !feishuChatIDRe.MatchString(chatID) {
		return fmt.Errorf("%w: feishu_chat_id %q 非法（须 oc_ 前缀的群 chat_id）", ErrInvalidArgument, chatID)
	}
	return nil
}

// ProjectService 项目服务。
type ProjectService struct {
	db *gorm.DB
}

// NewProjectService 构造项目服务。
func NewProjectService(db *gorm.DB) *ProjectService { return &ProjectService{db: db} }

// authorizeProject 项目资源权限判定（本矩阵只管"项目本身"：详情/设置/删除）。
//   - PAT scope：缺 projects:<action> → ErrForbidden；session 不受限
//   - 写/删操作（建/改/删项目、设置）：仅全局管理员，其余一律 ErrForbidden
//   - 读操作：所有登录用户可见全部项目（身份门按 projects:read 收窄，管理员直过）
//   - 项目不存在 → ErrNotFound（不泄露存在性）
func (s *ProjectService) authorizeProject(id *Identity, projectID int64, action string) error {
	if id == nil {
		return ErrForbidden
	}
	if !CheckScopeIdentity(id, ResProjects, action) {
		return ErrForbidden
	}
	if action != ScopeRead && !id.IsAdmin {
		return ErrForbidden
	}
	if err := projectExists(s.db, projectID); err != nil {
		return err
	}
	if !identityAllows(id, ResProjects, action) {
		return ErrIdentityForbidden
	}
	return nil
}

// errProjectCodeTaken 项目短码唯一索引冲突哨兵（自动生成撞号时用于换码重试）。
var errProjectCodeTaken = errors.New("项目短码已被占用")

// projectCodeRe 项目短码规则：字母开头（大小写均可）+ 字母/数字，长度 1~16（试用反馈第三批：允许 Litmus 等纯英文短码）。
var projectCodeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,15}$`)

// validateProjectCode 项目短码格式校验。
func validateProjectCode(code string) error {
	if !projectCodeRe.MatchString(code) {
		return fmt.Errorf("%w: 项目短码 %q 非法（字母开头，仅字母+数字，≤16 字符）", ErrInvalidArgument, code)
	}
	return nil
}

// validateProjectImpactEnds 项目影响端枚举校验（PATCH projects 扩展字段）：
// 至少留一端（空列表 400——缺陷取值需有枚举可依）；每端非空且 ≤64 字符；
// ≤32 端；重复项去重保序（调用方传入前已由 handler 原样转交，此处返回去重结果语义上等价）。
func validateProjectImpactEnds(ends []string) error {
	if len(ends) == 0 {
		return fmt.Errorf("%w: impact_ends 至少需要保留一端", ErrInvalidArgument)
	}
	if len(ends) > MaxProjectImpactEndsCount {
		return fmt.Errorf("%w: 影响端枚举不能超过 %d 个", ErrInvalidArgument, MaxProjectImpactEndsCount)
	}
	seen := make(map[string]struct{}, len(ends))
	for _, e := range ends {
		if e == "" || len([]rune(e)) > MaxProjectImpactEndLen {
			return fmt.Errorf("%w: 影响端 %q 非法（非空且不超过 %d 字符）", ErrInvalidArgument, e, MaxProjectImpactEndLen)
		}
		seen[e] = struct{}{}
	}
	// 去重保序（重复端无业务意义，静默收敛为一份）
	if len(seen) != len(ends) {
		out := make([]string, 0, len(seen))
		for _, e := range ends {
			if _, ok := seen[e]; !ok {
				continue
			}
			out = append(out, e)
			delete(seen, e)
		}
		copy(ends, out)
	}
	return nil
}

// nextProjectCode 自动生成下一个项目短码：现有 P<number> 形式编码的最大数字 +1（P01 起，>99 自然进位）。
func nextProjectCode(tx *gorm.DB) (string, error) {
	var codes []string
	if err := tx.Model(&store.Project{}).Pluck("code", &codes).Error; err != nil {
		return "", fmt.Errorf("查询项目短码: %w", err)
	}
	max := 0
	for _, c := range codes {
		if strings.HasPrefix(c, "P") {
			if n, err := strconv.Atoi(c[1:]); err == nil && n > max {
				max = n
			}
		}
	}
	return fmt.Sprintf("P%02d", max+1), nil
}

// CreateProject 创建项目（仅全局管理员）。
// code 为空时自动生成下一个 P01/P02…（全局唯一；并发撞号自动顺延重试）；指定时撞码 409。
func (s *ProjectService) CreateProject(id *Identity, name, description, code string) (*store.Project, error) {
	if id == nil {
		return nil, ErrForbidden
	}
	if !CheckScopeIdentity(id, ResProjects, ScopeWrite) {
		return nil, ErrForbidden
	}
	if !id.IsAdmin {
		return nil, ErrForbidden
	}
	if code != "" {
		if err := validateProjectCode(code); err != nil {
			return nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		project := store.Project{
			Name: name, Description: description, Code: code,
			ImpactEnds: DefaultProjectImpactEnds, CreatedBy: id.UserID,
			CaseDesignerEnabled: true,
		}
		err := s.db.Transaction(func(tx *gorm.DB) error {
			if project.Code == "" {
				next, err := nextProjectCode(tx)
				if err != nil {
					return err
				}
				project.Code = next
			}
			if err := tx.Create(&project).Error; err != nil {
				if isDuplicateError(err) {
					return errProjectCodeTaken // projects 表唯一索引只有 code（部分索引）
				}
				return fmt.Errorf("创建项目: %w", err)
			}
			return nil
		})
		if errors.Is(err, errProjectCodeTaken) && code == "" && attempt < 2 {
			continue // 自动生成撞号（并发建项目）：重读最大序号换码重试
		}
		if errors.Is(err, errProjectCodeTaken) {
			return nil, fmt.Errorf("%w: 项目短码 %s 已被使用", ErrConflict, code)
		}
		if err != nil {
			return nil, err
		}
		return &project, nil
	}
}

// ListProjects 项目列表：所有登录用户可见全部项目（身份权限制，不再按成员过滤）。
func (s *ProjectService) ListProjects(id *Identity) ([]store.Project, error) {
	if id == nil {
		return nil, ErrForbidden
	}
	if !CheckScopeIdentity(id, ResProjects, ScopeRead) {
		return nil, ErrForbidden
	}
	// 身份门（交集收窄，与 PAT scope 对称）：projects:read 未命中 → 拒绝（管理员直过）
	if !identityAllows(id, ResProjects, ScopeRead) {
		return nil, ErrIdentityForbidden
	}
	projects := []store.Project{}
	if err := s.db.Order("id").Find(&projects).Error; err != nil {
		return nil, fmt.Errorf("查询项目列表: %w", err)
	}
	return projects, nil
}

// GetProject 项目详情（所有登录用户可见；项目不存在 404）。
func (s *ProjectService) GetProject(id *Identity, projectID int64) (*store.Project, error) {
	if err := s.authorizeProject(id, projectID, ScopeRead); err != nil {
		return nil, err
	}
	return s.projectByID(projectID)
}

// UpdateProject 改名称/描述/短码/影响端枚举/飞书群通知目标/GitLab 项目映射（仅全局管理员；
// code 撞码 409）。impact_ends 为 M4-1 扩展字段：至少留一端，缺陷的 impact_ends 取值随之校验。
// feishuChatID/feishuChatIDClear 为 M5-3 扩展字段三态（同 UpdateModule 的 parentID/parentProvided
// 模式）：nil=未提供不改 / clear=true 清空（落 NULL，关闭通知）/ 传值须 oc_ 前缀格式（400）。
// gitlabProjectID/gitlabProjectIDClear 为 M6 扩展字段三态（GitLab 双向同步项目级映射）：
// nil=未提供不改 / clear=true 清空（落 NULL，出向跳过+入向忽略）/ 传值须正整数（400）。
// impactEnds 非 nil 即替换（nil=未提供不改）。
func (s *ProjectService) UpdateProject(id *Identity, projectID int64, name, description, code *string, impactEnds []string, feishuChatID *string, feishuChatIDClear bool, gitlabProjectID *int64, gitlabProjectIDClear bool) (*store.Project, error) {
	return s.UpdateProjectWithDesigner(id, projectID, name, description, code, impactEnds, feishuChatID, feishuChatIDClear, gitlabProjectID, gitlabProjectIDClear, nil)
}

func (s *ProjectService) UpdateProjectWithDesigner(id *Identity, projectID int64, name, description, code *string, impactEnds []string, feishuChatID *string, feishuChatIDClear bool, gitlabProjectID *int64, gitlabProjectIDClear bool, caseDesignerEnabled *bool) (*store.Project, error) {
	if err := s.authorizeProject(id, projectID, ScopeWrite); err != nil {
		return nil, err
	}
	if code != nil {
		if err := validateProjectCode(*code); err != nil {
			return nil, err
		}
	}
	if impactEnds != nil {
		if err := validateProjectImpactEnds(impactEnds); err != nil {
			return nil, err
		}
	}
	if feishuChatID != nil {
		if err := validateFeishuChatID(*feishuChatID); err != nil {
			return nil, err
		}
	}
	if gitlabProjectID != nil && *gitlabProjectID <= 0 {
		return nil, fmt.Errorf("%w: gitlab_project_id 须为正整数（GitLab 项目 ID）", ErrInvalidArgument)
	}
	updates := map[string]any{}
	if name != nil {
		updates["name"] = *name
	}
	if description != nil {
		updates["description"] = *description
	}
	if code != nil {
		updates["code"] = *code
	}
	if impactEnds != nil {
		updates["impact_ends"] = store.ImpactEndList(impactEnds) // 包 Valuer 类型：裸 []string 会被拼成 SQL 行值
	}
	if feishuChatID != nil {
		updates["feishu_chat_id"] = *feishuChatID
	}
	if feishuChatIDClear {
		updates["feishu_chat_id"] = nil // 清空：落 NULL（与未配置初始态一致）
	}
	if gitlabProjectID != nil {
		updates["gitlab_project_id"] = *gitlabProjectID
	}
	if gitlabProjectIDClear {
		updates["gitlab_project_id"] = nil // 清空：落 NULL（解除 GitLab 映射）
	}
	if caseDesignerEnabled != nil {
		updates["case_designer_enabled"] = *caseDesignerEnabled
	}
	if len(updates) > 0 {
		updates["updated_at"] = time.Now()
		if err := s.db.Model(&store.Project{}).Where("id = ?", projectID).Updates(updates).Error; err != nil {
			if isDuplicateError(err) && code != nil {
				return nil, fmt.Errorf("%w: 项目短码 %s 已被使用", ErrConflict, *code)
			}
			return nil, fmt.Errorf("更新项目: %w", err)
		}
	}
	return s.projectByID(projectID)
}

func (s *ProjectService) CaseDesignerEnabled(projectID int64) (bool, error) {
	var enabled bool
	if err := s.db.Table("projects").Where("id = ?", projectID).Select("case_designer_enabled").Scan(&enabled).Error; err != nil {
		return false, err
	}
	return enabled, nil
}

// projectByID 读项目（权限已由 authorizeProject 判定过）。
func (s *ProjectService) projectByID(projectID int64) (*store.Project, error) {
	var project store.Project
	if err := s.db.First(&project, projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询项目: %w", err)
	}
	return &project, nil
}

// DeleteProject 删除项目并在同一事务内级联删除项目全部业务数据（仅全局管理员）。
// 库级外键多为无 ON DELETE 的 immediate 约束（test_plans/defects/ai_generation_sessions 等
// 的 project_id 都不带级联），只删 projects 会对带计划/缺陷的项目撞外键 500——
// 故按"引用方先删"的顺序显式清理 18 张表，两步收集式：先 Pluck 项目内缺陷/计划/计划项/
// 用例/AI 会话 ID，再按 IN 批删（GORM 空切片 IN 匹配 0 行，不误删）。
// 两个库级自动行为保持设计语义：attachments.plan_item_id 为 ON DELETE SET NULL（删计划项时
// 库自动摘挂，附件行与磁盘文件保留）；knowledge_docs 走 FTS 触发器自动清 fts 表。
// knowledge_nodes/modules 自引用树按 project_id 单条 DELETE 全树删除（SQLite immediate
// 约束按语句末检查，同语句内父子一并删除不触发）；test_cases 必须先于 modules 删。
func (s *ProjectService) DeleteProject(id *Identity, projectID int64) error {
	if err := s.authorizeProject(id, projectID, ScopeDelete); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 第一步：收集项目内各域 ID（后续按 ID 删引用方数据）。
		var defectIDs []int64
		if err := tx.Model(&store.Defect{}).Where("project_id = ?", projectID).Pluck("id", &defectIDs).Error; err != nil {
			return fmt.Errorf("级联删除缺陷: 查询项目缺陷 ID: %w", err)
		}
		var planIDs []int64
		if err := tx.Model(&store.TestPlan{}).Where("project_id = ?", projectID).Pluck("id", &planIDs).Error; err != nil {
			return fmt.Errorf("级联删除计划: 查询项目计划 ID: %w", err)
		}
		var itemIDs []int64
		if err := tx.Model(&store.TestPlanItem{}).Where("plan_id IN (?)", planIDs).Pluck("id", &itemIDs).Error; err != nil {
			return fmt.Errorf("级联删除计划项: 查询项目计划项 ID: %w", err)
		}
		var caseIDs []int64
		if err := tx.Model(&store.TestCase{}).Where("project_id = ?", projectID).Pluck("id", &caseIDs).Error; err != nil {
			return fmt.Errorf("级联删除用例: 查询项目用例 ID: %w", err)
		}
		var sessionIDs []int64
		if err := tx.Model(&store.AIGenerationSession{}).Where("project_id = ?", projectID).Pluck("id", &sessionIDs).Error; err != nil {
			return fmt.Errorf("级联删除 AI 会话: 查询项目会话 ID: %w", err)
		}
		// 第二步：引用方先删，严格顺序（缺陷域 → 计划域 → AI 域 → 草稿/知识库 → 用例库 → 关联/项目）。
		if err := tx.Where("defect_id IN (?)", defectIDs).Delete(&store.DefectComment{}).Error; err != nil {
			return fmt.Errorf("级联删除缺陷评论: %w", err)
		}
		if err := tx.Where("defect_id IN (?)", defectIDs).Delete(&store.DefectCaseLink{}).Error; err != nil {
			return fmt.Errorf("级联删除缺陷用例关联: %w", err)
		}
		if err := tx.Where("defect_id IN (?)", defectIDs).Delete(&store.DefectAIAnalysis{}).Error; err != nil {
			return fmt.Errorf("级联删除缺陷 AI 分析: %w", err)
		}
		if err := tx.Where("id IN (?)", defectIDs).Delete(&store.Defect{}).Error; err != nil {
			return fmt.Errorf("级联删除缺陷: %w", err)
		}
		if err := tx.Where("plan_item_id IN (?)", itemIDs).Delete(&store.TestPlanStepResult{}).Error; err != nil {
			return fmt.Errorf("级联删除计划步骤结果: %w", err)
		}
		if err := tx.Where("plan_id IN (?)", planIDs).Delete(&store.TestPlanItem{}).Error; err != nil {
			return fmt.Errorf("级联删除计划项: %w", err)
		}
		if err := tx.Where("project_id = ?", projectID).Delete(&store.TestPlan{}).Error; err != nil {
			return fmt.Errorf("级联删除测试计划: %w", err)
		}
		if err := tx.Where("session_id IN (?)", sessionIDs).Delete(&store.AICaseDraft{}).Error; err != nil {
			return fmt.Errorf("级联删除 AI 用例草稿: %w", err)
		}
		if err := tx.Where("session_id IN (?)", sessionIDs).Delete(&store.AIPlanItem{}).Error; err != nil {
			return fmt.Errorf("级联删除 AI 计划行: %w", err)
		}
		if err := tx.Where("project_id = ?", projectID).Delete(&store.AIGenerationSession{}).Error; err != nil {
			return fmt.Errorf("级联删除 AI 生成会话: %w", err)
		}
		if err := tx.Where("project_id = ?", projectID).Delete(&store.DefectDraft{}).Error; err != nil {
			return fmt.Errorf("级联删除缺陷草稿: %w", err)
		}
		if err := tx.Where("project_id = ?", projectID).Delete(&store.KnowledgeDoc{}).Error; err != nil {
			return fmt.Errorf("级联删除知识库文档: %w", err)
		}
		if err := tx.Where("project_id = ?", projectID).Delete(&store.KnowledgeNode{}).Error; err != nil {
			return fmt.Errorf("级联删除知识库目录: %w", err)
		}
		if err := tx.Where("case_id IN (?)", caseIDs).Delete(&store.TestCaseVersion{}).Error; err != nil {
			return fmt.Errorf("级联删除用例版本: %w", err)
		}
		if err := tx.Where("id IN (?)", caseIDs).Delete(&store.TestCase{}).Error; err != nil {
			return fmt.Errorf("级联删除用例: %w", err)
		}
		if err := tx.Where("project_id = ?", projectID).Delete(&store.Module{}).Error; err != nil {
			return fmt.Errorf("级联删除模块: %w", err)
		}
		if err := tx.Where("project_id = ?", projectID).Delete(&store.EnvProject{}).Error; err != nil {
			return fmt.Errorf("级联删除环境关联: %w", err)
		}
		res := tx.Delete(&store.Project{}, projectID)
		if res.Error != nil {
			return fmt.Errorf("删除项目: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}
