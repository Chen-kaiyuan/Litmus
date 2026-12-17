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

func TestAnthropicMessagesTextAndImage(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "secret" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("unexpected Anthropic request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}]}`))
	}))
	defer srv.Close()

	p, err := NewAnthropic(srv.URL, "secret", "model-under-test", 0.2, srv.Client())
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
		"max_tokens":  float64(8192),
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": "inspect"},
				map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "iVA="}},
			},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("payload mismatch:\n got: %#v\nwant: %#v", got, want)
	}
}

func TestAnthropicMessagesCombinesSystemAndTextBlocks(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"first"},{"type":"tool_use","id":"ignored"},{"type":"text","text":"second"}]}`))
	}))
	defer srv.Close()
	p, err := NewAnthropic(srv.URL, "secret", "model-under-test", 0, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	text, err := p.ChatCompletion(context.Background(), []Message{
		{Role: "system", Content: "system one"},
		{Role: "user", Content: "inspect"},
		{Role: "system", Content: "system two"},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, second := strings.Index(text, "first"), strings.Index(text, "second")
	if first < 0 || second <= first {
		t.Fatalf("text blocks were not returned in order: %q", text)
	}
	if got["system"] != "system one\n\nsystem two" {
		t.Errorf("system=%v", got["system"])
	}
	messages, ok := got["messages"].([]any)
	if !ok || len(messages) != 1 {
		t.Fatalf("system messages must be excluded from messages: %v", got["messages"])
	}
	message, _ := messages[0].(map[string]any)
	if message["role"] != "user" {
		t.Fatalf("messages=%v", messages)
	}
}

func TestAnthropicMessagesErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantRedact bool
	}{
		{name: "non-2xx redacts API key", status: http.StatusUnauthorized, body: `{"error":"secret"}`, wantRedact: true},
		{name: "malformed JSON", status: http.StatusOK, body: `{`},
		{name: "empty content", status: http.StatusOK, body: `{"content":[{"type":"tool_use","id":"ignored"}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p, err := NewAnthropic(srv.URL, "secret", "model-under-test", 0, srv.Client())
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

func TestAnthropicMessagesRejectsNilClient(t *testing.T) {
	if _, err := NewAnthropic("http://example.test", "secret", "model", 0, nil); err == nil {
		t.Fatal("nil HTTP client should return an error")
	}
}

func TestAnthropicMessagesMissingParams(t *testing.T) {
	tests := []struct{ baseURL, apiKey, model string }{
		{apiKey: "secret", model: "model"},
		{baseURL: "http://example.test", model: "model"},
		{baseURL: "http://example.test", apiKey: "secret"},
	}
	for _, tc := range tests {
		if _, err := NewAnthropic(tc.baseURL, tc.apiKey, tc.model, 0, http.DefaultClient); err == nil {
			t.Fatalf("expected error for baseURL=%q apiKey=%q model=%q", tc.baseURL, tc.apiKey, tc.model)
		}
	}
}
