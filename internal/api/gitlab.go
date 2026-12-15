package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
)

// GitLab webhook 入向同步（M4-3）。不走 session/PAT 鉴权：路由仍经全局 Auth 中间件
//（匿名不拒绝，仅解析身份），本 handler 不依赖身份，改校验 X-Gitlab-Token 头 ==
// gitlab.webhook_secret（未配置 secret → 401，见 gitlabsync.go 文件头的事件语义）。
// HTTP 层审计由 Audit 中间件统一落（action=gitlab.webhook），业务级审计（建缺陷/回流评论/
// 状态迁移）在 service 落 gitlab.sync.*。

// ReceiveGitlabWebhook POST /api/v1/webhooks/gitlab：接收 GitLab 事件载荷并交给同步服务
// 处理。业务级忽略（幂等/非映射项目/自回流）返回 200；落库失败 500（GitLab 按重试策略重投）。
func (s *Server) ReceiveGitlabWebhook(c *gin.Context) {
	if s.GitlabSync == nil || !s.GitlabSync.WebhookAuthorized(c.GetHeader("X-Gitlab-Token")) {
		c.JSON(http.StatusUnauthorized, Error{Message: "GitLab webhook 未授权（X-Gitlab-Token 缺失或不匹配）"})
		return
	}
	var event gitlab.WebhookEvent
	if err := c.ShouldBindJSON(&event); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "事件载荷格式错误（须为合法 JSON，时间字段为 ISO8601）"})
		return
	}
	if err := s.GitlabSync.HandleEvent(&event); err != nil {
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "ok"})
}
