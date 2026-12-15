package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestOpenAIResponsesTextAndImage(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/responses" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output_text":"ok"}`))
	}))
	defer srv.Close()

	p, err := NewOpenAIResponses(srv.URL, "secret", "model-under-test", 0.2, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	text, err := p.ChatCompletion(context.Background(), []Message{{
		Role: "user", Content: "inspect", Images: []Image{{MIMEType: "image/png", Data: []byte{0x89, 0x50}}},
	}})
	if err != nil || text != "ok" {
		t.Fatalf("text=%q err=%v", text, err)
	}
	want := map[string]any{
		"model":       "model-under-test",
		"temperature": 0.2,
		"input": []any{map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "input_text", "text": "inspect"},
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64,iVA="},
			},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("payload mismatch:\n got: %#v\nwant: %#v", got, want)
	}
}

func TestOpenAIResponsesOutputTextFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"output":[{"content":[{"type":"output_text","text":"from output"}]}]}`))
	}))
	defer srv.Close()
	p, err := NewOpenAIResponses(srv.URL, "secret", "model-under-test", 0, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	text, err := p.ChatCompletion(context.Background(), []Message{{Role: "user", Content: "inspect"}})
	if err != nil || text != "from output" {
		t.Fatalf("text=%q err=%v", text, err)
	}
}

func TestOpenAIResponsesErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantRedact bool
	}{
		{name: "non-2xx redacts API key", status: http.StatusUnauthorized, body: `{"error":"secret"}`, wantRedact: true},
		{name: "malformed JSON", status: http.StatusOK, body: `{`},
		{name: "empty content", status: http.StatusOK, body: `{"output":[]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p, err := NewOpenAIResponses(srv.URL, "secret", "model-under-test", 0, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.ChatCompletion(context.Background(), []Message{{Role: "user", Content: "inspect"}})
			if err == nil {
				t.Fatal("expected error")
			}
			if tc.wantRedact && (strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "***")) {
				t.Fatalf("error was not redacted: %v", err)
			}
		})
	}
}

func TestOpenAIResponsesMissingParams(t *testing.T) {
	tests := []struct{ baseURL, apiKey, model string }{
		{apiKey: "secret", model: "model"},
		{baseURL: "http://example.test", model: "model"},
		{baseURL: "http://example.test", apiKey: "secret"},
	}
	for _, tc := range tests {
		if _, err := NewOpenAIResponses(tc.baseURL, tc.apiKey, tc.model, 0, http.DefaultClient); err == nil {
			t.Fatalf("expected error for baseURL=%q apiKey=%q model=%q", tc.baseURL, tc.apiKey, tc.model)
		}
	}
}
