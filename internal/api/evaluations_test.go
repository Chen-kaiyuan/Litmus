package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestEvaluationHTTPPreviewVersionRunAndIsolation(t *testing.T) {
	judgeResponse := `{"dimensions":{"functional_completion":{"score":100,"reason":"done","evidence":["expected"]},"software_engineering":{"score":100,"reason":"done","evidence":["expected"]},"test_design":{"score":100,"reason":"done","evidence":["expected"]},"context_understanding":{"score":100,"reason":"done","evidence":["expected"]}},"assertions":{},"reason":"pass"}`
	engine, db, _ := newGenerationServer(t, []string{judgeResponse, judgeResponse}, nil, nil)
	cookie := loginAdmin(t, engine)
	auth := map[string]string{"Cookie": cookie.String()}
	preview := doJSON(t, engine, http.MethodPost, "/api/v1/evaluations/preview", `{"source":"free_text","text":"login\nlogin"}`, auth)
	t.Logf("preview response: %s", preview.Body.String())
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), `"duplicates":1`) {
		t.Fatalf("preview=%d %s", preview.Code, preview.Body.String())
	}
	var admin store.User
	if err := db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	project := store.Project{Code: "EVALHTTP", Name: "Evaluation HTTP", CreatedBy: admin.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	projectID := strconv.FormatInt(project.ID, 10)
	created := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID+"/eval-sets", `{"name":"release","source":"free_text","items":[{"query":"q","expected":"expected","context":"ctx"}]}`, auth)
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	var setView struct {
		Set struct {
			ID string `json:"id"`
		} `json:"set"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &setView); err != nil {
		t.Fatal(err)
	}
	setID := setView.Set.ID
	parsedSetID, err := strconv.ParseInt(setID, 10, 64)
	if err != nil || parsedSetID <= 1<<53 {
		t.Fatalf("evaluation set id %q must be an exact snowflake decimal string", setID)
	}
	listed := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+projectID+"/eval-sets", ``, auth)
	if listed.Code != http.StatusOK {
		t.Fatalf("list=%d %s", listed.Code, listed.Body.String())
	}
	var listBody []struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Source         string `json:"source"`
		CurrentVersion int    `json:"current_version"`
		ItemCount      int    `json:"item_count"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("list must be a flat EvalSet array: %v; body=%s", err, listed.Body.String())
	}
	if len(listBody) != 1 || listBody[0].ID != setID || listBody[0].Name != "release" || listBody[0].Source != "free_text" || listBody[0].CurrentVersion != 0 || listBody[0].ItemCount != 1 {
		t.Fatalf("flat list contract mismatch: %+v; body=%s", listBody, listed.Body.String())
	}
	published := doJSON(t, engine, http.MethodPost, "/api/v1/eval-sets/"+setID+"/versions", ``, auth)
	if published.Code != http.StatusCreated {
		t.Fatalf("publish=%d %s", published.Code, published.Body.String())
	}
	update := doJSON(t, engine, http.MethodPatch, "/api/v1/eval-sets/"+setID, `{"items":[{"query":"q2","expected":"v2"}]}`, auth)
	if update.Code != http.StatusOK {
		t.Fatalf("update=%d %s", update.Code, update.Body.String())
	}
	historical := doJSON(t, engine, http.MethodGet, "/api/v1/eval-sets/"+setID+"?version=1", ``, auth)
	if historical.Code != http.StatusOK || !strings.Contains(historical.Body.String(), `"query":"q"`) || strings.Contains(historical.Body.String(), `"query":"q2"`) {
		t.Fatalf("historical=%d %s", historical.Code, historical.Body.String())
	}
	agentModel := store.AIModel{ModelID: "subject-model", DisplayName: "Subject", Enabled: true}
	judgeModel := store.AIModel{ModelID: "claude-opus-4-8", DisplayName: "Independent judge", Enabled: true}
	if err := db.Create(&agentModel).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&judgeModel).Error; err != nil {
		t.Fatal(err)
	}
	agent := store.Agent{ProjectID: project.ID, Name: "subject", Kind: "code_reviewer", LatestVersion: 1, Enabled: true, CreatedBy: admin.ID}
	nextAgent := store.Agent{ProjectID: project.ID, Name: "next", Kind: "test_designer", LatestVersion: 1, Enabled: true, CreatedBy: admin.ID}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&nextAgent).Error; err != nil {
		t.Fatal(err)
	}
	agentVersion := store.AgentVersion{AgentID: agent.ID, Version: 1, ModelID: agentModel.ID, ConfigSnapshot: `{}`, ToolPolicies: `{}`, SkillSnapshot: `[]`, CreatedBy: admin.ID}
	if err := db.Create(&agentVersion).Error; err != nil {
		t.Fatal(err)
	}
	session := store.AgentSession{ProjectID: project.ID, AgentID: agent.ID, AgentVersionID: agentVersion.ID, CreatedBy: admin.ID}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	agentRun := store.AgentRun{SessionID: session.ID, Attempt: 1, Status: "succeeded", InputJSON: `{"task":"evaluate expected"}`, ClientRequestID: "eval-run-1", CreatedBy: admin.ID}
	if err := db.Create(&agentRun).Error; err != nil {
		t.Fatal(err)
	}
	event := store.AgentEvent{SessionID: session.ID, RunID: &agentRun.ID, Seq: 1, Type: "assistant.message", PayloadJSON: `{"content":"expected"}`}
	if err := db.Create(&event).Error; err != nil {
		t.Fatal(err)
	}
	var publishedItem store.EvalItem
	if err := db.Where("eval_set_id = ? AND version = 1", setID).First(&publishedItem).Error; err != nil {
		t.Fatal(err)
	}
	runBody := `{"agent_id":` + strconv.Quote(strconv.FormatInt(agent.ID, 10)) + `,"agent_version":1,"judge_model_id":` + strconv.Quote(strconv.FormatInt(judgeModel.ID, 10)) + `,"next_agent_id":` + strconv.Quote(strconv.FormatInt(nextAgent.ID, 10)) + `,"bindings":{"` + strconv.FormatInt(publishedItem.ID, 10) + `":` + strconv.Quote(strconv.FormatInt(agentRun.ID, 10)) + `}}`
	run := doJSON(t, engine, http.MethodPost, "/api/v1/eval-sets/"+setID+"/runs", runBody, auth)
	if run.Code != http.StatusOK || !strings.Contains(run.Body.String(), `"output_text":"expected"`) || !strings.Contains(run.Body.String(), `"next_agent_unlocked":true`) || !strings.Contains(run.Body.String(), `"judge_model_name":"test-independent-judge"`) {
		t.Fatalf("run=%d %s", run.Code, run.Body.String())
	}
	var evalRunBody struct {
		Run struct {
			ID string `json:"id"`
		} `json:"run"`
	}
	if err := json.Unmarshal(run.Body.Bytes(), &evalRunBody); err != nil || evalRunBody.Run.ID == "" {
		t.Fatalf("evaluation run id: %v %s", err, run.Body.String())
	}
	iterationBody := `{"agent_id":` + strconv.Quote(strconv.FormatInt(agent.ID, 10)) + `,"agent_version":1,"eval_set_id":` + strconv.Quote(setID) + `,"eval_set_version":1,"baseline_eval_run_id":` + strconv.Quote(evalRunBody.Run.ID) + `,"judge_model_id":` + strconv.Quote(strconv.FormatInt(judgeModel.ID, 10)) + `,"name":"sandbox improvement","optimization_target":"preserve evidence","strategy":"prompt","input_artifacts":"doc-v1","max_rounds":2,"token_budget":10000}`
	iteration := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID+"/iteration-tasks", iterationBody, auth)
	if iteration.Code != http.StatusCreated {
		t.Fatalf("create iteration=%d %s", iteration.Code, iteration.Body.String())
	}
	var iterationTask struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(iteration.Body.Bytes(), &iterationTask); err != nil || iterationTask.ID == "" {
		t.Fatalf("iteration task id: %v %s", err, iteration.Body.String())
	}
	iterationList := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+projectID+"/iteration-tasks", ``, auth)
	var flatIterations []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(iterationList.Body.Bytes(), &flatIterations); err != nil || len(flatIterations) != 1 || flatIterations[0].ID != iterationTask.ID || flatIterations[0].Name != "sandbox improvement" {
		t.Fatalf("flat iteration list contract: %v %+v %s", err, flatIterations, iterationList.Body.String())
	}
	round := doJSON(t, engine, http.MethodPost, "/api/v1/iteration-tasks/"+iterationTask.ID+"/rounds", `{"candidate_prompt":"sandbox only","candidate_config":{"model_id":`+strconv.Quote(strconv.FormatInt(agentModel.ID, 10))+`},"outputs":{"`+strconv.FormatInt(publishedItem.ID, 10)+`":"expected"}}`, auth)
	if round.Code != http.StatusOK || !strings.Contains(round.Body.String(), `"candidate_score":100`) || !strings.Contains(round.Body.String(), `"baseline_score":100`) || !strings.Contains(round.Body.String(), `sandbox_output`) {
		t.Fatalf("iteration round=%d %s", round.Code, round.Body.String())
	}
	var productionVersions int64
	if err := db.Model(&store.AgentVersion{}).Where("agent_id = ?", agent.ID).Count(&productionVersions).Error; err != nil || productionVersions != 1 {
		t.Fatalf("sandbox mutated production versions: count=%d err=%v", productionVersions, err)
	}
	var roundBody struct {
		Round struct {
			ID string `json:"id"`
		} `json:"round"`
	}
	if err := json.Unmarshal(round.Body.Bytes(), &roundBody); err != nil || roundBody.Round.ID == "" {
		t.Fatalf("iteration round id: %v %s", err, round.Body.String())
	}
	applied := doJSON(t, engine, http.MethodPost, "/api/v1/iteration-tasks/"+iterationTask.ID+"/rounds/"+roundBody.Round.ID+"/apply", ``, auth)
	if applied.Code != http.StatusCreated || !strings.Contains(applied.Body.String(), `"version":2`) || !strings.Contains(applied.Body.String(), `"system_prompt":"sandbox only"`) {
		t.Fatalf("manual apply=%d %s", applied.Code, applied.Body.String())
	}
	drift := doJSON(t, engine, http.MethodPost, "/api/v1/iteration-tasks/"+iterationTask.ID+"/drift", `{"input_artifacts":"doc-v2"}`, auth)
	if drift.Code != http.StatusOK || !strings.Contains(drift.Body.String(), `"drift_detected":true`) {
		t.Fatalf("drift=%d %s", drift.Code, drift.Body.String())
	}
	imported := doJSON(t, engine, http.MethodPost, "/api/v1/evaluations/import-runs", `{"project_id":`+strconv.Quote(projectID)+`,"name":"real runs","filter":{"agent_id":`+strconv.Quote(strconv.FormatInt(agent.ID, 10))+`,"result":"succeeded","sample_rate":0.999999,"sample_seed":"fixed"}}`, auth)
	if imported.Code != http.StatusCreated || !strings.Contains(imported.Body.String(), `"source":"online_sampling"`) || !strings.Contains(imported.Body.String(), `"source_run_id":`+strconv.Quote(strconv.FormatInt(agentRun.ID, 10))) {
		t.Fatalf("import=%d %s", imported.Code, imported.Body.String())
	}
	cross := doJSON(t, engine, http.MethodPost, "/api/v1/projects/999999/eval-sets", `{"name":"cross","source":"free_text","items":[{"query":"q"}]}`, auth)
	if cross.Code != http.StatusNotFound {
		t.Fatalf("cross-project=%d %s", cross.Code, cross.Body.String())
	}
	bad := doJSON(t, engine, http.MethodGet, "/api/v1/eval-sets/not-a-number", ``, auth)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad id=%d", bad.Code)
	}
}
