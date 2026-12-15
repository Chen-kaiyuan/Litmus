// Lark OAuth 登录（网页应用授权码流程）：
//   - Start 生成防 CSRF 的 HMAC 签名 state 并拼出授权页链接（handler 302 跳转）；
//   - HandleCallback 校验 state → 授权码换 user_access_token → 拉取用户信息 → 账号关联 → 签发 session。
//
// 凭据与 PRD 文档读取同源（settings 表 feishu.app_id / feishu.app_secret，运行期可在集成设置修改）；
// 回调地址（config feishu.redirect_uri）为静态配置、改动需重启，须与飞书开放平台登记一致。
// 账号关联策略（用户确认）：open_id 命中直接登录 → 用户名=Lark 邮箱命中则绑定（身份保持）→
// 否则自动建号（无密码、非管理员，默认「访客」身份=九资源只读，管理员后续调整）。
package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/feishu"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// larkStateTTL 授权 state 有效期（发起授权到回调的合理窗口）。
const larkStateTTL = 5 * time.Minute

// 分类哨兵错误（api 层映射回调失败时的前端提示参数）。
var (
	ErrLarkNotEnabled      = errors.New("Lark 登录未启用：需配置 feishu.redirect_uri 且集成设置中填写飞书凭据")
	ErrLarkStateInvalid    = errors.New("授权状态校验失败（链接过期或重复提交）")
	ErrLarkAccountConflict = errors.New("该 Lark 身份已绑定其他平台账号")
)

// LarkAuthService Lark OAuth 登录服务。
type LarkAuthService struct {
	db       *gorm.DB
	settings *SettingsService
	cfg      *config.Config
}

// NewLarkAuth 构造 Lark OAuth 登录服务。
func NewLarkAuth(db *gorm.DB, settings *SettingsService, cfg *config.Config) *LarkAuthService {
	return &LarkAuthService{db: db, settings: settings, cfg: cfg}
}

// Enabled 登录能力是否可用：回调地址已配置（静态）且飞书凭据已在集成设置填写（同 PRD 读取来源）。
func (s *LarkAuthService) Enabled() bool {
	if s.cfg.Feishu.RedirectURI == "" {
		return false
	}
	vals := s.settings.GetAll(SettingFeishuAppID, SettingFeishuAppSecret)
	return vals[SettingFeishuAppID] != "" && vals[SettingFeishuAppSecret] != ""
}

// Start 生成授权页链接：state = nonce.过期时间.HMAC 签名（无状态校验，无服务端存储；
// 签名密钥用飞书 app_secret——集成设置改密后旧链接自然失效，可接受）。
func (s *LarkAuthService) Start(ctx context.Context) (string, error) {
	appID, appSecret, err := s.credentials()
	if err != nil {
		return "", err
	}
	state, err := s.signState(appSecret)
	if err != nil {
		return "", err
	}
	return feishu.BuildAuthorizeURL(s.baseURL(), appID, s.cfg.Feishu.RedirectURI, state), nil
}

// HandleCallback 回调处理全链路：校验 state → 换 user_access_token → 拉用户信息 → 关联账号
// → 签发服务端会话，返回用户与 session token 明文（handler 进 cookie）。
func (s *LarkAuthService) HandleCallback(ctx context.Context, code, state string) (*store.User, string, error) {
	appID, appSecret, err := s.credentials()
	if err != nil {
		return nil, "", err
	}
	if err := verifyLarkState(state, appSecret); err != nil {
		return nil, "", err
	}
	base := s.baseURL()
	token, err := feishu.ExchangeUserToken(ctx, base, appID, appSecret, code, s.cfg.Feishu.RedirectURI)
	if err != nil {
		return nil, "", err
	}
	info, err := feishu.GetAuthUserInfo(ctx, base, token)
	if err != nil {
		return nil, "", err
	}
	return s.bindOrCreate(info)
}

// credentials 从集成设置读取飞书凭据（同 PRD 文档读取来源），未配置齐返回 ErrLarkNotEnabled。
func (s *LarkAuthService) credentials() (appID, appSecret string, err error) {
	vals := s.settings.GetAll(SettingFeishuAppID, SettingFeishuAppSecret)
	appID, appSecret = vals[SettingFeishuAppID], vals[SettingFeishuAppSecret]
	if appID == "" || appSecret == "" {
		return "", "", ErrLarkNotEnabled
	}
	return appID, appSecret, nil
}

// baseURL 开放平台地址（config feishu.base_url，空用默认飞书地址）。
func (s *LarkAuthService) baseURL() string {
	if s.cfg.Feishu.BaseURL == "" {
		return feishu.DefaultBaseURL
	}
	return s.cfg.Feishu.BaseURL
}

