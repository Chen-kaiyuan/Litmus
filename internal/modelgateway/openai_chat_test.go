package modelgateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	mg "github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
)

type gatewayConstructor func(mg.Config, *http.Client) (mg.Gateway, error)

func protocolRequest(model string) mg.Request {
	return mg.Request{
		Model: model,
		Messages: []mg.Message{
			{Role: mg.RoleSystem, Content: []mg.ContentPart{{Type: "text", Text: "follow the rules"}}},
			{Role: mg.RoleUser, Content: []mg.ContentPart{
				{Type: "text", Text: "inspect this image"},
				{Type: "image", MIMEType: "image/png", Data: []byte{0, 1, 2}},
			}},
			{Role: mg.RoleAssistant, ToolCalls: []mg.ToolCall{{ID: "call_previous", Name: "previous_tool", Arguments: json.RawMessage(`{"old":true}`)}}},
			{Role: mg.RoleTool, ToolResult: &mg.ToolResult{ToolCallID: "call_previous", Content: "previous result", IsError: true}},
		},
		Tools: []mg.ToolSpec{{
			Name: "get_weather", Description: "Read weather",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`),
		}},
		ToolChoice: "required", Temperature: 0.25, MaxTokens: 123,
	}
}

func writeSSE(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for _, chunk := range chunks {
		_, _ = fmt.Fprint(w, chunk)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func runStream(t *testing.T, gateway mg.Gateway, request mg.Request) ([]mg.StreamEvent, error) {
	t.Helper()
	var events []mg.StreamEvent
	err := gateway.Stream(context.Background(), request, func(event mg.StreamEvent) error {
		events = append(events, event)
		return nil
	})
	return events, err
}

func assertSecretAbsent(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("期望返回错误")
	}
	for _, secret := range secrets {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("错误泄露密钥 %q: %v", secret, err)
		}
	}
}

func testGatewayCancellation(t *testing.T, construct gatewayConstructor, format, model string) {
	t.Helper()
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	gateway, err := construct(mg.Config{APIFormat: format, Model: model, BaseURL: srv.URL, APIKey: "cancel-secret"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- gateway.Stream(ctx, mg.Request{Model: model}, func(mg.StreamEvent) error { return nil })
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("上游请求未开始")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消错误=%v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("context 取消未中断流读取")
	}
}

type recordedChatRequest struct {
	Path          string
	Authorization string
	Body          struct {
		Model         string  `json:"model"`
		Stream        bool    `json:"stream"`
		ToolChoice    string  `json:"tool_choice"`
		Temperature   float64 `json:"temperature"`
		MaxTokens     int     `json:"max_tokens"`
		StreamOptions struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
		Messages []struct {
			Role       string          `json:"role"`
			Content    json.RawMessage `json:"content"`
			ToolCallID string          `json:"tool_call_id"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
	}
}

func TestOpenAIChatRejectsBaseURLQueryAndFragment(t *testing.T) {
	testGatewayRejectsBaseURLQueryAndFragment(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIChat(config, client)
	}, "openai-chat")
}

func testGatewayRejectsBaseURLQueryAndFragment(t *testing.T, construct gatewayConstructor, format string) {
	t.Helper()
	for _, baseURL := range []string{"https://example.com/v1?tenant=one", "https://example.com/v1#section"} {
		t.Run(baseURL, func(t *testing.T) {
			_, err := construct(mg.Config{APIFormat: format, Model: "model", BaseURL: baseURL, APIKey: "secret"}, nil)
			assertSecretAbsent(t, err, "secret")
		})
	}
	if _, err := construct(mg.Config{APIFormat: format, Model: "model", BaseURL: "https://example.com/custom/prefix/", APIKey: "secret"}, nil); err != nil {
		t.Fatalf("正常带路径 BaseURL 不应回归: %v", err)
	}
}

func TestOpenAIChatStreamsTypedRequestAndAggregatesToolCalls(t *testing.T) {
	recorded := make(chan recordedChatRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var record recordedChatRequest
		record.Path = r.URL.Path
		record.Authorization = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&record.Body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		recorded <- record
		writeSSE(w,
			": heartbeat\r\n\r\n",
			"data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Hel\"}}]}\r\n",
			"\r\n",
			"data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_weather\",\"type\":\"function\",\"function\":{\"name\":\"get_\",\"arguments\":\"{\\\"ci\"}}]}}]}\r\n\r\n",
			"data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lo\",\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"weather\",\"arguments\":\"ty\\\":\\\"Paris\\\"}\"}}]}}]}\r\n\r\n",
			"data: {\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":5,\"total_tokens\":8}}\r\n\r\n",
			"data: [DONE]\r\n\r\n",
		)
	}))
	defer srv.Close()

	gateway, err := mg.NewOpenAIChat(mg.Config{APIFormat: "openai-chat", Model: "gpt-pinned", BaseURL: srv.URL + "/v1/", APIKey: "sk-chat"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	events, err := runStream(t, gateway, protocolRequest("gpt-pinned"))
	if err != nil {
		t.Fatal(err)
	}
	record := <-recorded
	if record.Path != "/v1/chat/completions" || record.Authorization != "Bearer sk-chat" {
		t.Fatalf("请求 path=%q auth=%q", record.Path, record.Authorization)
	}
	body := record.Body
	if body.Model != "gpt-pinned" || !body.Stream || body.ToolChoice != "required" || body.Temperature != 0.25 || body.MaxTokens != 123 {
		t.Fatalf("请求基础字段异常: %+v", body)
	}
	if !body.StreamOptions.IncludeUsage {
		t.Fatal("OpenAI Chat 流式请求必须设置 stream_options.include_usage=true")
	}
	if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Function.Name != "get_weather" || body.Tools[0].Function.Description != "Read weather" || !json.Valid(body.Tools[0].Function.Parameters) {
		t.Fatalf("tools 编码异常: %+v", body.Tools)
	}
	if len(body.Messages) != 4 || body.Messages[0].Role != "system" || body.Messages[3].Role != "tool" || body.Messages[3].ToolCallID != "call_previous" {
		t.Fatalf("messages 编码异常: %+v", body.Messages)
	}
	var userParts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(body.Messages[1].Content, &userParts); err != nil {
		t.Fatalf("用户 content 应为 ContentPart 数组: %v (%s)", err, body.Messages[1].Content)
	}
	if len(userParts) != 2 || userParts[0].Text != "inspect this image" || userParts[1].Type != "image_url" || userParts[1].ImageURL.URL != "data:image/png;base64,AAEC" {
		t.Fatalf("图片 ContentPart 编码异常: %+v", userParts)
	}
	if len(body.Messages[2].ToolCalls) != 1 || body.Messages[2].ToolCalls[0].ID != "call_previous" || body.Messages[2].ToolCalls[0].Function.Name != "previous_tool" || body.Messages[2].ToolCalls[0].Function.Arguments != `{"old":true}` {
		t.Fatalf("历史 tool call 编码异常: %+v", body.Messages[2].ToolCalls)
	}
	var toolContent string
	if err := json.Unmarshal(body.Messages[3].Content, &toolContent); err != nil || toolContent != "previous result" {
		t.Fatalf("tool result 编码异常: content=%s err=%v", body.Messages[3].Content, err)
	}

	want := []mg.StreamEvent{
		{Type: mg.StreamTextDelta, Text: "Hel"},
		{Type: mg.StreamTextDelta, Text: "lo"},
		{Type: mg.StreamToolCall, ToolCall: &mg.ToolCall{ID: "call_weather", Name: "get_weather", Arguments: json.RawMessage(`{"city":"Paris"}`)}},
		{Type: mg.StreamUsage, Usage: &mg.Usage{InputTokens: 3, OutputTokens: 5, TotalTokens: 8}},
	}
	if !reflect.DeepEqual(events, want) {
		encoded, _ := json.Marshal(events)
		t.Fatalf("流事件不符: %s", encoded)
	}
}

func TestOpenAIChatAggregatesToolCallIDFragments(t *testing.T) {
	tests := []struct {
		name   string
		chunks []string
		wantID string
	}{
		{
			name: "ID 跨 chunk 追加且忽略后续空字段",
			chunks: []string{
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_\",\"function\":{\"name\":\"get_\",\"arguments\":\"{\"}}]}}]}\n\n",
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"123\",\"function\":{\"name\":\"weather\",\"arguments\":\"}\"}}]}}]}\n\n",
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"\",\"function\":{\"name\":\"\",\"arguments\":\"\"}}]}}]}\n\n",
			},
			wantID: "call_123",
		},
		{
			name: "首 chunk 完整 ID 后续仅 arguments",
			chunks: []string{
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_123\",\"function\":{\"name\":\"weather\",\"arguments\":\"\"}}]}}]}\n\n",
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{}\"}}]}}]}\n\n",
			},
			wantID: "call_123",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeSSE(w, tt.chunks...)
			}))
			defer srv.Close()
			gateway, err := mg.NewOpenAIChat(mg.Config{APIFormat: "openai-chat", Model: "gpt", BaseURL: srv.URL, APIKey: "sk"}, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			events, err := runStream(t, gateway, mg.Request{Model: "gpt"})
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 1 || events[0].ToolCall == nil || events[0].ToolCall.ID != tt.wantID {
				t.Fatalf("tool call ID 聚合异常: %+v, want %q", events, tt.wantID)
			}
		})
	}
}

func TestOpenAIChatRejectsMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: {not-json}\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIChat(mg.Config{APIFormat: "openai-chat", Model: "gpt", BaseURL: srv.URL, APIKey: "sk-malformed"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: "gpt"})
	assertSecretAbsent(t, err, "sk-malformed")
}

func TestOpenAIChatRedactsURLEncodedSecretOnHTTPAndStreamErrors(t *testing.T) {
	testGatewayURLEncodedSecretRedaction(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIChat(config, client)
	}, "openai-chat", "gpt", "data: {\"error\":{\"message\":\"bad SECRET\"}}\n\n")
}

func testGatewayURLEncodedSecretRedaction(t *testing.T, construct gatewayConstructor, format, model, streamPayload string) {
	t.Helper()
	secret := "sk-秘钥+/ =?"
	variants := []string{url.QueryEscape(secret), url.PathEscape(secret)}
	for _, escaped := range append([]string(nil), variants...) {
		variants = append(variants, strings.ToLower(escaped))
	}
	for _, escaped := range variants {
		if escaped == secret {
			t.Fatal("测试密钥未产生 URL 转义形式")
		}
	}
	t.Run("HTTP", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": strings.Join(variants, " ")})
		}))
		defer srv.Close()
		gateway, err := construct(mg.Config{APIFormat: format, Model: model, BaseURL: srv.URL, APIKey: secret}, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		_, err = runStream(t, gateway, mg.Request{Model: model})
		assertSecretAbsent(t, err, append([]string{secret}, variants...)...)
	})
	t.Run("stream", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeSSE(w, strings.ReplaceAll(streamPayload, "SECRET", strings.Join(variants, " ")))
		}))
		defer srv.Close()
		gateway, err := construct(mg.Config{APIFormat: format, Model: model, BaseURL: srv.URL, APIKey: secret}, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		_, err = runStream(t, gateway, mg.Request{Model: model})
		assertSecretAbsent(t, err, append([]string{secret}, variants...)...)
	})
}

func TestOpenAIChatRedactsSecretOnHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad sk-chat-secret"}`))
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIChat(mg.Config{APIFormat: "openai-chat", Model: "gpt", BaseURL: srv.URL, APIKey: "sk-chat-secret"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: "gpt"})
	assertSecretAbsent(t, err, "sk-chat-secret")
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("错误缺少安全状态摘要: %v", err)
	}
}

func TestOpenAIChatRedactsSecretOnStreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: {\"error\":{\"message\":\"bad sk-chat-stream-secret\"}}\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIChat(mg.Config{APIFormat: "openai-chat", Model: "gpt", BaseURL: srv.URL, APIKey: "sk-chat-stream-secret"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: "gpt"})
	assertSecretAbsent(t, err, "sk-chat-stream-secret")
}

func TestOpenAIChatParsesDataLineSplitAcrossNetworkWrites(t *testing.T) {
	testDataLineSplitAcrossNetworkWrites(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIChat(config, client)
	}, "openai-chat", "gpt", "data: {\"choices\":[{\"delta\":{\"content\":\"split\"}}]}\n\n")
}

func TestOpenAIChatRejectsOversizedSSELine(t *testing.T) {
	testOversizedSSELine(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIChat(config, client)
	}, "openai-chat", "gpt")
}

