// 业务数据域鉴权（身份权限制）：权限只看身份（users.job_role 对应字典项的 permissions），
// 不再依赖项目成员角色（MR-12 起项目成员制退役，project_members 表已删）。
// 三层判定（authorizeProjectResource 统一 enforcement，handler 不散落 if）：
//  1. PAT scope：缺 <resource>:<action> → ErrForbidden（session 身份不受 PAT scope 约束）
//  2. 项目存在性：项目不存在 → ErrNotFound（不泄露存在性）
//  3. 身份门（identityAllows）：按 <resource>:<action> 收窄，未命中 → ErrIdentityForbidden
//     （全局管理员直过；users.job_role 为 NULL 或字典项未配置 permissions = 不限制）
//
// 默认语义：所有登录用户可见全部项目业务数据（read 全员）；写/删由身份权限控制
//（默认身份未配置=全开，仅「访客」种子预置九资源只读）；项目管理（建/改/删项目、设置）
// 为全局管理员专属（见 ProjectService.authorizeProject）。
package service

import (
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// authorizeProjectResource 业务数据资源统一权限判定（见文件头说明）。
// resource 取 ResCases 等 scope 资源；action 取 ScopeRead/ScopeWrite/ScopeDelete。
func authorizeProjectResource(db *gorm.DB, id *Identity, projectID int64, resource, action string) error {
	if id == nil {
		return ErrForbidden // handler 已做登录校验，此为防御
	}
	if !CheckScopeIdentity(id, resource, action) {
		return ErrForbidden
	}
	if err := projectExists(db, projectID); err != nil {
		return err
	}
	// 身份门（身份绑权限）：按 resource:action 收窄，未命中 → ErrIdentityForbidden
	//（管理员/未配置身份在 identityAllows 内直过）。
	if !identityAllows(id, resource, action) {
		return ErrIdentityForbidden
	}
	return nil
}

// projectExists 项目存在性（不存在 → ErrNotFound，不泄露存在性）。
func projectExists(db *gorm.DB, projectID int64) error {
	var project store.Project
	err := db.Select("id").First(&project, projectID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("查询项目: %w", err)
	}
	return nil
}

// loadModuleInProject 加载属于指定项目的模块（不存在或不属于该项目 → ErrNotFound，
// 供"父模块/挂载模块必须与所属项目一致"类校验复用）。
func loadModuleInProject(db *gorm.DB, moduleID, projectID int64) (*store.Module, error) {
	var m store.Module
	err := db.Where("id = ? AND project_id = ?", moduleID, projectID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询模块: %w", err)
	}
	return &m, nil
}
