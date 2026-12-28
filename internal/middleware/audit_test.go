package middleware

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestAuditPersistsProjectAndRequestContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := store.Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "audit.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	user := store.User{Username: "audit-admin", PasswordHash: "x", DisplayName: "审计管理员"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	project := store.Project{Name: "A", Code: "AUD-A", CreatedBy: user.ID}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.Use(Audit(db))
	router.GET("/api/v1/projects/:projectId/audit/events", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+strconv.FormatInt(project.ID, 10)+"/audit/events", nil)
	req.Header.Set("X-Request-ID", "req-audit-123")
	router.ServeHTTP(httptest.NewRecorder(), req)
	var entry store.AuditLog
	if err := db.Where("path = ?", req.URL.Path).First(&entry).Error; err != nil {
		t.Fatal(err)
	}
	if entry.ProjectID == nil || *entry.ProjectID != project.ID {
		t.Fatalf("project_id=%v want %d", entry.ProjectID, project.ID)
	}
	if entry.RequestID != "req-audit-123" {
		t.Fatalf("request_id=%q", entry.RequestID)
	}
	req2 := httptest.NewRequest(http.MethodGet, req.URL.Path, nil)
	router.ServeHTTP(httptest.NewRecorder(), req2)
	var generated store.AuditLog
	if err := db.Where("request_id <> ?", "req-audit-123").First(&generated).Error; err != nil {
		t.Fatal(err)
	}
	if generated.RequestID == "" || generated.ProjectID == nil {
		t.Fatalf("generated context missing: %+v", generated)
	}
}
