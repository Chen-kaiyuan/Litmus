package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
)

func TestAuditHTTPContractOverviewAndEvents(t *testing.T) {
	router, admin, _, _, _, _, project := m4Fixture(t)
	base := "/api/v1/projects/" + strconv.FormatInt(int64(project.Id), 10) + "/audit"
	overview := doSkillJSON(t, router, http.MethodGet, base+"/overview", nil, admin)
	if overview.Code != http.StatusOK {
		t.Fatalf("overview=%d %s", overview.Code, overview.Body.String())
	}
	var counts struct {
		Succeeded, Failed, Waiting, RolledBack, Total int64
		BySource                                      []any `json:"by_source"`
	}
	if err := json.Unmarshal(overview.Body.Bytes(), &counts); err != nil || counts.Total != 0 || counts.BySource == nil {
		t.Fatalf("overview=%s err=%v", overview.Body.String(), err)
	}
	response := doSkillJSON(t, router, http.MethodGet, base+"/events", nil, admin)
	if response.Code != http.StatusOK {
		t.Fatalf("events=%d %s", response.Code, response.Body.String())
	}
	var page struct {
		Items []struct {
			ID        string         `json:"id"`
			Details   map[string]any `json:"details"`
			RequestID string         `json:"request_id"`
		} `json:"items"`
		Total  int `json:"total"`
		Limit  int `json:"limit"`
		Offset int `json:"offset"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) == 0 {
		t.Fatal("expected middleware audit events")
	}
	if page.Total != len(page.Items) || page.Total == 0 {
		t.Fatalf("total must be the real unpaginated count: total=%d items=%d body=%s", page.Total, len(page.Items), response.Body.String())
	}
	for _, item := range page.Items {
		if item.ID == "" || item.Details == nil || item.RequestID == "" {
			t.Fatalf("invalid audit event: %+v", item)
		}
	}
}
