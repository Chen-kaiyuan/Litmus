package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// larkRedirect 测试用回调地址（与授权/换 token 参数一致）。
const larkRedirect = "https://litmus.example.com/api/v1/auth/lark/callback"

// newLarkMock 拉起 mock Lark 开放平台（换 token + user_info 两端点，校验请求参数契约）。
func newLarkMock(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/authen/v2/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("解析换 token 请求失败: %v", err)
		}
		if req["grant_type"] != "authorization_code" || req["client_id"] != "cli_test" ||
			req["client_secret"] != "secret_test" || req["code"] != "code-good" ||
			req["redirect_uri"] != larkRedirect {
			t.Errorf("换 token 请求参数异常: %+v", req)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "access_token": "u-mock", "expires_in": 7200})
	})
	mux.HandleFunc("/open-apis/authen/v1/user_info", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer u-mock" {
			t.Errorf("user_info Authorization = %q, 期望 Bearer u-mock", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"open_id": "ou_abc123def456", "name": "张三", "email": "zhangsan@example.com"},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// newLarkService 建测试环境：临时库 + 种子凭据的 settings + 指向 mock Lark 的 config。
// （全零加密密钥仅测试用；settings 敏感值加密/解密链路随之覆盖）
func newLarkService(t *testing.T) (*LarkAuthService, *gorm.DB) {
	t.Helper()
	db := newTestDB(t)
	cfg := config.Default()
	cfg.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	cfg.Feishu = config.FeishuConfig{
		AppID: "cli_test", AppKey: "secret_test",
		BaseURL:     newLarkMock(t).URL,
		RedirectURI: larkRedirect,
	}
	settings := NewSettingsService(db, cfg.Security, cfg, NewIntegrationHolders())
	if err := settings.EnsureSettings(cfg); err != nil {
		t.Fatalf("种子设置失败: %v", err)
	}
	return NewLarkAuth(db, settings, cfg), db
}

func TestLarkEnabled(t *testing.T) {
	svc, _ := newLarkService(t)
	if !svc.Enabled() {
		t.Fatal("回调地址与凭据齐备时应可用")
	}
	svc.cfg.Feishu.RedirectURI = ""
	if svc.Enabled() {
		t.Error("缺回调地址时不可用")
	}
}

func TestLarkStateRoundTrip(t *testing.T) {
	svc, _ := newLarkService(t)

	url, err := svc.Start(context.Background())
	if err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	// 授权链接要素：authorize 路径 + app_id + redirect_uri（query 编码）+ state
	const encodedRedirect = "redirect_uri=https%3A%2F%2Flitmus.example.com%2Fapi%2Fv1%2Fauth%2Flark%2Fcallback"
	for _, want := range []string{"/open-apis/authen/v1/authorize", "app_id=cli_test", encodedRedirect, "state="} {
		if !strings.Contains(url, want) {
			t.Fatalf("授权链接缺少 %q: %s", want, url)
		}
	}
	state := stateOf(url)

	if err := verifyLarkState(state, "secret_test"); err != nil {
		t.Fatalf("合法 state 校验应通过: %v", err)
	}
	if err := verifyLarkState(state, "wrong-secret"); !errors.Is(err, ErrLarkStateInvalid) {
		t.Errorf("签名密钥不匹配应报 ErrLarkStateInvalid, got %v", err)
	}
	if err := verifyLarkState(state[:len(state)-2]+"xx", "secret_test"); !errors.Is(err, ErrLarkStateInvalid) {
		t.Errorf("篡改 state 应报 ErrLarkStateInvalid, got %v", err)
	}
	if err := verifyLarkState("not-a-state", "secret_test"); !errors.Is(err, ErrLarkStateInvalid) {
		t.Errorf("格式非法应报 ErrLarkStateInvalid, got %v", err)
	}
}

// TestLarkCallbackAutoCreate 全链路：无匹配用户 → 自动建号（无密码、非管理员、绑定 open_id）。
func TestLarkCallbackAutoCreate(t *testing.T) {
	svc, db := newLarkService(t)

	_, url, err := mockRoundTrip(svc)
	if err != nil {
		t.Fatalf("回调链路失败: %v", err)
	}
	_ = url

	var users []store.User
	if err := db.Find(&users).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("用户数 = %d, 期望 1（自动建号）", len(users))
	}
	u := users[0]
	if u.Username != "zhangsan@example.com" {
		t.Errorf("用户名 = %q, 期望 Lark 邮箱", u.Username)
	}
	if u.DisplayName != "张三" {
		t.Errorf("显示名 = %q, 期望 Lark 姓名", u.DisplayName)
	}
	if u.IsAdmin {
		t.Error("自动建号不应是管理员")
	}
	if u.PasswordHash != "" {
		t.Errorf("自动建号不应有密码哈希, got %q", u.PasswordHash)
	}
	if CheckPassword(u.PasswordHash, "anything") {
		t.Error("空哈希应拒绝一切密码校验（密码登录天然禁用）")
	}
	if u.LarkOpenID == nil || *u.LarkOpenID != "ou_abc123def456" {
		t.Errorf("open_id 应已绑定, got %v", u.LarkOpenID)
	}
	if u.JobRole == nil || *u.JobRole != GuestJobRoleName {
		t.Errorf("自动建号身份 = %v, 期望「%s」", u.JobRole, GuestJobRoleName)
	}
	// 字典应已随建号补种「访客」且自带九资源只读权限
	var role store.JobRole
	if err := db.Where("name = ?", GuestJobRoleName).First(&role).Error; err != nil {
		t.Fatalf("访客身份应已入字典: %v", err)
	}
	if len(role.Permissions) != len(guestJobRolePermissions) {
		t.Fatalf("访客身份权限 = %v, 期望 %v", role.Permissions, guestJobRolePermissions)
	}

	// 会话应已签发且未过期
	var sessions []store.Session
	if err := db.Where("user_id = ?", u.ID).Find(&sessions).Error; err != nil {
		t.Fatalf("查询会话失败: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("会话数 = %d, 期望 1", len(sessions))
	}
}

// TestLarkCallbackBindByEmail 已有用户名=Lark 邮箱 → 绑定该账号而非建号，且身份保持不变。
func TestLarkCallbackBindByEmail(t *testing.T) {
	svc, db := newLarkService(t)
	former := "研发"
	existing := &store.User{Username: "zhangsan@example.com", PasswordHash: "x", DisplayName: "老张", JobRole: &former, IsAdmin: true}
	if err := db.Create(existing).Error; err != nil {
		t.Fatalf("预置用户失败: %v", err)
	}

	user, _, err := mockRoundTrip(svc)
	if err != nil {
		t.Fatalf("回调链路失败: %v", err)
	}
	if user.ID != existing.ID {
		t.Fatalf("应绑定已有用户 %d, 实际返回 %d", existing.ID, user.ID)
	}
	var count int64
	if err := db.Model(&store.User{}).Count(&count).Error; err != nil {
		t.Fatalf("统计用户失败: %v", err)
	}
	if count != 1 {
		t.Errorf("用户数 = %d, 期望 1（不建新号）", count)
	}
	var refreshed store.User
	if err := db.First(&refreshed, existing.ID).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if refreshed.LarkOpenID == nil || *refreshed.LarkOpenID != "ou_abc123def456" {
		t.Errorf("open_id 应已绑定, got %v", refreshed.LarkOpenID)
	}
	if refreshed.JobRole == nil || *refreshed.JobRole != "研发" {
		t.Errorf("绑定已有账号身份应保持不变, got %v", refreshed.JobRole)
	}
}

// TestLarkAutoCreateRecreatesGuestRole 管理员删除「访客」后 Lark 建号：事务内幂等补种身份字典，
// 建号不因严格模式字典缺项而失败。
func TestLarkAutoCreateRecreatesGuestRole(t *testing.T) {
	svc, db := newLarkService(t)
	if err := db.Where("name = ?", GuestJobRoleName).Delete(&store.JobRole{}).Error; err != nil {
		t.Fatalf("预删访客身份失败: %v", err)
	}

	user, _, err := mockRoundTrip(svc)
	if err != nil {
		t.Fatalf("回调链路失败: %v", err)
	}
	var role store.JobRole
	if err := db.Where("name = ?", GuestJobRoleName).First(&role).Error; err != nil {
		t.Fatalf("建号应自愈补种访客身份: %v", err)
	}
	if len(role.Permissions) != len(guestJobRolePermissions) {
		t.Fatalf("补种访客身份权限 = %v, 期望 %v", role.Permissions, guestJobRolePermissions)
	}
	if user.JobRole == nil || *user.JobRole != GuestJobRoleName {
		t.Errorf("建号身份 = %v, 期望「%s」", user.JobRole, GuestJobRoleName)
	}
}

// TestLarkCallbackRebind open_id 已绑定 → 直接登录同一用户（幂等，不再建号/改绑定）。
func TestLarkCallbackRebind(t *testing.T) {
	svc, db := newLarkService(t)
	openID := "ou_abc123def456"
	bound := &store.User{Username: "zhang", PasswordHash: "x", DisplayName: "张", LarkOpenID: &openID}
	if err := db.Create(bound).Error; err != nil {
		t.Fatalf("预置绑定用户失败: %v", err)
	}

	user, _, err := mockRoundTrip(svc)
	if err != nil {
		t.Fatalf("回调链路失败: %v", err)
	}
	if user.ID != bound.ID {
		t.Fatalf("应直接登录已绑定用户 %d, 实际返回 %d", bound.ID, user.ID)
	}
	var count int64
	if err := db.Model(&store.User{}).Count(&count).Error; err != nil {
		t.Fatalf("统计用户失败: %v", err)
	}
	if count != 1 {
		t.Errorf("用户数 = %d, 期望 1", count)
	}
}

// TestLarkCallbackBadState 伪造 state → 拒绝且不落库。
func TestLarkCallbackBadState(t *testing.T) {
	svc, db := newLarkService(t)

	_, _, err := svc.HandleCallback(context.Background(), "code-good", "1.2.deadbeef")
	if !errors.Is(err, ErrLarkStateInvalid) {
		t.Fatalf("应报 ErrLarkStateInvalid, got %v", err)
	}
	var count int64
	if err := db.Model(&store.User{}).Count(&count).Error; err != nil {
		t.Fatalf("统计用户失败: %v", err)
	}
	if count != 0 {
		t.Errorf("校验失败不应建号, 用户数 = %d", count)
	}
}

// mockRoundTrip 走真实 Start → 取 state → 以 mock 授权码回调（全链路，含 settings 凭据解密）。
func mockRoundTrip(svc *LarkAuthService) (*store.User, string, error) {
	url, err := svc.Start(context.Background())
	if err != nil {
		return nil, "", err
	}
	return svc.HandleCallback(context.Background(), "code-good", stateOf(url))
}

// stateOf 从授权链接截取 state 参数值（测试辅助：state 是链接最后一段，不含后续参数）。
func stateOf(url string) string {
	const key = "state="
	idx := strings.LastIndex(url, key)
	if idx < 0 {
		return ""
	}
	return url[idx+len(key):]
}
