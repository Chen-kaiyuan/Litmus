package figma

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testDesignContextTool = "get_design_context"
	testScreenshotTool    = "get_screenshot"
)

type fakeRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	ctx     context.Context
}

type fakeMCPRequest struct {
	Method    string
	SessionID string
	Params    json.RawMessage
	ID        json.RawMessage
}

type fakeMCPServer struct {
	t              *testing.T
	token          string
	tools          []string
	contextText    []string
	screenshot     []byte
	screenshotMIME string
	screenshotData *string
	sse            bool
	holdSSE        bool
	override       func(http.ResponseWriter, fakeRPCRequest) bool
	server         *httptest.Server
	mu             sync.Mutex
	nextSession    int
	sessions       map[string]struct{}
	requests       []fakeMCPRequest
}

func newFakeMCPServer(t *testing.T, token string) *fakeMCPServer {
	t.Helper()
	f := &fakeMCPServer{
		t:              t,
		token:          token,
		tools:          []string{testDesignContextTool, testScreenshotTool},
		contextText:    []string{"design ", "context"},
		screenshot:     testPNG(),
		screenshotMIME: "image/png",
		sessions:       make(map[string]struct{}),
	}
	f.server = httptest.NewServer(f)
	t.Cleanup(f.server.Close)
	return f
}

func testPNG() []byte {
	return []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}
}

func testDesignRef() DesignRef {
	return DesignRef{
		URL:     "https://www.figma.com/design/abc123/My-File?node-id=12-34",
		FileKey: "abc123",
		NodeID:  "12:34",
	}
}

func (f *fakeMCPServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		f.t.Errorf("method=%s, want POST", r.Method)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	wantAuth := ""
	if f.token != "" {
		wantAuth = "Bearer " + f.token
	}
	if r.Header.Get("Authorization") != wantAuth {
		f.t.Errorf("missing or invalid Authorization header")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		f.t.Errorf("read request: %v", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var req fakeRPCRequest
	if err := json.Unmarshal(body, &req); err != nil {
		f.t.Errorf("decode request: %v", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.JSONRPC != "2.0" {
		f.t.Errorf("jsonrpc=%q, want 2.0", req.JSONRPC)
	}
	req.ctx = r.Context()

	sessionID := r.Header.Get("Mcp-Session-Id")
	if req.Method == "initialize" {
		f.mu.Lock()
		f.nextSession++
		sessionID = fmt.Sprintf("session-%d", f.nextSession)
		f.sessions[sessionID] = struct{}{}
		f.mu.Unlock()
		w.Header().Set("Mcp-Session-Id", sessionID)
	} else {
		f.mu.Lock()
		_, ok := f.sessions[sessionID]
		f.mu.Unlock()
		if sessionID == "" || !ok {
			f.t.Errorf("method %s has missing or unknown session header", req.Method)
			http.Error(w, "missing session", http.StatusBadRequest)
			return
		}
	}

	f.mu.Lock()
	f.requests = append(f.requests, fakeMCPRequest{
		Method:    req.Method,
		SessionID: sessionID,
		Params:    append(json.RawMessage(nil), req.Params...),
		ID:        append(json.RawMessage(nil), req.ID...),
	})
	f.mu.Unlock()

	if f.override != nil && f.override(w, req) {
		return
	}

	switch req.Method {
	case "initialize":
		f.writeResult(w, r, req.ID, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": "fake-figma", "version": "1.0"},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "tools/list":
		tools := make([]map[string]string, 0, len(f.tools))
		for _, name := range f.tools {
			tools = append(tools, map[string]string{"name": name})
		}
		f.writeResult(w, r, req.ID, map[string]any{"tools": tools})
	case "tools/call":
		var params struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			f.t.Errorf("decode tools/call params: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch params.Name {
		case testDesignContextTool:
			content := make([]map[string]string, 0, len(f.contextText))
			for _, text := range f.contextText {
				content = append(content, map[string]string{"type": "text", "text": text})
			}
			f.writeResult(w, r, req.ID, map[string]any{"content": content, "isError": false})
		case testScreenshotTool:
			data := base64.StdEncoding.EncodeToString(f.screenshot)
			if f.screenshotData != nil {
				data = *f.screenshotData
			}
			f.writeResult(w, r, req.ID, map[string]any{
				"content": []map[string]string{{
					"type":     "image",
					"data":     data,
					"mimeType": f.screenshotMIME,
				}},
				"isError": false,
			})
		default:
			f.t.Errorf("unexpected tool name %q", params.Name)
			writeFakeRPCError(w, req.ID, -32601, "unknown tool")
		}
	default:
		f.t.Errorf("unexpected method %q", req.Method)
		writeFakeRPCError(w, req.ID, -32601, "method not found")
	}
}

func (f *fakeMCPServer) writeResult(w http.ResponseWriter, r *http.Request, id json.RawMessage, result any) {
	if !f.sse {
		writeFakeRPCResult(w, id, result)
		return
	}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		f.t.Errorf("marshal SSE result: %v", err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	_, _ = io.WriteString(w, ": keepalive\n\n")
	_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n")
	_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\ndata: \"id\":%s,\ndata: \"result\":%s}\n\n", id, resultJSON)
	if f.holdSSE {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
}

func (f *fakeMCPServer) recordedRequests() []fakeMCPRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeMCPRequest(nil), f.requests...)
}

func (f *fakeMCPServer) sessionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sessions)
}

func writeFakeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func writeFakeRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": message},
	})
}

