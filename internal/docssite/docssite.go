// Package docssite 内嵌开发者文档站：
//   - GET /docs  开发者文档页（MCP 配置指南 + 服务端渲染的 REST API 文档）
//
// OpenAPI 规范（api/openapi.yaml 单一来源，Makefile docs-spec 刷新拷贝件）在服务端
// 解析并渲染为 HTML（apirender.go，左目录 + 端点双栏 + 嵌套字段卡片），注入页面后无任何前端渲染
// 依赖——不提供 /openapi.yaml 下载端点，规范文件不出服务边界。
//
// 公开访问（不挂 Auth 中间件）：页面只含接口结构与使用指南，无业务数据。
package docssite

import (
	"embed"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

//go:embed assets
var assets embed.FS

// docsPlaceholder 页面模板中的 API 文档注入占位符。
const docsPlaceholder = `<!--__API_DOCS__-->`

var (
	docsHTMLOnce sync.Once
	docsHTML     string
)

// renderDocsHTMLCached 规范渲染为文档 HTML（进程内一次，sync.Once 缓存）。
func renderDocsHTMLCached() string {
	docsHTMLOnce.Do(func() {
		raw, err := assets.ReadFile("assets/openapi.yaml")
		if err != nil {
			docsHTML = `<p style="color:#dc2626">内嵌规范缺失</p>`
			return
		}
		docsHTML = renderDocsHTML(raw)
	})
	return docsHTML
}

// Register 挂载文档站路由（需在 SPA fallback 之前注册——gin 精确路由优先于 NoRoute）。
func Register(r *gin.Engine) {
	r.GET("/docs", func(c *gin.Context) {
		page, err := assets.ReadFile("assets/index.html")
		if err != nil {
			c.String(http.StatusInternalServerError, "文档页缺失")
			return
		}
		rendered := strings.Replace(string(page), docsPlaceholder, renderDocsHTMLCached(), 1)
		c.Header("Cache-Control", "no-cache") // HTML 页每次 revalidate，确保发版后浏览器立即拉新
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(rendered))
	})
}
