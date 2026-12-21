package modelgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestMockStreamsToolCallAndUsage(t *testing.T) {
	mock := NewMock([]Script{{Events: []StreamEvent{
		{Type: StreamToolCall, ToolCall: &ToolCall{ID: "call-1", Name: "list_cases", Arguments: json.RawMessage(`{"project_id":"7"}`)}},
		{Type: StreamUsage, Usage: &Usage{InputTokens: 11, OutputTokens: 3, TotalTokens: 14}},
	}}})
	var got []StreamEvent
	err := mock.Stream(context.Background(), Request{Model: "mock-case-designer"}, func(e StreamEvent) error { got = append(got, e); return nil })
	if err != nil || len(got) != 2 || got[0].ToolCall.ID != "call-1" {
		t.Fatalf("events=%v err=%v", got, err)
	}
	if got[0].ToolCall.Name != "list_cases" || string(got[0].ToolCall.Arguments) != `{"project_id":"7"}` ||
		got[1].Usage == nil || got[1].Usage.InputTokens != 11 || got[1].Usage.OutputTokens != 3 || got[1].Usage.TotalTokens != 14 {
		t.Fatalf("unexpected event payloads: %+v", got)
	}
	if mock.Requests()[0].Model != "mock-case-designer" {
		t.Fatal("未记录 typed request")
	}
}

func TestMockStreamsTextDelta(t *testing.T) {
	mock := NewMock([]Script{{Events: []StreamEvent{{Type: StreamTextDelta, Text: "draft"}}}})
	var got []StreamEvent
	if err := mock.Stream(context.Background(), Request{Model: "mock"}, func(event StreamEvent) error {
		got = append(got, event)
		return nil
	}); err != nil {
		t.Fatalf("Stream() error = %v", err)
	}
	if len(got) != 1 || got[0].Type != StreamTextDelta || got[0].Text != "draft" {
		t.Fatalf("events = %v", got)
	}
}

func TestMockReturnsInjectedScriptError(t *testing.T) {
	injected := errors.New("injected provider failure")
	mock := NewMock([]Script{{Err: injected}})
	err := mock.Stream(context.Background(), Request{Model: "mock"}, func(StreamEvent) error { return nil })
	if !errors.Is(err, injected) {
		t.Fatalf("Stream() error = %v, want injected error", err)
	}
}

func TestMockPropagatesEmitError(t *testing.T) {
	emitErr := errors.New("consumer stopped")
	mock := NewMock([]Script{{Events: []StreamEvent{
		{Type: StreamTextDelta, Text: "first"},
		{Type: StreamTextDelta, Text: "second"},
	}}})
	var count int
	err := mock.Stream(context.Background(), Request{Model: "mock"}, func(StreamEvent) error {
		count++
		return emitErr
	})
	if !errors.Is(err, emitErr) {
		t.Fatalf("Stream() error = %v, want emit error", err)
	}
	if count != 1 {
		t.Fatalf("emit calls = %d, want 1", count)
	}
}

func TestMockStopsWhenContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	mock := NewMock([]Script{{Events: []StreamEvent{
		{Type: StreamTextDelta, Text: "first"},
		{Type: StreamTextDelta, Text: "second"},
	}}})
	var got []StreamEvent
	err := mock.Stream(ctx, Request{Model: "mock"}, func(event StreamEvent) error {
		got = append(got, event)
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Stream() error = %v, want context.Canceled", err)
	}
	if len(got) != 1 {
		t.Fatalf("events = %v, want only first event", got)
	}
}

func TestMockReturnsCancellationForPreCanceledEmptyScript(t *testing.T) {
	for _, withScriptErr := range []bool{false, true} {
		name := "without script error"
		if withScriptErr {
			name = "with script error"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			scriptErr := errors.New("injected script error")
			script := Script{}
			if withScriptErr {
				script.Err = scriptErr
			}
			mock := NewMock([]Script{script})
			err := mock.Stream(ctx, Request{Model: "mock"}, func(StreamEvent) error {
				t.Fatal("emit must not be called for an empty script")
				return nil
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Stream() error = %v, want context.Canceled", err)
			}
			if errors.Is(err, scriptErr) {
				t.Fatalf("Stream() error = %v, script error must not override cancellation", err)
			}
			if len(mock.Requests()) != 1 {
				t.Fatal("valid canceled Stream call must still record its request")
			}
		})
	}
}

