package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func newAuditFixture(t *testing.T) (*AuditService, *Identity, store.Project, store.Project) {
	t.Helper()
	db := newTestDB(t)
	if err := EnsureAdmin(db, "admin", "password"); err != nil {
		t.Fatal(err)
	}
	var user store.User
	if err := db.Where("username = ?", "admin").First(&user).Error; err != nil {
		t.Fatal(err)
	}
	actor := &Identity{UserID: user.ID, IsAdmin: true, Source: SourceWeb, SessionID: "audit-session"}
	project := store.Project{Name: "audit-project", CreatedBy: user.ID}
	other := store.Project{Name: "other-project", CreatedBy: user.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := db.Create(&store.AuditLog{ProjectID: &project.ID, UserID: &user.ID, Method: "PATCH", Path: "/api/v1/watch-plans/1", StatusCode: 200, Action: "watch.update", RequestID: "req-needle", CreatedAt: now.Add(-time.Minute)}).Error; err != nil {
		t.Fatal(err)
	}
	resourceID := store.NewID()
	if err := db.Create(&store.SecurityAuditLog{ProjectID: project.ID, ActorUserID: &user.ID, Action: "secret.rotate", ResourceType: "vault_secret", ResourceID: &resourceID, DetailsJSON: `{"password":"supersecret","request":"needle"}`, RequestID: "req-needle", CreatedAt: now.Add(-30 * time.Second)}).Error; err != nil {
		t.Fatal(err)
	}
	model := store.AIModel{APIFormat: "openai", ModelID: "mock", DisplayName: "Mock", Enabled: true}
	if err := db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	agent := store.Agent{ProjectID: project.ID, Name: "agent", CreatedBy: user.ID}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	version := store.AgentVersion{AgentID: agent.ID, Version: 1, ModelID: model.ID, CreatedBy: user.ID}
	if err := db.Create(&version).Error; err != nil {
		t.Fatal(err)
	}
	session := store.AgentSession{ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: version.ID, Status: "idle", SkillSnapshotJSON: "[]", CreatedBy: user.ID}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	run := store.AgentRun{SessionID: session.ID, Attempt: 1, Status: "queued", InputJSON: "{}", PrincipalJSON: "{}", CreatedBy: user.ID}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&store.AgentEvent{SessionID: session.ID, RunID: &run.ID, Seq: 1, Type: "run.started", PayloadJSON: `{"message":"needle-agent","authorization":"Bearer secret"}`}).Error; err != nil {
		t.Fatal(err)
	}
	env := store.TestEnv{ID: store.NewID(), ProjectID: project.ID, Name: "local", EnvType: "local", CreatedBy: user.ID}
	if err := db.Create(&env).Error; err != nil {
		t.Fatal(err)
	}
	plan := store.WatchPlan{ProjectID: project.ID, AgentID: agent.ID, TestEnvID: env.ID, Name: "night", TriggerType: "cron", ScheduleType: "cron", CronExpression: "*/5 * * * *", Timezone: "UTC", WorkerLabelsJSON: "[]", CreatorPrincipalJSON: `{"user_id":1,"source":"web","session_id":"s"}`, CreatedBy: user.ID}
	if err := db.Create(&plan).Error; err != nil {
		t.Fatal(err)
	}
	watch := store.WatchRun{WatchPlanID: plan.ID, ProjectID: project.ID, AgentID: agent.ID, TriggerType: "cron", EventKey: "needle-watch", Status: "rolled_back", InputJSON: "{}", EvidenceJSON: `[{"api_key":"hidden","result":"failed"}]`, StableVersion: 1, CreatedBy: user.ID}
	if err := db.Create(&watch).Error; err != nil {
		t.Fatal(err)
	}
	watchSucceeded := store.WatchRun{WatchPlanID: plan.ID, ProjectID: project.ID, AgentID: agent.ID, TriggerType: "cron", EventKey: "watch-success", Status: "succeeded", InputJSON: "{}", EvidenceJSON: "[]", StableVersion: 1, CreatedBy: user.ID}
	if err := db.Create(&watchSucceeded).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&store.AuditLog{ProjectID: &other.ID, UserID: &user.ID, Method: "GET", Path: "/cross-project-needle", StatusCode: 200, Action: "other", RequestID: "cross-project-needle"}).Error; err != nil {
		t.Fatal(err)
	}
	return NewAuditService(db), actor, project, other
}

func TestAuditEventsSearchTimeRedactionAndIsolation(t *testing.T) {
	svc, actor, project, other := newAuditFixture(t)
	page, err := svc.Events(actor, project.ID, AuditQuery{Search: "needle", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) < 4 {
		t.Fatalf("items=%d %+v", len(page.Items), page.Items)
	}
	encoded, _ := json.Marshal(page.Items)
	if strings.Contains(string(encoded), "supersecret") || strings.Contains(string(encoded), "Bearer secret") || strings.Contains(string(encoded), "cross-project") {
		t.Fatalf("redaction/isolation failed: %s", encoded)
	}
	for _, item := range page.Items {
		if item.ID == "" || item.ActorID == "" || item.Details == nil {
			t.Fatalf("bad flat event: %+v", item)
		}
	}
	security, err := svc.Events(actor, project.ID, AuditQuery{Source: "security", Search: "req-needle"})
	if err != nil || len(security.Items) != 1 || security.Items[0].Source != "security" || security.Items[0].RequestID != "req-needle" {
		t.Fatalf("security=%+v err=%v", security, err)
	}
	future := time.Now().Add(time.Hour)
	empty, err := svc.Events(actor, project.ID, AuditQuery{From: &future})
	if err != nil || len(empty.Items) != 0 {
		t.Fatalf("future=%+v err=%v", empty, err)
	}
	cross, err := svc.Events(actor, other.ID, AuditQuery{Search: "cross-project"})
	if err != nil || len(cross.Items) != 1 {
		t.Fatalf("other project must see only its own event: %+v err=%v", cross, err)
	}
}

func TestAuditEventsTotalIsComputedBeforePagination(t *testing.T) {
	svc, actor, project, _ := newAuditFixture(t)
	page, err := svc.Events(actor, project.ID, AuditQuery{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Total != 4 {
		t.Fatalf("items=%d total=%d, want one page item and four total events", len(page.Items), page.Total)
	}
}

func TestAuditOverviewAggregatesRealStatuses(t *testing.T) {
	svc, actor, project, _ := newAuditFixture(t)
	overview, err := svc.Overview(actor, project.ID, AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if overview.Total != 3 || overview.Waiting != 1 || overview.Succeeded != 1 || overview.RolledBack != 1 || overview.Failed != 0 {
		t.Fatalf("overview=%+v", overview)
	}
	if len(overview.BySource) != 4 {
		t.Fatalf("sources=%+v", overview.BySource)
	}
}
