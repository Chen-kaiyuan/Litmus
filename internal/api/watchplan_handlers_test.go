package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestWatchPlanHTTPContractAndExecution(t *testing.T) {
	router, db := newTestServer(t)
	admin := loginAdmin(t, router)
	project := createProjectAs(t, router, admin, "Watch Plan HTTP")
	projectID := int64(project.Id)
	if err := db.Model(&store.Project{}).Where("id = ?", projectID).Update("case_designer_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	model := store.AIModel{ID: store.NewID(), APIFormat: "openai-responses", ModelID: "watch-model", DisplayName: "Watch Model", BaseURL: "https://model.example.test", Enabled: true}
	if err := db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	createdAgent := doSkillJSON(t, router, http.MethodPost, "/api/v1/projects/"+strconv.FormatInt(projectID, 10)+"/agent-catalog", agentCatalogBody(model.ID, "watch prompt"), admin)
	if createdAgent.Code != http.StatusCreated {
		t.Fatalf("agent: %s", createdAgent.Body.String())
	}
	var agentBody struct {
		Agent struct {
			ID string `json:"id"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(createdAgent.Body.Bytes(), &agentBody); err != nil {
		t.Fatal(err)
	}
	env := store.TestEnv{ID: store.NewID(), ProjectID: projectID, Name: "night", EnvType: "local", Host: "localhost", Status: "online", ExecutorType: "local", OnlineStatus: "online", CreatedBy: 1}
	if err := db.Create(&env).Error; err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/projects/" + strconv.FormatInt(projectID, 10) + "/watch-plans"
	unauthenticated := doSkillJSON(t, router, http.MethodGet, base, nil, nil)
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauth=%d %s", unauthenticated.Code, unauthenticated.Body.String())
	}
	readOnly := createPatAs(t, router, admin, []string{"cases:read"})
	forbidden := doJSON(t, router, http.MethodPost, base, `{}`, map[string]string{"Authorization": "Bearer " + readOnly})
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("forbidden=%d %s", forbidden.Code, forbidden.Body.String())
	}
	body := map[string]any{"name": "night-watch", "agent_id": agentBody.Agent.ID, "test_env_id": strconv.FormatInt(env.ID, 10), "trigger_type": "webhook", "schedule_type": "fixed", "window_start": "2026-01-01T00:00:00Z", "window_end": "2027-01-01T00:00:00Z", "timezone": "UTC", "quality_gate": false}
	created := doSkillJSON(t, router, http.MethodPost, base, body, admin)
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	var plan struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		AgentID      string   `json:"agent_id"`
		TestEnvID    string   `json:"test_env_id"`
		WorkerLabels []string `json:"worker_labels"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &plan); err != nil || plan.ID == "" || plan.Name != "night-watch" || plan.AgentID != agentBody.Agent.ID || plan.TestEnvID == "" {
		t.Fatalf("plan=%+v body=%s err=%v", plan, created.Body.String(), err)
	}
	body["name"] = "night-watch-renamed"
	patched := doSkillJSON(t, router, http.MethodPatch, "/api/v1/watch-plans/"+plan.ID, body, admin)
	if patched.Code != http.StatusOK {
		t.Fatalf("patch without project_id=%d %s", patched.Code, patched.Body.String())
	}
	var patchBody struct{ ID, Name string }
	if err := json.Unmarshal(patched.Body.Bytes(), &patchBody); err != nil || patchBody.ID != plan.ID || patchBody.Name != "night-watch-renamed" {
		t.Fatalf("patch=%s err=%v", patched.Body.String(), err)
	}
	listed := doSkillJSON(t, router, http.MethodGet, base, nil, admin)
	var plans []struct {
		ID, Name  string
		AgentID   string `json:"agent_id"`
		TestEnvID string `json:"test_env_id"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &plans); err != nil || len(plans) != 1 || plans[0].ID != plan.ID || plans[0].Name != "night-watch-renamed" || plans[0].AgentID != agentBody.Agent.ID || plans[0].TestEnvID == "" {
		t.Fatalf("list=%s err=%v", listed.Body.String(), err)
	}
	triggered := doSkillJSON(t, router, http.MethodPost, "/api/v1/watch-plans/"+plan.ID+"/trigger", map[string]any{"trigger_type": "webhook", "event_key": "commit-1", "input": map[string]any{"commit": "1"}}, admin)
	if triggered.Code != http.StatusAccepted {
		t.Fatalf("trigger=%d %s", triggered.Code, triggered.Body.String())
	}
	var run struct {
		ID             string `json:"id"`
		Status         string `json:"status"`
		AgentSessionID string `json:"agent_session_id"`
		AgentRunID     string `json:"agent_run_id"`
	}
	if err := json.Unmarshal(triggered.Body.Bytes(), &run); err != nil || run.ID == "" || run.Status != "running" || run.AgentSessionID == "" || run.AgentRunID == "" {
		t.Fatalf("run=%+v body=%s err=%v", run, triggered.Body.String(), err)
	}
	completed := doSkillJSON(t, router, http.MethodPost, "/api/v1/watch-runs/"+run.ID+"/complete", map[string]any{"success": true, "evidence": map[string]any{"result": "passed"}}, admin)
	if completed.Code != http.StatusOK {
		t.Fatalf("complete=%d %s", completed.Code, completed.Body.String())
	}
	runs := doSkillJSON(t, router, http.MethodGet, "/api/v1/watch-plans/"+plan.ID+"/runs", nil, admin)
	var runList []struct {
		ID, Status string
		Evidence   []map[string]any
	}
	if err := json.Unmarshal(runs.Body.Bytes(), &runList); err != nil || len(runList) != 1 || runList[0].Status != "succeeded" || len(runList[0].Evidence) != 1 {
		t.Fatalf("runs=%s err=%v", runs.Body.String(), err)
	}
}
