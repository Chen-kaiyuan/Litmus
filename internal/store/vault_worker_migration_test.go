package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

func TestVaultWorkerMigrationAndSnowflakeIDs(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "vault.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"vault_secrets", "vault_secret_grants", "workers", "security_audit_logs"} {
		if !db.Migrator().HasTable(table) {
			t.Errorf("missing %s", table)
		}
	}
	for _, column := range []string{"description", "rotation_interval_days"} {
		if !hasTableColumn(t, db, "vault_secrets", column) {
			t.Errorf("missing vault_secrets.%s", column)
		}
	}
	user := User{Username: "vault-admin", PasswordHash: "x", DisplayName: "Vault Admin"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	project := Project{Name: "Vault Project", Code: "VAULT", ImpactEnds: ImpactEndList{}, CreatedBy: user.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	secret := VaultSecret{ProjectID: project.ID, Name: "s", Type: "bearer", Scope: "private", AllowedPatternsJSON: "[]", HeaderName: "Authorization", Ciphertext: "c", Version: 1, LastRotatedAt: &now, CreatedBy: user.ID}
	if err := db.Create(&secret).Error; err != nil {
		t.Fatal(err)
	}
	worker := Worker{ProjectID: project.ID, Name: "w", RegistrationTokenHash: "hash", Status: "pending", UpgradeStatus: "idle", CreatedBy: user.ID}
	if err := db.Create(&worker).Error; err != nil {
		t.Fatal(err)
	}
	if secret.ID == 0 || worker.ID == 0 {
		t.Fatal("vault and worker models must generate snowflake IDs")
	}
	m, err := newMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-6); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"vault_secrets", "vault_secret_grants", "workers", "security_audit_logs"} {
		if db.Migrator().HasTable(table) {
			t.Errorf("%s survived down migration", table)
		}
	}
}
