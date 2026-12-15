package middleware

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

// SessionCookie 会话 cookie 名（HttpOnly，仅此名称会被解析为登录态）。
const SessionCookie = "litmus_session"

const identityKey = "litmus_identity"

// Auth 鉴权中间件（双通道）：Authorization: Bearer <PAT> 优先，其次 session cookie。
// 仅解析身份、不拒绝匿名请求（公开接口如 /health 匿名放行）；
// 但显式携带了 Authorization 且 PAT 无效（不存在/已吊销/格式非法）时立即 401——
// 主动出示的凭证校验失败宁可拒绝，不做匿名降级。
func Auth(svc *service.AuthService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if h := c.GetHeader("Authorization"); h != "" {
			token, ok := strings.CutPrefix(h, "Bearer ")
			if !ok || token == "" {
				AbortUnauthorized(c)
				return
			}
			id, err := svc.ResolvePAT(token)
			if err != nil {
				slog.Error("解析 PAT 失败", "err", err)
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "服务器内部错误"})
				return
			}
			if id == nil {
				AbortUnauthorized(c)
				return
			}
			SetIdentity(c, id)
			c.Next()
			return
		}
		if token, err := c.Cookie(SessionCookie); err == nil && token != "" {
			id, err := svc.ResolveSession(token)
			if err != nil {
				slog.Error("解析会话失败", "err", err)
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "服务器内部错误"})
				return
			}
			if id != nil {
				SetIdentity(c, id)
			}
		}
		c.Next()
	}
}

// SetIdentity 将解析出的身份挂到请求上下文。
func SetIdentity(c *gin.Context, id *service.Identity) { c.Set(identityKey, id) }

// GetIdentity 读取请求身份，未认证返回 nil。
func GetIdentity(c *gin.Context) *service.Identity {
	v, ok := c.Get(identityKey)
	if !ok {
		return nil
	}
	id, _ := v.(*service.Identity)
	return id
}

// RequireIdentity 受保护接口的入口校验：无身份时写 401 并返回 false。
func RequireIdentity(c *gin.Context) bool {
	if GetIdentity(c) == nil {
		AbortUnauthorized(c)
		return false
	}
	return true
}

// AbortUnauthorized 以 401 拒绝请求（统一文案与 Error 结构）。
func AbortUnauthorized(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": "未登录或凭证无效"})
}

// RequireScope scope 校验钩子（MR-3 接入角色/项目权限矩阵时逐路由启用，本期只留接入点）。
// 规则：session 身份不受 PAT scope 约束（其权限走角色矩阵）；PAT scope 为空默认全开。
func RequireScope(resource, action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := GetIdentity(c)
		if id == nil {
			AbortUnauthorized(c)
			return
		}
		if !service.CheckScope(id.Scopes, resource, action) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": "令牌权限不足"})
			return
		}
		c.Next()
	}
}
