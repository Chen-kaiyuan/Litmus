package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func seedSkillAPI(t *testing.T, db *gorm.DB, projectID Id, name, content string) service.SkillInfo {
	t.Helper()
	skill, err := service.NewSkillsService(db).CreateSkill(&service.Identity{UserID: 1, IsAdmin: true}, int64(projectID), service.SkillInput{
		Name: name, ContentMD: content,
	})
	if err != nil {
		t.Fatalf("seed skill: %v", err)
	}
	return *skill
}

func seedAgentAPI(t *testing.T, db *gorm.DB, projectID Id) store.Agent {
	t.Helper()
	var admin store.User
	if err := db.First(&admin).Error; err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	agent := store.Agent{ID: store.NewID(), ProjectID: int64(projectID), Kind: "case_designer", Name: "Mounted Agent", LatestVersion: 1, CreatedBy: admin.ID}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	return agent
}

func doSkillJSON(t *testing.T, router *gin.Engine, method, path string, body any, who *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var raw string
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		raw = string(data)
	}
	var headers map[string]string
	if who != nil {
		headers = cookieHeader(who)
	}
	return doJSON(t, router, method, path, raw, headers)
}

func TestSkillsHTTPImmutableVersionsDiffDownloadAndIsolation(t *testing.T) {
	router, db := newTestServer(t)
	adminCookies := loginAdmin(t, router)
	project := createProjectAs(t, router, adminCookies, "Skills HTTP Project")
	projectID := project.Id
	skill := seedSkillAPI(t, db, projectID, "API Skill", "# v1\n\n- alpha")
	otherProject := createProjectAs(t, router, adminCookies, "Other Skills Project")
	otherSkill := seedSkillAPI(t, db, otherProject.Id, "Other Skill", "secret")

	list := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+strconv.FormatInt(int64(projectID), 10)+"/skills", nil)
	request.AddCookie(adminCookies)
	router.ServeHTTP(list, request)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", list.Code, list.Body.String())
	}
	var skills []struct {
		ID             string `json:"id"`
		CurrentVersion int    `json:"current_version"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &skills); err != nil || len(skills) != 1 || skills[0].ID != strconv.FormatInt(skill.ID, 10) || skills[0].CurrentVersion != 1 {
		t.Fatalf("unexpected skill list: %s (%v)", list.Body.String(), err)
	}

	readOnlyToken := createPatAs(t, router, adminCookies, []string{"cases:read"})
	viewerCreate := doJSON(t, router, http.MethodPost, "/api/v1/skills/"+strconv.FormatInt(skill.ID, 10)+"/versions?project_id="+strconv.FormatInt(int64(projectID), 10), `{"content_md":"forbidden"}`, map[string]string{"Authorization": "Bearer " + readOnlyToken})
	if viewerCreate.Code != http.StatusForbidden {
		t.Fatalf("viewer version status = %d, body = %s", viewerCreate.Code, viewerCreate.Body.String())
	}

	created := doSkillJSON(t, router, http.MethodPost, "/api/v1/skills/"+strconv.FormatInt(skill.ID, 10)+"/versions?project_id="+strconv.FormatInt(int64(projectID), 10), map[string]any{"content_md": "# v2\n\n- beta"}, adminCookies)
	if created.Code != http.StatusCreated {
		t.Fatalf("create version status = %d, body = %s", created.Code, created.Body.String())
	}
	var v2 struct {
		Version        int    `json:"version"`
		CurrentVersion int    `json:"current_version"`
		ContentMD      string `json:"content_md"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &v2); err != nil || v2.Version != 2 || v2.CurrentVersion != 2 || v2.ContentMD != "# v2\n\n- beta" {
		t.Fatalf("unexpected v2: %s (%v)", created.Body.String(), err)
	}

	old := doSkillJSON(t, router, http.MethodGet, "/api/v1/skills/"+strconv.FormatInt(skill.ID, 10)+"/versions/1?project_id="+strconv.FormatInt(int64(projectID), 10), nil, adminCookies)
	if old.Code != http.StatusOK || !strings.Contains(old.Body.String(), "# v1") {
		t.Fatalf("immutable v1 status = %d, body = %s", old.Code, old.Body.String())
	}
	diff := doSkillJSON(t, router, http.MethodGet, "/api/v1/skills/"+strconv.FormatInt(skill.ID, 10)+"/diff?project_id="+strconv.FormatInt(int64(projectID), 10)+"&from_version=1&to_version=2", nil, adminCookies)
	if diff.Code != http.StatusOK || !strings.Contains(diff.Body.String(), "unified_diff") || !strings.Contains(diff.Body.String(), "beta") {
		t.Fatalf("diff status = %d, body = %s", diff.Code, diff.Body.String())
	}

	download := httptest.NewRecorder()
	downloadRequest := httptest.NewRequest(http.MethodGet, "/api/v1/skills/"+strconv.FormatInt(skill.ID, 10)+"/download?project_id="+strconv.FormatInt(int64(projectID), 10)+"&version=1", nil)
	downloadRequest.AddCookie(adminCookies)
	router.ServeHTTP(download, downloadRequest)
	if download.Code != http.StatusOK || download.Header().Get("Content-Type") != "text/markdown; charset=utf-8" || download.Body.String() != "# v1\n\n- alpha" {
		t.Fatalf("download status = %d, headers = %v, body = %s", download.Code, download.Header(), download.Body.String())
	}

	cross := doSkillJSON(t, router, http.MethodGet, "/api/v1/skills/"+strconv.FormatInt(otherSkill.ID, 10)+"?project_id="+strconv.FormatInt(int64(projectID), 10), nil, adminCookies)
	if cross.Code != http.StatusNotFound {
		t.Fatalf("cross-project skill status = %d, body = %s", cross.Code, cross.Body.String())
	}
}