func assertMethods(t *testing.T, got []fakeMCPRequest, want ...string) {
	t.Helper()
	methods := make([]string, 0, len(got))
	for _, req := range got {
		methods = append(methods, req.Method)
	}
	if !reflect.DeepEqual(methods, want) {
		t.Fatalf("methods=%v, want %v", methods, want)
	}
}

func TestClientPingUsesAuthenticatedIndependentSession(t *testing.T) {
	f := newFakeMCPServer(t, "required-token")
	client := NewClient(f.server.URL, "required-token")
	var _ DesignFetcher = client
	if client.httpClient.Timeout != 60*time.Second {
		t.Fatalf("HTTP timeout=%s, want 60s", client.httpClient.Timeout)
	}

	if err := client.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	requests := f.recordedRequests()
	assertMethods(t, requests, "initialize", "notifications/initialized", "tools/list")
	if len(requests[0].ID) == 0 || len(requests[2].ID) == 0 {
		t.Fatal("JSON-RPC requests must have IDs")
	}
	if len(requests[1].ID) != 0 {
		t.Fatal("initialized notification must not have an ID")
	}
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(requests[0].Params, &params); err != nil {
		t.Fatal(err)
	}
	if params.ProtocolVersion != "2024-11-05" {
		t.Fatalf("protocolVersion=%q", params.ProtocolVersion)
	}
	for _, req := range requests[1:] {
		if req.SessionID != requests[0].SessionID || req.SessionID == "" {
			t.Fatalf("session was not propagated: %+v", requests)
		}
	}
}

