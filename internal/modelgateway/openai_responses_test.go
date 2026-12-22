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
		Model        string  `json:"model"`
		Instructions string  `json:"instructions"`
		Stream       bool    `json:"stream"`
		ToolChoice   string  `json:"tool_choice"`
		Temperature  float64 `json:"temperature"`
		MaxTokens    int     `json:"max_output_tokens"`
		Input        []struct {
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

func TestOpenAIResponsesRejectsBaseURLQueryAndFragment(t *testing.T) {
	testGatewayRejectsBaseURLQueryAndFragment(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIResponses(config, client)
	}, "openai-responses")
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
	if body.Model != "gpt-responses" || body.Instructions != "follow the rules" || !body.Stream || body.ToolChoice != "required" || body.Temperature != 0.25 || body.MaxTokens != 123 {
		t.Fatalf("请求基础字段或 instructions 异常: %+v", body)
	}
	if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Name != "get_weather" || body.Tools[0].Description != "Read weather" || !json.Valid(body.Tools[0].Parameters) {
		t.Fatalf("tools 编码异常: %+v", body.Tools)
	}
	if len(body.Input) != 3 || body.Input[0].Role != "user" || body.Input[1].Type != "function_call" || body.Input[1].CallID != "call_previous" || body.Input[1].Arguments != `{"old":true}` || body.Input[2].Type != "function_call_output" || body.Input[2].CallID != "call_previous" || body.Input[2].Output != "previous result" {
		t.Fatalf("input 编码异常或未排除 system: %+v", body.Input)
	}
	for _, item := range body.Input {
		if item.Role == "system" {
			t.Fatal("system 不应出现在 Responses input")
		}
	}
	var userParts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL string `json:"image_url"`
	}
	if err := json.Unmarshal(body.Input[0].Content, &userParts); err != nil {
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

func TestOpenAIResponsesInstructionsJoiningAndOmission(t *testing.T) {
	tests := []struct {
		name             string
		messages         []mg.Message
		wantInstructions string
		wantInputRoles   []string
	}{
		{
			name: "按顺序拼接多个 system",
			messages: []mg.Message{
				{Role: mg.RoleSystem, Content: []mg.ContentPart{{Type: "text", Text: "first"}}},
				{Role: mg.RoleUser, Content: []mg.ContentPart{{Type: "text", Text: "question"}}},
				{Role: mg.RoleSystem, Content: []mg.ContentPart{{Type: "text", Text: "second"}}},
				{Role: mg.RoleAssistant, Content: []mg.ContentPart{{Type: "text", Text: "answer"}}},
			},
			wantInstructions: "first\n\nsecond",
			wantInputRoles:   []string{"user", "assistant"},
		},
		{
			name:           "无 system 时省略 instructions",
			messages:       []mg.Message{{Role: mg.RoleUser, Content: []mg.ContentPart{{Type: "text", Text: "question"}}}},
			wantInputRoles: []string{"user"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var raw map[string]json.RawMessage
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				writeSSE(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			gateway, err := mg.NewOpenAIResponses(mg.Config{APIFormat: "openai-responses", Model: "gpt", BaseURL: srv.URL, APIKey: "sk"}, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runStream(t, gateway, mg.Request{Model: "gpt", Messages: tt.messages}); err != nil {
				t.Fatal(err)
			}
			instructions, hasInstructions := raw["instructions"]
			if tt.wantInstructions == "" {
				if hasInstructions {
					t.Fatalf("无 system 时未省略 instructions: %s", instructions)
				}
			} else {
				var got string
				if !hasInstructions || json.Unmarshal(instructions, &got) != nil || got != tt.wantInstructions {
					t.Fatalf("instructions=%s, want %q", instructions, tt.wantInstructions)
				}
			}
			var input []struct {
				Role string `json:"role"`
			}
			if err := json.Unmarshal(raw["input"], &input); err != nil {
				t.Fatal(err)
			}
			if len(input) != len(tt.wantInputRoles) {
				t.Fatalf("input=%+v, want roles=%v", input, tt.wantInputRoles)
			}
			for i, role := range tt.wantInputRoles {
				if input[i].Role != role {
					t.Fatalf("input[%d].Role=%q, want %q", i, input[i].Role, role)
				}
			}
		})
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

func TestOpenAIResponsesRedactsURLEncodedSecretOnHTTPAndStreamErrors(t *testing.T) {
	testGatewayURLEncodedSecretRedaction(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIResponses(config, client)
	}, "openai-responses", "gpt", "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"bad SECRET\"}}}\n\n")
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

func TestOpenAIResponsesRedactsSecretOnStreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"bad sk-responses-stream-secret\"}}}\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIResponses(mg.Config{APIFormat: "openai-responses", Model: "gpt", BaseURL: srv.URL, APIKey: "sk-responses-stream-secret"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: "gpt"})
	assertSecretAbsent(t, err, "sk-responses-stream-secret")
}

func TestOpenAIResponsesParsesDataLineSplitAcrossNetworkWrites(t *testing.T) {
	testDataLineSplitAcrossNetworkWrites(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIResponses(config, client)
	}, "openai-responses", "gpt", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"split\"}\n\n")
}

func TestOpenAIResponsesRejectsOversizedSSELine(t *testing.T) {
	testOversizedSSELine(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIResponses(config, client)
	}, "openai-responses", "gpt")
}

func TestOpenAIResponsesRejectsAccumulatedOversizedSSEEvent(t *testing.T) {
	testAccumulatedOversizedSSEEvent(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIResponses(config, client)
	}, "openai-responses", "gpt")
}

func TestOpenAIResponsesAcceptsExactlyMaxSSELine(t *testing.T) {
	testExactlyMaxSSELine(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIResponses(config, client)
	}, "openai-responses", "gpt")
}

func TestOpenAIResponsesParsesCRLFSSE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "event: response.output_text.delta\r\n", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"crlf\"}\r\n\r\n")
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
	want := []mg.StreamEvent{{Type: mg.StreamTextDelta, Text: "crlf"}}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("CRLF SSE 解析异常: %+v", events)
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
