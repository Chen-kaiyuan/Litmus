// 模块树：parent_id + 物化路径 path（名称以 "." 连接，仅展示；组树/父子判定一律走 parent_id，
// 模块名允许含 "." 等特殊字符，故不做字符串前缀匹配）。
// 权限（身份权限制，见 authz.go）：读=所有登录用户；写/删=身份门 cases:write/cases:delete。
package service

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// pathSep 物化路径分隔符。
const pathSep = "."

// ModuleService 模块树服务。
type ModuleService struct {
	db *gorm.DB
}

// NewModuleService 构造模块树服务。
func NewModuleService(db *gorm.DB) *ModuleService { return &ModuleService{db: db} }

// authorizeModule 模块权限判定（模块树属用例库域，资源 ResCases；身份权限制见 authz.go）。
func (s *ModuleService) authorizeModule(id *Identity, projectID int64, action string) error {
	return authorizeProjectResource(s.db, id, projectID, ResCases, action)
}

// validateModuleName 模块名校验（非空、≤128 字符）。
func validateModuleName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: 模块名不能为空", ErrInvalidArgument)
	}
	if len([]rune(name)) > 128 {
		return fmt.Errorf("%w: 模块名不能超过 128 字符", ErrInvalidArgument)
	}
	return nil
}

// sameParentNameTaken 同父级下是否已有同名模块（excludeID 用于改名时排除自身）。
func sameParentNameTaken(db *gorm.DB, projectID int64, parentID *int64, name string, excludeID int64) (bool, error) {
	q := db.Model(&store.Module{}).Where("project_id = ? AND name = ?", projectID, name)
	if parentID != nil {
		q = q.Where("parent_id = ?", *parentID)
	} else {
		q = q.Where("parent_id IS NULL")
	}
	if excludeID != 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return false, fmt.Errorf("查重模块名: %w", err)
	}
	return count > 0, nil
}

