// Package migrations 内嵌 SQL 迁移文件，避免运行时依赖文件路径。
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
