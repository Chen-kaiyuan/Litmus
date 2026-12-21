// 环境管理域（M3-3）：环境 = 跨项目共享的变量容器，经 env_projects 关联多个项目，
// env_vars 存变量（敏感值 AES-256-GCM 加密落 value_cipher，密钥零入库）。
// 设计语义见 docs/m3-plan.md §2 与 §3。权限（身份权限制，见 authz.go；envs 为全局资源，
// 判定为等价三段式 PAT scope → 存在性 → 身份门，不走单项目骨架）：
//   - 读（列表/详情/变量列表）：所有登录用户（身份门 envs:read 收窄）
//   - 创建/写/删（env 改删/关联/变量）：身份门 envs:write / envs:delete（创建 = envs:write）
//   - 敏感变量写：同 env 写（envs:write），不另设矩阵
//
// 脱敏铁律：任何读接口不返回敏感明文——敏感变量 value 恒返回 ****；非敏感变量明文返回；
// 不提供明文回读接口（修改变量 = 删旧建新）。
package service

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 环境状态取值（与 OpenAPI EnvStatus 枚举一致）。
const (
	EnvStatusEnabled  = "enabled"
	EnvStatusDisabled = "disabled"
)

// MaskedEnvValue 敏感变量读接口的恒定脱敏占位（不随值长度变化，避免泄露长度信息）。
const MaskedEnvValue = "****"

// 环境域字段长度上限（字符）。
const (
	MaxEnvNameLen        = 256
	MaxEnvDescriptionLen = 2048
	MaxEnvVarKeyLen      = 128
	MaxEnvVarValueLen    = 2048
	MaxEnvVarRemarkLen   = 2048
)

// validEnvStatuses 环境状态枚举（与 OpenAPI EnvStatus 一致）。

// envDebugHook 临时调试钩子（测试用，勿提交）
var EnvDebugHook = func(format string, args ...any) {}

var validEnvStatuses = map[string]struct{}{
	EnvStatusEnabled: {}, EnvStatusDisabled: {},
}

// EnvService 环境管理服务。
type EnvService struct {
	db *gorm.DB
	// security 提供 AES-256-GCM 密钥（config security.encryption_key，环境变量
	// LITMUS_ENCRYPTION_KEY 覆盖）。未配置不阻塞启动：仅在写入敏感变量时按 400 明确报错。
	security config.SecurityConfig
}

// NewEnvService 构造环境管理服务。
func NewEnvService(db *gorm.DB, security config.SecurityConfig) *EnvService {
	return &EnvService{db: db, security: security}
}

// EnvInput 创建环境入参。
type EnvInput struct {
	Name        string
	Description string
}

// EnvPatch 更新环境入参（nil 字段不修改；name/description/status 至少提供其一）。
type EnvPatch struct {
	Name        *string
	Description *string
	Status      *string
}

// EnvVarInput 创建变量入参。Value 为明文（敏感值由本服务加密后落 value_cipher）。
type EnvVarInput struct {
	Key         string
	Value       string
	IsSensitive bool
	Remark      string
}

// EnvVarView 变量读视图：Value 已按脱敏铁律组装（敏感=****，非敏感=明文），
// ValueCipher 不出 service 层。
type EnvVarView struct {
	Var    store.EnvVar
	Value  string
}

// EnvProjectView 环境关联项目视图（含项目名，供前端展示）。
type EnvProjectView struct {
	Link        store.EnvProject
	ProjectName string
}

// EnvDetail 环境详情（变量按创建顺序脱敏返回 + 关联项目按关联顺序）。
type EnvDetail struct {
	Env      store.Env
	Vars     []EnvVarView
	Projects []EnvProjectView
}

// EnvSummary 列表元素：环境基本信息 + 关联项目数/变量数统计。
type EnvSummary struct {
	Env          store.Env
	ProjectCount int64
	VarCount     int64
}

