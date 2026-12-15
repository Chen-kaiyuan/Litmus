// 身份字典（严格模式）：users.job_role 的合法取值集管理与启动种子。
// 维护仅全局管理员（/api/v1/job-roles 四端点）；用户创建/更新时 job_role 必须命中字典
// （校验见 users.go 的 CreateUser/UpdateUser，与写入同事务防 TOCTOU）。
// 字典改名同步 UPDATE users.job_role（引用一致性由本服务保证，故 users.job_role 不建外键）；
// 仍被用户引用的字典项禁删（409 带使用人数）。
// 身份绑权限（migrations/000015）：字典项可配 permissions（交集收窄，见 scopes.go 的
// identityAllows），PATCH /job-roles 传数组替换、传 null 清空回未配置。
package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// GuestJobRoleName Lark OAuth 自动建号用户的默认身份（种子自带全资源只读权限）。
const GuestJobRoleName = "访客"

// defaultJobRoles 启动种子默认七项（迁移 000013 注释中的常用六项 + Lark 建号默认「访客」）。
var defaultJobRoles = []string{"产品", "研发", "测试", "设计", "运维", "其他", GuestJobRoleName}

// guestJobRolePermissions 访客身份默认权限：九资源只读（只能看不能改，管理员可随时经
// PATCH /job-roles 调整）。
var guestJobRolePermissions = []string{
	ResProjects + ":read", ResCases + ":read", ResDefects + ":read", ResPlans + ":read",
	ResExecutions + ":read", ResEnvs + ":read", ResKnowledge + ":read",
	ResGenerations + ":read", ResCodes + ":read",
}

// defaultJobRolePermissions 种子/补种身份时预置的权限表。
var defaultJobRolePermissions = map[string][]string{
	GuestJobRoleName: guestJobRolePermissions,
}

// seedJobRole 构造身份行（命中预置权限表则随行写入）。
func seedJobRole(name string) store.JobRole {
	role := store.JobRole{Name: name}
	if perms, ok := defaultJobRolePermissions[name]; ok {
		role.Permissions = store.PermList(perms)
	}
	return role
}

// JobRoleView 列表视图：字典行 + 引用用户数（LEFT JOIN 聚合）。
type JobRoleView struct {
	Role      store.JobRole
	UserCount int64
}

// EnsureJobRoles 服务启动时调用（EnsureAdmin 之后）：幂等种子——候选集 = 默认七项
// + users.job_role 的存量非空值去重合并，逐项查 name 不存在才插入（ID 用 NewID()）。
func EnsureJobRoles(db *gorm.DB) error {
	existing := make([]string, 0)
	if err := db.Model(&store.JobRole{}).Pluck("name", &existing).Error; err != nil {
		return fmt.Errorf("查询身份字典: %w", err)
	}
	known := make(map[string]struct{}, len(existing))
	for _, n := range existing {
		known[n] = struct{}{}
	}
	// 存量 users.job_role 并入候选（严格模式上线前已落库的自由文本全部收编）
	var used []string
	if err := db.Model(&store.User{}).Where("job_role IS NOT NULL").
		Distinct().Pluck("job_role", &used).Error; err != nil {
		return fmt.Errorf("查询用户身份存量值: %w", err)
	}
	for _, n := range append(append([]string{}, defaultJobRoles...), used...) {
		if _, ok := known[n]; ok {
			continue
		}
		known[n] = struct{}{}
		role := seedJobRole(n)
		if err := db.Create(&role).Error; err != nil {
			return fmt.Errorf("种子身份「%s」: %w", n, err)
		}
	}
	return nil
}

// EnsureJobRole 事务内幂等确保字典含指定身份（缺则按预置权限补种，存在即不动）。
// Lark 自动建号前调用，防管理员删除「访客」后建号写入字典外值（严格模式校验依赖字典存在性）。
func EnsureJobRole(tx *gorm.DB, name string) error {
	var count int64
	if err := tx.Model(&store.JobRole{}).Where("name = ?", name).Count(&count).Error; err != nil {
		return fmt.Errorf("查询身份字典: %w", err)
	}
	if count > 0 {
		return nil
	}
	role := seedJobRole(name)
	if err := tx.Create(&role).Error; err != nil {
		return fmt.Errorf("补种身份「%s」: %w", name, err)
	}
	return nil
}

// JobRoleService 身份字典管理服务。
type JobRoleService struct {
	db *gorm.DB
}

// NewJobRoleService 构造身份字典服务。
func NewJobRoleService(db *gorm.DB) *JobRoleService { return &JobRoleService{db: db} }

// validateJobRoleName 校验身份名：trim / 非空 / ≤64 字符（同 users.go 的 job_role 约束）。
func validateJobRoleName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("%w: 身份名不能为空", ErrInvalidArgument)
	}
	if len([]rune(name)) > MaxJobRoleLen {
		return "", fmt.Errorf("%w: 身份名不能超过 %d 字符", ErrInvalidArgument, MaxJobRoleLen)
	}
	return name, nil
}

