// Package migrations 内嵌 golang-migrate 格式的 SQL 迁移文件（*.up.sql / *.down.sql），
// 服务启动时由 internal/store.Migrate 自动执行。
package migrations

import "embed"

// FS 暴露全部迁移 SQL 文件（位于本包目录根部）。
//
//go:embed *.sql
var FS embed.FS
