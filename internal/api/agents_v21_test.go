package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func agentCatalogBody(modelID int64, prompt string) map[string]any {
	return map[string]any{
		"name": "API Reviewer", "kind": "code_reviewer", "description": "review API changes",
		"system_prompt": prompt, "model_id": modelID, "context_tokens": 32000,
		"max_steps": 12, "max_input_tokens": 12000, "max_output_tokens": 2000,
		"tool_policies": map[string]string{"get_case": "allow", "create_case": "ask"},
		"skill_ids":     []int64{}, "rag": map[string]any{"document_ids": []int64{}, "top_k": 4},
		"mcp": []map[string]any{},
	}
}

func TestAgentCatalogHTTPImmutableVersionsCloneTrialAndMCP(t *testing.T) {
	router, db := newTestServer(t)
	admin := loginAdmin(t, router)
	project := createProjectAs(t, router, admin, "Agent Catalog HTTP")
	projectID := int64(project.Id)
	if err := db.Model(&store.Project{}).Where("id = ?", projectID).Update("case_designer_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	model := store.AIModel{ID: store.NewID(), APIFormat: "openai-responses", ModelID: "catalog-model", DisplayName: "Catalog Model", BaseURL: "https://model.example.test", Enabled: true}
	if err := db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/projects/" + strconv.FormatInt(projectID, 10) + "/agent-catalog"

	unauthenticated := doSkillJSON(t, router, http.MethodGet, base, nil, nil)
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, body = %s", unauthenticated.Code, unauthenticated.Body.String())
	}
	readOnly := createPatAs(t, router, admin, []string{"cases:read"})
	forbidden := doJSON(t, router, http.MethodPost, base, `{"name":"forbidden"}`, map[string]string{"Authorization": "Bearer " + readOnly})
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("read-only create status = %d, body = %s", forbidden.Code, forbidden.Body.String())
	}

	created := doSkillJSON(t, router, http.MethodPost, base, agentCatalogBody(model.ID, "prompt v1"), admin)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", created.Code, created.Body.String())
	}
	var createdBody struct {
		Agent struct {
			ID             string `json:"id"`
			CurrentVersion int    `json:"current_version"`
			Enabled        bool   `json:"enabled"`
		} `json:"agent"`
		Version struct {
			Version      int    `json:"version"`
			SystemPrompt string `json:"system_prompt"`
		} `json:"version"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdBody); err != nil || createdBody.Agent.ID == "" || createdBody.Agent.CurrentVersion != 1 || !createdBody.Agent.Enabled || createdBody.Version.SystemPrompt != "prompt v1" {
		t.Fatalf("create response = %s (%v)", created.Body.String(), err)
	}
	agentPath := "/api/v1/agent-catalog/" + createdBody.Agent.ID

	viewerGet := doJSON(t, router, http.MethodGet, agentPath, "", map[string]string{"Authorization": "Bearer " + readOnly})
	if viewerGet.Code != http.StatusOK || !strings.Contains(viewerGet.Body.String(), "prompt v1") {
		t.Fatalf("viewer get status = %d, body = %s", viewerGet.Code, viewerGet.Body.String())
	}
	publishBody := agentCatalogBody(model.ID, "prompt v2")
	published := doSkillJSON(t, router, http.MethodPost, agentPath+"/versions", publishBody, admin)
	if published.Code != http.StatusCreated || !strings.Contains(published.Body.String(), `"version":2`) {
		t.Fatalf("publish status = %d, body = %s", published.Code, published.Body.String())
	}
	versions := doSkillJSON(t, router, http.MethodGet, agentPath+"/versions", nil, admin)
	if versions.Code != http.StatusOK || !strings.Contains(versions.Body.String(), "prompt v1") || !strings.Contains(versions.Body.String(), "prompt v2") {
		t.Fatalf("versions status = %d, body = %s", versions.Code, versions.Body.String())
	}
	diff := doSkillJSON(t, router, http.MethodGet, agentPath+"/diff?from=1&to=2", nil, admin)
	if diff.Code != http.StatusOK || !strings.Contains(diff.Body.String(), "prompt v2") {
		t.Fatalf("diff status = %d, body = %s", diff.Code, diff.Body.String())
	}
	rollback := doSkillJSON(t, router, http.MethodPost, agentPath+"/rollback", map[string]any{"version": 1}, admin)
	if rollback.Code != http.StatusCreated || !strings.Contains(rollback.Body.String(), `"version":3`) || !strings.Contains(rollback.Body.String(), "prompt v1") {
		t.Fatalf("rollback status = %d, body = %s", rollback.Code, rollback.Body.String())
	}

	clone := doSkillJSON(t, router, http.MethodPost, agentPath+"/clone", map[string]any{"name": "Cloned Reviewer"}, admin)
	if clone.Code != http.StatusCreated || !strings.Contains(clone.Body.String(), "Cloned Reviewer") {
		t.Fatalf("clone status = %d, body = %s", clone.Code, clone.Body.String())
	}
	var before int64
	if err := db.Model(&store.Agent{}).Where("project_id = ?", projectID).Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	trial := doSkillJSON(t, router, http.MethodPost, base+"/trial", agentCatalogBody(model.ID, "dry-run prompt"), admin)
	if trial.Code != http.StatusOK || !strings.Contains(trial.Body.String(), "estimated_input_tokens") {
		t.Fatalf("trial status = %d, body = %s", trial.Code, trial.Body.String())
	}
	var trialBody struct {
		DryRun               bool     `json:"dry_run"`
		Budget               string   `json:"budget"`
		Warnings             []string `json:"warnings"`
		EstimatedInputTokens int64    `json:"estimated_input_tokens"`
		Usage                struct {
			EstimatedInputTokens  int64 `json:"estimated_input_tokens"`
			EstimatedOutputTokens int64 `json:"estimated_output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(trial.Body.Bytes(), &trialBody); err != nil || !trialBody.DryRun || trialBody.Budget != "sufficient" || len(trialBody.Warnings) == 0 || trialBody.EstimatedInputTokens <= 0 || trialBody.Usage.EstimatedInputTokens != trialBody.EstimatedInputTokens || trialBody.Usage.EstimatedOutputTokens <= 0 {
		t.Fatalf("trial contract mismatch: %s (%v)", trial.Body.String(), err)
	}
	var after int64
	if err := db.Model(&store.Agent{}).Where("project_id = ?", projectID).Count(&after).Error; err != nil || after != before {
		t.Fatalf("trial persisted agents: before=%d after=%d err=%v", before, after, err)
	}

	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer mcp.Close()
	mcpOK := doSkillJSON(t, router, http.MethodPost, agentPath+"/mcp/test", map[string]any{"endpoint": mcp.URL}, admin)
	if mcpOK.Code != http.StatusOK {
		t.Fatalf("MCP status = %d, body = %s", mcpOK.Code, mcpOK.Body.String())
	}
	mcpBad := doSkillJSON(t, router, http.MethodPost, agentPath+"/mcp/test", map[string]any{"endpoint": "http://127.0.0.1:1"}, admin)
	if mcpBad.Code != http.StatusUnprocessableEntity || strings.Contains(mcpBad.Body.String(), "secret") {
		t.Fatalf("bad MCP status = %d, body = %s", mcpBad.Code, mcpBad.Body.String())
	}

	disabled := doSkillJSON(t, router, http.MethodPost, agentPath+"/enabled", map[string]any{"enabled": false}, admin)
	if disabled.Code != http.StatusOK || !strings.Contains(disabled.Body.String(), `"enabled":false`) {
		t.Fatalf("disable status = %d, body = %s", disabled.Code, disabled.Body.String())
	}
	repeat := doSkillJSON(t, router, http.MethodPost, agentPath+"/enabled", map[string]any{"enabled": false}, admin)
	if repeat.Code != http.StatusConflict {
		t.Fatalf("repeat disable status = %d, body = %s", repeat.Code, repeat.Body.String())
	}

	otherModel := store.AIModel{ID: store.NewID(), APIFormat: "openai-responses", ModelID: "other", BaseURL: "https://other.example.test", Enabled: true}
	if err := db.Create(&otherModel).Error; err != nil {
		t.Fatal(err)
	}
	// A missing model is an invalid configuration reference, not a missing Agent resource.
	missing := agentCatalogBody(store.NewID(), "missing model")
	missingResponse := doSkillJSON(t, router, http.MethodPost, base, missing, admin)
	if missingResponse.Code != http.StatusBadRequest {
		t.Fatalf("missing model status = %d, body = %s", missingResponse.Code, missingResponse.Body.String())
	}
}

