// Package web 内嵌前端构建产物（web/dist），实现单二进制交付。
// dist 由 make build（vite build）产出；未构建前端时仅含 .placeholder 占位，
// 服务仍可编译启动（页面 404，API 不受影响）。
package web

import "embed"

// Dist 前端静态资源（内嵌 web/dist 目录）。
//
//go:embed all:dist
var Dist embed.FS
