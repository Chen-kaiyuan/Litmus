package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/harness"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"github.com/Chen-kaiyuan/Litmus/migrations"
)

var postgresControlTables = []string{
	"agent_session_files", "pending_actions", "agent_events", "agent_runs",
	"agent_sessions", "agent_versions", "agents",
}
var postgresSessionInstructionTables = []string{"agent_session_instructions"}

var postgresSkillTables = []string{
	"agent_skill_mounts", "skill_versions", "skills", "skill_market_versions", "skill_market_entries",
}

var postgresEvaluationTables = []string{
	"eval_results", "eval_runs", "eval_items", "eval_set_versions", "eval_sets",
}

var postgresIterationTables = []string{"iteration_results", "iteration_rounds", "iteration_tasks"}
var postgresVaultWorkerTables = []string{"security_audit_logs", "vault_secret_grants", "vault_secrets", "workers"}
var postgresWatchPlanTables = []string{"watch_runs", "watch_plans"}

func TestPostgresRejectsNonUTCProcessTimezone(t *testing.T) {
	previousLocal := time.Local
	time.Local = time.FixedZone("UTC+8", 8*60*60)
	t.Cleanup(func() { time.Local = previousLocal })

	db, err := store.Open(config.DatabaseConfig{Type: "postgres", PostgresDSN: "invalid-dsn"})
	if db != nil {
		t.Fatal("non-UTC PostgreSQL initialization returned a database handle")
	}
	if err == nil || !strings.Contains(err.Error(), "TZ=UTC") {
		t.Fatalf("non-UTC PostgreSQL initialization error=%v, want explicit TZ=UTC requirement", err)
	}
}

func TestAgentPostgresDedicatedSchemaGuard(t *testing.T) {
	for _, test := range []struct {
		name   string
		schema string
	}{
		{name: "public", schema: "public"},
		{name: "role shadowing schema", schema: "litmus_release_test"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := verifyPostgresDedicatedSchema(test.schema)
			if test.schema == "public" && err != nil {
				t.Fatalf("public schema was rejected: %v", err)
			}
			if test.schema != "public" {
				if err == nil {
					t.Fatal("non-public current_schema was accepted")
				}
				if strings.Contains(err.Error(), test.schema) {
					t.Fatal("schema rejection error should not repeat connection-specific names")
				}
			}
		})
	}
}

func verifyPostgresDedicatedSchema(currentSchema string) error {
	if currentSchema != "public" {
		return errors.New("refusing PostgreSQL access: current_schema() must be public")
	}
	return nil
}

func currentPostgresSchema(db *gorm.DB) string {
	var currentSchema string
	if err := db.Raw("SELECT current_schema()").Scan(&currentSchema).Error; err != nil {
		return ""
	}
	return currentSchema
}

func verifyPostgresDedicatedTarget(db *gorm.DB) error {
	if err := verifyPostgresDedicatedSchema(currentPostgresSchema(db)); err != nil {
		return err
	}
	var existing int64
	if err := db.Raw(`SELECT count(*) FROM pg_catalog.pg_class AS relations
		JOIN pg_catalog.pg_namespace AS namespaces ON namespaces.oid = relations.relnamespace
		WHERE namespaces.nspname = current_schema() AND NOT EXISTS (
			SELECT 1 FROM pg_catalog.pg_namespace WHERE oid = pg_catalog.pg_my_temp_schema()
			AND nspname = current_schema())`).Scan(&existing).Error; err != nil {
		return fmt.Errorf("verify empty current PostgreSQL schema: %w", err)
	}
	if existing != 0 {
		return fmt.Errorf("refusing non-empty database: current schema contains %d relations", existing)
	}
	return nil
}

type postgresFixture struct {
	db        *gorm.DB
	project   store.Project
	module    store.Module
	version   store.AgentVersion
	session   store.AgentSession
	run       *store.AgentRun
	requester *service.Identity
	approver  *service.Identity
	snapshot  service.ApprovalSnapshot
	runs      *service.AgentRunService
	actions   *service.PendingActionService
	events    *service.AgentEventService
}

type postgresGatewayResolver struct {
	gateway *modelgateway.Mock
}

func (r postgresGatewayResolver) ResolvePinned(snapshot modelgateway.RuntimeSnapshot) (modelgateway.ResolvedRuntime, error) {
	return modelgateway.ResolvedRuntime{
		Gateway: r.gateway, Snapshot: snapshot, CredentialSHA256: "postgres-test-credential-sha256",
	}, nil
}

