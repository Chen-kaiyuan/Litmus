package service

import (
	"errors"
	"strings"
)

// scope 常量：资源 × read/write/delete（delete 单独一档，收紧授权时不与 write 混同）。
// 约定：scope 为空 = 默认全开；"*" = 显式全开。
// scope 与角色/项目级权限矩阵的双重 enforcement 自 MR-3 起在 service 层统一实现
// （见 CheckScopeIdentity 与各 service 的 authorize* 函数），handler 不散落权限判断。
const (
	ScopeRead   = "read"
	ScopeWrite  = "write"
	ScopeDelete = "delete"

	ScopeAll = "*"

	// 资源清单（随 MR 逐步接入权限矩阵）
	ResProjects   = "projects"
	ResCases      = "cases"
	ResDefects    = "defects"
	ResPlans      = "plans"
	ResExecutions = "executions"
	ResEnvs       = "envs"
	ResKnowledge  = "knowledge"
	// ResGenerations AI 生成会话（M2-3 接入权限矩阵：写=manager+tester，读=任意成员）
	ResGenerations = "generations"
	// ResCodes AI 代码分析（M7：读=任意成员；写=manager+tester+developer；删除=仅 manager）
	ResCodes = "codes"
)

// scopeResources 预置资源集合，用于创建 PAT 时的 scope 合法性校验（防手滑写错资源名）。
var scopeResources = map[string]struct{}{
	ResProjects: {}, ResCases: {}, ResDefects: {}, ResPlans: {},
	ResExecutions: {}, ResEnvs: {}, ResKnowledge: {}, ResGenerations: {},
	ResCodes: {},
}

// ValidScope 判断单个 scope 是否合法："*" 或 "<资源>:<read|write|delete>"。
func ValidScope(s string) bool {
	if s == ScopeAll {
		return true
	}
	res, action, ok := strings.Cut(s, ":")
	if !ok {
		return false
	}
	if action != ScopeRead && action != ScopeWrite && action != ScopeDelete {
		return false
	}
	_, known := scopeResources[res]
	return known
}

// CheckScope 判断 scope 集合是否允许对资源执行动作。
// 空集合（未收紧）默认全开；显式列出的集合只有精确命中或 "*" 才放行。
func CheckScope(scopes []string, resource, action string) bool {
	if len(scopes) == 0 {
		return true
	}
	for _, s := range scopes {
		if s == ScopeAll || s == resource+":"+action {
			return true
		}
	}
	return false
}

// ErrForbidden 权限不足（角色不够或 PAT scope 不含所需授权，HTTP 403 由 handler 映射）。
var ErrForbidden = errors.New("权限不足")

// ErrIdentityForbidden 身份权限不足（项目角色已放行但身份权限配置未命中，HTTP 403 由 handler
// 映射；与 ErrForbidden 分开，前端文案可区分「角色不够」与「身份收窄」）。
var ErrIdentityForbidden = errors.New("身份权限不足")

// identityAllows 身份门判定（身份绑权限，交集收窄）：生效权限 = 项目角色允许 ∧ 身份允许。
//   - 全局管理员不受身份限制（全放行）
//   - 身份未配置权限（nil/空）或用户无身份 → 不限制
//   - 配置后仅命中 resource:action 或 "*" 才放行（复用 CheckScope 语义）
func identityAllows(id *Identity, resource, action string) bool {
	if id == nil || id.IsAdmin {
		return true
	}
	return CheckScope(id.JobRolePermissions, resource, action)
}

// CheckScopeIdentity 对请求身份做 PAT scope 校验（scope 与角色双重校验的第一道）：
// session 来源不受 PAT scope 约束（权限走角色矩阵）；PAT 的 scope 为空默认全开（沿用 MR-2 语义）。
func CheckScopeIdentity(id *Identity, resource, action string) bool {
	if id == nil || id.Source != SourceAPI {
		return true
	}
	return CheckScope(id.Scopes, resource, action)
}

// RequireAdmin 全局管理员检查（用户管理等全局功能的统一入口，HTTP 403 由 handler 映射）。
// 全局管理域不对 PAT 开放，避免受限 token 绕过 scope 语义访问凭据与账号管理。
func RequireAdmin(id *Identity) error {
	if id == nil || !id.IsAdmin || id.Source == SourceAPI {
		return ErrForbidden
	}
	return nil
}

// RequireLogin 登录检查（handler 已做 RequireIdentity，此为 service 层防御）。
func RequireLogin(id *Identity) error {
	if id == nil {
		return ErrForbidden
	}
	return nil
}
