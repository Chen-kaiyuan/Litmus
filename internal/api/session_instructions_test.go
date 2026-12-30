package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func TestSessionInstructionHTTPQueueListIdempotencyAndCancel(t *testing.T) {
	f := newCaseDesignerAPIFixture(t, nil)
	agent := f.createAgent(t)
	session := f.createSession(t, agent.Id)
	run := f.createRun(t, session.Id, "开始", false, nil)
	path := fmt.Sprintf("/api/v1/agent-sessions/%d/instructions", session.Id)
	body := `{"input":"运行中补充指令","client_request_id":"api-instruction-0001"}`
	w := doJSON(t, f.engine, http.MethodPost, path, body, cookieHeader(f.admin))
	if w.Code != http.StatusOK {
		t.Fatalf("queue status=%d body=%s", w.Code, w.Body.String())
	}
	var queued struct {
		ID     string `json:"id"`
		RunID  string `json:"run_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &queued); err != nil {
		t.Fatal(err)
	}
	if queued.ID == "" || queued.RunID != fmt.Sprint(run.Id) || queued.Status != "queued" {
		t.Fatalf("queue response=%+v", queued)
	}
	duplicate := doJSON(t, f.engine, http.MethodPost, path, body, cookieHeader(f.admin))
	if duplicate.Code != http.StatusOK {
		t.Fatalf("idempotent queue=%d body=%s", duplicate.Code, duplicate.Body.String())
	}
	list := doJSON(t, f.engine, http.MethodGet, path+"?limit=20&offset=0", "", cookieHeader(f.admin))
	if list.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", list.Code, list.Body.String())
	}
	var page struct {
		Total int `json:"total"`
		Items []struct {
			Input  string `json:"input"`
			Status string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Input != "运行中补充指令" {
		t.Fatalf("list response=%+v", page)
	}
	cancel := doJSON(t, f.engine, http.MethodPost, fmt.Sprintf("/api/v1/agent-sessions/%d/cancel", session.Id), "", cookieHeader(f.admin))
	if cancel.Code != http.StatusAccepted {
		t.Fatalf("cancel=%d body=%s", cancel.Code, cancel.Body.String())
	}
	var instruction store.AgentSessionInstruction
	if err := f.db.First(&instruction, queued.ID).Error; err != nil {
		t.Fatal(err)
	}
	if instruction.Status != "cancelled" {
		t.Fatalf("instruction after cancel=%+v", instruction)
	}
	unauthenticated := doJSON(t, f.engine, http.MethodPost, path, body, nil)
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated=%d", unauthenticated.Code)
	}
}