func TestClientPingAllowsOptionalBearerToken(t *testing.T) {
	f := newFakeMCPServer(t, "")
	if err := NewClient(f.server.URL, "").Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestClientPingAcceptsMultilineSSEAndOpenStreams(t *testing.T) {
	f := newFakeMCPServer(t, "required-token")
	f.sse = true
	f.holdSSE = true
	client := NewClient(f.server.URL, "required-token")
	client.httpClient.Timeout = time.Second
	start := time.Now()
	if err := client.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 750*time.Millisecond {
		t.Fatalf("Ping waited for SSE streams to close: %s", elapsed)
	}
	assertMethods(t, f.recordedRequests(), "initialize", "notifications/initialized", "tools/list")
}

func TestClientFetchSnapshotAcceptsSSEToolResponses(t *testing.T) {
	f := newFakeMCPServer(t, "required-token")
	f.sse = true
	f.holdSSE = true
	client := NewClient(f.server.URL, "required-token")
	client.httpClient.Timeout = time.Second
	start := time.Now()
	got, err := client.FetchSnapshot(context.Background(), testDesignRef())
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 750*time.Millisecond {
		t.Fatalf("FetchSnapshot waited for SSE streams to close: %s", elapsed)
	}
	if got.Content != "design context" || !bytes.Equal(got.Screenshot, testPNG()) || got.ScreenshotMIME != "image/png" {
		t.Fatalf("snapshot=%+v", got)
	}
	assertMethods(t, f.recordedRequests(), "initialize", "notifications/initialized", "tools/call", "tools/call")
}

func TestClientRejectsSSEThatEndsWithoutTargetResponse(t *testing.T) {
	f := newFakeMCPServer(t, "")
	f.override = func(w http.ResponseWriter, req fakeRPCRequest) bool {
		if req.Method != "initialize" {
			return false
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
		return true
	}
	err := NewClient(f.server.URL, "").Ping(context.Background())
	if !errors.Is(err, ErrMCPUnavailable) {
		t.Fatalf("error=%v, want ErrMCPUnavailable", err)
	}
}

func TestClientRejectsOversizedSSEResponse(t *testing.T) {
	f := newFakeMCPServer(t, "")
	f.override = func(w http.ResponseWriter, req fakeRPCRequest) bool {
		if req.Method != "initialize" {
			return false
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(bytes.Repeat([]byte{'x'}, (8<<20)+1))
		return true
	}
	err := NewClient(f.server.URL, "").Ping(context.Background())
	if !errors.Is(err, ErrMCPUnavailable) {
		t.Fatalf("error=%v, want ErrMCPUnavailable", err)
	}
	if !strings.Contains(err.Error(), "超过") {
		t.Fatalf("error=%v, want response size error", err)
	}
}

func TestClientFetchSnapshotUsesFixedToolsAndArguments(t *testing.T) {
	f := newFakeMCPServer(t, "required-token")
	client := NewClient(f.server.URL, "required-token")
	ref := testDesignRef()

	got, err := client.FetchSnapshot(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ref != ref {
		t.Fatalf("Ref=%+v, want %+v", got.Ref, ref)
	}
	if got.Content != "design context" {
		t.Fatalf("Content=%q", got.Content)
	}
	if !bytes.Equal(got.Screenshot, testPNG()) {
		t.Fatalf("Screenshot=%v, want %v", got.Screenshot, testPNG())
	}
	if got.ScreenshotMIME != "image/png" {
		t.Fatalf("ScreenshotMIME=%q", got.ScreenshotMIME)
	}

	requests := f.recordedRequests()
	assertMethods(t, requests, "initialize", "notifications/initialized", "tools/call", "tools/call")
	var names []string
	for _, req := range requests[2:] {
		var params struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			t.Fatal(err)
		}
		names = append(names, params.Name)
		wantArgs := map[string]string{"fileKey": "abc123", "nodeId": "12:34"}
		if !reflect.DeepEqual(params.Arguments, wantArgs) {
			t.Fatalf("tool %s arguments=%v, want %v", params.Name, params.Arguments, wantArgs)
		}
	}
	if !reflect.DeepEqual(names, []string{testDesignContextTool, testScreenshotTool}) {
		t.Fatalf("tool names=%v", names)
	}
}

func TestClientFetchSnapshotAllowsMaximumSizes(t *testing.T) {
	f := newFakeMCPServer(t, "")
	f.contextText = []string{strings.Repeat("x", 200<<10)}
	f.screenshot = bytes.Repeat([]byte{0x5a}, 5<<20)

	got, err := NewClient(f.server.URL, "").FetchSnapshot(context.Background(), testDesignRef())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Content) != 200<<10 {
		t.Fatalf("text size=%d", len(got.Content))
	}
	if len(got.Screenshot) != 5<<20 {
		t.Fatalf("screenshot size=%d", len(got.Screenshot))
	}
	if got.Screenshot[0] != 0x5a || got.Screenshot[len(got.Screenshot)-1] != 0x5a {
		t.Fatal("screenshot bytes were changed")
	}
}

func TestClientFetchSnapshotUsesIndependentConcurrentSessions(t *testing.T) {
	f := newFakeMCPServer(t, "")
	client := NewClient(f.server.URL, "")
	const callers = 4
	start := make(chan struct{})
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			snapshot, err := client.FetchSnapshot(context.Background(), testDesignRef())
			if err == nil && snapshot.Content != "design context" {
				err = fmt.Errorf("unexpected content %q", snapshot.Content)
			}
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if got := f.sessionCount(); got != callers {
		t.Fatalf("sessions=%d, want %d", got, callers)
	}
}

func TestClientPingRejectsMissingRequiredTools(t *testing.T) {
	tests := []struct {
		name  string
		tools []string
	}{
		{name: "design context missing", tools: []string{testScreenshotTool}},
		{name: "screenshot missing", tools: []string{testDesignContextTool}},
		{name: "both missing", tools: []string{"unrelated_tool"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeMCPServer(t, "")
			f.tools = tt.tools
			err := NewClient(f.server.URL, "").Ping(context.Background())
			if !errors.Is(err, ErrMCPUnavailable) {
				t.Fatalf("error=%v, want ErrMCPUnavailable", err)
			}
			if !errors.Is(err, ErrMCPIncompatible) {
				t.Fatalf("error=%v, want ErrMCPIncompatible", err)
			}
			assertMethods(t, f.recordedRequests(), "initialize", "notifications/initialized", "tools/list")
		})
	}
}

func TestClientClassifiesProtocolFailures(t *testing.T) {
	tests := []struct {
		name     string
		fetch    bool
		override func(http.ResponseWriter, fakeRPCRequest) bool
	}{
		{
			name: "initialize JSON-RPC error",
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "initialize" {
					return false
				}
				writeFakeRPCError(w, req.ID, -32000, "initialize failed")
				return true
			},
		},
		{
			name: "initialize result missing protocol version",
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "initialize" {
					return false
				}
				writeFakeRPCResult(w, req.ID, map[string]any{})
				return true
			},
		},
		{
			name: "tools list JSON-RPC error",
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "tools/list" {
					return false
				}
				writeFakeRPCError(w, req.ID, -32001, "list failed")
				return true
			},
		},
		{
			name:  "tool result isError",
			fetch: true,
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "tools/call" {
					return false
				}
				writeFakeRPCResult(w, req.ID, map[string]any{
					"content": []map[string]string{{"type": "text", "text": "tool failed"}},
					"isError": true,
				})
				return true
			},
		},
		{
			name: "malformed JSON",
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "initialize" {
					return false
				}
				_, _ = w.Write([]byte("{not-json"))
				return true
			},
		},
		{
			name: "wrong response ID",
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "initialize" {
					return false
				}
				writeFakeRPCResult(w, json.RawMessage("999"), map[string]any{})
				return true
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeMCPServer(t, "")
			f.override = tt.override
			client := NewClient(f.server.URL, "")
			var err error
			if tt.fetch {
				_, err = client.FetchSnapshot(context.Background(), testDesignRef())
			} else {
				err = client.Ping(context.Background())
			}
			if !errors.Is(err, ErrMCPUnavailable) {
				t.Fatalf("error=%v, want ErrMCPUnavailable", err)
			}
		})
	}
}

