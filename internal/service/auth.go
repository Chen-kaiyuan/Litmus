// Package service 承载业务逻辑：账号认证、会话签发、PAT 管理与初始管理员创建。
// 数据访问直接使用 GORM（模型定义在 internal/store），鉴权与审计中间件依赖本包。
package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 请求身份来源（audit_logs.source 同语义）
const (
	SourceWeb = "web" // session cookie（浏览器）
	SourceAPI = "api" // PAT（Authorization: Bearer）
)

// SessionTTL 会话有效期（cookie 与服务端 session 一致）。
const SessionTTL = 7 * 24 * time.Hour

// PAT 明文格式：litmus_ + 32 位随机（base64url 字符集）。
const (
	PatPrefix  = "litmus_"
	PatBodyLen = 32
)

var (
	ErrInvalidCredentials  = errors.New("用户名或密码错误")
	ErrInvalidArgument     = errors.New("请求参数非法")
	ErrUnprocessable       = errors.New("资源内容超限")
	ErrInvalidScope        = errors.New("scope 非法")
	ErrNotFound            = errors.New("资源不存在或无权访问")
	ErrUnavailable         = errors.New("服务暂不可用")
	ErrOldPasswordMismatch = errors.New("旧密码不正确")
)

// Identity 请求身份：由鉴权中间件解析并挂到 gin.Context，贯穿 handler 与审计。
type Identity struct {
	UserID      int64
	Username    string
	DisplayName string
	JobRole     *string // 用户身份（users.job_role 透传，供 /auth/me 透出）
	// JobRolePermissions 身份权限（身份字典项 job_roles.permissions 的解析结果；交集收窄用，
	// 见 scopes.go 的 identityAllows）。无身份/未配置/字典行缺失 → nil（不限制）。
	JobRolePermissions []string
	IsAdmin            bool
	Source             string   // web | api
	Scopes             []string // PAT scope（session 来源不受 PAT 约束，为 nil）
	// SessionID 当前 web 会话的行 ID（token 的 SHA-256 十六进制）：会话来源时填、PAT 来源留空；
	// 会话管理（ListSessions 的 is_current 判定、DeleteSession 的当前会话保护）使用。
	SessionID string
	// PATID 当前 PAT 的行 ID：PAT 来源时填、Web Session 来源留空，供无秘密 PrincipalRef 恢复身份。
	PATID int64
}

// AuthService 账号认证服务。
type AuthService struct {
	db *gorm.DB
}

// New 构造认证服务。
func New(db *gorm.DB) *AuthService { return &AuthService{db: db} }

// Login 校验用户名密码，成功时创建服务端会话，返回用户与原始会话 token（明文，仅进 cookie）。
func (s *AuthService) Login(username, password string) (*store.User, string, error) {
	var u store.User
	err := s.db.Where("username = ?", username).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", ErrInvalidCredentials
	}
	if err != nil {
		return nil, "", fmt.Errorf("查询用户: %w", err)
	}
	if !CheckPassword(u.PasswordHash, password) {
		return nil, "", ErrInvalidCredentials
	}

	raw, id, err := newSessionToken()
	if err != nil {
		return nil, "", err
	}
	sess := store.Session{ID: id, UserID: u.ID, ExpiresAt: time.Now().Add(SessionTTL)}
	if err := s.db.Create(&sess).Error; err != nil {
		return nil, "", fmt.Errorf("创建会话: %w", err)
	}
	return &u, raw, nil
}

// Logout 删除服务端会话（token 为 cookie 中的原始明文；不存在的会话幂等忽略）。
func (s *AuthService) Logout(token string) error {
	if token == "" {
		return nil
	}
	if err := s.db.Where("id = ?", sha256Hex(token)).Delete(&store.Session{}).Error; err != nil {
		return fmt.Errorf("删除会话: %w", err)
	}
	return nil
}

