// 用户管理（全局管理员专用）：创建、列表、改显示名/重置密码。
package service

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// ErrConflict 资源冲突（如用户名已存在、成员重复，HTTP 409 由 handler 映射）。
var ErrConflict = errors.New("资源冲突")

// ErrUsernameTaken 用户名已存在。
var ErrUsernameTaken = errors.New("用户名已存在")

// MaxJobRoleLen 用户身份（job_role）最大长度（字符）。
const MaxJobRoleLen = 64

// UserService 用户管理服务。
type UserService struct {
	db *gorm.DB
}

// NewUserService 构造用户管理服务。
func NewUserService(db *gorm.DB) *UserService { return &UserService{db: db} }

// CreateUser 创建用户（仅全局管理员；display_name 为空时取 username；jobRole 非 nil 时
// 须命中身份字典——严格模式，校验与写入同事务防 TOCTOU）。
func (s *UserService) CreateUser(actor *Identity, username, password, displayName string, jobRole *string) (*store.User, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	if displayName == "" {
		displayName = username
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	u := store.User{
		Username: username, PasswordHash: hash, DisplayName: displayName,
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if jobRole != nil {
			if *jobRole == "" {
				return fmt.Errorf("%w: job_role 不能为空串（不设置身份请省略该字段）", ErrInvalidArgument)
			}
			if len([]rune(*jobRole)) > MaxJobRoleLen {
				return fmt.Errorf("%w: job_role 不能超过 %d 字符", ErrInvalidArgument, MaxJobRoleLen)
			}
			ok, err := jobRoleExists(tx, *jobRole)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("%w: job_role「%s」不在身份字典中", ErrInvalidArgument, *jobRole)
			}
			u.JobRole = jobRole
		}
		if err := tx.Create(&u).Error; err != nil {
			// 唯一索引冲突（SQLite/PG 错误码不同，按约束名兜底识别）
			if isDuplicateError(err) {
				return ErrUsernameTaken
			}
			return fmt.Errorf("创建用户: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &u, nil
}

// ListUsers 用户列表（按创建顺序）。身份权限制：全局管理员返回全量（含 is_admin 等管理字段，
// handler 出 UserInfo）；非管理员同样返回全量但仅基本信息（handler 出 UserBrief）——
// 项目成员制退役后，缺陷指派人选择、创建者/执行人显示名解析需要全量用户简表。
func (s *UserService) ListUsers(actor *Identity) ([]store.User, error) {
	if err := RequireLogin(actor); err != nil {
		return nil, err
	}
	var users []store.User
	if err := s.db.Order("id").Find(&users).Error; err != nil {
		return nil, fmt.Errorf("查询用户列表: %w", err)
	}
	return users, nil
}

// SearchUsers 用户名/显示名前缀搜索（任何登录用户可调用——添加成员选人等场景；
// 与 ListUsers 的差异：不做 RequireAdmin，鉴权由 handler 按 query 参数分流）。
// query trim 后非空且 ≤64 字符；LIKE 前缀匹配 username 或 display_name（PG 侧换 ILIKE
// 对齐 SQLite LIKE 的 ASCII 大小写折叠）；按 username 排序，LIMIT 20。
// 不排除 actor 自己（选自己无意义但无害，由前端过滤现有成员）。
func (s *UserService) SearchUsers(actor *Identity, query string) ([]store.User, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("%w: 搜索关键字不能为空", ErrInvalidArgument)
	}
	if len([]rune(q)) > 64 {
		return nil, fmt.Errorf("%w: 搜索关键字不能超过 64 字符", ErrInvalidArgument)
	}
	// 前缀匹配串（转义元字符 \ % _，配合 SQL 侧 ESCAPE '\'；PG 用 ILIKE）
	op := "LIKE"
	if s.db.Dialector != nil && s.db.Dialector.Name() == "postgres" {
		op = "ILIKE"
	}
	pattern := prefixLikePattern(q)
	var users []store.User
	if err := s.db.
		Where("username "+op+" ? ESCAPE '\\' OR display_name "+op+" ? ESCAPE '\\'", pattern, pattern).
		Order("username").Limit(20).Find(&users).Error; err != nil {
		return nil, fmt.Errorf("搜索用户: %w", err)
	}
	return users, nil
}

// prefixLikePattern 构造 LIKE 前缀匹配串（kw% 形式；转义元字符 \ % _，配合 SQL 侧 ESCAPE '\'）。
func prefixLikePattern(kw string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(kw) + "%"
}

// UpdateUser 改显示名 / 身份 / 重置密码（仅全局管理员；三者至少其一，password 非空时重置）。
// jobRole/jobRoleClear 三态（同 UpdateProject 的 feishuChatID 模式）：
// nil=未提供不改 / clear=true 清空（落 NULL）/ 传值须非空且 ≤64 字符。
func (s *UserService) UpdateUser(actor *Identity, userID int64, displayName, password *string, jobRole *string, jobRoleClear bool) (*store.User, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	var u store.User
	if err := s.db.First(&u, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询用户: %w", err)
	}
	if jobRole != nil {
		if *jobRole == "" {
			return nil, fmt.Errorf("%w: job_role 不能为空串（清空请显式传 null）", ErrInvalidArgument)
		}
		if len([]rune(*jobRole)) > MaxJobRoleLen {
			return nil, fmt.Errorf("%w: job_role 不能超过 %d 字符", ErrInvalidArgument, MaxJobRoleLen)
		}
	}
	updates := map[string]any{}
	if displayName != nil {
		updates["display_name"] = *displayName
	}
	if password != nil {
		hash, err := HashPassword(*password)
		if err != nil {
			return nil, err
		}
		updates["password_hash"] = hash
	}
	if jobRole != nil {
		updates["job_role"] = *jobRole
	}
	if jobRoleClear {
		updates["job_role"] = nil // 清空：落 NULL（与未设置初始态一致）
	}
	if len(updates) > 0 {
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			// 身份严格校验（与写入同事务，防 TOCTOU）：字典未命中 400
			if jobRole != nil {
				ok, err := jobRoleExists(tx, *jobRole)
				if err != nil {
					return err
				}
				if !ok {
					return fmt.Errorf("%w: job_role「%s」不在身份字典中", ErrInvalidArgument, *jobRole)
				}
			}
			if err := tx.Model(&u).Updates(updates).Error; err != nil {
				return fmt.Errorf("更新用户: %w", err)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		if displayName != nil {
			u.DisplayName = *displayName
		}
		if jobRole != nil {
			u.JobRole = jobRole
		}
		if jobRoleClear {
			u.JobRole = nil
		}
	}
	return &u, nil
}

// DeleteUser 删除用户（仅全局管理员）：被数据引用时 409 并带引用明细（不删业务数据）。
// 防线：不能删除当前登录账号；不能删除最后一个管理员（避免自锁）；无引用才在事务内
// 删除其全部会话（sessions）与账号本体。引用检查只覆盖有外键指向 users 的表
//（audit_logs/defect_comments 等无外键引用按设计保留，assignee 等无约束字段不检查）。
func (s *UserService) DeleteUser(actor *Identity, userID int64) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	if actor.UserID == userID {
		return fmt.Errorf("%w: 不能删除当前登录的账号", ErrConflict)
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var user store.User
		if err := tx.First(&user, userID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("查询用户: %w", err)
		}
		if user.IsAdmin {
			var adminCount int64
			if err := tx.Model(&store.User{}).Where("is_admin = ?", true).Count(&adminCount).Error; err != nil {
				return fmt.Errorf("统计管理员数量: %w", err)
			}
			if adminCount <= 1 {
				return fmt.Errorf("%w: 不能删除最后一个管理员", ErrConflict)
			}
		}
		// 表驱动引用检查（均为有外键指向 users 的表）：count > 0 收集「label ×N」明细。
		checks := []struct {
			model  any
			column string
			label  string
		}{
			{&store.PersonalAccessToken{}, "user_id", "访问令牌"},
			{&store.Project{}, "created_by", "项目"},
			{&store.Module{}, "created_by", "模块"},
			{&store.TestCase{}, "created_by", "用例"},
			{&store.TestCaseVersion{}, "created_by", "用例版本"},
			{&store.TestPlan{}, "created_by", "测试计划"},
			{&store.AIGenerationSession{}, "created_by", "AI 生成会话"},
			{&store.DefectDraft{}, "created_by", "缺陷草稿"},
			{&store.Defect{}, "created_by", "缺陷"},
			{&store.DefectCaseLink{}, "created_by", "缺陷用例关联"},
			{&store.DefectAIAnalysis{}, "created_by", "缺陷 AI 分析"},
			{&store.Env{}, "created_by", "环境"},
			{&store.KnowledgeNode{}, "created_by", "知识库目录"},
			{&store.KnowledgeDoc{}, "created_by", "知识库文档"},
			{&store.Attachment{}, "uploaded_by", "附件"},
		}
		var refs []string
		for _, c := range checks {
			var n int64
			if err := tx.Model(c.model).Where(c.column+" = ?", userID).Count(&n).Error; err != nil {
				return fmt.Errorf("检查用户引用 %s: %w", c.label, err)
			}
			if n > 0 {
				refs = append(refs, fmt.Sprintf("%s ×%d", c.label, n))
			}
		}
		if len(refs) > 0 {
			return fmt.Errorf("%w: 用户仍被数据引用，无法删除：%s（请先转移数据归属）",
				ErrConflict, strings.Join(refs, "、"))
		}
		if err := tx.Where("user_id = ?", userID).Delete(&store.Session{}).Error; err != nil {
			return fmt.Errorf("删除用户会话: %w", err)
		}
		res := tx.Delete(&store.User{}, userID)
		if res.Error != nil {
			return fmt.Errorf("删除用户: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// isDuplicateError 判断是否唯一约束冲突（SQLite 侧无错误码细分，按消息匹配兜底）。
func isDuplicateError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "duplicate key value")
}
