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

type recordedAnthropicRequest struct {
	Path          string
	APIKey        string
	Version       string
	Authorization string
	Body          struct {
		Model       string          `json:"model"`
		System      string          `json:"system"`
		Stream      bool            `json:"stream"`
		Temperature float64         `json:"temperature"`
		MaxTokens   int             `json:"max_tokens"`
		ToolChoice  json.RawMessage `json:"tool_choice"`
		Messages    []struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Input     json.RawMessage `json:"input"`
				ToolUseID string          `json:"tool_use_id"`
				Content   string          `json:"content"`
				IsError   bool            `json:"is_error"`
				Source    struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
	}
}

func TestAnthropicRejectsBaseURLQueryAndFragment(t *testing.T) {
	testGatewayRejectsBaseURLQueryAndFragment(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewAnthropic(config, client)
	}, "anthropic-messages")
}

func TestAnthropicStreamsTypedRequestAndAggregatesToolUse(t *testing.T) {
	recorded := make(chan recordedAnthropicRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var record recordedAnthropicRequest
		record.Path = r.URL.Path
		record.APIKey = r.Header.Get("x-api-key")
		record.Version = r.Header.Get("anthropic-version")
		record.Authorization = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&record.Body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		recorded <- record
		writeSSE(w,
			": heartbeat\r\n\r\n",
			"event: message_start\r\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":11}}}\r\n\r\n",
			"event: content_block_start\r\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"get_weather\",\"input\":{}}}\r\n\r\n",
			"event: content_block_delta\r\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hel\"}}\r\n\r\n",
			"event: content_block_delta\r\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"ci\"}}\r\n\r\n",
			"event: content_block_delta\r\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"ty\\\":\\\"Paris\\\"}\"}}\r\n\r\n",
			"event: content_block_delta\r\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"lo\"}}\r\n\r\n",
			"event: message_delta\r\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":7}}\r\n\r\n",
			"event: message_stop\r\ndata: {\"type\":\"message_stop\"}\r\n\r\n",
		)
	}))
	defer srv.Close()

	gateway, err := mg.NewAnthropic(mg.Config{APIFormat: "anthropic-messages", Model: "claude-pinned", BaseURL: srv.URL + "/", APIKey: "sk-anthropic"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	events, err := runStream(t, gateway, protocolRequest("claude-pinned"))
	if err != nil {
		t.Fatal(err)
	}
	record := <-recorded
	if record.Path != "/v1/messages" || record.APIKey != "sk-anthropic" || record.Version != "2023-06-01" || record.Authorization != "" {
		t.Fatalf("请求 path=%q key=%q version=%q auth=%q", record.Path, record.APIKey, record.Version, record.Authorization)
	}
	body := record.Body
	if body.Model != "claude-pinned" || body.System != "follow the rules" || !body.Stream || body.Temperature != 0.25 || body.MaxTokens != 123 {
		t.Fatalf("请求基础字段异常: %+v", body)
	}
	var choice struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body.ToolChoice, &choice); err != nil || choice.Type != "any" {
		t.Fatalf("required 应映射为 Anthropic any: %s err=%v", body.ToolChoice, err)
	}
	if len(body.Tools) != 1 || body.Tools[0].Name != "get_weather" || body.Tools[0].Description != "Read weather" || !json.Valid(body.Tools[0].InputSchema) {
		t.Fatalf("tools 编码异常: %+v", body.Tools)
	}
	if len(body.Messages) != 3 || body.Messages[0].Role != "user" || body.Messages[1].Role != "assistant" || body.Messages[2].Role != "user" {
		t.Fatalf("system 未分离或 messages 异常: %+v", body.Messages)
	}
	for _, message := range body.Messages {
		if message.Role == "system" {
			t.Fatal("system 不应出现在 messages")
		}
	}
	if len(body.Messages[0].Content) != 2 || body.Messages[0].Content[0].Type != "text" || body.Messages[0].Content[0].Text != "inspect this image" || body.Messages[0].Content[1].Type != "image" || body.Messages[0].Content[1].Source.Type != "base64" || body.Messages[0].Content[1].Source.MediaType != "image/png" || body.Messages[0].Content[1].Source.Data != "AAEC" {
		t.Fatalf("图片 ContentPart 编码异常: %+v", body.Messages[0].Content)
	}
	if len(body.Messages[1].Content) != 1 || body.Messages[1].Content[0].Type != "tool_use" || body.Messages[1].Content[0].ID != "call_previous" || body.Messages[1].Content[0].Name != "previous_tool" || string(body.Messages[1].Content[0].Input) != `{"old":true}` {
		t.Fatalf("历史 tool_use 编码异常: %+v", body.Messages[1].Content)
	}
	if len(body.Messages[2].Content) != 1 || body.Messages[2].Content[0].Type != "tool_result" || body.Messages[2].Content[0].ToolUseID != "call_previous" || body.Messages[2].Content[0].Content != "previous result" || !body.Messages[2].Content[0].IsError {
		t.Fatalf("tool result 编码异常: %+v", body.Messages[2].Content)
	}

	want := []mg.StreamEvent{
		{Type: mg.StreamTextDelta, Text: "Hel"},
		{Type: mg.StreamTextDelta, Text: "lo"},
		{Type: mg.StreamToolCall, ToolCall: &mg.ToolCall{ID: "toolu_1", Name: "get_weather", Arguments: json.RawMessage(`{"city":"Paris"}`)}},
		{Type: mg.StreamUsage, Usage: &mg.Usage{InputTokens: 11, OutputTokens: 7, TotalTokens: 18}},
	}
	if !reflect.DeepEqual(events, want) {
		encoded, _ := json.Marshal(events)
		t.Fatalf("流事件不符: %s", encoded)
	}
}

func TestAnthropicRejectsMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: {broken\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewAnthropic(mg.Config{APIFormat: "anthropic-messages", Model: "claude", BaseURL: srv.URL, APIKey: "sk-malformed"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: "claude"})
	assertSecretAbsent(t, err, "sk-malformed")
}

func TestAnthropicRedactsURLEncodedSecretOnHTTPAndStreamErrors(t *testing.T) {
	testGatewayURLEncodedSecretRedaction(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewAnthropic(config, client)
	}, "anthropic-messages", "claude", "data: {\"type\":\"error\",\"error\":{\"message\":\"bad SECRET\"}}\n\n")
}

func TestAnthropicRedactsSecretOnHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad sk-live-secret"}`))
	}))
	defer srv.Close()
	gateway, err := mg.NewAnthropic(mg.Config{APIFormat: "anthropic-messages", Model: "claude-test", BaseURL: srv.URL, APIKey: "sk-live-secret"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	err = gateway.Stream(context.Background(), mg.Request{Model: "claude-test"}, func(mg.StreamEvent) error { return nil })
	assertSecretAbsent(t, err, "sk-live-secret")
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("错误缺少安全状态摘要: %v", err)
	}
}

func TestAnthropicRedactsSecretOnStreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"bad sk-stream-secret\"}}\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewAnthropic(mg.Config{APIFormat: "anthropic-messages", Model: "claude", BaseURL: srv.URL, APIKey: "sk-stream-secret"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: "claude"})
	assertSecretAbsent(t, err, "sk-stream-secret")
}

func TestAnthropicParsesDataLineSplitAcrossNetworkWrites(t *testing.T) {
	testDataLineSplitAcrossNetworkWrites(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewAnthropic(config, client)
	}, "anthropic-messages", "claude", "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"split\"}}\n\n")
}

func TestAnthropicRejectsOversizedSSELine(t *testing.T) {
	testOversizedSSELine(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewAnthropic(config, client)
	}, "anthropic-messages", "claude")
}

func TestAnthropicRejectsAccumulatedOversizedSSEEvent(t *testing.T) {
	testAccumulatedOversizedSSEEvent(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewAnthropic(config, client)
	}, "anthropic-messages", "claude")
}

func TestAnthropicAcceptsExactlyMaxSSELine(t *testing.T) {
	testExactlyMaxSSELine(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewAnthropic(config, client)
	}, "anthropic-messages", "claude")
}

func TestAnthropicStopsOnEmitError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"first\"}}\n\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"second\"}}\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewAnthropic(mg.Config{APIFormat: "anthropic-messages", Model: "claude", BaseURL: srv.URL, APIKey: "sk"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("emit failed")
	calls := 0
	err = gateway.Stream(context.Background(), mg.Request{Model: "claude"}, func(mg.StreamEvent) error {
		calls++
		return sentinel
	})
	if !errors.Is(err, sentinel) || calls != 1 {
		t.Fatalf("emit err=%v calls=%d", err, calls)
	}
}

func TestAnthropicContextCancellationInterruptsStream(t *testing.T) {
	testGatewayCancellation(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewAnthropic(config, client)
	}, "anthropic-messages", "claude")
}