func TestSkillZipDownloadIsRealArchive(t *testing.T) {
	router, db := newTestServer(t)
	cookies := loginAdmin(t, router)
	project := createProjectAs(t, router, cookies, "Skill ZIP Project")
	projectID := project.Id
	skill := seedSkillAPI(t, db, projectID, "ZIP Skill", "# zip")
	if _, err := service.NewSkillsService(db).CreateSkillVersion(&service.Identity{UserID: 1, IsAdmin: true}, int64(projectID), skill.ID, service.SkillVersionInput{ContentMD: "# zip", Files: []service.SkillFile{{Path: "references/guide.md", Content: "guide"}}}); err != nil {
		t.Fatalf("seed files: %v", err)
	}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/skills/"+strconv.FormatInt(skill.ID, 10)+"/download?project_id="+strconv.FormatInt(int64(projectID), 10), nil)
	request.AddCookie(cookies)
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("zip status = %d, headers = %v", recorder.Code, recorder.Header())
	}
	archive, err := zip.NewReader(bytes.NewReader(recorder.Body.Bytes()), int64(recorder.Body.Len()))
	if err != nil {
		t.Fatalf("response is not zip: %v", err)
	}
	contents := map[string]string{}
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		contents[file.Name] = string(data)
	}
	if contents["SKILL.md"] != "# zip" || contents["references/guide.md"] != "guide" {
		t.Fatalf("unexpected zip contents: %#v", contents)
	}
}