func TestClientRejectsOversizedRPCResponse(t *testing.T) {
	f := newFakeMCPServer(t, "")
	f.override = func(w http.ResponseWriter, req fakeRPCRequest) bool {
		if req.Method != "initialize" {
			return false
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, (8<<20)+1))
		return true
	}
	err := NewClient(f.server.URL, "").Ping(context.Background())
	if !errors.Is(err, ErrMCPUnavailable) {
		t.Fatalf("error=%v, want ErrMCPUnavailable", err)
	}
}

func TestClientRejectsInvalidDesignContent(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(*fakeMCPServer)
		tooLarge bool
	}{
		{name: "whitespace text", setup: func(f *fakeMCPServer) { f.contextText = []string{" \n\t "} }},
		{name: "text too large", setup: func(f *fakeMCPServer) { f.contextText = []string{strings.Repeat("x", (200<<10)+1)} }, tooLarge: true},
		{name: "empty screenshot", setup: func(f *fakeMCPServer) { f.screenshot = nil }},
		{name: "unsupported MIME", setup: func(f *fakeMCPServer) { f.screenshotMIME = "image/svg+xml" }},
		{name: "invalid base64", setup: func(f *fakeMCPServer) {
			data := "not-base64!"
			f.screenshotData = &data
		}},
		{name: "screenshot too large", setup: func(f *fakeMCPServer) { f.screenshot = make([]byte, (5<<20)+1) }, tooLarge: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeMCPServer(t, "")
			tt.setup(f)
			snapshot, err := NewClient(f.server.URL, "").FetchSnapshot(context.Background(), testDesignRef())
			if !errors.Is(err, ErrInvalidDesign) {
				t.Fatalf("error=%v, want ErrInvalidDesign", err)
			}
			if errors.Is(err, ErrDesignTooLarge) != tt.tooLarge {
				t.Fatalf("error=%v, ErrDesignTooLarge match=%t, want %t", err, errors.Is(err, ErrDesignTooLarge), tt.tooLarge)
			}
			if snapshot != nil {
				t.Fatalf("snapshot=%+v, want nil", snapshot)
			}
		})
	}
}