func TestAgentDiffHTTPIncludesConfigPoliciesAndSkills(t *testing.T) {
	router, db := newTestServer(t)
	admin := loginAdmin(t, router)
	project := createProjectAs(t, router, admin, "Agent Full Diff HTTP")
	projectID := int64(project.Id)
	if err := db.Model(&store.Project{}).Where("id = ?", projectID).Update("case_designer_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	model := store.AIModel{ID: store.NewID(), APIFormat: "openai-responses", ModelID: "diff-model", BaseURL: "https://diff.example.test", Enabled: true}
	if err := db.Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	var user store.User
	if err := db.First(&user).Error; err != nil {
		t.Fatal(err)
	}
	skill := store.Skill{ID: store.NewID(), ProjectID: projectID, Name: "diff-skill", Origin: "manual", CurrentVersion: 1, CreatedBy: user.ID}
	if err := db.Create(&skill).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&store.SkillVersion{ID: store.NewID(), SkillID: skill.ID, Version: 1, ContentMD: "skill v1", FilesJSON: "[]", CreatedBy: user.ID}).Error; err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/projects/" + strconv.FormatInt(projectID, 10) + "/agent-catalog"
	body := agentCatalogBody(model.ID, "prompt stays identical")
	body["max_steps"] = 12
	body["skill_ids"] = []int64{skill.ID}
	body["tool_policies"] = map[string]string{"get_case": "allow"}
	created := doSkillJSON(t, router, http.MethodPost, base, body, admin)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", created.Code, created.Body.String())
	}
	var createdBody struct {
		Agent struct {
			ID string `json:"id"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdBody); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&store.SkillVersion{ID: store.NewID(), SkillID: skill.ID, Version: 2, ContentMD: "skill v2", FilesJSON: "[]", CreatedBy: user.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&store.Skill{}).Where("id = ?", skill.ID).Update("current_version", 2).Error; err != nil {
		t.Fatal(err)
	}
	body["max_steps"] = 13
	body["tool_policies"] = map[string]string{"get_case": "deny"}
	agentPath := "/api/v1/agent-catalog/" + createdBody.Agent.ID
	published := doSkillJSON(t, router, http.MethodPost, agentPath+"/versions", body, admin)
	if published.Code != http.StatusCreated {
		t.Fatalf("publish status = %d, body = %s", published.Code, published.Body.String())
	}
	response := doSkillJSON(t, router, http.MethodGet, agentPath+"/diff?from=1&to=2", nil, admin)
	if response.Code != http.StatusOK {
		t.Fatalf("diff status = %d, body = %s", response.Code, response.Body.String())
	}
	var diff struct {
		ChangedFields []string `json:"changed_fields"`
		UnifiedDiff   string   `json:"unified_diff"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &diff); err != nil {
		t.Fatal(err)
	}
	changed := strings.Join(diff.ChangedFields, ",")
	for _, field := range []string{"max_steps", "tool_policies", "skills"} {
		if !strings.Contains(changed, field) {
			t.Errorf("changed_fields %v does not contain %s", diff.ChangedFields, field)
		}
	}
	if strings.Contains(changed, "system_prompt") {
		t.Fatalf("unchanged prompt must not be reported: %v", diff.ChangedFields)
	}
	for _, text := range []string{`"max_steps": 12`, `"max_steps": 13`, `"get_case": "allow"`, `"get_case": "deny"`, `"version": 1`, `"version": 2`, "skill v2"} {
		if !strings.Contains(diff.UnifiedDiff, text) {
			t.Errorf("unified diff does not contain %q:\n%s", text, diff.UnifiedDiff)
		}
	}
	same := doSkillJSON(t, router, http.MethodGet, agentPath+"/diff?from=2&to=2", nil, admin)
	if same.Code != http.StatusOK || !strings.Contains(same.Body.String(), `"changed_fields":[]`) || !strings.Contains(same.Body.String(), `"unified_diff":""`) {
		t.Fatalf("same-version diff status = %d, body = %s", same.Code, same.Body.String())
	}
}

