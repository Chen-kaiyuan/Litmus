// 用例 CRUD 与编号生成。
// 权限（身份权限制，见 authz.go 文件头）：read=所有登录用户（身份门 cases:read 收窄）；
// write/delete=身份门 cases:write / cases:delete（创建/更新统一 :write，删除 :delete）；
// PAT scope 走 ResCases。
//
// 版本链与乐观锁（MR-5，链路实现见 versions.go）：创建即 version=1 并写 v1 快照；
// 每次保存成功 version+1 并写新快照；保存必带 expected_version，与当前版本不一致 → 409
// 并返回字段级差异数据（多人修改不冲突的保证）。
//
// 编号语义：case_no 为可编辑业务字段（{项目code}-TC-{3位序号}），项目内唯一、防重；
// 所有关联关系走内部 ID，编号调整不破坏引用。自动编号取项目内现有编号（含手工改过的）
// 中 TC- 序号最大值 +1；>999 自然进位 4 位。
package service

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// errCaseNoTaken 编号唯一索引冲突哨兵（并发撞号时用于换号重试）。
var errCaseNoTaken = errors.New("编号已被占用")

// validPriorities 用例优先级枚举（与 OpenAPI CasePriority 一致）。
var validPriorities = map[string]struct{}{"P0": {}, "P1": {}, "P2": {}, "P3": {}}

// CaseService 用例服务。
type CaseService struct {
	db *gorm.DB
}

// NewCaseService 构造用例服务。
func NewCaseService(db *gorm.DB) *CaseService { return &CaseService{db: db} }

// authorizeCase 用例权限判定（资源 ResCases；身份权限制见 authz.go）。
func (s *CaseService) authorizeCase(id *Identity, projectID int64, action string) error {
	return authorizeProjectResource(s.db, id, projectID, ResCases, action)
}

// CaseInput 创建用例入参。
type CaseInput struct {
	ModuleID     int64
	Title        string
	Precondition string
	Priority     string
	Tags         []string
	Requirement  string
	Steps        []store.CaseStep
}

// CasePatch 更新用例入参（nil 字段不修改）。
type CasePatch struct {
	ModuleID     *int64
	CaseNo       *string
	Title        *string
	Precondition *string
	Priority     *string
	Tags         *[]string
	Requirement  *string
	Steps        *[]store.CaseStep
}

// ListCasesQuery 用例列表过滤条件。
type ListCasesQuery struct {
	ProjectID int64
	ModuleID  *int64
	Keyword   string
	Priority  string
	Limit     int
	Offset    int
}

// CasePage 用例分页结果。
type CasePage struct {
	Items []store.TestCase
	Total int64
}

// CreateCase 创建用例并自动生成编号（项目内 TC- 序号最大值 +1）。
// 编号唯一由数据库索引兜底，并发撞号自动换号重试。
// 创建即进入版本链：version=1 并写入 v1 全量快照（与建用例同一事务）。
func (s *CaseService) CreateCase(id *Identity, projectID int64, in CaseInput) (*store.TestCase, error) {
	if err := s.authorizeCase(id, projectID, ScopeWrite); err != nil {
		return nil, err
	}
	if err := validateTitle(in.Title); err != nil {
		return nil, err
	}
	if err := validatePriority(in.Priority); err != nil {
		return nil, err
	}
	if err := validateSteps(in.Steps); err != nil {
		return nil, err
	}
	var project store.Project
	if err := s.db.First(&project, projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询项目: %w", err)
	}
	if _, err := loadModuleInProject(s.db, in.ModuleID, projectID); err != nil {
		return nil, err
	}
	steps := normalizeSteps(in.Steps)
	in.Steps = steps
	var created store.TestCase
	for attempt := 0; ; attempt++ {
		err := s.db.Transaction(func(tx *gorm.DB) error {
			var err error
			created, err = createCaseInTx(tx, id, &project, in, nil)
			return err
		})
		if errors.Is(err, errCaseNoTaken) && attempt < 2 {
			continue // 并发建用例撞号：重读最大序号换号重试
		}
		if errors.Is(err, errCaseNoTaken) {
			return nil, fmt.Errorf("%w: 编号生成冲突，请重试", ErrConflict)
		}
		if err != nil {
			return nil, err
		}
		return &created, nil
	}
}

