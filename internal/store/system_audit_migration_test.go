package store

import (
	"path/filepath"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

func TestSystemAuditMigrationPreservesLegacyRows(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "audit.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	legacy := AuditLog{Method: "GET", Path: "/legacy", StatusCode: 200, Action: "legacy"}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if legacy.ProjectID != nil {
		t.Fatal("legacy project_id must remain NULL")
	}
	for _, column := range []string{"project_id", "request_id"} {
		if !hasTableColumn(t, db, "audit_logs", column) {
			t.Fatalf("missing audit_logs.%s", column)
		}
	}
	m, err := newMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"project_id", "request_id"} {
		if hasTableColumn(t, db, "audit_logs", column) {
			t.Fatalf("%s survived down migration", column)
		}
	}
}