func TestMockReturnsCancellationAfterLastEmit(t *testing.T) {
	for _, withScriptErr := range []bool{false, true} {
		name := "without script error"
		if withScriptErr {
			name = "with script error"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			scriptErr := errors.New("injected script error")
			script := Script{Events: []StreamEvent{{Type: StreamTextDelta, Text: "last"}}}
			if withScriptErr {
				script.Err = scriptErr
			}
			mock := NewMock([]Script{script})
			var emitted int
			err := mock.Stream(ctx, Request{Model: "mock"}, func(StreamEvent) error {
				emitted++
				cancel()
				return nil
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Stream() error = %v, want context.Canceled", err)
			}
			if errors.Is(err, scriptErr) {
				t.Fatalf("Stream() error = %v, script error must not override cancellation", err)
			}
			if emitted != 1 {
				t.Fatalf("emit calls = %d, want 1", emitted)
			}
		})
	}
}

func TestMockReturnsExplicitErrorWhenScriptsAreExhausted(t *testing.T) {
	mock := NewMock([]Script{{Events: []StreamEvent{{Type: StreamTextDelta, Text: "only"}}}})
	emit := func(StreamEvent) error { return nil }
	if err := mock.Stream(context.Background(), Request{Model: "first"}, emit); err != nil {
		t.Fatalf("first Stream() error = %v", err)
	}
	err := mock.Stream(context.Background(), Request{Model: "second"}, emit)
	if err == nil || err.Error() != "modelgateway: mock script exhausted" {
		t.Fatalf("second Stream() error = %v, want script exhaustion error", err)
	}
}