func createCaseInTx(tx *gorm.DB, id *Identity, project *store.Project, in CaseInput, provenance *CaseProvenance) (store.TestCase, error) {
	caseNo, err := nextCaseNo(tx, project.ID, project.Code)
	if err != nil {
		return store.TestCase{}, err
	}
	c := store.TestCase{
		ProjectID: project.ID, ModuleID: in.ModuleID, CaseNo: caseNo,
		Title: in.Title, Precondition: in.Precondition, Priority: in.Priority,
		Tags: store.TagList(in.Tags), Requirement: in.Requirement, Steps: store.StepList(in.Steps),
		Version: 1, CreatedBy: id.UserID,
	}
	if provenance != nil {
		source := "case_designer"
		c.Source = &source
		c.SourceAgentID = &provenance.AgentID
		c.AgentSessionID = &provenance.SessionID
		c.AgentRunID = &provenance.RunID
		c.OriginPendingActionID = &provenance.PendingActionID
	}
	if err := tx.Create(&c).Error; err != nil {
		if isDuplicateError(err) {
			return store.TestCase{}, errCaseNoTaken
		}
		return store.TestCase{}, fmt.Errorf("创建用例: %w", err)
	}
	if err := insertVersionSnapshot(tx, c.ID, 1, store.SnapshotOf(&c), id.UserID); err != nil {
		return store.TestCase{}, err
	}
	return c, nil
}