func TestClientErrorsRedactBearerToken(t *testing.T) {
	const token = "super-secret-token"
	tests := []struct {
		name     string
		fetch    bool
		override func(http.ResponseWriter, fakeRPCRequest) bool
	}{
		{
			name: "HTTP error summary",
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "initialize" {
					return false
				}
				http.Error(w, "upstream echoed "+token, http.StatusInternalServerError)
				return true
			},
		},
		{
			name: "JSON-RPC error",
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "initialize" {
					return false
				}
				writeFakeRPCError(w, req.ID, -32000, "upstream echoed "+token)
				return true
			},
		},
		{
			name: "malformed response summary",
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "initialize" {
					return false
				}
				_, _ = w.Write([]byte("invalid json " + token))
				return true
			},
		},
		{
			name:  "tool error text",
			fetch: true,
			override: func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "tools/call" {
					return false
				}
				writeFakeRPCResult(w, req.ID, map[string]any{
					"content": []map[string]string{{"type": "text", "text": "tool echoed " + token}},
					"isError": true,
				})
				return true
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeMCPServer(t, token)
			f.override = tt.override
			client := NewClient(f.server.URL, token)
			var err error
			if tt.fetch {
				_, err = client.FetchSnapshot(context.Background(), testDesignRef())
			} else {
				err = client.Ping(context.Background())
			}
			if !errors.Is(err, ErrMCPUnavailable) {
				t.Fatalf("error=%v, want ErrMCPUnavailable", err)
			}
			if strings.Contains(err.Error(), token) {
				t.Fatalf("error leaked bearer token: %v", err)
			}
			if !strings.Contains(err.Error(), "***") {
				t.Fatalf("error does not contain redaction marker: %v", err)
			}
		})
	}
}

