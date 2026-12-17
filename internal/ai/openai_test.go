package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	testAPIKey = "sk-test-secret-key-123456"
	testModel  = "deepseek-test"
)

func newTestClient(t *testing.T, baseURL string, opts ...Option) *OpenAICompatClient {
	t.Helper()
	c, err := NewOpenAICompat(baseURL, testAPIKey, testModel, opts...)
	if err != nil {
		t.Fatalf("构造客户端失败: %v", err)
	}
	return c
}

func TestOpenAIRequestConstruction(t *testing.T) {
	var (
		gotMethod string
		gotPath   string
		gotAuth   string
		gotCT     string
		gotBody   map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth, gotCT = r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		var err error
		gotBody, err = decodeJSONBody(r)
		if err != nil {
			t.Errorf("请求体不是合法 JSON: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()

	messages := []Message{
		{Role: "system", Content: "你是资深测试架构师"},
		{Role: "user", Content: "请生成测试计划"},
	}
	if _, err := newTestClient(t, srv.URL, WithTemperature(0.3)).ChatCompletion(context.Background(), messages); err != nil {
		t.Fatalf("调用失败: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("请求方法 = %q, 期望 POST", gotMethod)
	}
	if gotPath != "/chat/completions" {
		t.Errorf("请求路径 = %q, 期望 /chat/completions", gotPath)
	}
	if gotAuth != "Bearer "+testAPIKey {
		t.Errorf("Authorization = %q, 期望 Bearer 密钥", gotAuth)
	}
	if !strings.HasPrefix(gotCT, "application/json") {
		t.Errorf("Content-Type = %q, 期望 application/json", gotCT)
	}
	if gotBody["model"] != testModel {
		t.Errorf("请求体 model = %v, 期望 %q", gotBody["model"], testModel)
	}
	if temp, ok := gotBody["temperature"].(float64); !ok || temp != 0.3 {
		t.Errorf("请求体 temperature = %v, 期望 0.3", gotBody["temperature"])
	}
	reqMsgs, ok := gotBody["messages"].([]any)
	if !ok || len(reqMsgs) != 2 {
		t.Fatalf("请求体 messages = %v, 期望 2 条", gotBody["messages"])
	}
	first, _ := reqMsgs[0].(map[string]any)
	if first["role"] != "system" || first["content"] != "你是资深测试架构师" {
		t.Errorf("请求体第 1 条消息错误: %v", first)
	}
	second, _ := reqMsgs[1].(map[string]any)
	if second["role"] != "user" || second["content"] != "请生成测试计划" {
		t.Errorf("请求体第 2 条消息错误: %v", second)
	}
}

func TestOpenAIBaseURLTrailingSlash(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()

	if _, err := newTestClient(t, srv.URL+"/").ChatCompletion(context.Background(), nil); err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if gotPath != "/chat/completions" {
		t.Errorf("base_url 尾部斜杠未去除, 请求路径 = %q", gotPath)
	}
}

func TestOpenAISuccessParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","choices":[{"index":0,"message":{"role":"assistant","content":"[{\"module_name\":\"登录\"}]"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	got, err := newTestClient(t, srv.URL).ChatCompletion(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if want := `[{"module_name":"登录"}]`; got != want {
		t.Errorf("回复 = %q, 期望 %q", got, want)
	}
}

func TestOpenAIHTTPError(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"401 未授权", http.StatusUnauthorized, `{"error":{"message":"invalid api key"}}`},
		{"500 服务错误", http.StatusInternalServerError, `{"error":{"message":"upstream overload"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := newTestClient(t, srv.URL).ChatCompletion(context.Background(), nil)
			if err == nil {
				t.Fatal("非 2xx 响应应返回错误")
			}
			msg := err.Error()
			if !strings.Contains(msg, strconv.Itoa(tc.status)) {
				t.Errorf("错误信息应包含状态码: %v", err)
			}
			if !strings.Contains(msg, "invalid api key") && !strings.Contains(msg, "upstream overload") {
				t.Errorf("错误信息应包含响应体摘要: %v", err)
			}
		})
	}
}

func TestOpenAIErrorTruncatesLongBody(t *testing.T) {
	long := strings.Repeat("x", 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(long))
	}))
	defer srv.Close()

	_, err := newTestClient(t, srv.URL).ChatCompletion(context.Background(), nil)
	if err == nil {
		t.Fatal("非 2xx 响应应返回错误")
	}
	// 摘要应被截断：错误信息远小于响应体
	if len(err.Error()) > 1024 {
		t.Errorf("错误信息未被截断, 长度 = %d", len(err.Error()))
	}
	if !strings.Contains(err.Error(), "502") {
		t.Errorf("错误信息应包含状态码: %v", err)
	}
}

func TestOpenAIErrorRedactsAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		// 模拟错误响应回显密钥
		_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided: ` + testAPIKey + `"}}`))
	}))
	defer srv.Close()

	_, err := newTestClient(t, srv.URL).ChatCompletion(context.Background(), nil)
	if err == nil {
		t.Fatal("401 应返回错误")
	}
	if strings.Contains(err.Error(), testAPIKey) {
		t.Errorf("错误信息泄漏了 API 密钥: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Errorf("错误信息应包含脱敏占位: %v", err)
	}
}

func TestOpenAITimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()

	start := time.Now()
	_, err := newTestClient(t, srv.URL, WithTimeout(50*time.Millisecond)).ChatCompletion(context.Background(), nil)
	if err == nil {
		t.Fatal("超时应返回错误")
	}
	// 包装链（fmt %w -> url.Error）需用 errors.As 透传判断超时
	var timeoutErr interface{ Timeout() bool }
	if !errors.As(err, &timeoutErr) || !timeoutErr.Timeout() {
		t.Errorf("错误应为超时类型, 实际: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Errorf("未按短超时及时返回, 耗时 %v", elapsed)
	}
}

func TestOpenAIMissingChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	_, err := newTestClient(t, srv.URL).ChatCompletion(context.Background(), nil)
	if err == nil {
		t.Fatal("空 choices 应返回错误")
	}
	if !strings.Contains(err.Error(), "choices") {
		t.Errorf("错误信息应说明缺少 choices: %v", err)
	}
}

func TestNewOpenAICompatMissingParams(t *testing.T) {
	if _, err := NewOpenAICompat("", "key", "model"); err == nil {
		t.Error("缺 base_url 应返回错误")
	}
	if _, err := NewOpenAICompat("http://x", "", "model"); err == nil {
		t.Error("缺 api_key 应返回错误")
	}
	if _, err := NewOpenAICompat("http://x", "key", ""); err == nil {
		t.Error("缺 model 应返回错误")
	}
}

func TestOpenAICompatTextAndImage(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()

	p, err := NewOpenAICompat(srv.URL, "secret", "model-under-test", WithTemperature(0.2))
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
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": "inspect"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,iVA="}},
			},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("payload mismatch:\n got: %#v\nwant: %#v", got, want)
	}
}

func TestOpenAICompatResponseErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantRedact bool
	}{
		{name: "non-2xx redacts API key", status: http.StatusUnauthorized, body: `{"error":"secret"}`, wantRedact: true},
		{name: "malformed JSON", status: http.StatusOK, body: `{`},
		{name: "empty content", status: http.StatusOK, body: `{"choices":[{"message":{"content":""}}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p, err := NewOpenAICompat(srv.URL, "secret", "model-under-test")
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

func decodeJSONBody(r *http.Request) (map[string]any, error) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, err
	}
	return body, nil
}