// CreateEnv 创建环境（初始状态 enabled；name 全局唯一，撞名 409；权限 = envs:write 身份门）。
func (s *EnvService) CreateEnv(id *Identity, in EnvInput) (*EnvDetail, error) {
	if err := s.authorizeEnvCreate(id); err != nil {
		return nil, err
	}
	if in.Name == "" || len([]rune(in.Name)) > MaxEnvNameLen {
		return nil, fmt.Errorf("%w: 环境名非法（非空且不超过 %d 字符）", ErrInvalidArgument, MaxEnvNameLen)
	}
	if len([]rune(in.Description)) > MaxEnvDescriptionLen {
		return nil, fmt.Errorf("%w: 环境描述不能超过 %d 字符", ErrInvalidArgument, MaxEnvDescriptionLen)
	}
	var count int64
	if err := s.db.Model(&store.Env{}).Where("name = ?", in.Name).Count(&count).Error; err != nil {
		return nil, fmt.Errorf("查询环境名: %w", err)
	}
	if count > 0 {
		return nil, fmt.Errorf("%w: 环境名 %q 已被使用", ErrConflict, in.Name)
	}
	env := store.Env{
		Name: in.Name, Description: in.Description,
		Status: EnvStatusEnabled, CreatedBy: id.UserID,
	}
	if err := s.db.Create(&env).Error; err != nil {
		if isDuplicateError(err) {
			return nil, fmt.Errorf("%w: 环境名 %q 已被使用", ErrConflict, in.Name)
		}
		return nil, fmt.Errorf("创建环境: %w", err)
	}
	return s.envDetail(&env)
}

// ListEnvs 环境列表（按创建倒序）：所有登录用户可见全部环境（身份门 envs:read 收窄）。
func (s *EnvService) ListEnvs(id *Identity) ([]EnvSummary, error) {
	if id == nil {
		return nil, ErrForbidden
	}
	if !CheckScopeIdentity(id, ResEnvs, ScopeRead) {
		return nil, ErrForbidden
	}
	// 身份门（交集收窄）：列表读与创建/读写门对齐，按 envs:read 收窄（管理员在 identityAllows 内直过）
	if !identityAllows(id, ResEnvs, ScopeRead) {
		return nil, ErrIdentityForbidden
	}
	q := s.db.Model(&store.Env{})
	var envs []store.Env
	if err := q.Order("id DESC").Find(&envs).Error; err != nil {
		return nil, fmt.Errorf("查询环境列表: %w", err)
	}
	out := make([]EnvSummary, 0, len(envs))
	if len(envs) == 0 {
		return out, nil
	}
	ids := make([]int64, 0, len(envs))
	for _, e := range envs {
		ids = append(ids, e.ID)
	}
	projectCounts := map[int64]int64{}
	var pcRows []envCountRow
	if err := s.db.Model(&store.EnvProject{}).
		Select("env_id, COUNT(*) AS n").Where("env_id IN ?", ids).Group("env_id").Scan(&pcRows).Error; err != nil {
		return nil, fmt.Errorf("统计环境关联项目数: %w", err)
	}
	for _, r := range pcRows {
		projectCounts[r.EnvID] = r.N
	}
	varCounts := map[int64]int64{}
	var vcRows []envCountRow
	if err := s.db.Model(&store.EnvVar{}).
		Select("env_id, COUNT(*) AS n").Where("env_id IN ?", ids).Group("env_id").Scan(&vcRows).Error; err != nil {
		return nil, fmt.Errorf("统计环境变量数: %w", err)
	}
	for _, r := range vcRows {
		varCounts[r.EnvID] = r.N
	}
	for i := range envs {
		out = append(out, EnvSummary{
			Env: envs[i], ProjectCount: projectCounts[envs[i].ID], VarCount: varCounts[envs[i].ID],
		})
	}
	return out, nil
}

// envCountRow 分组计数行（关联项目数/变量数统计共用）。
type envCountRow struct {
	EnvID int64
	N     int64
}

// GetEnv 环境详情（变量脱敏 + 关联项目列表）。
func (s *EnvService) GetEnv(id *Identity, envID int64) (*EnvDetail, error) {
	env, err := s.loadEnvForAuth(id, envID, ScopeRead)
	if err != nil {
		return nil, err
	}
	return s.envDetail(env)
}

