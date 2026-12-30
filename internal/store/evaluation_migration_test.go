package store

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/migrations"
)

func TestEvaluationMigrationPortableAndReversible(t *testing.T) {
	up, err := migrations.FS.ReadFile("000028_evaluation.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(string(up)), "BIGTEXT") {
		t.Fatal("evaluation migration must use portable TEXT")
	}
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "evaluation.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.Raw("SELECT version FROM schema_migrations").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	if version != 35 {
		t.Fatalf("version=%d want 35", version)
	}
	for _, table := range []string{"eval_sets", "eval_set_versions", "eval_items", "eval_runs", "eval_results"} {
		if !db.Migrator().HasTable(table) {
			t.Errorf("missing %s", table)
		}
	}
	m, err := newMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-7); err != nil {
		t.Fatalf("down 000033 through 000029: %v", err)
	}
	if err := m.Migrate(27); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"eval_results", "eval_runs", "eval_items", "eval_set_versions", "eval_sets"} {
		if db.Migrator().HasTable(table) {
			t.Errorf("%s should be dropped by down migration", table)
		}
	}
}
