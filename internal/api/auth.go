package api

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// Login POST /api/v1/auth/login：校验 bcrypt 密码后签发 HttpOnly 会话 cookie。
func (s *Server) Login(c *gin.Context) {
	var req LoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.Username == "" || req.Password == nil || *req.Password == "" {
		c.JSON(http.StatusBadRequest, Error{Message: "用户名与密码不能为空"})
		return
	}
	user, token, err := s.Auth.Login(req.Username, *req.Password)
	if err != nil {
		if errors.Is(err, service.ErrInvalidCredentials) {
			c.JSON(http.StatusUnauthorized, Error{Message: err.Error()})
			return
		}
		s.internalError(c, err)
		return
	}
	// 登录响应带身份权限（前端登录即拿到 identity_permissions 用于界面收窄，无需等 /auth/me）
	perms, err := s.Auth.JobRolePermissionsOf(user.JobRole)
	if err != nil {
		s.internalError(c, err)
		return
	}
	info := userInfoOf(user)
	info.IdentityPermissions = identityPermissionsPtr(perms)
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(middleware.SessionCookie, token, int(service.SessionTTL.Seconds()), "/", "", false, true)
	c.JSON(http.StatusOK, info)
}

// Logout POST /api/v1/auth/logout：删除服务端 session 并清除 cookie。
func (s *Server) Logout(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	token, _ := c.Cookie(middleware.SessionCookie)
	if err := s.Auth.Logout(token); err != nil {
		s.internalError(c, err)
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(middleware.SessionCookie, "", -1, "/", "", false, true)
	c.Status(http.StatusNoContent)
}

// ChangePassword POST /api/v1/auth/password：验证旧密码后修改本人密码。
// web 会话来源保留当前会话（其余吊销）；PAT 来源无 cookie 会话，传空串由 service 吊销全部
// web 会话（PAT 本身保留）。
func (s *Server) ChangePassword(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req ChangePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.OldPassword == nil || *req.OldPassword == "" || req.NewPassword == nil || *req.NewPassword == "" {
		c.JSON(http.StatusBadRequest, Error{Message: "旧密码与新密码不能为空"})
		return
	}
	token, _ := c.Cookie(middleware.SessionCookie)
	id := middleware.GetIdentity(c)
	if err := s.Auth.ChangePassword(id.UserID, *req.OldPassword, *req.NewPassword, token); err != nil {
		if errors.Is(err, service.ErrOldPasswordMismatch) || errors.Is(err, service.ErrInvalidArgument) {
			c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
			return
		}
		s.internalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// GetMe GET /api/v1/auth/me：返回当前用户（session / PAT 双通道）。
// identity_permissions 透出身份上的权限配置（admin 不参与收窄但也透出原始值；无身份/未配置 null）。
func (s *Server) GetMe(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	id := middleware.GetIdentity(c)
	c.JSON(http.StatusOK, UserInfo{
		Id: store.ID(id.UserID), Username: id.Username, DisplayName: id.DisplayName, JobRole: id.JobRole, IsAdmin: id.IsAdmin,
		IdentityPermissions: identityPermissionsPtr(id.JobRolePermissions),
	})
}

const (
	larkOAuthStateCookie       = "litmus_lark_oauth_state"
	larkOAuthStateCookiePath   = "/api/v1/auth/lark"
	larkOAuthStateCookieMaxAge = 600
)

// LarkConfig GET /api/v1/auth/lark/config：Lark 登录可用性探测（登录页据此显示/隐藏按钮）。
func (s *Server) LarkConfig(c *gin.Context) {
	c.JSON(http.StatusOK, LarkAuthConfig{Enabled: s.LarkAuth.Enabled()})
}

// LarkStart GET /api/v1/auth/lark/start：生成签名 state 并 302 到 Lark 授权页。
// 未启用（缺回调地址或凭据）404。
func (s *Server) LarkStart(c *gin.Context) {
	authURL, err := s.LarkAuth.Start(c.Request.Context())
	if err != nil {
		if errors.Is(err, service.ErrLarkNotEnabled) {
			c.JSON(http.StatusNotFound, Error{Message: err.Error()})
			return
		}
		s.internalError(c, err)
		return
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		s.internalError(c, err)
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(larkOAuthStateCookie, parsed.Query().Get("state"), larkOAuthStateCookieMaxAge, larkOAuthStateCookiePath, "", false, true)
	c.Redirect(http.StatusFound, authURL)
}

// LarkCallback GET /api/v1/auth/lark/callback：Lark 授权后浏览器顶层导航回调。
// 浏览器端点不走 JSON：成功 Set-Cookie 后 302 回平台首页；任何失败统一 302 登录页
// 并带 lark_error 分类参数（前端映射文案），避免错误细节经 URL 泄露。
func (s *Server) LarkCallback(c *gin.Context, params LarkCallbackParams) {
	const errRedirect = "/login?lark_error="
	if params.Error != nil && *params.Error != "" {
		c.Redirect(http.StatusFound, errRedirect+"lark_failed")
		return
	}
	code, state := params.Code, params.State
	if code == nil || *code == "" {
		c.JSON(http.StatusBadRequest, Error{Message: "缺少授权码"})
		return
	}
	stateValue := derefLarkQuery(state)
	stateCookie, cookieErr := c.Cookie(larkOAuthStateCookie)
	if cookieErr != nil || stateValue == "" || stateCookie != stateValue {
		c.Redirect(http.StatusFound, errRedirect+"invalid_state")
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(larkOAuthStateCookie, "", -1, larkOAuthStateCookiePath, "", false, true)
	_, token, err := s.LarkAuth.HandleCallback(c.Request.Context(), *code, stateValue)
	if err != nil {
		c.Redirect(http.StatusFound, errRedirect+larkErrorKind(err))
		return
	}
	// 登录成功：签发与密码登录同一套 HttpOnly 会话 cookie，302 回首页
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(middleware.SessionCookie, token, int(service.SessionTTL.Seconds()), "/", "", false, true)
	c.Redirect(http.StatusFound, "/")
}

// larkErrorKind 服务错误 → 回调重定向的 lark_error 分类参数。
func larkErrorKind(err error) string {
	switch {
	case errors.Is(err, service.ErrLarkStateInvalid):
		return "invalid_state"
	case errors.Is(err, service.ErrLarkAccountConflict):
		return "account_conflict"
	default:
		return "lark_failed"
	}
}

// derefLarkQuery 可选 query 参数转 string（nil → ""）。
func derefLarkQuery(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func userInfoOf(u *store.User) UserInfo {
	return UserInfo{Id: store.ID(u.ID), Username: u.Username, DisplayName: u.DisplayName, JobRole: u.JobRole, IsAdmin: u.IsAdmin}
}

// identityPermissionsPtr 身份权限数组转指针（空/nil → nil，JSON 序列化为 null，与「未配置=不限制」语义一致）。
func identityPermissionsPtr(perms []string) *[]string {
	if len(perms) == 0 {
		return nil
	}
	return &perms
}

// ListSessions GET /api/v1/sessions：会话列表（仅全局管理员；按登录时间倒序）。
// 权限判定在 service 层（RequireAdmin），handler 只做错误映射与视图组装；
// is_current 标记请求者的当前会话（PAT 来源恒 false）。
func (s *Server) ListSessions(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	views, err := s.Auth.ListSessions(middleware.GetIdentity(c))
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]SessionInfo, 0, len(views))
	for _, v := range views {
		out = append(out, SessionInfo{
			Id: v.ID, Username: v.Username, DisplayName: v.DisplayName, JobRole: v.JobRole,
			CreatedAt: v.CreatedAt, ExpiresAt: v.ExpiresAt, IsCurrent: v.IsCurrent,
		})
	}
	c.JSON(http.StatusOK, out)
}

// DeleteSession DELETE /api/v1/sessions/{sessionId}：踢下线（仅全局管理员）。
// sessionID 格式非法 400 / 不存在 404 / 踢当前会话 409（文案提示用退出登录）。
func (s *Server) DeleteSession(c *gin.Context, sessionId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	if err := s.Auth.DeleteSession(middleware.GetIdentity(c), sessionId); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}