func TestAgentPostgresReleaseGate(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("LITMUS_TEST_POSTGRES_DSN"))
	required := os.Getenv("LITMUS_REQUIRE_POSTGRES") == "1"
	if dsn == "" {
		if required {
			t.Fatal("LITMUS_REQUIRE_POSTGRES=1 requires LITMUS_TEST_POSTGRES_DSN; release gate is not satisfied")
		}
		t.Skip("SKIP: dedicated PostgreSQL is not configured; release gate remains BLOCKED")
	}
	if os.Getenv("LITMUS_TEST_POSTGRES_DEDICATED") != "1" {
		t.Fatal("refusing PostgreSQL access: set LITMUS_TEST_POSTGRES_DEDICATED=1 only for a disposable, dedicated empty database")
	}

	db, err := store.Open(config.DatabaseConfig{Type: "postgres", PostgresDSN: dsn})
	if err != nil {
		t.Fatal("cannot connect to the dedicated PostgreSQL database (connection details redacted)")
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal("cannot obtain the dedicated PostgreSQL connection pool")
	}
	if err := verifyPostgresDedicatedTarget(db); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("dedicated PostgreSQL schema safety check failed: %v", err)
	}
	sqlDB.SetMaxOpenConns(64)
	sqlDB.SetMaxIdleConns(16)

	t.Cleanup(func() {
		if err := verifyPostgresDedicatedSchema(currentPostgresSchema(db)); err != nil {
			t.Errorf("refusing cleanup after schema changed: %v", err)
		} else {
			var tables []string
			if err := db.Raw(`SELECT relations.relname FROM pg_catalog.pg_class AS relations
				JOIN pg_catalog.pg_namespace AS namespaces ON namespaces.oid = relations.relnamespace
				WHERE namespaces.nspname = current_schema() AND relations.relkind IN ('r', 'p')
				ORDER BY relations.relname`).Scan(&tables).Error; err != nil {
				t.Errorf("list dedicated test tables for cleanup: %v", err)
			} else {
				for _, table := range tables {
					if _, err := sqlDB.Exec("DROP TABLE IF EXISTS " + quotePostgresIdentifier(table) + " CASCADE"); err != nil {
						t.Errorf("drop dedicated test table %s: %v", table, err)
					}
				}
			}
		}
		_ = sqlDB.Close()
	})

	if err := store.Migrate(db); err != nil {
		t.Fatalf("initial production migration to 35: %v", err)
	}
	runPostgres35Down(t, db)
	runPostgres34Down(t, db)
	runPostgres33Down(t, db)
	runPostgres32Down(t, db)
	runPostgres31Down(t, db)
	runPostgres30Down(t, db)
	runPostgres29Down(t, db)
	runPostgres28Down(t, db)
	runPostgres27Down(t, db)
	runPostgres26Down(t, db)
	runPostgres25Down(t, db)
	legacy := seedPostgresLegacyFixture(t, db)
	if err := store.Migrate(db); err != nil {
		t.Fatalf("execute production migration path through 000035: %v", err)
	}
	assertPostgresVersion(t, db, 35)
	assertPostgresLegacyRow(t, db, legacy)
	var enabled int64
	if err := db.Raw("SELECT count(*) FROM projects WHERE case_designer_enabled = TRUE").Scan(&enabled).Error; err != nil {
		t.Fatal(err)
	}
	if enabled != 0 {
		t.Fatalf("existing projects must default to disabled, enabled=%d", enabled)
	}

	t.Run("principal and runtime fields stay in control plane", func(t *testing.T) {
		fixture := newPostgresFixture(t, db, service.SourceWeb)
		var locations []struct {
			TableName  string `gorm:"column:table_name"`
			ColumnName string `gorm:"column:column_name"`
		}
		if err := db.Raw(`SELECT table_name, column_name FROM information_schema.columns
			WHERE table_schema = current_schema() AND column_name IN
			('principal_json', 'model_runtime_snapshot', 'credential_sha256', 'decision_principal_json')
			ORDER BY table_name, column_name`).Scan(&locations).Error; err != nil {
			t.Fatal(err)
		}
		allowedLocations := map[string]string{
			"agent_runs.principal_json":               "agent_runs",
			"agent_runs.model_runtime_snapshot":       "agent_runs",
			"agent_runs.credential_sha256":            "agent_runs",
			"pending_actions.decision_principal_json": "pending_actions",
		}
		if len(locations) != len(allowedLocations) {
			t.Fatalf("control-plane field locations=%v, want exactly %d", locations, len(allowedLocations))
		}
		for _, location := range locations {
			key := location.TableName + "." + location.ColumnName
			if _, ok := allowedLocations[key]; !ok {
				t.Errorf("control-plane field leaked to %s", key)
			}
		}
		var stored store.AgentRun
		if err := db.First(&stored, fixture.run.ID).Error; err != nil {
			t.Fatal(err)
		}
		var principal map[string]any
		if err := json.Unmarshal([]byte(stored.PrincipalJSON), &principal); err != nil {
			t.Fatal(err)
		}
		if len(principal) != 3 || principal["session_id"] == "" || principal["source"] != service.SourceWeb {
			t.Fatalf("unexpected PrincipalRef keys: %#v", principal)
		}
		for _, forbidden := range []string{"cookie", "password", "token_hash", "api_key", "scopes", "permissions"} {
			if strings.Contains(strings.ToLower(stored.PrincipalJSON), forbidden) || strings.Contains(strings.ToLower(stored.ModelRuntimeSnapshot), forbidden) {
				t.Errorf("control-plane snapshot contains forbidden field %q", forbidden)
			}
		}
	})

	t.Run("v21 immutable config and execution environment gates", func(t *testing.T) {
		fixture := newPostgresFixture(t, db, service.SourceWeb)
		agents := service.NewAgentService(db)
		createdAgent, err := agents.CreateAgent(fixture.requester, service.AgentInput{
			ProjectID: fixture.project.ID, Kind: "case_designer", Name: "pg-v21-agent", Description: "immutable config gate",
			Version: service.AgentVersionInput{
				SystemPrompt: "PG immutable prompt", ModelID: fixture.version.ModelID,
				ToolPolicies: map[string]service.ToolPolicy{"get_case": service.PolicyAllow},
				MaxSteps:     12, MaxInputTokens: 12000, MaxOutputTokens: 2000, ContextTokens: 32000,
				SkillIDs: []int64{}, RAG: service.AgentRAGConfig{DocumentIDs: []int64{}, TopK: 4}, MCP: []service.AgentMCPConfig{},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		version, err := agents.GetAgentVersion(fixture.requester, createdAgent.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(version.ConfigSnapshot, "system_prompt") || version.SkillSnapshot == "" {
			t.Fatalf("missing aggregate snapshot: %+v", version)
		}
		env, err := agents.CreateEnv(fixture.requester, service.ExecutionEnvInput{ProjectID: fixture.project.ID, Name: "pg-ssh", EnvType: "ssh", Host: "localhost", ExecutorType: "ssh", VaultRef: "vault/litmus/pg"})
		if err != nil {
			t.Fatal(err)
		}
		sessions := service.NewAgentSessionService(db)
		created, err := sessions.Create(fixture.requester, service.CreateAgentSessionInput{AgentID: createdAgent.ID, TestEnvID: &env.ID, ClientRequestID: "pg-v21-env-session", PRDSource: "none"})
		if err != nil || created.TestEnvID == nil {
			t.Fatalf("create env session: %+v %v", created, err)
		}
		if _, err := agents.SetEnvArchived(fixture.requester, env.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := sessions.Create(fixture.requester, service.CreateAgentSessionInput{AgentID: createdAgent.ID, TestEnvID: &env.ID, ClientRequestID: "pg-v21-archived", PRDSource: "none"}); !errors.Is(err, service.ErrConflict) {
			t.Fatalf("archived env accepted: %v", err)
		}
		if err := agents.SetAgentEnabled(fixture.requester, createdAgent.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := sessions.Create(fixture.requester, service.CreateAgentSessionInput{AgentID: createdAgent.ID, ClientRequestID: "pg-v21-disabled", PRDSource: "none"}); !errors.Is(err, service.ErrConflict) {
			t.Fatalf("disabled agent accepted: %v", err)
		}
	})

	t.Run("sixteen concurrent event appends are serialized", func(t *testing.T) {
		fixture := newPostgresFixture(t, db, service.SourceWeb)
		events := service.NewAgentEventService(fixture.db)
		var baseline store.AgentSession
		if err := db.First(&baseline, fixture.session.ID).Error; err != nil {
			t.Fatal(err)
		}
		const workers = 16
		start := make(chan struct{})
		errs := make(chan error, workers)
		var wg sync.WaitGroup
		for worker := 0; worker < workers; worker++ {
			worker := worker
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs <- fixture.db.Transaction(func(tx *gorm.DB) error {
					_, err := events.Append(tx, service.AppendEventInput{
						SessionID: fixture.session.ID, Type: "postgres.concurrent", Payload: map[string]any{"worker": worker},
					})
					return err
				})
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Errorf("concurrent Append: %v", err)
			}
		}
		var persisted []store.AgentEvent
		if err := db.Where("session_id = ? AND type = ?", fixture.session.ID, "postgres.concurrent").Order("seq ASC").Find(&persisted).Error; err != nil {
			t.Fatal(err)
		}
		if len(persisted) != workers {
			t.Fatalf("events=%d, want %d", len(persisted), workers)
		}
		for index, event := range persisted {
			wantSeq := baseline.LastSeq + int64(index) + 1
			if event.Seq != wantSeq {
				t.Fatalf("event index %d has seq %d, want %d", index, event.Seq, wantSeq)
			}
		}
		var session store.AgentSession
		if err := db.First(&session, fixture.session.ID).Error; err != nil {
			t.Fatal(err)
		}
		if session.LastSeq != baseline.LastSeq+workers {
			t.Fatalf("last_seq=%d, want %d", session.LastSeq, baseline.LastSeq+workers)
		}
	})

	t.Run("competing approvals have one winner", func(t *testing.T) {
		fixture := newPostgresFixture(t, db, service.SourceWeb)
		action := fixture.requestPlan(t)
		secondApprover := newPostgresApprover(t, db)
		actors := []*service.Identity{fixture.approver, secondApprover}
		start := make(chan struct{})
		results := make(chan error, len(actors))
		var wg sync.WaitGroup
		for _, actor := range actors {
			actor := actor
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results <- fixture.actions.Decide(actor, action.ID, service.DecisionInput{
					Revision: action.Revision, ArgsSHA256: action.ArgsSHA256, Decision: "approved",
				})
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		succeeded, conflicts := 0, 0
		for err := range results {
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, service.ErrConflict):
				conflicts++
			default:
				t.Errorf("unexpected competing decision error: %v", err)
			}
		}
		if succeeded != 1 || conflicts != 1 {
			t.Fatalf("decision successes=%d conflicts=%d, want 1/1", succeeded, conflicts)
		}
		var approvedEvents int64
		if err := db.Model(&store.AgentEvent{}).Where("run_id = ? AND type = ?", fixture.run.ID, "approval.approved").Count(&approvedEvents).Error; err != nil {
			t.Fatal(err)
		}
		if approvedEvents != 1 {
			t.Fatalf("approval.approved events=%d, want 1", approvedEvents)
		}
	})

	for _, test := range []struct {
		name  string
		want  string
		close func(*testing.T, *postgresFixture, *store.PendingAction)
	}{
		{name: "cancel closes pending and approved", want: "superseded", close: func(t *testing.T, fixture *postgresFixture, _ *store.PendingAction) {
			if err := fixture.runs.Cancel(fixture.requester, fixture.session.ID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "timeout closes pending and approved", want: "expired", close: func(t *testing.T, fixture *postgresFixture, _ *store.PendingAction) {
			past := time.Now().Add(-time.Minute)
			if err := db.Model(&store.PendingAction{}).Where("run_id = ?", fixture.run.ID).Update("expires_at", &past).Error; err != nil {
				t.Fatal(err)
			}
			if err := fixture.actions.ExpirePending(time.Now()); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "follow up closes pending and approved", want: "superseded", close: func(t *testing.T, fixture *postgresFixture, approved *store.PendingAction) {
			if _, err := fixture.runs.Create(fixture.requester, service.CreateAgentRunInput{
				SessionID: fixture.session.ID, Input: "追问替代未执行动作", ClientRequestID: fmt.Sprintf("pg-follow-up-%d", store.NewID()),
				RevisionOfActionID: &approved.ID,
			}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newPostgresFixture(t, db, service.SourceWeb)
			approved, pending := fixture.approvedAndPendingCreates(t)
			test.close(t, fixture, approved)
			for _, action := range []*store.PendingAction{approved, pending} {
				var stored store.PendingAction
				if err := db.First(&stored, action.ID).Error; err != nil {
					t.Fatal(err)
				}
				if stored.Status != test.want {
					t.Errorf("action %d status=%q, want %q", action.ID, stored.Status, test.want)
				}
			}
			assertPostgresNoBusinessWrites(t, db, fixture.project.ID)
		})
	}

	t.Run("expired lease takeover increments fencing", func(t *testing.T) {
		fixture := newPostgresFixture(t, db, service.SourceWeb)
		oldExpiry := time.Now().Add(-time.Minute)
		if err := db.Model(&store.AgentRun{}).Where("id = ?", fixture.run.ID).Update("lease_expires_at", &oldExpiry).Error; err != nil {
			t.Fatal(err)
		}
		const competitors = 8
		start := make(chan struct{})
		results := make(chan []int64, competitors)
		errs := make(chan error, competitors)
		var wg sync.WaitGroup
		for index := 0; index < competitors; index++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				ids, err := fixture.runs.RequeueExpired(time.Now())
				results <- ids
				errs <- err
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		close(errs)
		for err := range errs {
			if err != nil {
				t.Errorf("RequeueExpired: %v", err)
			}
		}
		recovered := 0
		for ids := range results {
			recovered += len(ids)
		}
		if recovered != 1 {
			t.Fatalf("successful lease recoveries=%d, want 1", recovered)
		}
		var requeued store.AgentRun
		if err := db.First(&requeued, fixture.run.ID).Error; err != nil {
			t.Fatal(err)
		}
		if requeued.Status != "queued" || requeued.FencingToken != fixture.run.FencingToken+1 {
			t.Fatalf("requeued run status=%q fencing=%d", requeued.Status, requeued.FencingToken)
		}
		if err := fixture.runs.Heartbeat(requeued.ID, fixture.run.LeaseOwner, fixture.run.FencingToken, time.Now().Add(time.Hour)); !errors.Is(err, service.ErrConflict) {
			t.Fatalf("stale owner heartbeat error=%v, want conflict", err)
		}
		claimed, err := fixture.runs.Claim(requeued.SessionID, "postgres-new-owner", time.Now(), time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if claimed.FencingToken != requeued.FencingToken || claimed.LeaseOwner != "postgres-new-owner" {
			t.Fatalf("new owner claim fencing=%d owner=%q", claimed.FencingToken, claimed.LeaseOwner)
		}
	})

	t.Run("run then action locks reject changed conditions without writes", func(t *testing.T) {
		fixture := newPostgresFixture(t, db, service.SourceWeb)
		action, _ := fixture.approvedAndPendingCreates(t)
		if err := db.Model(&store.PendingAction{}).Where("run_id = ? AND status = ?", fixture.run.ID, "pending").Delete(&store.PendingAction{}).Error; err != nil {
			t.Fatal(err)
		}
		designer := newPostgresCaseDesigner(t, fixture)
		blocker := db.Begin()
		if blocker.Error != nil {
			t.Fatal(blocker.Error)
		}
		defer blocker.Rollback()
		var lockedRun int64
		if err := blocker.Raw("SELECT id FROM agent_runs WHERE id = ? FOR UPDATE", fixture.run.ID).Scan(&lockedRun).Error; err != nil {
			t.Fatal(err)
		}
		if err := blocker.Model(&store.AgentRun{}).Where("id = ?", fixture.run.ID).Update("cancel_requested", true).Error; err != nil {
			t.Fatal(err)
		}
		execution := make(chan error, 1)
		go func() {
			_, err := designer.ExecuteApprovedCreate(context.Background(), action.ID, fixture.run.FencingToken)
			execution <- err
		}()
		waitErr := waitForPostgresRunLock(db)
		probe := db.Begin()
		var probeErr error
		if probe.Error != nil {
			probeErr = probe.Error
		} else {
			var lockedAction int64
			probeErr = probe.Raw("SELECT id FROM pending_actions WHERE id = ? FOR UPDATE NOWAIT", action.ID).Scan(&lockedAction).Error
			_ = probe.Rollback()
		}
		if err := blocker.Commit().Error; err != nil {
			t.Fatal(err)
		}
		var executeErr error
		select {
		case executeErr = <-execution:
		case <-time.After(15 * time.Second):
			t.Fatal("execution did not finish after releasing the Run row lock")
		}
		if waitErr != nil {
			t.Fatal(waitErr)
		}
		if probeErr != nil {
			t.Fatalf("PendingAction must still be lockable while execution waits on Run: %v", probeErr)
		}
		if !errors.Is(executeErr, service.ErrConflict) {
			t.Fatalf("changed Run condition error=%v, want conflict", executeErr)
		}
		var storedAction store.PendingAction
		if err := db.First(&storedAction, action.ID).Error; err != nil {
			t.Fatal(err)
		}
		if storedAction.Status != "approved" {
			t.Fatalf("condition failure changed action status to %q", storedAction.Status)
		}
		assertPostgresNoBusinessWrites(t, db, fixture.project.ID)
	})

	t.Run("revoked PAT is rejected by fresh runner recovery", func(t *testing.T) {
		fixture := newPostgresFixture(t, db, service.SourceAPI)
		action, _ := fixture.approvedAndPendingCreates(t)
		if err := service.New(db).RevokePAT(fixture.requester.UserID, fixture.requester.PATID); err != nil {
			t.Fatal(err)
		}
		runner, gateway := newPostgresRunner(t, fixture, "postgres-restarted-pat")
		if err := runner.RecoverStartup(context.Background()); err != nil {
			t.Fatalf("fresh Runner recovery: %v", err)
		}
		closePostgresRunner(t, runner)
		var storedRun store.AgentRun
		var storedAction store.PendingAction
		if err := db.First(&storedRun, fixture.run.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.First(&storedAction, action.ID).Error; err != nil {
			t.Fatal(err)
		}
		if storedRun.Status != "failed" || storedAction.Status != "failed" {
			t.Fatalf("revoked PAT recovery run=%q action=%q, want failed/failed", storedRun.Status, storedAction.Status)
		}
		if got := len(gateway.Requests()); got != 0 {
			t.Fatalf("revoked PAT recovery made %d model calls", got)
		}
		assertPostgresNoBusinessWrites(t, db, fixture.project.ID)
	})

	t.Run("terminal run does not recover approved action", func(t *testing.T) {
		fixture := newPostgresFixture(t, db, service.SourceWeb)
		action, _ := fixture.approvedAndPendingCreates(t)
		now := time.Now()
		if err := db.Model(&store.AgentRun{}).Where("id = ?", fixture.run.ID).Updates(map[string]any{
			"status": "failed", "completed_at": &now,
		}).Error; err != nil {
			t.Fatal(err)
		}
		runner, gateway := newPostgresRunner(t, fixture, "postgres-terminal-run")
		if err := runner.RecoverStartup(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := runner.ResumeDecided(action.ID); err != nil {
			t.Fatal(err)
		}
		closePostgresRunner(t, runner)
		if got := len(gateway.Requests()); got != 0 {
			t.Fatalf("terminal Run recovery made %d model calls", got)
		}
		var stored store.PendingAction
		if err := db.First(&stored, action.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != "approved" {
			t.Fatalf("terminal Run action status=%q, want unchanged approved", stored.Status)
		}
		assertPostgresNoBusinessWrites(t, db, fixture.project.ID)
	})

	for _, table := range append(append([]string{}, postgresControlTables...), postgresSessionInstructionTables...) {
		if err := db.Exec("DELETE FROM " + quotePostgresIdentifier(table)).Error; err != nil {
			t.Fatalf("empty V2 data before destructive rehearsal: %s: %v", table, err)
		}
	}
	beforeDown := snapshotPostgresV1Counts(t, db)
	if err := db.Exec("DELETE FROM test_envs").Error; err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"eval_results", "eval_runs", "eval_items", "eval_set_versions", "eval_sets"} {
		if err := db.Exec("DELETE FROM " + quotePostgresIdentifier(table)).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"iteration_results", "iteration_rounds", "iteration_tasks"} {
		if err := db.Exec("DELETE FROM " + quotePostgresIdentifier(table)).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"security_audit_logs", "vault_secret_grants", "vault_secrets", "workers"} {
		if err := db.Exec("DELETE FROM " + quotePostgresIdentifier(table)).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"watch_runs", "watch_plans"} {
		if err := db.Exec("DELETE FROM " + quotePostgresIdentifier(table)).Error; err != nil {
			t.Fatal(err)
		}
	}
	runPostgres35Down(t, db)
	runPostgres34Down(t, db)
	runPostgres33Down(t, db)
	runPostgres32Down(t, db)
	runPostgres31Down(t, db)
	runPostgres30Down(t, db)
	runPostgres29Down(t, db)
	runPostgres28Down(t, db)
	runPostgres27Down(t, db)
	runPostgres26Down(t, db)
	runPostgres25Down(t, db)
	assertPostgresVersion(t, db, 24)
	for _, table := range postgresControlTables {
		var count int64
		if err := db.Raw(`SELECT count(*) FROM pg_catalog.pg_class AS relations
			JOIN pg_catalog.pg_namespace AS namespaces ON namespaces.oid = relations.relnamespace
			WHERE namespaces.nspname = current_schema() AND relations.relname = ?
			AND relations.relkind IN ('r', 'p')`, table).Scan(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("control table %s survived down migration", table)
		}
	}
	assertPostgresCountsEqual(t, beforeDown, snapshotPostgresV1Counts(t, db))
	if err := store.Migrate(db); err != nil {
		t.Fatalf("reapply 000035 after down rehearsal: %v", err)
	}
	assertPostgresVersion(t, db, 35)
	assertPostgresCountsEqual(t, beforeDown, snapshotPostgresV1Counts(t, db))
	assertPostgresLegacyRow(t, db, legacy)
}

func runPostgres35Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	statement, err := migrations.FS.ReadFile("000035_case_agent_source.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (34, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000035 down: %v", err)
	}
	assertPostgresVersion(t, db, 34)
}

func runPostgres34Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	statement, err := migrations.FS.ReadFile("000034_execution_env_network.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (33, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000034 down: %v", err)
	}
	assertPostgresVersion(t, db, 33)
}

func runPostgres33Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	statement, err := migrations.FS.ReadFile("000033_session_instructions.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (32, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000033 down: %v", err)
	}
	assertPostgresVersion(t, db, 32)
}

func runPostgres32Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	statement, err := migrations.FS.ReadFile("000032_system_audit.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (31, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000032 down: %v", err)
	}
	assertPostgresVersion(t, db, 31)
}

func runPostgres31Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []string{"watch_runs", "watch_plans"} {
		var count int64
		if err := db.Raw("SELECT count(*) FROM " + quotePostgresIdentifier(table)).Scan(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("refusing destructive 000031 down with %d rows in %s", count, table)
		}
	}
	statement, err := migrations.FS.ReadFile("000031_watchplans.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (30, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000031 down: %v", err)
	}
	assertPostgresVersion(t, db, 30)
}

