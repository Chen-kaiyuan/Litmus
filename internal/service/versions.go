// 用例版本链与乐观锁（MR-5）：每次保存生成全量快照、版本号冲突返回字段级差异、
// 回滚以目标快照内容生成新版本（历史只增不改）。
//
// 语义约定：
//   - 版本号在用例内自增（从 1 起）；test_cases.version 为当前版本号 = 乐观锁基准
//   - 迁移前的存量用例 version=0（尚未进入版本链）：首次保存时先补写 v1（迁移前内容）
//     再写 v2（保存后内容），历史不丢（见 migrations/000005）
//   - 保存（PATCH/restore）一律带 expected_version；与当前版本不一致 → VersionConflictError
//     （handler 映射 409 + current_version + conflicts 差异数据，供前端渲染合并提示）
//   - 权限沿用用例矩阵（authorizeCase）：读=任意项目成员；写=project_manager+tester
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// errVersionRace 并发保存竞态哨兵：事务内守卫式 UPDATE 未命中（版本号已被并发推进，
// 前置检查与落库之间的窗口），事务回滚后由调用方重读当前行构造冲突差异。
var errVersionRace = errors.New("版本已被并发修改")

// VersionConflictError 乐观锁冲突：expected_version 与当前版本不一致。
// Conflicts 为字段级差异（Field/Old/New；Old=当前值，New=提交值），handler 映射 409。
type VersionConflictError struct {
	CurrentVersion int
	Conflicts      []FieldDiff
}

// Error 实现 error 接口（正文走差异数据，不用 %w 拼接错误链）。
func (e *VersionConflictError) Error() string {
	return fmt.Sprintf("版本冲突：当前版本 %d", e.CurrentVersion)
}

// FieldDiff 单字段差异（版本对比与乐观锁冲突共用）：Old/New 为具体字段值
// （string / []string / []store.CaseStep / store.ID 化的 module_id）。
type FieldDiff struct {
	Field string
	Old   any
	New   any
}

// VersionBrief 版本概要（列表元素：version/created_by/created_at/title）。
type VersionBrief struct {
	Version   int
	CreatedBy int64
	CreatedAt time.Time
	Title     string
}

// VersionDetail 版本详情（完整快照 + 元信息）。
type VersionDetail struct {
	Version   int
	CreatedBy int64
	CreatedAt time.Time
	Snapshot  store.CaseSnapshot
}

// loadCaseForAuth 加载用例并鉴权（身份权限制见 authz.go：read 全员可见，写/删身份门）。
func (s *CaseService) loadCaseForAuth(id *Identity, caseID int64, action string) (*store.TestCase, error) {
	var c store.TestCase
	if err := s.db.First(&c, caseID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询用例: %w", err)
	}
	if err := s.authorizeCase(id, c.ProjectID, action); err != nil {
		return nil, err
	}
	return &c, nil
}

// ListVersions 版本概要列表（按版本号降序；读=所有登录用户）。
func (s *CaseService) ListVersions(id *Identity, caseID int64) ([]VersionBrief, error) {
	if _, err := s.loadCaseForAuth(id, caseID, ScopeRead); err != nil {
		return nil, err
	}
	var rows []store.TestCaseVersion
	if err := s.db.Where("case_id = ?", caseID).Order("version DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询版本列表: %w", err)
	}
	out := make([]VersionBrief, 0, len(rows))
	for _, r := range rows {
		snap, err := parseSnapshot(r.Snapshot)
		if err != nil {
			return nil, err
		}
		out = append(out, VersionBrief{Version: r.Version, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, Title: snap.Title})
	}
	return out, nil
}

// GetVersion 版本详情（完整快照；读=任意项目成员；版本不存在 404）。
func (s *CaseService) GetVersion(id *Identity, caseID int64, version int) (*VersionDetail, error) {
	if _, err := s.loadCaseForAuth(id, caseID, ScopeRead); err != nil {
		return nil, err
	}
	row, err := s.loadVersionRow(caseID, version)
	if err != nil {
		return nil, err
	}
	snap, err := parseSnapshot(row.Snapshot)
	if err != nil {
		return nil, err
	}
	return &VersionDetail{Version: row.Version, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt, Snapshot: snap}, nil
}

