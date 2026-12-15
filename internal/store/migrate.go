package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/migrations"
)

// Migrate 使用 golang-migrate 引擎执行内嵌迁移文件（migrations/*.sql），幂等可重复执行。
func Migrate(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("获取底层连接: %w", err)
	}

	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("读取内嵌迁移文件: %w", err)
	}

	drv := &sqlDriver{db: sqlDB, pg: db.Dialector != nil && db.Dialector.Name() == "postgres"}
	m, err := migrate.NewWithInstance("iofs", src, "litmus", drv)
	if err != nil {
		return fmt.Errorf("初始化迁移器: %w", err)
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("执行迁移: %w", err)
	}
	return nil
}

// sqlDriver 实现 golang-migrate 的 database.Driver 接口，直接桥接 database/sql 连接。
//
// 说明：官方 database/sqlite 驱动绑定 mattn/go-sqlite3（CGO），与"纯 Go 无 CGO"目标冲突，
// 故自实现驱动；schema_migrations 表结构与官方约定一致，后续可无缝切回官方驱动/CLI。
type sqlDriver struct {
	db *sql.DB
	pg bool
}

var _ database.Driver = (*sqlDriver)(nil)

func (d *sqlDriver) Open(url string) (database.Driver, error) { return d, nil }

func (d *sqlDriver) Close() error { return d.db.Close() }

// SQLite 自带单写者锁，迁移在进程内启动时串行执行，无需额外锁。
func (d *sqlDriver) Lock() error   { return nil }
func (d *sqlDriver) Unlock() error { return nil }

func (d *sqlDriver) Run(r io.Reader) error {
	buf, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if _, err := d.db.Exec(string(buf)); err != nil {
		return err
	}
	return nil
}

func (d *sqlDriver) SetVersion(version int, dirty bool) error {
	if err := d.ensureTable(); err != nil {
		return err
	}
	if _, err := d.db.Exec("DELETE FROM schema_migrations"); err != nil {
		return err
	}
	var err error
	if d.pg {
		_, err = d.db.Exec("INSERT INTO schema_migrations (version, dirty) VALUES ($1, $2)", version, dirty)
	} else {
		_, err = d.db.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (?, ?)", version, dirty)
	}
	return err
}

func (d *sqlDriver) Version() (version int, dirty bool, err error) {
	if err := d.ensureTable(); err != nil {
		return 0, false, err
	}
	err = d.db.QueryRow("SELECT version, dirty FROM schema_migrations LIMIT 1").Scan(&version, &dirty)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// 未应用过任何迁移（golang-migrate 约定：返回 NilVersion 且不返回错误）
		return database.NilVersion, false, nil
	case err != nil:
		return 0, false, err
	}
	return version, dirty, nil
}

// Drop 清空数据库（仅 migrate CLI drop 命令会调用，服务内迁移流程不触发）。
func (d *sqlDriver) Drop() error {
	return errors.New("drop 操作暂不支持")
}

// ensureTable 保证版本记录表存在（与 golang-migrate 官方表结构一致）。
func (d *sqlDriver) ensureTable() error {
	_, err := d.db.Exec("CREATE TABLE IF NOT EXISTS schema_migrations (version bigint NOT NULL, dirty boolean NOT NULL)")
	return err
}