func TestMockDeepCopiesRecordedRequests(t *testing.T) {
	req := Request{
		Model: "original-model",
		Messages: []Message{{
			Role: RoleAssistant,
			Content: []ContentPart{{
				Type: "image",
				Text: "original-content",
				Data: []byte{1, 2, 3},
			}},
			ToolCalls: []ToolCall{{
				ID:        "original-call",
				Arguments: json.RawMessage(`{"value":1}`),
			}},
			ToolResult: &ToolResult{ToolCallID: "original-call", Content: "original-result"},
		}},
		Tools: []ToolSpec{{
			Name:        "original-tool",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
	}
	mock := NewMock([]Script{{}})
	if err := mock.Stream(context.Background(), req, func(StreamEvent) error { return nil }); err != nil {
		t.Fatalf("Stream() error = %v", err)
	}

	req.Model = "mutated-model"
	req.Messages[0].Role = RoleUser
	req.Messages[0].Content[0].Text = "mutated-content"
	req.Messages[0].Content[0].Data[0] = 9
	req.Messages[0].ToolCalls[0].ID = "mutated-call"
	req.Messages[0].ToolCalls[0].Arguments[0] = '['
	req.Messages[0].ToolResult.Content = "mutated-result"
	req.Tools[0].Name = "mutated-tool"
	req.Tools[0].InputSchema[0] = '['

	got := mock.Requests()
	if got[0].Model != "original-model" ||
		got[0].Messages[0].Role != RoleAssistant ||
		got[0].Messages[0].Content[0].Text != "original-content" ||
		got[0].Messages[0].Content[0].Data[0] != 1 ||
		got[0].Messages[0].ToolCalls[0].ID != "original-call" ||
		string(got[0].Messages[0].ToolCalls[0].Arguments) != `{"value":1}` ||
		got[0].Messages[0].ToolResult.Content != "original-result" ||
		got[0].Tools[0].Name != "original-tool" ||
		string(got[0].Tools[0].InputSchema) != `{"type":"object"}` {
		t.Fatalf("recorded request changed after caller mutation: %+v", got[0])
	}

	got[0].Model = "returned-mutation"
	got[0].Messages[0].Content[0].Data[1] = 8
	got[0].Messages[0].ToolCalls[0].Arguments[1] = ']'
	got[0].Messages[0].ToolResult.Content = "returned-result"
	got[0].Tools[0].InputSchema[1] = ']'

	again := mock.Requests()
	if again[0].Model != "original-model" ||
		again[0].Messages[0].Content[0].Data[1] != 2 ||
		string(again[0].Messages[0].ToolCalls[0].Arguments) != `{"value":1}` ||
		again[0].Messages[0].ToolResult.Content != "original-result" ||
		string(again[0].Tools[0].InputSchema) != `{"type":"object"}` {
		t.Fatalf("Requests() exposed internal data: %+v", again[0])
	}
}

func TestMockDeepCopiesScripts(t *testing.T) {
	events := []StreamEvent{
		{Type: StreamToolCall, ToolCall: &ToolCall{ID: "original-call", Arguments: json.RawMessage(`{"value":1}`)}},
		{Type: StreamUsage, Usage: &Usage{InputTokens: 4}},
	}
	mock := NewMock([]Script{{Events: events}})
	events[0].Type = StreamTextDelta
	events[0].ToolCall.ID = "mutated-call"
	events[0].ToolCall.Arguments[0] = '['
	events[1].Usage.InputTokens = 99

	var got []StreamEvent
	if err := mock.Stream(context.Background(), Request{Model: "mock"}, func(event StreamEvent) error {
		got = append(got, event)
		return nil
	}); err != nil {
		t.Fatalf("Stream() error = %v", err)
	}
	if got[0].Type != StreamToolCall || got[0].ToolCall.ID != "original-call" ||
		string(got[0].ToolCall.Arguments) != `{"value":1}` || got[1].Usage.InputTokens != 4 {
		t.Fatalf("emitted events changed after script mutation: %+v", got)
	}
}

func TestMockConsumesScriptsAtomically(t *testing.T) {
	const count = 64
	scripts := make([]Script, count)
	for i := range scripts {
		scripts[i].Events = []StreamEvent{{Type: StreamTextDelta, Text: fmt.Sprint(i)}}
	}
	mock := NewMock(scripts)
	start := make(chan struct{})
	errs := make(chan error, count)
	texts := make(chan string, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			var got []StreamEvent
			err := mock.Stream(context.Background(), Request{Model: fmt.Sprint(id)}, func(event StreamEvent) error {
				got = append(got, event)
				return nil
			})
			if err != nil {
				errs <- err
				return
			}
			if len(got) != 1 {
				errs <- fmt.Errorf("request %d received events %v", id, got)
				return
			}
			texts <- got[0].Text
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	close(texts)
	for err := range errs {
		t.Error(err)
	}
	seenEvents := make(map[string]bool, count)
	for text := range texts {
		seenEvents[text] = true
	}
	for i := 0; i < count; i++ {
		if !seenEvents[fmt.Sprint(i)] {
			t.Errorf("script %d was not consumed exactly once", i)
		}
	}

	requests := mock.Requests()
	if len(requests) != count {
		t.Fatalf("len(Requests()) = %d, want %d", len(requests), count)
	}
	seen := make(map[string]bool, count)
	for _, request := range requests {
		seen[request.Model] = true
	}
	for i := 0; i < count; i++ {
		if !seen[fmt.Sprint(i)] {
			t.Errorf("request %d was not recorded", i)
		}
	}
}

func TestRequestValidate(t *testing.T) {
	if err := (Request{Model: "model"}).Validate(); err != nil {
		t.Fatalf("valid Request.Validate() error = %v", err)
	}
	if err := (Request{}).Validate(); err == nil {
		t.Fatal("Request.Validate() accepted an empty model")
	}
}

func TestStreamEventValidate(t *testing.T) {
	valid := []StreamEvent{
		{Type: StreamTextDelta},
		{Type: StreamToolCall, ToolCall: &ToolCall{}},
		{Type: StreamUsage, Usage: &Usage{}},
	}
	for _, event := range valid {
		if err := event.Validate(); err != nil {
			t.Errorf("valid %s event.Validate() error = %v", event.Type, err)
		}
	}
	invalid := []StreamEvent{
		{},
		{Type: "unknown"},
		{Type: StreamToolCall},
		{Type: StreamUsage},
	}
	for _, event := range invalid {
		if err := event.Validate(); err == nil {
			t.Errorf("invalid event.Validate() succeeded: %+v", event)
		}
	}
}

func TestRequestJSONUsesContractFieldNames(t *testing.T) {
	request := Request{
		Model: "model",
		Messages: []Message{{
			Role:       RoleTool,
			Content:    []ContentPart{{Type: "image", MIMEType: "image/png", Data: []byte{1}}},
			ToolCalls:  []ToolCall{{ID: "call", Name: "tool", Arguments: json.RawMessage(`{"value":1}`)}},
			ToolResult: &ToolResult{ToolCallID: "call", Content: "ok", Simulated: true},
		}},
		Tools:       []ToolSpec{{Name: "tool", Description: "description", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		ToolChoice:  "auto",
		Temperature: 0.5,
		MaxTokens:   8,
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	got := string(data)
	for _, field := range []string{
		`"model"`, `"messages"`, `"mime_type"`, `"tool_calls"`, `"tool_call_id"`,
		`"is_error"`, `"simulated"`, `"tools"`, `"input_schema"`, `"tool_choice"`,
		`"temperature"`, `"max_tokens"`,
	} {
		if !strings.Contains(got, field) {
			t.Errorf("JSON %s does not contain field %s", got, field)
		}
	}
}

func TestRuntimeSnapshotJSONContainsNoCredentials(t *testing.T) {
	data, err := json.Marshal(RuntimeSnapshot{
		ModelID: 7, APIFormat: "openai", Model: "model", BaseURL: "https://example.test", Temperature: 0.5,
	})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	got := strings.ToLower(string(data))
	for _, forbidden := range []string{"api_key", "apikey", "credential", "ciphertext"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("RuntimeSnapshot JSON contains %q: %s", forbidden, got)
		}
	}
}

func TestMockRejectsNilEmitWithoutConsumingScript(t *testing.T) {
	mock := NewMock([]Script{{Events: []StreamEvent{{Type: StreamTextDelta, Text: "original"}}}})
	var err error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Errorf("Stream() panicked with nil emit: %v", recovered)
			}
		}()
		err = mock.Stream(context.Background(), Request{Model: "nil-emit"}, nil)
	}()
	if err == nil || err.Error() != "modelgateway: nil emit callback" {
		t.Errorf("Stream() error = %v, want explicit nil emit error", err)
	}
	if requests := mock.Requests(); len(requests) != 0 {
		t.Errorf("nil emit recorded requests: %+v", requests)
	}

	var got []StreamEvent
	if err := mock.Stream(context.Background(), Request{Model: "valid"}, func(event StreamEvent) error {
		got = append(got, event)
		return nil
	}); err != nil {
		t.Fatalf("Stream() after nil emit error = %v, original script must remain", err)
	}
	if len(got) != 1 || got[0].Text != "original" {
		t.Fatalf("events after nil emit = %v, want original script", got)
	}
}

func TestMockRejectsInvalidRequestWithoutConsumingScript(t *testing.T) {
	mock := NewMock([]Script{{Events: []StreamEvent{{Type: StreamTextDelta, Text: "valid"}}}})
	if err := mock.Stream(context.Background(), Request{}, func(StreamEvent) error { return nil }); err == nil {
		t.Fatal("Stream() accepted an invalid request")
	}
	var got []StreamEvent
	if err := mock.Stream(context.Background(), Request{Model: "valid"}, func(event StreamEvent) error {
		got = append(got, event)
		return nil
	}); err != nil {
		t.Fatalf("valid Stream() after invalid request error = %v", err)
	}
	if len(got) != 1 || got[0].Text != "valid" {
		t.Fatalf("script was consumed by invalid request: %v", got)
	}
}

func TestMockRejectsInvalidScriptEvent(t *testing.T) {
	mock := NewMock([]Script{{Events: []StreamEvent{{Type: StreamToolCall}}}})
	called := false
	err := mock.Stream(context.Background(), Request{Model: "valid"}, func(StreamEvent) error {
		called = true
		return nil
	})
	if err == nil {
		t.Fatal("Stream() accepted an invalid script event")
	}
	if called {
		t.Fatal("emit was called for an invalid script event")
	}
}