// ChangePassword 自助修改密码：校验旧密码后更新密码哈希，并在同一事务内吊销其他 web 会话
// （currentSessionToken 为当前会话 cookie 中的明文，保留该会话；为空表示 PAT 来源，
// 无当前 web 会话可保，吊销该用户全部 web 会话——PAT 本身不受影响）。
func (s *AuthService) ChangePassword(userID int64, oldPwd, newPwd, currentSessionToken string) error {
	if newPwd == "" {
		return fmt.Errorf("%w: 新密码不能为空", ErrInvalidArgument)
	}
	if len(newPwd) > 128 {
		return fmt.Errorf("%w: 新密码长度不能超过 128 字符", ErrInvalidArgument)
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var u store.User
		if err := tx.First(&u, userID).Error; err != nil {
			return fmt.Errorf("查询用户: %w", err)
		}
		if !CheckPassword(u.PasswordHash, oldPwd) {
			return ErrOldPasswordMismatch
		}
		hash, err := HashPassword(newPwd)
		if err != nil {
			return err
		}
		if err := tx.Model(&store.User{}).Where("id = ?", userID).Update("password_hash", hash).Error; err != nil {
			return fmt.Errorf("更新密码: %w", err)
		}
		// 吊销其他会话：PAT 来源（token 为空）删该用户全部 session
		del := tx.Where("user_id = ?", userID)
		if currentSessionToken != "" {
			del = del.Where("id <> ?", sha256Hex(currentSessionToken))
		}
		if err := del.Delete(&store.Session{}).Error; err != nil {
			return fmt.Errorf("吊销会话: %w", err)
		}
		return nil
	})
}

// ResolveSession 由会话 token 解析身份；无效/过期返回 nil（不视为错误）。
// 过期会话顺带删除，避免死会话堆积。
func (s *AuthService) ResolveSession(token string) (*Identity, error) {
	var sess store.Session
	err := s.db.Where("id = ?", sha256Hex(token)).First(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询会话: %w", err)
	}
	if time.Now().After(sess.ExpiresAt) {
		s.db.Where("id = ?", sess.ID).Delete(&store.Session{})
		return nil, nil
	}
	u, err := s.loadUser(sess.UserID)
	if err != nil || u == nil {
		return nil, err
	}
	id, err := s.buildIdentity(u, SourceWeb, nil)
	if err != nil {
		return nil, err
	}
	id.SessionID = sess.ID
	return id, nil
}

// SessionView 会话列表视图：会话行 JOIN users 的展示字段（is_current 按请求身份判定）。
type SessionView struct {
	ID          string
	Username    string
	DisplayName string
	JobRole     *string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	IsCurrent   bool
}

// ListSessions 会话列表（仅全局管理员）：全部 web 会话按登录时间倒序，JOIN users 透出
// 用户名/显示名/身份；is_current = 行 ID == 请求者当前会话 ID（PAT 来源无当前会话恒 false）。
// ID 为 token 的 SHA-256 十六进制，不泄露 token 本身；用户删除时其会话一并删除（INNER JOIN 安全）。
func (s *AuthService) ListSessions(actor *Identity) ([]SessionView, error) {
	if err := RequireAdmin(actor); err != nil {
		return nil, err
	}
	var rows []struct {
		ID          string    `gorm:"column:id"`
		Username    string    `gorm:"column:username"`
		DisplayName string    `gorm:"column:display_name"`
		JobRole     *string   `gorm:"column:job_role"`
		CreatedAt   time.Time `gorm:"column:created_at"`
		ExpiresAt   time.Time `gorm:"column:expires_at"`
	}
	if err := s.db.Table("sessions").
		Select("sessions.id, users.username, users.display_name, users.job_role, sessions.created_at, sessions.expires_at").
		Joins("JOIN users ON users.id = sessions.user_id").
		Order("sessions.created_at DESC").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询会话列表: %w", err)
	}
	views := make([]SessionView, 0, len(rows))
	for _, r := range rows {
		views = append(views, SessionView{
			ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, JobRole: r.JobRole,
			CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, IsCurrent: r.ID == actor.SessionID,
		})
	}
	return views, nil
}