func testDataLineSplitAcrossNetworkWrites(t *testing.T, construct gatewayConstructor, format, model, payload string) {
	t.Helper()
	split := len(payload) / 2
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, payload[:split], payload[split:])
	}))
	defer srv.Close()
	gateway, err := construct(mg.Config{APIFormat: format, Model: model, BaseURL: srv.URL, APIKey: "sk-split"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	events, err := runStream(t, gateway, mg.Request{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	want := []mg.StreamEvent{{Type: mg.StreamTextDelta, Text: "split"}}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("网络写 chunk 内拆分 data 行解析异常: %+v", events)
	}
}

func testOversizedSSELine(t *testing.T, construct gatewayConstructor, format, model string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: "+strings.Repeat("x", (1<<20)+1)+"\n\n")
	}))
	defer srv.Close()
	gateway, err := construct(mg.Config{APIFormat: format, Model: model, BaseURL: srv.URL, APIKey: "sk-oversized"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: model})
	assertSecretAbsent(t, err, "sk-oversized")
}

func TestOpenAIChatRejectsAccumulatedOversizedSSEEvent(t *testing.T) {
	testAccumulatedOversizedSSEEvent(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIChat(config, client)
	}, "openai-chat", "gpt")
}

func TestOpenAIChatAcceptsExactlyMaxSSELine(t *testing.T) {
	testExactlyMaxSSELine(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIChat(config, client)
	}, "openai-chat", "gpt")
}

func testAccumulatedOversizedSSEEvent(t *testing.T, construct gatewayConstructor, format, model string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// 两行均低于 1 MiB，但含 data 分隔符的事件正文超过 1 MiB。
		writeSSE(w, "data: "+strings.Repeat("a", (1<<20)-32)+"\n", "data: "+strings.Repeat("b", 64)+"\n\n")
	}))
	defer srv.Close()
	gateway, err := construct(mg.Config{APIFormat: format, Model: model, BaseURL: srv.URL, APIKey: "sk-event-limit"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runStream(t, gateway, mg.Request{Model: model})
	assertSecretAbsent(t, err, "sk-event-limit")
	if !strings.Contains(err.Error(), "event exceeds") {
		t.Fatalf("累计超限应明确报告 event exceeds，而不是由后续 JSON 解析兜底: %v", err)
	}
}

func testExactlyMaxSSELine(t *testing.T, construct gatewayConstructor, format, model string) {
	t.Helper()
	const prefix = ": "
	padding := strings.Repeat("x", (1<<20)-len(prefix))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// 恰好 1 MiB 的 heartbeat/comment 行应被接受，随后正常文本事件仍可解析。
		writeSSE(w, prefix+padding+"\n\n")
	}))
	defer srv.Close()
	gateway, err := construct(mg.Config{APIFormat: format, Model: model, BaseURL: srv.URL, APIKey: "sk-line-boundary"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	events, err := runStream(t, gateway, mg.Request{Model: model})
	if err != nil {
		t.Fatalf("恰好 1 MiB 行被拒绝: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("comment/[DONE] 不应产生事件: %+v", events)
	}
}

func TestOpenAIChatStopsOnEmitError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"second\"}}]}\n\n")
	}))
	defer srv.Close()
	gateway, err := mg.NewOpenAIChat(mg.Config{APIFormat: "openai-chat", Model: "gpt", BaseURL: srv.URL, APIKey: "sk"}, srv.Client())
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

func TestOpenAIChatContextCancellationInterruptsStream(t *testing.T) {
	testGatewayCancellation(t, func(config mg.Config, client *http.Client) (mg.Gateway, error) {
		return mg.NewOpenAIChat(config, client)
	}, "openai-chat", "gpt")
}
