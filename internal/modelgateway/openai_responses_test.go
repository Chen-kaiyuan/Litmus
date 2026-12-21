package modelgateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	mg "github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
)

type recordedResponsesRequest struct {
	Path          string
	Authorization string
	Body          struct {
		Model       string  `json:"model"`
		Stream      bool    `json:"stream"`
		ToolChoice  string  `json:"tool_choice"`
		Temperature float64 `json:"temperature"`
		MaxTokens   int     `json:"max_output_tokens"`
		Input       []struct {
			Type      string          `json:"type"`
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			CallID    string          `json:"call_id"`
			Name      string          `json:"name"`
			Arguments string          `json:"arguments"`
			Output    string          `json:"output"`
		} `json:"input"`
		Tools []struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"tools"`
	}
}

func TestOpenAIResponsesStreamsTypedRequestAndFunctionCalls(t *testing.T) {
	recorded := make(chan recordedResponsesRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var record recordedResponsesRequest
		record.Path = r.URL.Path
		record.Authorization = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&record.Body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		recorded <- record
		writeSSE(w,
			": heartbeat\n\n",
			"event: response.output_text.delta\n",
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hel\"}\n\n",
			"data: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"id\":\"fc_1\",\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"get_weather\",\"arguments\":\"\"}}\n\n",
			"data: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc_1\",\"output_index\":1,\"delta\":\"{\\\"ci\"}\n\n",
			"data: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc_1\",\"output_index\":1,\"delta\":\"ty\\\":\\\"Paris\\\"}\"}\n\n",
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"lo\"}\n\n",
			"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":4,\"output_tokens\":6,\"total_tokens\":10}}}\n\n",
		)
	}))
	defer srv.Close()

	gateway, err := mg.NewOpenAIResponses(mg.Config{APIFormat: "openai-responses", Model: "gpt-responses", BaseURL: srv.URL + "/v1/", APIKey: "sk-responses"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	events, err := runStream(t, gateway, protocolRequest("gpt-responses"))
	if err != nil {
		t.Fatal(err)
	}
	record := <-recorded
	if record.Path != "/v1/responses" || record.Authorization != "Bearer sk-responses" {
		t.Fatalf("请求 path=%q auth=%q", record.Path, record.Authorization)
	}
	body := record.Body
	if body.Model != "gpt-responses" || !body.Stream || body.ToolChoice != "required" || body.Temperature != 0.25 || body.MaxTokens != 123 {
		t.Fatalf("请求基础字段异常: %+v", body)
	}
	if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Name != "get_weather" || body.Tools[0].Description != "Read weather" || !json.Valid(body.Tools[0].Parameters) {
		t.Fatalf("tools 编码异常: %+v", body.Tools)
	}
	if len(body.Input) != 4 || body.Input[0].Role != "system" || body.Input[2].Type != "function_call" || body.Input[2].CallID != "call_previous" || body.Input[2].Arguments != `{"old":true}` || body.Input[3].Type != "function_call_output" || body.Input[3].CallID != "call_previous" || body.Input[3].Output != "previous result" {
		t.Fatalf("input 编码异常: %+v", body.Input)
	}
	var userParts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL string `json:"image_url"`
	}
	if err := json.Unmarshal(body.Input[1].Content, &userParts); err != nil {
		t.Fatalf("用户 input content 应为数组: %v (%s)", err, body.Input[1].Content)
	}
	if len(userParts) != 2 || userParts[0].Type != "input_text" || userParts[0].Text != "inspect this image" || userParts[1].Type != "input_image" || userParts[1].ImageURL != "data:image/png;base64,AAEC" {
		t.Fatalf("图片 ContentPart 编码异常: %+v", userParts)
	}

	want := []mg.StreamEvent{
		{Type: mg.StreamTextDelta, Text: "Hel"},
		{Type: mg.StreamTextDelta, Text: "lo"},
		{Type: mg.StreamToolCall, ToolCall: &mg.ToolCall{ID: "call_1", Name: "get_weather", Arguments: json.RawMessage(`{"city":"Paris"}`)}},
		{Type: mg.StreamUsage, Usage: &mg.Usage{InputTokens: 4, OutputTokens: 6, TotalTokens: 10}},
	}
	if !reflect.DeepEqual(events, want) {
		encoded, _ := json.Marshal(events)
		t.Fatalf("流事件不符: %s", encoded)
	}
}

func TestOpenAIResponsesUsesCompletedFunctionCallItem(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"fc_done\",\"type\":\"function_call\",\"call_id\":\"call_done\",\"name\":\"finished_tool\",\"arguments\":\"{\\\"done\\\":true}\"}}\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIResponses(mg.Config{APIFormat: "openai-responses", Model: "gpt", BaseURL: srv.URL, APIKey: "sk"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	events, err := runStream(t, gateway, mg.Request{Model: "gpt"})
	if err != nil {
		t.Fatal(err)
	}
	want := []mg.StreamEvent{{Type: mg.StreamToolCall, ToolCall: &mg.ToolCall{ID: "call_done", Name: "finished_tool", Arguments: json.RawMessage(`{"done":true}`)}}}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("completed function call 未解析: %+v", events)
	}
}

func TestOpenAIResponsesRejectsMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: not-json\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIResponses(mg.Config{APIFormat: "openai-responses", Model: "gpt", BaseURL: srv.URL, APIKey: "sk-malformed"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: "gpt"})
	assertSecretAbsent(t, err, "sk-malformed")
}

func TestOpenAIResponsesRedactsSecretOnHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"bad sk-responses-secret"}`))
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIResponses(mg.Config{APIFormat: "openai-responses", Model: "gpt", BaseURL: srv.URL, APIKey: "sk-responses-secret"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: "gpt"})
	assertSecretAbsent(t, err, "sk-responses-secret")
	if !strings.Contains(err.Error(), "502") {
		t.Fatalf("错误缺少安全状态摘要: %v", err)
	}
}

func TestOpenAIResponsesStopsOnEmitError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"first\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"second\"}\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIResponses(mg.Config{APIFormat: "openai-responses", Model: "gpt", BaseURL: srv.URL, APIKey: "sk"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("emit failed")
	calls := 0
	err = gateway.Stream(context.Background(), mg.Request{Model: "gpt"}, func(mg.StreamEvent) error {
		calls++
		return sentinel
	})
	if !errors.Is(err, sentinel) || calls != 1 {
		t.Fatalf("emit err=%v calls=%d", err, calls)
	}
}

func TestOpenAIResponsesContextCancellationInterruptsStream(t *testing.T) {
	testGatewayCancellation(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIResponses(config, client)
	}, "openai-responses", "gpt")
}