// DeleteSession 踢下线（仅全局管理员）：删除指定服务端会话，该用户对应 cookie 立即失效。
// sessionID 须为 64 位十六进制（否则 400）；不能删请求者当前会话（409，请使用退出登录）——
// PAT 来源的 actor 无当前会话，不受此限；不存在（RowsAffected==0）返回 404。
func (s *AuthService) DeleteSession(actor *Identity, sessionID string) error {
	if err := RequireAdmin(actor); err != nil {
		return err
	}
	if !isHex64(sessionID) {
		return fmt.Errorf("%w: 会话 ID 格式非法", ErrInvalidArgument)
	}
	// PAT 来源 actor.SessionID 为空，与 64 位十六进制 sessionID 必不相等（不受此限）
	if sessionID == actor.SessionID {
		return fmt.Errorf("%w: 不能踢当前登录会话，请使用退出登录", ErrConflict)
	}
	res := s.db.Where("id = ?", sessionID).Delete(&store.Session{})
	if res.Error != nil {
		return fmt.Errorf("删除会话: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// isHex64 判定是否 64 位十六进制字符串（会话 token SHA-256 的存储格式）。
func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// ResolvePAT 由 PAT 明文解析身份；不存在/已吊销返回 nil（不视为错误）。
// 命中后更新 last_used_at。
func (s *AuthService) ResolvePAT(token string) (*Identity, error) {
	if !strings.HasPrefix(token, PatPrefix) {
		return nil, nil
	}
	var pat store.PersonalAccessToken
	err := s.db.Where("token_hash = ?", sha256Hex(token)).First(&pat).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询 PAT: %w", err)
	}
	if pat.RevokedAt != nil {
		return nil, nil
	}
	now := time.Now()
	if err := s.db.Model(&store.PersonalAccessToken{}).Where("id = ?", pat.ID).
		Update("last_used_at", now).Error; err != nil {
		return nil, fmt.Errorf("更新 PAT last_used_at: %w", err)
	}
	u, err := s.loadUser(pat.UserID)
	if err != nil || u == nil {
		return nil, err
	}
	identity, err := s.buildIdentity(u, SourceAPI, []string(pat.Scopes))
	if err != nil {
		return nil, err
	}
	identity.PATID = pat.ID
	return identity, nil
}

// CreatePAT 为用户签发 PAT：生成明文 token（仅返回本次），库内存 SHA-256 哈希。
func (s *AuthService) CreatePAT(userID int64, name string, scopes []string) (*store.PersonalAccessToken, string, error) {
	if name == "" {
		return nil, "", fmt.Errorf("%w: 令牌名称不能为空", ErrInvalidArgument)
	}
	for _, sc := range scopes {
		if !ValidScope(sc) {
			return nil, "", fmt.Errorf("%w: %q", ErrInvalidScope, sc)
		}
	}
	body, err := randomString(PatBodyLen)
	if err != nil {
		return nil, "", err
	}
	token := PatPrefix + body
	pat := store.PersonalAccessToken{
		UserID: userID, Name: name, TokenHash: sha256Hex(token), Scopes: scopes,
	}
	if err := s.db.Create(&pat).Error; err != nil {
		return nil, "", fmt.Errorf("创建 PAT: %w", err)
	}
	return &pat, token, nil
}

// ListPATs 返回当前用户的 PAT 列表（模型不含明文 token）。
func (s *AuthService) ListPATs(userID int64) ([]store.PersonalAccessToken, error) {
	var pats []store.PersonalAccessToken
	if err := s.db.Where("user_id = ?", userID).Order("created_at DESC").Find(&pats).Error; err != nil {
		return nil, fmt.Errorf("查询 PAT 列表: %w", err)
	}
	return pats, nil
}

// RevokePAT 吊销 PAT（置 revoked_at；仅限本人令牌，幂等）。
func (s *AuthService) RevokePAT(userID, patID int64) error {
	res := s.db.Model(&store.PersonalAccessToken{}).
		Where("id = ? AND user_id = ? AND revoked_at IS NULL", patID, userID).
		Update("revoked_at", time.Now())
	if res.Error != nil {
		return fmt.Errorf("吊销 PAT: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		// 已吊销视为幂等成功；不存在/不属于本人返回 ErrNotFound
		var count int64
		if err := s.db.Model(&store.PersonalAccessToken{}).
			Where("id = ? AND user_id = ?", patID, userID).Count(&count).Error; err != nil {
			return fmt.Errorf("查询 PAT: %w", err)
		}
		if count == 0 {
			return ErrNotFound
		}
	}
	return nil
}

// EnsureAdmin 服务启动时调用：users 表为空则创建初始管理员。
// password 为空时生成随机密码并打印一次（仅此一次，之后无处可查，务必提示首次登录）。
func EnsureAdmin(db *gorm.DB, username, password string) error {
	var count int64
	if err := db.Model(&store.User{}).Count(&count).Error; err != nil {
		return fmt.Errorf("查询用户数: %w", err)
	}
	if count > 0 {
		return nil
	}
	if username == "" {
		username = "admin"
	}
	generated := false
	if password == "" {
		var err error
		if password, err = randomString(16); err != nil {
			return err
		}
		generated = true
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	admin := &store.User{
		Username: username, PasswordHash: hash, DisplayName: "管理员", IsAdmin: true,
	}
	if err := db.Create(admin).Error; err != nil {
		return fmt.Errorf("创建初始管理员: %w", err)
	}
	if generated {
		slog.Warn("已创建初始管理员：随机密码仅本次打印，请立即登录并妥善保管",
			"username", username, "password", password)
	} else {
		slog.Info("已创建初始管理员", "username", username)
	}
	return nil
}

func (s *AuthService) loadUser(userID int64) (*store.User, error) {
	var u store.User
	err := s.db.First(&u, userID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil // 用户已被删除：会话/令牌视为失效
	}
	if err != nil {
		return nil, fmt.Errorf("查询用户: %w", err)
	}
	return &u, nil
}

// buildIdentity 按用户行组装请求身份（会话与 PAT 双通道共用）：users.job_role 非空时顺带
// 解析身份权限注入 JobRolePermissions（判定语义见 scopes.go 的 identityAllows）。
func (s *AuthService) buildIdentity(u *store.User, source string, scopes []string) (*Identity, error) {
	id := &Identity{
		UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName, JobRole: u.JobRole,
		IsAdmin: u.IsAdmin, Source: source, Scopes: scopes,
	}
	perms, err := s.JobRolePermissionsOf(u.JobRole)
	if err != nil {
		return nil, err
	}
	id.JobRolePermissions = perms
	return id, nil
}

// JobRolePermissionsOf 查身份字典项配置的权限列表（jobRole 为 NULL 或字典项未配置 → nil 不限制；
// 字典行缺失属防御性场景——严格模式下 users.job_role 必命中字典，slog.Warn 提示但不拦截鉴权）。
// 登录响应透出 identity_permissions 与身份构建（buildIdentity）共用本查询。
func (s *AuthService) JobRolePermissionsOf(jobRole *string) ([]string, error) {
	if jobRole == nil {
		return nil, nil
	}
	var role store.JobRole
	err := s.db.Where("name = ?", *jobRole).First(&role).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		slog.Warn("用户身份不在字典中，身份权限按未配置处理", "job_role", *jobRole)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询身份字典: %w", err)
	}
	if len(role.Permissions) == 0 {
		return nil, nil
	}
	return []string(role.Permissions), nil
}

// HashPassword 生成 bcrypt 哈希。
func HashPassword(plain string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("生成密码哈希: %w", err)
	}
	return string(b), nil
}

// CheckPassword 校验 bcrypt 哈希（哈希非法或口令不符均返回 false）。
func CheckPassword(hash, plain string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// newSessionToken 返回原始会话 token（明文，32 字节 base64url=43 字符）与其 SHA-256 十六进制（库内主键）。
func newSessionToken() (raw, id string, err error) {
	raw, err = randomString(43)
	if err != nil {
		return "", "", err
	}
	return raw, sha256Hex(raw), nil
}

// randomString 生成 n 字符随机串（base64url 字符集，无填充）。
func randomString(n int) (string, error) {
	nb := n * 3 / 4
	b := make([]byte, nb)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成随机数: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b)[:n], nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
