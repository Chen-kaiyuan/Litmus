// Package store 封装数据访问：GORM 连接初始化与 SQL 迁移执行。
// SQLite 使用 modernc.org/sqlite（纯 Go 无 CGO，可交叉编译单二进制），默认开启 WAL。
package store

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

// Open 按配置初始化 GORM 连接，并做连通性检查。
func Open(cfg config.DatabaseConfig) (*gorm.DB, error) {
	var dialector gorm.Dialector
	switch cfg.Type {
	case "sqlite":
		// busy_timeout / foreign_keys 是连接级 PRAGMA，必须挂在 DSN 上，
		// 连接池内每个新连接才会生效（WAL 为库级持久属性，见下方 Exec）。
		// _txlock=immediate：事务 BEGIN 即取写锁（而非默认 deferred 的读锁）——
		// M5-3 起通知 goroutine 异步写审计与业务事务并发，deferred 事务在升级写锁时
		// 遇到其他活跃写者会立即 SQLITE_BUSY（busy_timeout 不覆盖该死锁型冲突）；
		// immediate 把写写竞争变为纯排队（busy_timeout 等待生效）。WAL 读不受影响。
		dsn := fmt.Sprintf("%s?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate", cfg.SQLitePath)
		dialector = sqlite.Open(dsn)
	case "postgres":
		// 现有迁移使用 TIMESTAMP（无时区）；非 UTC 进程会改变时间写入/读取后的比较语义。
		year := time.Now().Year()
		for _, month := range []time.Month{time.January, time.July} {
			_, offset := time.Date(year, month, 1, 0, 0, 0, 0, time.Local).Zone()
			if offset != 0 {
				return nil, errors.New("PostgreSQL 模式要求进程使用 UTC 时区，请设置 TZ=UTC")
			}
		}
		dialector = postgres.Open(cfg.PostgresDSN)
	default:
		return nil, fmt.Errorf("不支持的数据库类型 %q", cfg.Type)
	}

	db, err := gorm.Open(dialector, &gorm.Config{})
	if err != nil {
		return nil, fmt.Errorf("打开数据库: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("获取底层连接: %w", err)
	}
	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("数据库连通性检查失败: %w", err)
	}

	if cfg.Type == "sqlite" {
		if err := db.Exec("PRAGMA journal_mode=WAL").Error; err != nil {
			return nil, fmt.Errorf("开启 SQLite WAL 失败: %w", err)
		}
		slog.Info("SQLite 已就绪", "path", cfg.SQLitePath, "journal_mode", "WAL")
	}
	return db, nil
}