// ListJobRoles 字典列表（仅全局管理员；按 id 升序，含引用用户数）。
func (s *JobRoleService) ListJobRoles(actor *Identity) ([]JobRoleView, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	// 扁平行结构（GORM 对命名结构体字段按关联处理无法 Scan 成列，故平铺字段）
	var rows []struct {
		ID          int64           `gorm:"column:id"`
		Name        string          `gorm:"column:name"`
		Permissions store.PermList  `gorm:"column:permissions"`
		CreatedBy   *int64          `gorm:"column:created_by"`
		CreatedAt   time.Time       `gorm:"column:created_at"`
		UpdatedAt   time.Time       `gorm:"column:updated_at"`
		UserCount   int64           `gorm:"column:user_count"`
	}
	if err := s.db.Table("job_roles").
		Select("job_roles.*, COUNT(users.id) AS user_count").
		Joins("LEFT JOIN users ON users.job_role = job_roles.name").
		Group("job_roles.id").
		Order("job_roles.id").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询身份字典列表: %w", err)
	}
	views := make([]JobRoleView, 0, len(rows))
	for _, r := range rows {
		views = append(views, JobRoleView{
			Role: store.JobRole{
				ID: r.ID, Name: r.Name, Permissions: r.Permissions, CreatedBy: r.CreatedBy,
				CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
			},
			UserCount: r.UserCount,
		})
	}
	return views, nil
}

// CreateJobRole 新增身份（仅全局管理员；name 全局唯一，撞名 409）。
func (s *JobRoleService) CreateJobRole(actor *Identity, name string) (*store.JobRole, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	name, err := validateJobRoleName(name)
	if err != nil {
		return nil, err
	}
	role := store.JobRole{Name: name}
	if err := s.db.Create(&role).Error; err != nil {
		if isDuplicateError(err) {
			return nil, fmt.Errorf("%w: 身份「%s」已存在", ErrConflict, name)
		}
		return nil, fmt.Errorf("创建身份: %w", err)
	}
	return &role, nil
}

// UpdateJobRole 改名/配置权限（仅全局管理员；两者至少其一）：
//   - name 非 nil：校验后事务内先读行（404），更新后同步 UPDATE users.job_role（改名不破坏
//     引用用户，与字典改名同事务），新名撞唯一约束 409
//   - permissions 非 nil：逐项 ValidScope 校验（非法 400）；len==0 归一为 NULL 落库
//     （清空回未配置=不限制）；非空整体替换
func (s *JobRoleService) UpdateJobRole(actor *Identity, roleID int64, name *string, permissions *[]string) (*store.JobRole, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	if name == nil && permissions == nil {
		return nil, fmt.Errorf("%w: 至少提供 name / permissions 之一", ErrInvalidArgument)
	}
	var roleName string
	if name != nil {
		var err error
		roleName, err = validateJobRoleName(*name)
		if err != nil {
			return nil, err
		}
	}
	if permissions != nil {
		for _, p := range *permissions {
			if !ValidScope(p) {
				return nil, fmt.Errorf("%w: 权限 %q 非法（形如 cases:write 或 *）", ErrInvalidArgument, p)
			}
		}
	}
	var role store.JobRole
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&role, roleID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("查询身份: %w", err)
		}
		oldName := role.Name
		updates := map[string]any{"updated_at": time.Now()}
		if name != nil {
			updates["name"] = roleName
		}
		if permissions != nil {
			if len(*permissions) == 0 {
				updates["permissions"] = nil // 清空：落 NULL（回未配置=不限制）
			} else {
				updates["permissions"] = store.PermList(*permissions) // 包 Valuer 类型：裸 []string 会被拼成 SQL 行值
			}
		}
		if err := tx.Model(&store.JobRole{}).Where("id = ?", roleID).
			Updates(updates).Error; err != nil {
			if isDuplicateError(err) {
				return fmt.Errorf("%w: 身份「%s」已存在", ErrConflict, roleName)
			}
			return fmt.Errorf("更新身份: %w", err)
		}
		// 引用同步：旧名用户的 job_role 一并改到新名（与字典改名同事务）
		if name != nil {
			if err := tx.Model(&store.User{}).Where("job_role = ?", oldName).
				Update("job_role", roleName).Error; err != nil {
				return fmt.Errorf("同步引用用户身份: %w", err)
			}
		}
		if name != nil {
			role.Name = roleName
		}
		if permissions != nil {
			if len(*permissions) == 0 {
				role.Permissions = nil
			} else {
				role.Permissions = store.PermList(*permissions)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &role, nil
}

// DeleteJobRole 删除（仅全局管理员）：仍被用户引用 409（文案带使用人数），无引用才删。
func (s *JobRoleService) DeleteJobRole(actor *Identity, roleID int64) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var role store.JobRole
		if err := tx.First(&role, roleID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("查询身份: %w", err)
		}
		var count int64
		if err := tx.Model(&store.User{}).Where("job_role = ?", role.Name).Count(&count).Error; err != nil {
			return fmt.Errorf("统计身份引用用户数: %w", err)
		}
		if count > 0 {
			return fmt.Errorf("%w: 身份「%s」仍被 %d 名用户使用，不能删除", ErrConflict, role.Name, count)
		}
		res := tx.Delete(&store.JobRole{}, roleID)
		if res.Error != nil {
			return fmt.Errorf("删除身份: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// jobRoleExists 校验身份名命中字典（严格模式核心校验；调用方须在写入事务内调用防 TOCTOU）。
func jobRoleExists(tx *gorm.DB, name string) (bool, error) {
	var count int64
	if err := tx.Model(&store.JobRole{}).Where("name = ?", name).Count(&count).Error; err != nil {
		return false, fmt.Errorf("查询身份字典: %w", err)
	}
	return count > 0, nil
}
