// oauth.go Lark OAuth 登录（网页应用授权码流程）：构建授权链接、授权码换 user_access_token、
// 拉取授权用户信息。与 Client（tenant token 应用身份）解耦——用户授权流程为一次性短链路，
// 无 token 缓存诉求，独立函数直调开放平台，凭据由调用方（service 层）从 settings 读取。
package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// OAuth 接口标识（错误定位）。
const (
	opOAuthToken = "oauth_token"
	opOAuthUser  = "oauth_user_info"
)

// OAuth 授权链接路径（页面端点，浏览器跳转）与令牌/用户信息端点。
const (
	pathAuthorize = "/open-apis/authen/v1/authorize"
	pathOAuthV2Token = "/open-apis/authen/v2/oauth/token"
	pathUserInfo     = "/open-apis/authen/v1/user_info"
)

// ErrOAuthFailed Lark OAuth 业务失败（换 token / 拉用户信息被开放平台拒绝）。
var ErrOAuthFailed = errors.New("Lark 授权失败")

// OAuthUserInfo 授权用户信息（user_info 接口解析结果，仅保留登录关联所需字段）。
type OAuthUserInfo struct {
	OpenID  string // 用户在应用下的 open_id（绑定主键）
	Name    string // 用户姓名（自动建号时作 DisplayName）
	Email   string // 邮箱（可能为空：用户未绑定/未授权邮箱时缺失）
	UserID  string // 企业内 user_id（可能为空）
}

// BuildAuthorizeURL 构建授权页链接（浏览器 302 目标）：app_id + redirect_uri + state。
// authorize 为页面端点，state 原样透传（CSRF 校验由调用方实现）。
func BuildAuthorizeURL(baseURL, appID, redirectURI, state string) string {
	q := url.Values{}
	q.Set("app_id", appID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	return strings.TrimSuffix(baseURL, "/") + pathAuthorize + "?" + q.Encode()
}

// ExchangeUserToken 授权码换 user_access_token（POST /open-apis/authen/v2/oauth/token）。
// 返回 token 明文与有效期；业务失败（code != 0 / error 字段）返回带原因的 ErrOAuthFailed。
func ExchangeUserToken(ctx context.Context, baseURL, appID, appSecret, code, redirectURI string) (string, error) {
	body, err := json.Marshal(map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     appID,
		"client_secret": appSecret,
		"code":          code,
		"redirect_uri":  redirectURI,
	})
	if err != nil {
		return "", fmt.Errorf("构造换 token 请求失败: %w", err)
	}
	b, err := oauthPost(ctx, baseURL+pathOAuthV2Token, body)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Code      int    `json:"code"`
		Error     string `json:"error"`
		ErrorDesc string `json:"error_description"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return "", fmt.Errorf("解析换 token 响应失败: %w（响应摘要: %s）", err, snippet(redactSecret(appSecret, string(b))))
	}
	if parsed.AccessToken == "" {
		reason := parsed.ErrorDesc
		if reason == "" {
			reason = parsed.Error
		}
		if parsed.Code != 0 {
			reason = fmt.Sprintf("code=%d %s", parsed.Code, reason)
		}
		return "", fmt.Errorf("%w: 换取用户令牌被拒绝（%s）", ErrOAuthFailed, strings.TrimSpace(reason))
	}
	return parsed.AccessToken, nil
}

// GetAuthUserInfo 拉取授权用户信息（GET /open-apis/authen/v1/user_info，Bearer user_access_token）。
// open_id 缺失视为业务失败（绑定主键不可缺）。
func GetAuthUserInfo(ctx context.Context, baseURL, userAccessToken string) (*OAuthUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(baseURL, "/")+pathUserInfo, nil)
	if err != nil {
		return nil, fmt.Errorf("构造用户信息请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+userAccessToken)
	resp, err := (&http.Client{Timeout: defaultTimeout}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 Lark 用户信息失败: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("读取 Lark 用户信息响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Lark 用户信息接口返回非成功状态 %d: %s", resp.StatusCode, snippet(string(b)))
	}
	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			OpenID  string `json:"open_id"`
			UserID  string `json:"user_id"`
			Name    string `json:"name"`
			Email   string `json:"email"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil, fmt.Errorf("解析 Lark 用户信息响应失败: %w（响应摘要: %s）", err, snippet(string(b)))
	}
	if parsed.Code != 0 {
		return nil, fmt.Errorf("%w: 获取用户信息失败: code=%d, msg=%s", ErrOAuthFailed, parsed.Code, parsed.Msg)
	}
	if parsed.Data.OpenID == "" {
		return nil, fmt.Errorf("%w: 用户信息缺少 open_id（响应摘要: %s）", ErrOAuthFailed, snippet(string(b)))
	}
	return &OAuthUserInfo{
		OpenID: parsed.Data.OpenID,
		Name:   parsed.Data.Name,
		Email:  parsed.Data.Email,
		UserID: parsed.Data.UserID,
	}, nil
}

// oauthPost JSON POST 通用封装（换 token 专用：无需 Bearer，错误文本对 app_secret 脱敏）。
func oauthPost(ctx context.Context, u string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造 OAuth 请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := (&http.Client{Timeout: defaultTimeout}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 Lark OAuth 接口失败: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("读取 Lark OAuth 响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Lark OAuth 接口返回非成功状态 %d: %s", resp.StatusCode, snippet(string(b)))
	}
	return b, nil
}

// redactSecret 将 secret 替换为 ***（密钥可能被错误响应回显，防泄漏）。
func redactSecret(secret, s string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "***")
}