// envDetail 组装环境详情（变量脱敏 + 关联项目）。写操作（创建/更新）完成后的响应组装走
// 本内部方法而非 GetEnv：权限已在写入口判定过，避免 envs:write 单 scope PAT 在读回环节
// 被 read scope 拒绝（响应组装不是一次独立的读授权）。
func (s *EnvService) envDetail(env *store.Env) (*EnvDetail, error) {
	vars, err := s.listVars(env.ID)
	if err != nil {
		return nil, err
	}
	projects, err := s.listProjects(env.ID)
	if err != nil {
		return nil, err
	}
	return &EnvDetail{Env: *env, Vars: vars, Projects: projects}, nil
}

// UpdateEnv 修改环境名/描述/状态（status 仅标识，本期不做强约束；至少提供其一）。
func (s *EnvService) UpdateEnv(id *Identity, envID int64, p EnvPatch) (*EnvDetail, error) {
	if _, err := s.loadEnvForAuth(id, envID, ScopeWrite); err != nil {
		return nil, err
	}
	if p.Name == nil && p.Description == nil && p.Status == nil {
		return nil, fmt.Errorf("%w: 未提供任何要修改的字段", ErrInvalidArgument)
	}
	if p.Name != nil {
		if *p.Name == "" || len([]rune(*p.Name)) > MaxEnvNameLen {
			return nil, fmt.Errorf("%w: 环境名非法（非空且不超过 %d 字符）", ErrInvalidArgument, MaxEnvNameLen)
		}
		var count int64
		if err := s.db.Model(&store.Env{}).Where("name = ? AND id <> ?", *p.Name, envID).Count(&count).Error; err != nil {
			return nil, fmt.Errorf("查询环境名: %w", err)
		}
		if count > 0 {
			return nil, fmt.Errorf("%w: 环境名 %q 已被使用", ErrConflict, *p.Name)
		}
	}
	if p.Description != nil && len([]rune(*p.Description)) > MaxEnvDescriptionLen {
		return nil, fmt.Errorf("%w: 环境描述不能超过 %d 字符", ErrInvalidArgument, MaxEnvDescriptionLen)
	}
	if p.Status != nil {
		if _, ok := validEnvStatuses[*p.Status]; !ok {
			return nil, fmt.Errorf("%w: 环境状态 %q 非法（enabled/disabled）", ErrInvalidArgument, *p.Status)
		}
	}
	updates := map[string]any{"updated_at": time.Now()}
	if p.Name != nil {
		updates["name"] = *p.Name
	}
	if p.Description != nil {
		updates["description"] = *p.Description
	}
	if p.Status != nil {
		updates["status"] = *p.Status
	}
	if err := s.db.Model(&store.Env{}).Where("id = ?", envID).Updates(updates).Error; err != nil {
		if isDuplicateError(err) && p.Name != nil {
			return nil, fmt.Errorf("%w: 环境名 %q 已被使用", ErrConflict, *p.Name)
		}
		return nil, fmt.Errorf("更新环境: %w", err)
	}
	var updated store.Env
	if err := s.db.First(&updated, envID).Error; err != nil {
		return nil, fmt.Errorf("重读环境: %w", err)
	}
	return s.envDetail(&updated)
}