func runPostgres30Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []string{"vault_secret_grants", "vault_secrets", "workers", "security_audit_logs"} {
		var count int64
		if err := db.Raw("SELECT count(*) FROM " + quotePostgresIdentifier(table)).Scan(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("refusing destructive 000030 down with %d rows in %s", count, table)
		}
	}
	statement, err := migrations.FS.ReadFile("000030_vault_worker.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (29, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000030 down: %v", err)
	}
	assertPostgresVersion(t, db, 29)
}

func runPostgres29Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []string{"iteration_results", "iteration_rounds", "iteration_tasks"} {
		var count int64
		if err := db.Raw("SELECT count(*) FROM " + quotePostgresIdentifier(table)).Scan(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("refusing destructive 000029 down with %d rows in %s", count, table)
		}
	}
	statement, err := migrations.FS.ReadFile("000029_iteration.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (28, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000029 down: %v", err)
	}
	assertPostgresVersion(t, db, 28)
}

func runPostgres28Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []string{"eval_results", "eval_runs", "eval_items", "eval_set_versions", "eval_sets"} {
		var count int64
		if err := db.Raw("SELECT count(*) FROM " + quotePostgresIdentifier(table)).Scan(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("refusing destructive 000028 down with %d rows in %s", count, table)
		}
	}
	statement, err := migrations.FS.ReadFile("000028_evaluation.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (27, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000028 down: %v", err)
	}
	assertPostgresVersion(t, db, 27)
}