// CreateModule 创建模块（parentID 为 nil 表示根模块）。同父下重名 409；父模块不存在或不属于本项目 404。
func (s *ModuleService) CreateModule(id *Identity, projectID int64, name string, parentID *int64) (*store.Module, error) {
	if err := s.authorizeModule(id, projectID, ScopeWrite); err != nil {
		return nil, err
	}
	if err := validateModuleName(name); err != nil {
		return nil, err
	}
	var module store.Module
	err := s.db.Transaction(func(tx *gorm.DB) error {
		path := name
		if parentID != nil {
			parent, err := loadModuleInProject(tx, *parentID, projectID)
			if err != nil {
				return err
			}
			path = parent.Path + pathSep + name
		}
		taken, err := sameParentNameTaken(tx, projectID, parentID, name, 0)
		if err != nil {
			return err
		}
		if taken {
			return fmt.Errorf("%w: 同级下已存在同名模块 %q", ErrConflict, name)
		}
		module = store.Module{
			ProjectID: projectID, ParentID: parentID, Name: name, Path: path, CreatedBy: id.UserID,
		}
		if err := tx.Create(&module).Error; err != nil {
			return fmt.Errorf("创建模块: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &module, nil
}

// ListModules 平铺列表（含 parent_id 与 path，前端组树；按创建顺序）。
func (s *ModuleService) ListModules(id *Identity, projectID int64) ([]store.Module, error) {
	if err := s.authorizeModule(id, projectID, ScopeRead); err != nil {
		return nil, err
	}
	var modules []store.Module
	if err := s.db.Where("project_id = ?", projectID).Order("id").Find(&modules).Error; err != nil {
		return nil, fmt.Errorf("查询模块列表: %w", err)
	}
	return modules, nil
}

// UpdateModule 改名与/或移动（任一变更都会重算自身与整棵子树的 path）。
// parent 三态由 parentSet 编码显式提供与否：parentSet=false 不动父级；
// parentSet=true 且 parent=nil 移回根级（parent 置 NULL）；否则移到 *parent 下。
// 移动到自身或其后代下 400（防环）；新父模块不存在或不属于同项目 404；目标父级下重名 409。
func (s *ModuleService) UpdateModule(id *Identity, moduleID int64, name *string, parent *int64, parentSet bool) (*store.Module, error) {
	var module store.Module
	if err := s.db.First(&module, moduleID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询模块: %w", err)
	}
	if err := s.authorizeModule(id, module.ProjectID, ScopeWrite); err != nil {
		return nil, err
	}
	if name == nil && !parentSet {
		return nil, fmt.Errorf("%w: 至少提供 name / parent_id 之一", ErrInvalidArgument)
	}
	newName := module.Name
	if name != nil {
		if err := validateModuleName(*name); err != nil {
			return nil, err
		}
		newName = *name
	}
	newParent := module.ParentID
	if parentSet {
		if parent == nil {
			newParent = nil // 显式 null：移回根级
		} else {
			if *parent == moduleID {
				return nil, fmt.Errorf("%w: 不能把模块移动到自身下面", ErrInvalidArgument)
			}
			parentModule, err := loadModuleInProject(s.db, *parent, module.ProjectID)
			if err != nil {
				return nil, err
			}
			inAncestry, err := s.moduleInAncestry(parentModule.ID, moduleID)
			if err != nil {
				return nil, err
			}
			if inAncestry {
				return nil, fmt.Errorf("%w: 不能把模块移动到其后代下面", ErrInvalidArgument)
			}
			p := parentModule.ID
			newParent = &p
		}
	}
	// 目标父级下重名（排除自身）——移动与改名统一按"新父级 + 新名"判重
	taken, err := sameParentNameTaken(s.db, module.ProjectID, newParent, newName, moduleID)
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, fmt.Errorf("%w: 目标同级下已存在同名模块 %q", ErrConflict, newName)
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		path := newName
		if newParent != nil {
			var parent store.Module
			if err := tx.First(&parent, *newParent).Error; err != nil {
				return fmt.Errorf("查询新父模块: %w", err)
			}
			path = parent.Path + pathSep + newName
		}
		updates := map[string]any{"name": newName, "path": path, "updated_at": time.Now()}
		if parentSet {
			if newParent != nil {
				updates["parent_id"] = *newParent
			} else {
				updates["parent_id"] = nil // 移回根级：parent 置 NULL
			}
		}
		if err := tx.Model(&store.Module{}).Where("id = ?", moduleID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新模块: %w", err)
		}
		module.Name, module.Path, module.ParentID = newName, path, newParent
		return recomputeSubtreePaths(tx, moduleID)
	})
	if err != nil {
		return nil, err
	}
	return &module, nil
}

// DeleteModule 删除模块。非空模块——有子模块或直挂用例——409 拒绝（防止误删）。
func (s *ModuleService) DeleteModule(id *Identity, moduleID int64) error {
	var module store.Module
	if err := s.db.First(&module, moduleID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("查询模块: %w", err)
	}
	if err := s.authorizeModule(id, module.ProjectID, ScopeDelete); err != nil {
		return err
	}
	var count int64
	if err := s.db.Model(&store.Module{}).Where("parent_id = ?", moduleID).Count(&count).Error; err != nil {
		return fmt.Errorf("查询子模块数: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: 模块下有 %d 个子模块，不能删除", ErrConflict, count)
	}
	if err := s.db.Model(&store.TestCase{}).Where("module_id = ?", moduleID).Count(&count).Error; err != nil {
		return fmt.Errorf("查询模块下用例数: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: 模块下直挂 %d 个用例，不能删除", ErrConflict, count)
	}
	res := s.db.Delete(&store.Module{}, moduleID)
	if res.Error != nil {
		return fmt.Errorf("删除模块: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// moduleInAncestry 判断 moduleID 是否在 from 的祖先链上（含 from 自身），用于移动防环。
func (s *ModuleService) moduleInAncestry(from, moduleID int64) (bool, error) {
	cur := from
	for {
		if cur == moduleID {
			return true, nil
		}
		var m store.Module
		err := s.db.Select("id", "parent_id").First(&m, cur).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("查询祖先链: %w", err)
		}
		if m.ParentID == nil {
			return false, nil
		}
		cur = *m.ParentID
	}
}

// recomputeSubtreePaths 重算 moduleID 整棵子树的 path（不含自身——自身 path 已由调用方写入）。
// 按 parent_id 逐层 BFS 下探，path = 父 path + "." + 本节点名。
func recomputeSubtreePaths(tx *gorm.DB, moduleID int64) error {
	var self store.Module
	if err := tx.First(&self, moduleID).Error; err != nil {
		return fmt.Errorf("查询模块: %w", err)
	}
	type node struct {
		id   int64
		path string
	}
	queue := []node{}
	var children []store.Module
	if err := tx.Where("parent_id = ?", moduleID).Find(&children).Error; err != nil {
		return fmt.Errorf("查询子模块: %w", err)
	}
	for _, ch := range children {
		path := self.Path + pathSep + ch.Name
		if err := updateModulePath(tx, ch.ID, path); err != nil {
			return err
		}
		queue = append(queue, node{ch.ID, path})
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		var kids []store.Module
		if err := tx.Where("parent_id = ?", cur.id).Find(&kids).Error; err != nil {
			return fmt.Errorf("查询子模块: %w", err)
		}
		for _, ch := range kids {
			path := cur.path + pathSep + ch.Name
			if err := updateModulePath(tx, ch.ID, path); err != nil {
				return err
			}
			queue = append(queue, node{ch.ID, path})
		}
	}
	return nil
}

// updateModulePath 写回单个模块的重算路径（顺带更新 updated_at——行内容已变更）。
func updateModulePath(tx *gorm.DB, moduleID int64, path string) error {
	if err := tx.Model(&store.Module{}).Where("id = ?", moduleID).
		Updates(map[string]any{"path": path, "updated_at": time.Now()}).Error; err != nil {
		return fmt.Errorf("重算模块路径: %w", err)
	}
	return nil
}