func TestSkillMountAndMarketHTTP(t *testing.T) {
	router, db := newTestServer(t)
	cookies := loginAdmin(t, router)
	project := createProjectAs(t, router, cookies, "Skill Mount Project")
	projectID := project.Id
	agent := seedAgentAPI(t, db, projectID)
	skill := seedSkillAPI(t, db, projectID, "Mount Skill", "# mount")

	mount := doSkillJSON(t, router, http.MethodPost, "/api/v1/projects/"+strconv.FormatInt(int64(projectID), 10)+"/skill-mounts", map[string]any{"agent_id": agent.ID, "skill_id": skill.ID}, cookies)
	if mount.Code != http.StatusCreated || !strings.Contains(mount.Body.String(), `"agent_id":"`+strconv.FormatInt(agent.ID, 10)+`"`) {
		t.Fatalf("mount status = %d, body = %s", mount.Code, mount.Body.String())
	}
	list := doSkillJSON(t, router, http.MethodGet, "/api/v1/projects/"+strconv.FormatInt(int64(projectID), 10)+"/skill-mounts", nil, cookies)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"skill_name":"Mount Skill"`) {
		t.Fatalf("mount list status = %d, body = %s", list.Code, list.Body.String())
	}
	unmount := doSkillJSON(t, router, http.MethodDelete, "/api/v1/projects/"+strconv.FormatInt(int64(projectID), 10)+"/skill-mounts/"+strconv.FormatInt(agent.ID, 10)+"/"+strconv.FormatInt(skill.ID, 10), nil, cookies)
	if unmount.Code != http.StatusNoContent {
		t.Fatalf("unmount status = %d, body = %s", unmount.Code, unmount.Body.String())
	}

	var entry store.SkillMarketEntry
	if err := db.Where("slug = ?", "requirement-review").First(&entry).Error; err != nil {
		t.Fatalf("market seed: %v", err)
	}
	installed := doSkillJSON(t, router, http.MethodPost, "/api/v1/skill-market/"+strconv.FormatInt(entry.ID, 10)+"/install?project_id="+strconv.FormatInt(int64(projectID), 10), map[string]any{}, cookies)
	if installed.Code != http.StatusCreated || !strings.Contains(installed.Body.String(), `"origin":"market"`) || !strings.Contains(installed.Body.String(), `"market_version":2`) {
		t.Fatalf("install status = %d, body = %s", installed.Code, installed.Body.String())
	}
	entries := doSkillJSON(t, router, http.MethodGet, "/api/v1/projects/"+strconv.FormatInt(int64(projectID), 10)+"/skill-market", nil, cookies)
	if entries.Code != http.StatusOK || !strings.Contains(entries.Body.String(), "Litmus") {
		t.Fatalf("market list status = %d, body = %s", entries.Code, entries.Body.String())
	}
}

func TestKnowledgeHTTPDiffAndSkillDistillation(t *testing.T) {
	router, _ := newTestServer(t)
	cookies := loginAdmin(t, router)
	project := createProjectAs(t, router, cookies, "Knowledge Skill Project")
	projectID := project.Id
	doc := createKnowledgeDocAs(t, router, cookies, projectID, "Distill Doc", "v1", nil)
	updated := doSkillJSON(t, router, http.MethodPatch, "/api/v1/knowledge/docs/"+strconv.FormatInt(int64(doc.Id), 10), map[string]any{"title": "Distill Doc", "content_md": "1. one\n2. two\n3. three\n4. four\n5. five\n6. six\n7. seven\n8. eight\n9. nine"}, cookies)
	if updated.Code != http.StatusOK || !strings.Contains(updated.Body.String(), `"current_version":2`) {
		t.Fatalf("knowledge version status = %d, body = %s", updated.Code, updated.Body.String())
	}
	diff := doSkillJSON(t, router, http.MethodGet, "/api/v1/knowledge/docs/"+strconv.FormatInt(int64(doc.Id), 10)+"/diff?from_version=1&to_version=2", nil, cookies)
	if diff.Code != http.StatusOK || !strings.Contains(diff.Body.String(), "nine") {
		t.Fatalf("knowledge diff status = %d, body = %s", diff.Code, diff.Body.String())
	}
	preview := doSkillJSON(t, router, http.MethodPost, "/api/v1/knowledge/docs/"+strconv.FormatInt(int64(doc.Id), 10)+"/distill-skill-preview", nil, cookies)
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), `"checklist_count":8`) || strings.Contains(preview.Body.String(), "nine") {
		t.Fatalf("distill preview status = %d, body = %s", preview.Code, preview.Body.String())
	}
	created := doSkillJSON(t, router, http.MethodPost, "/api/v1/knowledge/docs/"+strconv.FormatInt(int64(doc.Id), 10)+"/skills", map[string]any{"name": "Distilled Skill", "content_md": "# Distilled\n\n- one"}, cookies)
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"origin":"knowledge"`) || !strings.Contains(created.Body.String(), `"source_document_id":"`+strconv.FormatInt(int64(doc.Id), 10)+`"`) {
		t.Fatalf("distill save status = %d, body = %s", created.Code, created.Body.String())
	}
}