func TestClientJSONRPCErrorMessageUsesRedactedSummaryLimit(t *testing.T) {
	const token = "super-secret-token"
	f := newFakeMCPServer(t, token)
	message := strings.Repeat("a", 300) + token + strings.Repeat("b", 400)
	f.override = func(w http.ResponseWriter, req fakeRPCRequest) bool {
		if req.Method != "initialize" {
			return false
		}
		writeFakeRPCError(w, req.ID, -32000, message)
		return true
	}
	err := NewClient(f.server.URL, token).Ping(context.Background())
	if !errors.Is(err, ErrMCPUnavailable) {
		t.Fatalf("error=%v, want ErrMCPUnavailable", err)
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaked bearer token: %v", err)
	}
	wantSummary := strings.Repeat("a", 300) + "***" + strings.Repeat("b", 209) + "...（截断）"
	if !strings.Contains(err.Error(), wantSummary) {
		t.Fatalf("JSON-RPC error message was not limited to 512 redacted bytes: %v", err)
	}
	if strings.Contains(err.Error(), strings.Repeat("b", 210)) {
		t.Fatalf("JSON-RPC error message was not truncated: %v", err)
	}
}

func TestClientInvalidDesignErrorRedactsBearerToken(t *testing.T) {
	const token = "super-secret-token"
	f := newFakeMCPServer(t, token)
	f.screenshotMIME = "image/" + token
	_, err := NewClient(f.server.URL, token).FetchSnapshot(context.Background(), testDesignRef())
	if !errors.Is(err, ErrInvalidDesign) {
		t.Fatalf("error=%v, want ErrInvalidDesign", err)
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaked bearer token: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("error does not contain redaction marker: %v", err)
	}
}

func TestClientPreCanceledContextPreservesCauseAndRedactsToken(t *testing.T) {
	const token = "super-secret-token"
	f := newFakeMCPServer(t, token)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err := NewClient(f.server.URL+"/?access_token="+token, token).Ping(ctx)
	if !errors.Is(err, ErrMCPUnavailable) {
		t.Fatalf("error=%v, want ErrMCPUnavailable", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v, want context.Canceled in chain", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatal("pre-canceled request did not return promptly")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaked bearer token: %v", err)
	}
}

func TestClientSSEReadPreservesContextCancellationAndDeadline(t *testing.T) {
	tests := []struct {
		name string
		want error
	}{
		{name: "cancellation", want: context.Canceled},
		{name: "deadline", want: context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeMCPServer(t, "")
			started := make(chan struct{})
			f.override = func(w http.ResponseWriter, req fakeRPCRequest) bool {
				if req.Method != "initialize" {
					return false
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, ": waiting for response\n\n")
				w.(http.Flusher).Flush()
				close(started)
				<-req.ctx.Done()
				return true
			}

			ctx := context.Background()
			cancel := func() {}
			if tt.want == context.Canceled {
				ctx, cancel = context.WithCancel(ctx)
			} else {
				var timeoutCancel context.CancelFunc
				ctx, timeoutCancel = context.WithTimeout(ctx, 150*time.Millisecond)
				cancel = timeoutCancel
			}
			defer cancel()
			errCh := make(chan error, 1)
			go func() { errCh <- NewClient(f.server.URL, "").Ping(ctx) }()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("SSE response did not start")
			}
			if tt.want == context.Canceled {
				cancel()
			}
			select {
			case err := <-errCh:
				if !errors.Is(err, ErrMCPUnavailable) {
					t.Fatalf("error=%v, want ErrMCPUnavailable", err)
				}
				if !errors.Is(err, tt.want) {
					t.Fatalf("error=%v, want %v in chain", err, tt.want)
				}
			case <-time.After(time.Second):
				t.Fatal("canceled SSE read did not return promptly")
			}
		})
	}
}

func TestClientNetworkFailureIsUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	endpoint := server.URL
	server.Close()
	err := NewClient(endpoint, "").Ping(context.Background())
	if !errors.Is(err, ErrMCPUnavailable) {
		t.Fatalf("error=%v, want ErrMCPUnavailable", err)
	}
}