// signState 生成 nonce.过期时间戳.HMAC 签名 形态的 state（明文段可读，签名防篡改）。
func (s *LarkAuthService) signState(secret string) (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("生成随机数: %w", err)
	}
	payload := hex.EncodeToString(nonce) + "." + strconv.FormatInt(time.Now().Add(larkStateTTL).Unix(), 10)
	return payload + "." + larkStateMAC(payload, secret), nil
}

// verifyLarkState 校验回调 state：签名一致且未过期（错误统一归 ErrLarkStateInvalid，不泄露细节）。
func verifyLarkState(state, secret string) error {
	parts := strings.Split(state, ".")
	if len(parts) != 3 {
		return ErrLarkStateInvalid
	}
	payload := parts[0] + "." + parts[1]
	if !hmac.Equal([]byte(larkStateMAC(payload, secret)), []byte(parts[2])) {
		return ErrLarkStateInvalid
	}
	expiry, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > expiry {
		return ErrLarkStateInvalid
	}
	return nil
}

// larkStateMAC 计算 state 明文段的 HMAC-SHA256 十六进制签名。
func larkStateMAC(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte("litmus:lark-oauth:"+secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// bindOrCreate 账号关联：open_id 命中直接登录 → 用户名=Lark 邮箱命中则绑定 → 否则自动建号。
func (s *LarkAuthService) bindOrCreate(info *feishu.OAuthUserInfo) (*store.User, string, error) {
	// 1. open_id 已绑定：直接登录
	var bound store.User
	err := s.db.Where("lark_open_id = ?", info.OpenID).First(&bound).Error
	if err == nil {
		raw, err := s.createSession(&bound)
		if err != nil {
			return nil, "", err
		}
		return &bound, raw, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", fmt.Errorf("查询 Lark 绑定: %w", err)
	}

	// 2. 用户名 == Lark 邮箱：绑定已有账号（邮箱缺失或无命中则走建号）
	if info.Email != "" {
		var matched store.User
		err := s.db.Where("username = ?", info.Email).First(&matched).Error
		switch {
		case err == nil:
			if err := s.db.Model(&store.User{}).Where("id = ?", matched.ID).
				Update("lark_open_id", info.OpenID).Error; err != nil {
				return nil, "", fmt.Errorf("绑定 Lark 身份: %w", err)
			}
			raw, err := s.createSession(&matched)
			if err != nil {
				return nil, "", err
			}
			return &matched, raw, nil
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return nil, "", fmt.Errorf("按邮箱匹配用户: %w", err)
		}
	}

	// 3. 自动建号：用户名优先邮箱（第 2 步已排除同名，必无冲突）；无邮箱用 lark_+open_id 尾 8 位。
	// PasswordHash 置空串——bcrypt 校验空哈希必失败，密码登录天然被禁（管理员可重置密码放开）。
	// 身份默认「访客」（种子自带全资源只读，见 jobroles.go）：建号事务内幂等补种，防字典被删后写入字典外值。
	username := info.Email
	if username == "" {
		oid := info.OpenID
		if len(oid) > 8 {
			oid = oid[len(oid)-8:]
		}
		username = "lark_" + strings.ToLower(oid)
	}
	displayName := info.Name
	if displayName == "" {
		displayName = username
	}
	role := GuestJobRoleName
	user := &store.User{
		Username:     username,
		PasswordHash: "",
		DisplayName:  displayName,
		JobRole:      &role,
		LarkOpenID:   &info.OpenID,
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := EnsureJobRole(tx, GuestJobRoleName); err != nil {
			return err
		}
		return tx.Create(user).Error
	}); err != nil {
		// open_id 唯一索引冲突（并发双回调等）归一为明确业务错误
		if isUniqueViolation(err) {
			return nil, "", ErrLarkAccountConflict
		}
		return nil, "", fmt.Errorf("创建 Lark 用户: %w", err)
	}
	raw, err := s.createSession(user)
	if err != nil {
		return nil, "", err
	}
	return user, raw, nil
}

// createSession 签发服务端会话（与密码登录同一机制，7 天 TTL）。
func (s *LarkAuthService) createSession(u *store.User) (string, error) {
	raw, id, err := newSessionToken()
	if err != nil {
		return "", err
	}
	sess := store.Session{ID: id, UserID: u.ID, ExpiresAt: time.Now().Add(SessionTTL)}
	if err := s.db.Create(&sess).Error; err != nil {
		return "", fmt.Errorf("创建会话: %w", err)
	}
	return raw, nil
}

// isUniqueViolation 判定唯一约束冲突（SQLite: UNIQUE constraint failed；PG: duplicate key，SQLSTATE 23505）。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "duplicate key") || strings.Contains(msg, "23505")
}