// DiffVersions 两版本字段级 diff（读=任意项目成员；base 与 target 均须存在，相同则 400）。
func (s *CaseService) DiffVersions(id *Identity, caseID int64, base, target int) ([]FieldDiff, error) {
	if base == target {
		return nil, fmt.Errorf("%w: 对比版本不能相同（base=%d）", ErrInvalidArgument, base)
	}
	if _, err := s.loadCaseForAuth(id, caseID, ScopeRead); err != nil {
		return nil, err
	}
	baseSnap, err := s.loadSnapshot(caseID, base)
	if err != nil {
		return nil, err
	}
	targetSnap, err := s.loadSnapshot(caseID, target)
	if err != nil {
		return nil, err
	}
	return diffSnapshots(baseSnap, targetSnap), nil
}

// RestoreVersion 回滚到指定版本：以目标版本快照内容写入 version+1 新快照并更新用例行，
// 历史版本不删不改。expected_version 走乐观锁（不匹配 → 409 + 当前内容 vs 回滚目标的差异）。
// 落库前校验沿用 PATCH 语义：快照中模块已不存在 404；编号被其他用例占用 409。
func (s *CaseService) RestoreVersion(id *Identity, caseID int64, targetVersion, expectedVersion int) (*store.TestCase, error) {
	c, err := s.loadCaseForAuth(id, caseID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	row, err := s.loadVersionRow(caseID, targetVersion)
	if err != nil {
		return nil, err
	}
	snap, err := parseSnapshot(row.Snapshot)
	if err != nil {
		return nil, err
	}
	if expectedVersion != c.Version {
		return nil, &VersionConflictError{
			CurrentVersion: c.Version,
			Conflicts:      diffSnapshots(store.SnapshotOf(c), snap), // Old=当前值, New=回滚目标值
		}
	}
	if _, err := loadModuleInProject(s.db, int64(snap.ModuleID), c.ProjectID); err != nil {
		return nil, err
	}
	if snap.CaseNo != c.CaseNo {
		taken, err := caseNoTakenByOthers(s.db, c.ProjectID, snap.CaseNo, caseID)
		if err != nil {
			return nil, err
		}
		if taken {
			return nil, fmt.Errorf("%w: 编号 %s 已被项目内其他用例占用", ErrConflict, snap.CaseNo)
		}
	}

	now := time.Now()
	newVersion := c.Version + 1
	err = s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&store.TestCase{}).Where("id = ? AND version = ?", caseID, expectedVersion).Updates(map[string]any{
			"module_id": int64(snap.ModuleID), "case_no": snap.CaseNo, "title": snap.Title,
			"precondition": snap.Precondition, "priority": snap.Priority,
			"tags":         store.TagList(snap.Tags), "requirement": snap.Requirement,
			"steps":  store.StepList(snap.Steps),
			"version": newVersion, "updated_at": now,
		})
		if res.Error != nil {
			return fmt.Errorf("回滚用例: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return errVersionRace
		}
		return insertVersionSnapshot(tx, caseID, newVersion, snap, id.UserID)
	})
	if errors.Is(err, errVersionRace) {
		var fresh store.TestCase
		if err := s.db.First(&fresh, caseID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("查询用例: %w", err)
		}
		return nil, &VersionConflictError{
			CurrentVersion: fresh.Version,
			Conflicts:      diffSnapshots(store.SnapshotOf(&fresh), snap),
		}
	}
	if err != nil {
		return nil, err
	}
	return s.GetCase(id, caseID)
}

// insertVersionSnapshot 在事务内写入一条版本快照（version 号由调用方计算）。
func insertVersionSnapshot(tx *gorm.DB, caseID int64, version int, snap store.CaseSnapshot, userID int64) error {
	b, err := json.Marshal(snap)
	if err != nil {
		return fmt.Errorf("序列化版本快照: %w", err)
	}
	row := store.TestCaseVersion{CaseID: caseID, Version: version, Snapshot: string(b), CreatedBy: userID}
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("写入版本快照: %w", err)
	}
	return nil
}

// loadVersionRow 加载指定版本记录（不存在 → ErrNotFound）。
func (s *CaseService) loadVersionRow(caseID int64, version int) (*store.TestCaseVersion, error) {
	var row store.TestCaseVersion
	if err := s.db.Where("case_id = ? AND version = ?", caseID, version).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: 版本 %d 不存在", ErrNotFound, version)
		}
		return nil, fmt.Errorf("查询版本: %w", err)
	}
	return &row, nil
}

// loadSnapshot 加载指定版本快照（不存在 → ErrNotFound）。
func (s *CaseService) loadSnapshot(caseID int64, version int) (store.CaseSnapshot, error) {
	row, err := s.loadVersionRow(caseID, version)
	if err != nil {
		return store.CaseSnapshot{}, err
	}
	snap, err := parseSnapshot(row.Snapshot)
	if err != nil {
		return store.CaseSnapshot{}, err
	}
	return snap, nil
}