// DeleteEnv 删除环境（同一事务级联删除变量与项目关联；库级 ON DELETE CASCADE 兜底）。
func (s *EnvService) DeleteEnv(id *Identity, envID int64) error {
	if _, err := s.loadEnvForAuth(id, envID, ScopeDelete); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var refs int64
		if err := tx.Model(&store.AgentSession{}).Where("env_id = ?", envID).Count(&refs).Error; err != nil {
			return fmt.Errorf("统计 Agent 会话环境引用: %w", err)
		}
		if refs > 0 {
			return fmt.Errorf("%w: 环境仍被 %d 个 Agent 会话引用，不能删除", ErrConflict, refs)
		}
		if err := tx.Where("env_id = ?", envID).Delete(&store.EnvVar{}).Error; err != nil {
			return fmt.Errorf("级联删除环境变量: %w", err)
		}
		if err := tx.Where("env_id = ?", envID).Delete(&store.EnvProject{}).Error; err != nil {
			return fmt.Errorf("级联删除项目关联: %w", err)
		}
		res := tx.Delete(&store.Env{}, envID)
		if res.Error != nil {
			return fmt.Errorf("删除环境: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// CreateEnvVar 创建环境变量：敏感值以 config 密钥 AES-256-GCM 加密落 value_cipher
//（未配置密钥 → 明确 400，提示配置 LITMUS_ENCRYPTION_KEY）；非敏感值明文存储。
// env 内 key 重复 → 409。返回视图已脱敏（敏感=****）。
func (s *EnvService) CreateEnvVar(id *Identity, envID int64, in EnvVarInput) (*EnvVarView, error) {
	if _, err := s.loadEnvForAuth(id, envID, ScopeWrite); err != nil {
		return nil, err
	}
	if in.Key == "" || len([]rune(in.Key)) > MaxEnvVarKeyLen {
		return nil, fmt.Errorf("%w: 变量 key 非法（非空且不超过 %d 字符）", ErrInvalidArgument, MaxEnvVarKeyLen)
	}
	if len([]rune(in.Value)) > MaxEnvVarValueLen {
		return nil, fmt.Errorf("%w: 变量 value 不能超过 %d 字符", ErrInvalidArgument, MaxEnvVarValueLen)
	}
	if len([]rune(in.Remark)) > MaxEnvVarRemarkLen {
		return nil, fmt.Errorf("%w: 变量备注不能超过 %d 字符", ErrInvalidArgument, MaxEnvVarRemarkLen)
	}
	valueCipher := in.Value
	if in.IsSensitive {
		key, err := s.security.EncryptionKeyBytes()
		if err != nil {
			return nil, fmt.Errorf("%w: 敏感值需要加密密钥——%v", ErrInvalidArgument, err)
		}
		cipher, err := store.Encrypt(key, []byte(in.Value))
		if err != nil {
			return nil, fmt.Errorf("加密敏感值: %w", err)
		}
		valueCipher = cipher
	}
	v := store.EnvVar{
		EnvID: envID, Key: in.Key, ValueCipher: valueCipher,
		IsSensitive: in.IsSensitive, Remark: in.Remark,
	}
	if err := s.db.Create(&v).Error; err != nil {
		if isDuplicateError(err) {
			return nil, fmt.Errorf("%w: 变量 key %q 已存在（修改变量请删除后重建）", ErrConflict, in.Key)
		}
		return nil, fmt.Errorf("创建环境变量: %w", err)
	}
	return &EnvVarView{Var: v, Value: maskedValue(v)}, nil
}

// ListEnvVars 环境变量列表（按创建顺序；value 已脱敏——敏感=****，非敏感=明文）。
func (s *EnvService) ListEnvVars(id *Identity, envID int64) ([]EnvVarView, error) {
	if _, err := s.loadEnvForAuth(id, envID, ScopeRead); err != nil {
		return nil, err
	}
	return s.listVars(envID)
}

// DeleteEnvVar 删除环境变量（修改变量 = 删旧建新，无 PATCH 端点）。
func (s *EnvService) DeleteEnvVar(id *Identity, envID, varID int64) error {
	if _, err := s.loadEnvForAuth(id, envID, ScopeWrite); err != nil {
		return err
	}
	res := s.db.Where("id = ? AND env_id = ?", varID, envID).Delete(&store.EnvVar{})
	if res.Error != nil {
		return fmt.Errorf("删除环境变量: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// LinkEnvProject 环境关联项目（env 写权限：管理员/创建者/任一关联项目经理）。
// 项目不存在 → 404；已关联 → 409。
func (s *EnvService) LinkEnvProject(id *Identity, envID, projectID int64) (*EnvProjectView, error) {
	if _, err := s.loadEnvForAuth(id, envID, ScopeWrite); err != nil {
		return nil, err
	}
	var project store.Project
	if err := s.db.First(&project, projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询项目: %w", err)
	}
	var count int64
	if err := s.db.Model(&store.EnvProject{}).
		Where("env_id = ? AND project_id = ?", envID, projectID).Count(&count).Error; err != nil {
		return nil, fmt.Errorf("查询项目关联: %w", err)
	}
	if count > 0 {
		return nil, fmt.Errorf("%w: 项目 %s 已关联到本环境", ErrConflict, project.Name)
	}
	link := store.EnvProject{EnvID: envID, ProjectID: projectID}
	if err := s.db.Create(&link).Error; err != nil {
		if isDuplicateError(err) {
			return nil, fmt.Errorf("%w: 项目 %s 已关联到本环境", ErrConflict, project.Name)
		}
		return nil, fmt.Errorf("创建项目关联: %w", err)
	}
	return &EnvProjectView{Link: link, ProjectName: project.Name}, nil
}

// UnlinkEnvProject 解除环境与项目的关联（关联不存在 → 404）。
func (s *EnvService) UnlinkEnvProject(id *Identity, envID, projectID int64) error {
	if _, err := s.loadEnvForAuth(id, envID, ScopeWrite); err != nil {
		return err
	}
	res := s.db.Where("env_id = ? AND project_id = ?", envID, projectID).Delete(&store.EnvProject{})
	if res.Error != nil {
		return fmt.Errorf("解除项目关联: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// authorizeEnvCreate 创建环境权限（envs:write 身份门；PAT scope 先行）。
func (s *EnvService) authorizeEnvCreate(id *Identity) error {
	if id == nil {
		return ErrForbidden // handler 已做登录校验，此为防御
	}
	if !CheckScopeIdentity(id, ResEnvs, ScopeWrite) {
		return ErrForbidden
	}
	// 身份门（交集收窄）：按 envs:write 收窄（管理员在 identityAllows 内直过）
	if !identityAllows(id, ResEnvs, ScopeWrite) {
		return ErrIdentityForbidden
	}
	return nil
}

// loadEnvForAuth 加载环境并做权限判定（不存在 → 404；权限语义见 authz.go 与文件头）：
// PAT scope → 环境存在性 → 身份门（按调用的 action 收窄，管理员直过）。
func (s *EnvService) loadEnvForAuth(id *Identity, envID int64, action string) (*store.Env, error) {
	if id == nil {
		return nil, ErrForbidden
	}
	if !CheckScopeIdentity(id, ResEnvs, action) {
		return nil, ErrForbidden
	}
	var env store.Env
	err := s.db.First(&env, envID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询环境: %w", err)
	}
	// 身份门（交集收窄）：按 envs:<action> 收窄（管理员直过）
	if !identityAllows(id, ResEnvs, action) {
		return nil, ErrIdentityForbidden
	}
	return &env, nil
}

// listVars 查询环境的变量并组装脱敏视图（权限已由调用方判定）。
func (s *EnvService) listVars(envID int64) ([]EnvVarView, error) {
	var vars []store.EnvVar
	if err := s.db.Where("env_id = ?", envID).Order("id").Find(&vars).Error; err != nil {
		return nil, fmt.Errorf("查询环境变量: %w", err)
	}
	out := make([]EnvVarView, 0, len(vars))
	for i := range vars {
		out = append(out, EnvVarView{Var: vars[i], Value: maskedValue(vars[i])})
	}
	return out, nil
}

// listProjects 查询环境的关联项目（含项目名，按关联顺序；权限已由调用方判定）。
func (s *EnvService) listProjects(envID int64) ([]EnvProjectView, error) {
	var rows []struct {
		store.EnvProject
		Name string `gorm:"column:name"`
	}
	err := s.db.Table("env_projects").
		Select("env_projects.id AS id, env_projects.env_id AS env_id, "+
			"env_projects.project_id AS project_id, env_projects.created_at AS created_at, "+
			"projects.name AS name").
		Joins("JOIN projects ON projects.id = env_projects.project_id").
		Where("env_projects.env_id = ?", envID).
		Order("env_projects.id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("查询环境关联项目: %w", err)
	}
	out := make([]EnvProjectView, 0, len(rows))
	for _, r := range rows {
		out = append(out, EnvProjectView{Link: r.EnvProject, ProjectName: r.Name})
	}
	return out, nil
}

// maskedValue 组装变量的读出值：敏感恒 ****（脱敏铁律），非敏感明文。
func maskedValue(v store.EnvVar) string {
	if v.IsSensitive {
		return MaskedEnvValue
	}
	return v.ValueCipher
}