func runPostgres27Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	var rows int64
	if err := db.Raw("SELECT count(*) FROM test_envs").Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("refusing destructive 000027 down with %d test environments", rows)
	}
	statement, err := migrations.FS.ReadFile("000027_agent_v21.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (26, FALSE)").Error
	}); err != nil {
		t.Fatalf("transactional 000027 down: %v", err)
	}
	assertPostgresVersion(t, db, 26)
}

func runPostgres26Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []string{"agent_skill_mounts", "skill_versions", "skills"} {
		var count int64
		if err := db.Raw("SELECT count(*) FROM " + quotePostgresIdentifier(table)).Scan(&count).Error; err != nil {
			t.Fatalf("verify empty Skill table before down: %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("refusing destructive 000026 down with %d rows in %s", count, table)
		}
	}
	statement, err := migrations.FS.ReadFile("000026_skills.down.sql")
	if err != nil {
		t.Fatalf("read embedded 000026 down migration: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return fmt.Errorf("execute 000026 down on empty Skill rehearsal data: %w", err)
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		if err := tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (25, FALSE)").Error; err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("transactional 000026 down and version update: %v", err)
	}
	assertPostgresVersion(t, db, 25)
}

func runPostgres25Down(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range postgresControlTables {
		var count int64
		if err := db.Raw("SELECT count(*) FROM " + quotePostgresIdentifier(table)).Scan(&count).Error; err != nil {
			t.Fatalf("verify empty control table before down: %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("refusing destructive down with %d rows in %s", count, table)
		}
	}
	var sourcedCases int64
	if err := db.Raw(`SELECT count(*) FROM test_cases WHERE source IS NOT NULL OR agent_session_id IS NOT NULL
		OR agent_run_id IS NOT NULL OR origin_pending_action_id IS NOT NULL`).Scan(&sourcedCases).Error; err != nil {
		t.Fatalf("verify no Agent-sourced V1 cases before down: %v", err)
	}
	if sourcedCases != 0 {
		t.Fatalf("refusing destructive down with %d Agent-sourced test cases", sourcedCases)
	}
	statement, err := migrations.FS.ReadFile("000025_agent_control_plane.down.sql")
	if err != nil {
		t.Fatalf("read embedded 000025 down migration: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(statement)).Error; err != nil {
			return fmt.Errorf("execute 000025 down on empty V2 rehearsal data: %w", err)
		}
		if err := tx.Exec("DELETE FROM schema_migrations").Error; err != nil {
			return err
		}
		if err := tx.Exec("INSERT INTO schema_migrations (version, dirty) VALUES (24, FALSE)").Error; err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("transactional 000025 down and version update: %v", err)
	}
}

func newPostgresFixture(t *testing.T, db *gorm.DB, source string) *postgresFixture {
	t.Helper()
	id := store.NewID()
	requesterUser := store.User{Username: fmt.Sprintf("pg-requester-%d", id), PasswordHash: "x", DisplayName: "PG Requester", IsAdmin: true}
	if err := db.Create(&requesterUser).Error; err != nil {
		t.Fatal(err)
	}
	var requester *service.Identity
	if source == service.SourceAPI {
		pat := store.PersonalAccessToken{
			UserID: requesterUser.ID, Name: "postgres-release-gate", TokenHash: fmt.Sprintf("%064x", store.NewID()), Scopes: store.ScopeList{"*"},
		}
		if err := db.Create(&pat).Error; err != nil {
			t.Fatal(err)
		}
		requester = &service.Identity{UserID: requesterUser.ID, IsAdmin: true, Source: service.SourceAPI, PATID: pat.ID, Scopes: []string{"*"}}
	} else {
		sessionID := fmt.Sprintf("%064x", store.NewID())
		if err := db.Create(&store.Session{ID: sessionID, UserID: requesterUser.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
			t.Fatal(err)
		}
		requester = &service.Identity{UserID: requesterUser.ID, IsAdmin: true, Source: service.SourceWeb, SessionID: sessionID}
	}
	project := store.Project{Name: "PostgreSQL Gate", Code: fmt.Sprintf("G%012x", id&0xffffffffffff), CreatedBy: requesterUser.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&store.Project{}).Where("id = ?", project.ID).Update("case_designer_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	module := store.Module{ProjectID: project.ID, Name: "PG Module", Path: "PG Module", CreatedBy: requesterUser.ID}
	if err := db.Create(&module).Error; err != nil {
		t.Fatal(err)
	}
	model := store.AIModel{
		APIFormat: "openai-chat", ModelID: "gpt-postgres-gate", DisplayName: "PG Gate", BaseURL: "https://model.invalid/v1",
		APIKeyCiphertext: "test-only-ciphertext", Enabled: true,
	}
	if err := db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	agent := store.Agent{ProjectID: project.ID, Name: "PG Case Designer", LatestVersion: 1, CreatedBy: requesterUser.ID}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	version := store.AgentVersion{
		AgentID: agent.ID, Version: 1, SystemPrompt: "PostgreSQL release gate", ModelID: model.ID,
		ModelSnapshot: `{"api_format":"openai-chat","base_url":"https://model.invalid/v1","display_name":"PG Gate","model_id":"gpt-postgres-gate","temperature":0,"vision_enabled":false}`,
		ToolPolicies:  `{"propose_plan":"ask","create_case":"ask"}`, MaxSteps: 10, MaxInputTokens: 4096, MaxOutputTokens: 1024,
		ApprovalTimeoutSeconds: 900, CreatedBy: requesterUser.ID,
	}
	if err := db.Create(&version).Error; err != nil {
		t.Fatal(err)
	}
	session := store.AgentSession{
		ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: version.ID, EnvironmentSnapshot: "{}", InputJSON: `{"prd_source":"none"}`,
		ContextSnapshotJSON: "{}", Status: "idle", ClientRequestID: fmt.Sprintf("pg-session-%d", id), CreatedBy: requesterUser.ID,
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	events := service.NewAgentEventService(db)
	runs := service.NewAgentRunService(db, events)
	_, err := runs.Create(requester, service.CreateAgentRunInput{
		SessionID: session.ID, Input: "PostgreSQL 发布门禁", ClientRequestID: fmt.Sprintf("pg-run-%d", store.NewID()),
	})
	if err != nil {
		t.Fatalf("create Run through production service: %v", err)
	}
	claimed, err := runs.Claim(session.ID, fmt.Sprintf("pg-owner-%d", id), time.Now(), time.Hour)
	if err != nil {
		t.Fatalf("claim Run through production service: %v", err)
	}
	ref, err := service.PrincipalRefFromIdentity(requester)
	if err != nil {
		t.Fatal(err)
	}
	approver := newPostgresApprover(t, db)
	t.Cleanup(func() {
		now := time.Now()
		if err := db.Model(&store.PendingAction{}).
			Where("run_id IN (SELECT id FROM agent_runs WHERE session_id = ?) AND status IN ?", session.ID, []string{"pending", "approved"}).
			Updates(map[string]any{"status": "failed", "completed_at": &now}).Error; err != nil {
			t.Errorf("quiesce fixture actions: %v", err)
		}
		if err := db.Model(&store.AgentRun{}).
			Where("session_id = ? AND status IN ?", session.ID, []string{"queued", "running", "waiting_approval", "cancelling"}).
			Updates(map[string]any{
				"status": "failed", "lease_owner": "", "lease_expires_at": nil, "heartbeat_at": nil, "completed_at": &now,
			}).Error; err != nil {
			t.Errorf("quiesce fixture runs: %v", err)
		}
	})
	return &postgresFixture{
		db: db, project: project, module: module, version: version, session: session, run: claimed,
		requester: requester, approver: approver, runs: runs, actions: service.NewPendingActionService(db, events), events: events,
		snapshot: service.ApprovalSnapshot{
			AgentVersionID: version.ID, ModelSnapshot: version.ModelSnapshot, ToolPolicies: version.ToolPolicies,
			RequesterPrincipal: ref, ProjectID: project.ID,
		},
	}
}

func newPostgresApprover(t *testing.T, db *gorm.DB) *service.Identity {
	t.Helper()
	id := store.NewID()
	user := store.User{Username: fmt.Sprintf("pg-approver-%d", id), PasswordHash: "x", DisplayName: "PG Approver", IsAdmin: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	sessionID := fmt.Sprintf("%064x", store.NewID())
	if err := db.Create(&store.Session{ID: sessionID, UserID: user.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	actor, err := service.NewIdentityResolver(db).Resolve(context.Background(), service.PrincipalRef{
		UserID: user.ID, Source: service.SourceWeb, SessionID: sessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return actor
}

func (f *postgresFixture) requestPlan(t *testing.T) *store.PendingAction {
	t.Helper()
	action, err := f.actions.Request(f.requester, *f.run, modelgateway.ToolCall{
		ID: fmt.Sprintf("pg-plan-%d", store.NewID()), Name: "propose_plan", Arguments: json.RawMessage(`{"steps":[]}`),
	}, f.snapshot)
	if err != nil {
		t.Fatalf("request propose_plan approval: %v", err)
	}
	return action
}

func (f *postgresFixture) approve(t *testing.T, action *store.PendingAction) {
	t.Helper()
	if err := f.actions.Decide(f.approver, action.ID, service.DecisionInput{
		Revision: action.Revision, ArgsSHA256: action.ArgsSHA256, Decision: "approved",
	}); err != nil {
		t.Fatalf("approve action through production service: %v", err)
	}
}

func (f *postgresFixture) approvedAndPendingCreates(t *testing.T) (*store.PendingAction, *store.PendingAction) {
	t.Helper()
	plan := f.requestPlan(t)
	f.approve(t, plan)
	now := time.Now()
	if err := f.db.Model(&store.PendingAction{}).Where("id = ? AND status = ?", plan.ID, "approved").Updates(map[string]any{
		"status": "executed", "completed_at": &now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	newCall := func() modelgateway.ToolCall {
		return modelgateway.ToolCall{
			ID: fmt.Sprintf("pg-create-%d", store.NewID()), Name: "create_case",
			Arguments: json.RawMessage(fmt.Sprintf(`{"project_id":%d,"module_id":%d,"title":"PG approval gate","priority":"P1","steps":[{"step":"step","expected":"expected"}]}`, f.project.ID, f.module.ID)),
		}
	}
	approved, err := f.actions.Request(f.requester, *f.run, newCall(), f.snapshot)
	if err != nil {
		t.Fatalf("request first create_case approval: %v", err)
	}
	f.approve(t, approved)
	pending, err := f.actions.Request(f.requester, *f.run, newCall(), f.snapshot)
	if err != nil {
		t.Fatalf("request second create_case approval: %v", err)
	}
	return approved, pending
}

func newPostgresCaseDesigner(t *testing.T, fixture *postgresFixture) *service.CaseDesignerService {
	t.Helper()
	identities := service.NewIdentityResolver(fixture.db)
	files := service.NewSessionFileService(fixture.db, t.TempDir(), fixture.events)
	return service.NewCaseDesignerService(
		fixture.db, service.NewCaseService(fixture.db), fixture.actions, fixture.events, files, identities, nil,
	)
}

func newPostgresRunner(t *testing.T, fixture *postgresFixture, owner string) (*harness.Runner, *modelgateway.Mock) {
	t.Helper()
	gateway := modelgateway.NewMock(nil)
	runner, err := harness.NewRunner(harness.RunnerConfig{
		DB: fixture.db, Gateways: postgresGatewayResolver{gateway: gateway}, Identities: service.NewIdentityResolver(fixture.db),
		Tools: &harness.ToolRegistry{}, Actions: fixture.actions, Cases: newPostgresCaseDesigner(t, fixture),
		Events: fixture.events, Runs: fixture.runs, OwnerID: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	return runner, gateway
}

func closePostgresRunner(t *testing.T, runner *harness.Runner) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := runner.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func waitForPostgresRunLock(db *gorm.DB) error {
	deadline := time.Now().Add(15 * time.Second)
	for {
		var waiting int64
		err := db.Raw(`SELECT count(*) FROM pg_catalog.pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid()
			AND wait_event_type = 'Lock' AND query LIKE '%agent_runs%'`).Scan(&waiting).Error
		if err == nil && waiting > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("inspect PostgreSQL row-lock wait state: %w", err)
			}
			return errors.New("execution never entered the observed PostgreSQL Run row-lock wait state")
		}
		// The assertion is the server-reported wait state, not elapsed time.
		time.Sleep(20 * time.Millisecond)
	}
}

func assertPostgresNoBusinessWrites(t *testing.T, db *gorm.DB, projectID int64) {
	t.Helper()
	queries := map[string]string{
		"test_cases":          "SELECT count(*) FROM test_cases WHERE project_id = ?",
		"test_case_versions":  "SELECT count(*) FROM test_case_versions AS versions JOIN test_cases AS cases ON cases.id = versions.case_id WHERE cases.project_id = ?",
		"agent_session_files": "SELECT count(*) FROM agent_session_files AS files JOIN agent_sessions AS sessions ON sessions.id = files.session_id WHERE sessions.project_id = ?",
	}
	for table, query := range queries {
		var count int64
		if err := db.Raw(query, projectID).Scan(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("unexpected business write in %s: %d rows", table, count)
		}
	}
}

type postgresLegacyFixture struct {
	userID, projectID, moduleID, caseID int64
}

func seedPostgresLegacyFixture(t *testing.T, db *gorm.DB) postgresLegacyFixture {
	t.Helper()
	user := store.User{Username: "pg-legacy-user", PasswordHash: "x", DisplayName: "Legacy"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	project := store.Project{ID: store.NewID(), Name: "Legacy V1", Code: "LEGACYPG", CreatedBy: user.ID}
	if err := db.Exec(`INSERT INTO projects (id, name, description, code, impact_ends, created_by)
		VALUES (?, 'Legacy V1', '', 'LEGACYPG', '[]', ?)`, project.ID, user.ID).Error; err != nil {
		t.Fatal(err)
	}
	module := store.Module{ProjectID: project.ID, Name: "Legacy Module", Path: "Legacy Module", CreatedBy: user.ID}
	if err := db.Create(&module).Error; err != nil {
		t.Fatal(err)
	}
	caseID := store.NewID()
	if err := db.Exec(`INSERT INTO test_cases (id, project_id, module_id, case_no, title, priority, created_by)
		VALUES (?, ?, ?, 'LEGACYPG-TC-001', 'Legacy case survives', 'P1', ?)`, caseID, project.ID, module.ID, user.ID).Error; err != nil {
		t.Fatal(err)
	}
	return postgresLegacyFixture{userID: user.ID, projectID: project.ID, moduleID: module.ID, caseID: caseID}
}

func assertPostgresLegacyRow(t *testing.T, db *gorm.DB, fixture postgresLegacyFixture) {
	t.Helper()
	var title string
	if err := db.Raw("SELECT title FROM test_cases WHERE id = ?", fixture.caseID).Scan(&title).Error; err != nil {
		t.Fatal(err)
	}
	if title != "Legacy case survives" {
		t.Fatalf("legacy case title=%q", title)
	}
	var version int
	if err := db.Raw("SELECT version FROM schema_migrations").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	if version >= 25 {
		var nulls struct{ Source, AgentSessionID, AgentRunID, OriginPendingActionID *string }
		if err := db.Raw(`SELECT source::text, agent_session_id::text, agent_run_id::text, origin_pending_action_id::text
			FROM test_cases WHERE id = ?`, fixture.caseID).Scan(&nulls).Error; err != nil {
			t.Fatal(err)
		}
		if nulls.Source != nil || nulls.AgentSessionID != nil || nulls.AgentRunID != nil || nulls.OriginPendingActionID != nil {
			t.Fatalf("legacy provenance was backfilled: %+v", nulls)
		}
	}
}

func assertPostgresVersion(t *testing.T, db *gorm.DB, want int) {
	t.Helper()
	var row struct {
		Version int
		Dirty   bool
	}
	if err := db.Raw("SELECT version, dirty FROM schema_migrations").Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Version != want || row.Dirty {
		t.Fatalf("migration version=%d dirty=%t, want %d/false", row.Version, row.Dirty, want)
	}
}

func snapshotPostgresV1Counts(t *testing.T, db *gorm.DB) map[string]int64 {
	t.Helper()
	controlTables := append(append([]string{}, postgresControlTables...), postgresSessionInstructionTables...)
	var tables []string
	if err := db.Raw(`SELECT relations.relname FROM pg_catalog.pg_class AS relations
		JOIN pg_catalog.pg_namespace AS namespaces ON namespaces.oid = relations.relnamespace
		WHERE namespaces.nspname = current_schema() AND relations.relkind IN ('r', 'p')
		AND relations.relname <> 'schema_migrations' AND relations.relname <> 'test_envs'
		AND relations.relname NOT IN ? AND relations.relname NOT IN ? AND relations.relname NOT IN ? AND relations.relname NOT IN ? AND relations.relname NOT IN ? AND relations.relname NOT IN ?
		ORDER BY relations.relname`, controlTables, postgresSkillTables, postgresEvaluationTables, postgresIterationTables, postgresVaultWorkerTables, postgresWatchPlanTables).Scan(&tables).Error; err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		var count int64
		if err := db.Raw("SELECT count(*) FROM " + quotePostgresIdentifier(table)).Scan(&count).Error; err != nil {
			t.Fatalf("count V1 table %s: %v", table, err)
		}
		counts[table] = count
	}
	return counts
}

func assertPostgresCountsEqual(t *testing.T, want, got map[string]int64) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("V1 table count changed: before=%d after=%d", len(want), len(got))
	}
	for table, before := range want {
		if after, ok := got[table]; !ok || before != after {
			t.Errorf("V1 table %s rows before=%d after=%d present=%t", table, before, after, ok)
		}
	}
}

func quotePostgresIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}
