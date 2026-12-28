package store

import (
	"path/filepath"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

func TestWatchPlanMigrationAndSnowflakeIDs(t *testing.T) {
	db, err := Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "watch.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.Raw("SELECT version FROM schema_migrations").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	if version != 31 {
		t.Fatalf("version=%d want 31", version)
	}
	plan := WatchPlan{ProjectID: 1, AgentID: 2, TestEnvID: 3, Name: "night", TriggerType: "cron", ScheduleType: "cron", CronExpression: "0 0 * * *", Timezone: "UTC", WorkerLabelsJSON: "[]", QualityGate: true, CreatedBy: 1, CreatorPrincipalJSON: `{"user_id":1,"source":"web","session_id":"s"}`}
	if err := db.Create(&plan).Error; err != nil {
		t.Fatal(err)
	}
	run := WatchRun{WatchPlanID: plan.ID, ProjectID: 1, AgentID: 2, TriggerType: "cron", EventKey: "e1", Status: "queued", InputJSON: "{}", EvidenceJSON: "[]", StableVersion: 1, CreatedBy: 1}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	if plan.ID == 0 || run.ID == 0 {
		t.Fatal("watch models must generate snowflake IDs")
	}
	m, err := newMigrator(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"watch_runs", "watch_plans"} {
		if db.Migrator().HasTable(table) {
			t.Errorf("%s survived down migration", table)
		}
	}
}