func TestExecutionEnvHTTPArchiveUsageAndPermissions(t *testing.T) {
	router, db := newTestServer(t)
	admin := loginAdmin(t, router)
	project := createProjectAs(t, router, admin, "Execution Env HTTP")
	projectID := int64(project.Id)
	base := "/api/v1/projects/" + strconv.FormatInt(projectID, 10) + "/test-envs"
	body := map[string]any{"name": "Staging", "type": "ssh", "host": "10.0.0.8", "port": 22, "username": "tester", "status": "ready", "executor_type": "ssh", "vault_ref": "vault/staging"}

	readOnly := createPatAs(t, router, admin, []string{"plans:read"})
	forbidden := doJSON(t, router, http.MethodPost, base, `{"name":"forbidden"}`, map[string]string{"Authorization": "Bearer " + readOnly})
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("read-only env status = %d, body = %s", forbidden.Code, forbidden.Body.String())
	}
	created := doSkillJSON(t, router, http.MethodPost, base, body, admin)
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"type":"ssh"`) {
		t.Fatalf("create env status = %d, body = %s", created.Code, created.Body.String())
	}
	var env struct {
		ID       string `json:"id"`
		Archived bool   `json:"archived"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &env); err != nil || env.ID == "" {
		t.Fatalf("env response = %s (%v)", created.Body.String(), err)
	}
	duplicate := doSkillJSON(t, router, http.MethodPost, base, body, admin)
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate env status = %d, body = %s", duplicate.Code, duplicate.Body.String())
	}
	invalid := agentCatalogBody(0, "")
	_ = invalid
	badBody := map[string]any{"name": "Bad", "type": "invalid", "host": "host", "username": "u"}
	bad := doSkillJSON(t, router, http.MethodPost, base, badBody, admin)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid env status = %d, body = %s", bad.Code, bad.Body.String())
	}

	envPath := "/api/v1/test-envs/" + env.ID
	updatedBody := map[string]any{"name": "Staging 2", "type": "ssh", "host": "10.0.0.9", "port": 2222, "username": "tester", "status": "ready", "executor_type": "ssh", "vault_ref": "vault/staging"}
	updated := doSkillJSON(t, router, http.MethodPut, envPath, updatedBody, admin)
	if updated.Code != http.StatusOK || !strings.Contains(updated.Body.String(), "Staging 2") {
		t.Fatalf("update env status = %d, body = %s", updated.Code, updated.Body.String())
	}
	usage := doSkillJSON(t, router, http.MethodGet, envPath+"/usage", nil, admin)
	if usage.Code != http.StatusOK || !strings.Contains(usage.Body.String(), "agent_ids") || !strings.Contains(usage.Body.String(), "plan_ids") {
		t.Fatalf("usage status = %d, body = %s", usage.Code, usage.Body.String())
	}
	archived := doSkillJSON(t, router, http.MethodPost, envPath+"/archive", map[string]any{"archived": true}, admin)
	if archived.Code != http.StatusOK || !strings.Contains(archived.Body.String(), `"archived":true`) {
		t.Fatalf("archive status = %d, body = %s", archived.Code, archived.Body.String())
	}
	list := doSkillJSON(t, router, http.MethodGet, base, nil, admin)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), "Staging 2") {
		t.Fatalf("list status = %d, body = %s", list.Code, list.Body.String())
	}
	var stored store.TestEnv
	if err := db.First(&stored, env.ID).Error; err != nil || !stored.Archived {
		t.Fatalf("stored env = %+v, err=%v", stored, err)
	}
}