// parseSnapshot 反序列化版本快照 JSON（失败视为数据损坏 → 500）。
func parseSnapshot(text string) (store.CaseSnapshot, error) {
	var snap store.CaseSnapshot
	if err := json.Unmarshal([]byte(text), &snap); err != nil {
		return snap, fmt.Errorf("反序列化版本快照: %w", err)
	}
	return snap, nil
}

// caseNoTakenByOthers 编号是否被同项目其他用例占用（excludeID 排除自身）。
func caseNoTakenByOthers(db *gorm.DB, projectID int64, caseNo string, excludeID int64) (bool, error) {
	var count int64
	if err := db.Model(&store.TestCase{}).
		Where("project_id = ? AND case_no = ? AND id <> ?", projectID, caseNo, excludeID).
		Count(&count).Error; err != nil {
		return false, fmt.Errorf("查重编号: %w", err)
	}
	return count > 0, nil
}

// diffSnapshots 对比两个快照的差异字段（顺序固定，便于前端稳定渲染）。
// module_id 差异以 store.ID 字符串化给出（沿用 ID 字符串化契约）。
func diffSnapshots(a, b store.CaseSnapshot) []FieldDiff {
	var out []FieldDiff
	if a.ModuleID != b.ModuleID {
		out = append(out, FieldDiff{Field: "module_id", Old: a.ModuleID, New: b.ModuleID})
	}
	if a.CaseNo != b.CaseNo {
		out = append(out, FieldDiff{Field: "case_no", Old: a.CaseNo, New: b.CaseNo})
	}
	if a.Title != b.Title {
		out = append(out, FieldDiff{Field: "title", Old: a.Title, New: b.Title})
	}
	if a.Precondition != b.Precondition {
		out = append(out, FieldDiff{Field: "precondition", Old: a.Precondition, New: b.Precondition})
	}
	if a.Priority != b.Priority {
		out = append(out, FieldDiff{Field: "priority", Old: a.Priority, New: b.Priority})
	}
	if !slices.Equal(a.Tags, b.Tags) {
		out = append(out, FieldDiff{Field: "tags", Old: a.Tags, New: b.Tags})
	}
	if a.Requirement != b.Requirement {
		out = append(out, FieldDiff{Field: "requirement", Old: a.Requirement, New: b.Requirement})
	}
	if !slices.Equal(a.Steps, b.Steps) {
		out = append(out, FieldDiff{Field: "steps", Old: a.Steps, New: b.Steps})
	}
	return out
}

// patchConflicts 计算补丁与当前内容的冲突字段（仅补丁提交且与当前值不同的字段；
// steps 先按保存语义重编序号再比较，避免客户端序号差异造成假冲突）。
func patchConflicts(c store.TestCase, p CasePatch) []FieldDiff {
	var out []FieldDiff
	if p.ModuleID != nil && *p.ModuleID != c.ModuleID {
		out = append(out, FieldDiff{Field: "module_id", Old: store.ID(c.ModuleID), New: store.ID(*p.ModuleID)})
	}
	if p.CaseNo != nil && *p.CaseNo != c.CaseNo {
		out = append(out, FieldDiff{Field: "case_no", Old: c.CaseNo, New: *p.CaseNo})
	}
	if p.Title != nil && *p.Title != c.Title {
		out = append(out, FieldDiff{Field: "title", Old: c.Title, New: *p.Title})
	}
	if p.Precondition != nil && *p.Precondition != c.Precondition {
		out = append(out, FieldDiff{Field: "precondition", Old: c.Precondition, New: *p.Precondition})
	}
	if p.Priority != nil && *p.Priority != c.Priority {
		out = append(out, FieldDiff{Field: "priority", Old: c.Priority, New: *p.Priority})
	}
	if p.Tags != nil && !slices.Equal(*p.Tags, []string(c.Tags)) {
		out = append(out, FieldDiff{Field: "tags", Old: []string(c.Tags), New: *p.Tags})
	}
	if p.Requirement != nil && *p.Requirement != c.Requirement {
		out = append(out, FieldDiff{Field: "requirement", Old: c.Requirement, New: *p.Requirement})
	}
	if p.Steps != nil {
		submitted := normalizeSteps(*p.Steps)
		if !slices.Equal(submitted, []store.CaseStep(c.Steps)) {
			out = append(out, FieldDiff{Field: "steps", Old: []store.CaseStep(c.Steps), New: submitted})
		}
	}
	return out
}