// ListCases 用例列表：module_id / keyword（标题模糊）/ priority 过滤 + limit/offset 分页。
func (s *CaseService) ListCases(id *Identity, q ListCasesQuery) (*CasePage, error) {
	if err := s.authorizeCase(id, q.ProjectID, ScopeRead); err != nil {
		return nil, err
	}
	if q.Priority != "" {
		if err := validatePriority(q.Priority); err != nil {
			return nil, err
		}
	}
	if q.Limit <= 0 {
		q.Limit = 20
	} else if q.Limit > 100 {
		q.Limit = 100
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	base := s.db.Model(&store.TestCase{}).Where("project_id = ?", q.ProjectID)
	if q.ModuleID != nil {
		base = base.Where("module_id = ?", *q.ModuleID)
	}
	if q.Priority != "" {
		base = base.Where("priority = ?", q.Priority)
	}
	if q.Keyword != "" {
		// ESCAPE '\' + Go 侧转义 %/_/\，SQLite/PG 语义一致
		base = base.Where("title LIKE ? ESCAPE '\\'", likePattern(q.Keyword))
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, fmt.Errorf("统计用例数: %w", err)
	}
	var items []store.TestCase
	if err := base.Order("id").Limit(q.Limit).Offset(q.Offset).Find(&items).Error; err != nil {
		return nil, fmt.Errorf("查询用例列表: %w", err)
	}
	return &CasePage{Items: items, Total: total}, nil
}

// GetCase 用例详情（权限由 authorizeCase 判定）。
func (s *CaseService) GetCase(id *Identity, caseID int64) (*store.TestCase, error) {
	var c store.TestCase
	if err := s.db.First(&c, caseID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询用例: %w", err)
	}
	if err := s.authorizeCase(id, c.ProjectID, ScopeRead); err != nil {
		return nil, err
	}
	return &c, nil
}

// UpdateCase 全字段更新（乐观锁 + 版本链）：
//   - expectedVersion 与当前版本不一致 → VersionConflictError（409 + 字段级差异数据），
//     并发窗口内被抢先保存由守卫式 UPDATE 兜底（见 versions.go 的 errVersionRace）
//   - 保存成功 version+1 并写新快照；case_no 撞号 409；module_id 可移动用例到同项目其他模块
//   - 存量用例（迁移前 version=0、无版本链）首次保存：先补写 v1（迁移前内容）再写 v2（保存后内容）
func (s *CaseService) UpdateCase(id *Identity, caseID int64, expectedVersion int, p CasePatch) (*store.TestCase, error) {
	c, err := s.loadCaseForAuth(id, caseID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if p.ModuleID == nil && p.CaseNo == nil && p.Title == nil && p.Precondition == nil &&
		p.Priority == nil && p.Tags == nil && p.Requirement == nil && p.Steps == nil {
		return nil, fmt.Errorf("%w: 未提供任何要修改的字段", ErrInvalidArgument)
	}
	// 校验出现的字段（值语义与创建一致）
	if p.Title != nil {
		if err := validateTitle(*p.Title); err != nil {
			return nil, err
		}
	}
	if p.Priority != nil {
		if err := validatePriority(*p.Priority); err != nil {
			return nil, err
		}
	}
	if p.Steps != nil {
		if err := validateSteps(*p.Steps); err != nil {
			return nil, err
		}
	}
	if p.CaseNo != nil {
		if *p.CaseNo == "" || len(*p.CaseNo) > 64 {
			return nil, fmt.Errorf("%w: 编号非法（非空且不超过 64 字符）", ErrInvalidArgument)
		}
		taken, err := caseNoTakenByOthers(s.db, c.ProjectID, *p.CaseNo, caseID)
		if err != nil {
			return nil, err
		}
		if taken {
			return nil, fmt.Errorf("%w: 编号 %s 已被项目内其他用例占用", ErrConflict, *p.CaseNo)
		}
	}
	if p.ModuleID != nil {
		if _, err := loadModuleInProject(s.db, *p.ModuleID, c.ProjectID); err != nil {
			return nil, err
		}
	}
	// 乐观锁前置检查：版本不匹配直接 409（携带当前值 vs 提交值的字段级差异）
	if expectedVersion != c.Version {
		return nil, &VersionConflictError{CurrentVersion: c.Version, Conflicts: patchConflicts(*c, p)}
	}

	// 计算保存后的完整内容（快照与更新列同源；步骤按保存语义重编序号）
	next := *c
	if p.ModuleID != nil {
		next.ModuleID = *p.ModuleID
	}
	if p.CaseNo != nil {
		next.CaseNo = *p.CaseNo
	}
	if p.Title != nil {
		next.Title = *p.Title
	}
	if p.Precondition != nil {
		next.Precondition = *p.Precondition
	}
	if p.Priority != nil {
		next.Priority = *p.Priority
	}
	if p.Tags != nil {
		next.Tags = store.TagList(*p.Tags)
	}
	if p.Requirement != nil {
		next.Requirement = *p.Requirement
	}
	if p.Steps != nil {
		next.Steps = store.StepList(normalizeSteps(*p.Steps))
	}
	now := time.Now()
	next.UpdatedAt = now
	newVersion := c.Version + 1

	err = s.db.Transaction(func(tx *gorm.DB) error {
		// 存量用例首次保存：先把迁移前内容补写为 v1，本次保存为 v2
		if c.Version == 0 {
			if err := insertVersionSnapshot(tx, c.ID, 1, store.SnapshotOf(c), id.UserID); err != nil {
				return err
			}
			newVersion = 2
		}
		updates := map[string]any{}
		if p.ModuleID != nil {
			updates["module_id"] = *p.ModuleID
		}
		if p.CaseNo != nil {
			updates["case_no"] = *p.CaseNo
		}
		if p.Title != nil {
			updates["title"] = *p.Title
		}
		if p.Precondition != nil {
			updates["precondition"] = *p.Precondition
		}
		if p.Priority != nil {
			updates["priority"] = *p.Priority
		}
		if p.Tags != nil {
			updates["tags"] = store.TagList(*p.Tags)
		}
		if p.Requirement != nil {
			updates["requirement"] = *p.Requirement
		}
		if p.Steps != nil {
			updates["steps"] = store.StepList(normalizeSteps(*p.Steps))
		}
		updates["version"] = newVersion
		updates["updated_at"] = now
		// 守卫式更新：WHERE version = expectedVersion 兜住前置检查与落库之间的并发窗口
		res := tx.Model(&store.TestCase{}).Where("id = ? AND version = ?", caseID, expectedVersion).Updates(updates)
		if res.Error != nil {
			if isDuplicateError(res.Error) && p.CaseNo != nil {
				return fmt.Errorf("%w: 编号 %s 已被项目内其他用例占用", ErrConflict, *p.CaseNo)
			}
			return fmt.Errorf("更新用例: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return errVersionRace
		}
		next.Version = newVersion
		return insertVersionSnapshot(tx, caseID, newVersion, store.SnapshotOf(&next), id.UserID)
	})
	if errors.Is(err, errVersionRace) {
		return nil, s.updateConflictAfterRace(caseID, p)
	}
	if err != nil {
		return nil, err
	}
	return s.GetCase(id, caseID)
}

// updateConflictAfterRace 并发保存竞态兜底：重读当前行构造冲突差异（行已删除则 404）。
func (s *CaseService) updateConflictAfterRace(caseID int64, p CasePatch) error {
	var fresh store.TestCase
	if err := s.db.First(&fresh, caseID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("查询用例: %w", err)
	}
	return &VersionConflictError{CurrentVersion: fresh.Version, Conflicts: patchConflicts(fresh, p)}
}

// DeleteCase 删除用例（同一事务级联删除其全部版本）。
func (s *CaseService) DeleteCase(id *Identity, caseID int64) error {
	var c store.TestCase
	if err := s.db.First(&c, caseID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("查询用例: %w", err)
	}
	if err := s.authorizeCase(id, c.ProjectID, ScopeDelete); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("case_id = ?", caseID).Delete(&store.TestCaseVersion{}).Error; err != nil {
			return fmt.Errorf("级联删除版本: %w", err)
		}
		res := tx.Delete(&store.TestCase{}, caseID)
		if res.Error != nil {
			return fmt.Errorf("删除用例: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// nextCaseNo 计算项目内下一个编号：现有编号（含手工编辑过的）中 "TC-" 后缀数值的最大值 + 1。
// 3 位起（%03d，>999 自然进位 4 位）。
func nextCaseNo(tx *gorm.DB, projectID int64, projectCode string) (string, error) {
	var nos []string
	if err := tx.Model(&store.TestCase{}).Where("project_id = ?", projectID).Pluck("case_no", &nos).Error; err != nil {
		return "", fmt.Errorf("查询现有编号: %w", err)
	}
	maxSeq := 0
	for _, no := range nos {
		if i := strings.LastIndex(no, "TC-"); i >= 0 {
			if n, err := strconv.Atoi(no[i+3:]); err == nil && n > maxSeq {
				maxSeq = n
			}
		}
	}
	return fmt.Sprintf("%s-TC-%03d", projectCode, maxSeq+1), nil
}

// normalizeSteps 重编步骤序号（服务端按数组顺序生成 1..n，客户端传入的 no 不作为依据）。
func normalizeSteps(steps []store.CaseStep) []store.CaseStep {
	out := make([]store.CaseStep, len(steps))
	for i, st := range steps {
		out[i] = store.CaseStep{No: i + 1, Step: st.Step, Expected: st.Expected}
	}
	return out
}

// likePattern 构造 LIKE 模糊匹配串（转义元字符 \ % _，配合 SQL 侧 ESCAPE '\'）。
func likePattern(kw string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(kw) + "%"
}

// validateTitle 标题校验（非空、≤256 字符）。
func validateTitle(title string) error {
	if title == "" {
		return fmt.Errorf("%w: 标题不能为空", ErrInvalidArgument)
	}
	if len([]rune(title)) > 256 {
		return fmt.Errorf("%w: 标题不能超过 256 字符", ErrInvalidArgument)
	}
	return nil
}

// validatePriority 优先级校验（P0/P1/P2/P3）。
func validatePriority(p string) error {
	if _, ok := validPriorities[p]; !ok {
		return fmt.Errorf("%w: 优先级 %q 非法（P0/P1/P2/P3）", ErrInvalidArgument, p)
	}
	return nil
}

// validateSteps 步骤表校验（至少 1 条、≤100 条，每条 step/expected 非空且 ≤2048 字符）。
func validateSteps(steps []store.CaseStep) error {
	if len(steps) == 0 {
		return fmt.Errorf("%w: steps 至少需要 1 条", ErrInvalidArgument)
	}
	if len(steps) > 100 {
		return fmt.Errorf("%w: steps 不能超过 100 条", ErrInvalidArgument)
	}
	for i, st := range steps {
		if st.Step == "" {
			return fmt.Errorf("%w: 第 %d 条步骤的 step 不能为空", ErrInvalidArgument, i+1)
		}
		if st.Expected == "" {
			return fmt.Errorf("%w: 第 %d 条步骤的 expected 不能为空", ErrInvalidArgument, i+1)
		}
		if len([]rune(st.Step)) > 2048 || len([]rune(st.Expected)) > 2048 {
			return fmt.Errorf("%w: 第 %d 条步骤的 step/expected 不能超过 2048 字符", ErrInvalidArgument, i+1)
		}
	}
	return nil
}
