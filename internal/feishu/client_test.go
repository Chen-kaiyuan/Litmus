package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

// 假飞书凭据与 token（与客户端测试配置配对使用）。
const (
	fakeAppID  = "cli_test_app"
	fakeAppKey = "test-feishu-secret-key"
	fakeToken  = "t-gc-test-token"
)

// fakeNode 假 wiki 节点：node token -> 实际文档 token 与类型。
type fakeNode struct {
	objToken string
	objType  string
}

// newFakeFeishu 启动假飞书开放平台（httptest）：
//   - tenant_access_token/internal：校验 app_id/app_secret，不匹配返回 code 10003
//     且回显 secret（顺带覆盖错误文本脱敏验证）；匹配则返回固定 token 与指定 expire；
//   - im/v1/messages：校验 Bearer token 与 receive_id_type=chat_id 查询参数，
//     记录请求体（messages 长度断言用）；msg 不为空即成功，msg="fail500" 返回 HTTP 500；
//   - docx raw_content：校验 Bearer token，按 docs（docID->内容）返回，缺失返回 code 1770002；
//   - wiki get_node：校验 Bearer token 与 obj_type=wiki 请求参数，按 nodes 返回节点，
//     缺失返回 code 1310002。
//
// 返回服务与 token 接口请求计数（atomic，用于缓存断言）。
func newFakeFeishu(t *testing.T, docs map[string]string, nodes map[string]fakeNode, expireSeconds int64) (*httptest.Server, *int32) {
	t.Helper()
	return newFakeFeishuRecording(t, docs, nodes, expireSeconds, nil)
}

// newFakeFeishuRecording 在 newFakeFeishu 基础上额外记录 im/v1/messages 请求体
//（SendGroupMessage 断言用；msgs 非 nil 时启用记录，发送侧加锁读写）。
func newFakeFeishuRecording(t *testing.T, docs map[string]string, nodes map[string]fakeNode, expireSeconds int64, msgs *[]string) (*httptest.Server, *int32) {
	t.Helper()
	var tokenCalls int32
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			atomic.AddInt32(&tokenCalls, 1)
			var body struct {
				AppID     string `json:"app_id"`
				AppSecret string `json:"app_secret"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				_, _ = w.Write([]byte(`{"code":230001,"msg":"bad json"}`))
				return
			}
			if body.AppID != fakeAppID || body.AppSecret != fakeAppKey {
				// 错误响应回显 app_key，用于验证错误文本脱敏
				_, _ = w.Write([]byte(fmt.Sprintf(`{"code":10003,"msg":"invalid app_secret: %s"}`, body.AppSecret)))
				return
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{"code":0,"msg":"ok","tenant_access_token":%q,"expire":%d}`, fakeToken, expireSeconds)))

		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/messages":
			if r.Header.Get("Authorization") != "Bearer "+fakeToken {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":99991663,"msg":"invalid tenant_access_token"}`))
				return
			}
			if got := r.URL.Query().Get("receive_id_type"); got != "chat_id" {
				_, _ = w.Write([]byte(fmt.Sprintf(`{"code":230001,"msg":"bad receive_id_type: %q"}`, got)))
				return
			}
			var body struct {
				ReceiveID string `json:"receive_id"`
				MsgType   string `json:"msg_type"`
				Content   string `json:"content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				_, _ = w.Write([]byte(`{"code":230001,"msg":"bad json"}`))
				return
			}
			if msgs != nil {
				mu.Lock()
				*msgs = append(*msgs, body.Content)
				mu.Unlock()
			}
			if body.MsgType != "text" || body.Content == "" {
				_, _ = w.Write([]byte(`{"code":230002,"msg":"invalid message"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"om_123"}}`))

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/docx/v1/documents/") && strings.HasSuffix(r.URL.Path, "/raw_content"):
			if r.Header.Get("Authorization") != "Bearer "+fakeToken {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":99991663,"msg":"invalid tenant_access_token"}`))
				return
			}
			docID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/open-apis/docx/v1/documents/"), "/raw_content")
			content, ok := docs[docID]
			if !ok {
				_, _ = w.Write([]byte(fmt.Sprintf(`{"code":1770002,"msg":"permission denied or document not found: %s"}`, docID)))
				return
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{"code":0,"msg":"success","data":{"content":%q}}`, content)))

		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/wiki/v2/spaces/get_node":
			if r.Header.Get("Authorization") != "Bearer "+fakeToken {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":99991663,"msg":"invalid tenant_access_token"}`))
				return
			}
			if got := r.URL.Query().Get("obj_type"); got != "wiki" {
				_, _ = w.Write([]byte(fmt.Sprintf(`{"code":230001,"msg":"bad obj_type: %q"}`, got)))
				return
			}
			node, ok := nodes[r.URL.Query().Get("token")]
			if !ok {
				_, _ = w.Write([]byte(`{"code":1310002,"msg":"node not found"}`))
				return
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{"code":0,"msg":"ok","data":{"node":{"obj_token":%q,"obj_type":%q}}}`, node.objToken, node.objType)))

		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":230001,"msg":"no such api"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &tokenCalls
}

func newTestClient(t *testing.T, baseURL string, opts ...Option) *Client {
	t.Helper()
	c, err := NewClient(fakeAppID, fakeAppKey, baseURL, opts...)
	if err != nil {
		t.Fatalf("构造飞书客户端失败: %v", err)
	}
	return c
}

func TestNewClientNotConfigured(t *testing.T) {
	cases := []struct {
		name   string
		appID  string
		appKey string
	}{
		{"缺 app_id", "", "key"},
		{"缺 app_key", "id", ""},
		{"全缺", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewClient(tc.appID, tc.appKey, "http://x")
			if !errors.Is(err, ErrNotConfigured) {
				t.Errorf("错误类别应为 ErrNotConfigured, 实际: %v", err)
			}
		})
	}
}

func TestNewFromConfig(t *testing.T) {
	if _, err := NewFromConfig(config.FeishuConfig{BaseURL: "http://x"}); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("凭据缺失时错误类别应为 ErrNotConfigured, 实际: %v", err)
	}
	c, err := NewFromConfig(config.FeishuConfig{AppID: "id", AppKey: "key"})
	if err != nil {
		t.Fatalf("凭据齐全不应报错: %v", err)
	}
	if c.baseURL != DefaultBaseURL {
		t.Errorf("base_url 缺省 = %q, 期望默认 %q", c.baseURL, DefaultBaseURL)
	}
}

func TestNewClientBaseURL(t *testing.T) {
	c, err := NewClient("id", "key", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.baseURL != DefaultBaseURL {
		t.Errorf("base_url 缺省 = %q, 期望默认 %q", c.baseURL, DefaultBaseURL)
	}
	c, err = NewClient("id", "key", "http://x/")
	if err != nil {
		t.Fatal(err)
	}
	if c.baseURL != "http://x" {
		t.Errorf("base_url 尾部斜杠未去除: %q", c.baseURL)
	}
}

// 完整链路：取 token -> 读 docx；含凭据请求体与 Bearer 头断言（假服务侧校验）。
func TestFetchDocumentDocxLink(t *testing.T) {
	srv, tokenCalls := newFakeFeishu(t, map[string]string{"doccNq7fDB": "登录模块 PRD 全文"}, nil, 7200)
	c := newTestClient(t, srv.URL)

	content, err := c.FetchDocument(context.Background(), "https://example.feishu.cn/docx/doccNq7fDB?from=from_copylink")
	if err != nil {
		t.Fatalf("读取文档失败: %v", err)
	}
	if content != "登录模块 PRD 全文" {
		t.Errorf("文档内容 = %q, 期望假服务返回值", content)
	}
	if got := atomic.LoadInt32(tokenCalls); got != 1 {
		t.Errorf("token 接口请求数 = %d, 期望 1", got)
	}
}

func TestFetchDocumentBareToken(t *testing.T) {
	srv, _ := newFakeFeishu(t, map[string]string{"doccNq7fDB": "裸 token PRD"}, nil, 7200)
	c := newTestClient(t, srv.URL)

	content, err := c.FetchDocument(context.Background(), "doccNq7fDB")
	if err != nil {
		t.Fatalf("裸 token 读取失败: %v", err)
	}
	if content != "裸 token PRD" {
		t.Errorf("文档内容 = %q, 期望假服务返回值", content)
	}
}

// wiki 链接：get_node 解析 obj_token -> 再走 docx 读取。
func TestFetchDocumentWikiLink(t *testing.T) {
	srv, tokenCalls := newFakeFeishu(t,
		map[string]string{"doxcnObjDoc": "wiki 来源 PRD 内容"},
		map[string]fakeNode{"wikcnNode": {objToken: "doxcnObjDoc", objType: "docx"}},
		7200)
	c := newTestClient(t, srv.URL)

	content, err := c.FetchDocument(context.Background(), "https://example.feishu.cn/wiki/wikcnNode")
	if err != nil {
		t.Fatalf("wiki 链接读取失败: %v", err)
	}
	if content != "wiki 来源 PRD 内容" {
		t.Errorf("文档内容 = %q, 期望假服务返回值", content)
	}
	// 两个接口共享 token 缓存：整条链路只取一次 token
	if got := atomic.LoadInt32(tokenCalls); got != 1 {
		t.Errorf("token 接口请求数 = %d, 期望 1", got)
	}
}

// token 缓存：同一客户端第二次调用不再请求 token 接口。
func TestFetchDocumentTokenCached(t *testing.T) {
	srv, tokenCalls := newFakeFeishu(t, map[string]string{
		"doccOne": "内容一",
		"doccTwo": "内容二",
	}, nil, 7200)
	c := newTestClient(t, srv.URL)

	for _, tok := range []string{"doccOne", "doccTwo"} {
		if _, err := c.FetchDocument(context.Background(), tok); err != nil {
			t.Fatalf("读取 %s 失败: %v", tok, err)
		}
	}
	if got := atomic.LoadInt32(tokenCalls); got != 1 {
		t.Errorf("token 接口请求数 = %d, 期望 1（缓存生效）", got)
	}
}

// token 过期刷新：expire=1s 远小于 5 分钟提前刷新量，每次调用都应重新取 token。
func TestFetchDocumentTokenRefreshedOnExpiry(t *testing.T) {
	srv, tokenCalls := newFakeFeishu(t, map[string]string{"doccOne": "内容一"}, nil, 1)
	c := newTestClient(t, srv.URL)

	if _, err := c.FetchDocument(context.Background(), "doccOne"); err != nil {
		t.Fatalf("第一次读取失败: %v", err)
	}
	if _, err := c.FetchDocument(context.Background(), "doccOne"); err != nil {
		t.Fatalf("第二次读取失败: %v", err)
	}
	if got := atomic.LoadInt32(tokenCalls); got != 2 {
		t.Errorf("token 接口请求数 = %d, 期望 2（过期后刷新）", got)
	}
}

// 并发调用共享 token 缓存：多 goroutine 同时读取，token 只取一次。
func TestFetchDocumentConcurrentSharesTokenCache(t *testing.T) {
	docs := map[string]string{}
	for i := 0; i < 8; i++ {
		docs[fmt.Sprintf("docc%02d", i)] = "内容"
	}
	srv, tokenCalls := newFakeFeishu(t, docs, nil, 7200)
	c := newTestClient(t, srv.URL)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := c.FetchDocument(context.Background(), fmt.Sprintf("docc%02d", i)); err != nil {
				t.Errorf("并发读取 docc%02d 失败: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if got := atomic.LoadInt32(tokenCalls); got != 1 {
		t.Errorf("token 接口请求数 = %d, 期望 1（并发共享缓存）", got)
	}
}

// 非法链接在发请求前即被拦截（零网络请求）。
func TestFetchDocumentInvalidLink(t *testing.T) {
	srv, tokenCalls := newFakeFeishu(t, map[string]string{"doccX": "x"}, nil, 7200)
	c := newTestClient(t, srv.URL)

	_, err := c.FetchDocument(context.Background(), "https://example.feishu.cn/sheets/shtcnW1")
	if !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("错误类别应为 ErrInvalidLink, 实际: %v", err)
	}
	if got := atomic.LoadInt32(tokenCalls); got != 0 {
		t.Errorf("非法链接不应发起请求, token 接口请求数 = %d, 期望 0", got)
	}
}

// wiki 节点指向非 docx 类型（如电子表格）：明确的不支持类型错误。
func TestFetchDocumentUnsupportedType(t *testing.T) {
	srv, _ := newFakeFeishu(t,
		map[string]string{"shtcnSheet": "x"},
		map[string]fakeNode{"wikcnNode": {objToken: "shtcnSheet", objType: "sheets"}},
		7200)
	c := newTestClient(t, srv.URL)

	_, err := c.FetchDocument(context.Background(), "https://example.feishu.cn/wiki/wikcnNode")
	if !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("错误类别应为 ErrUnsupportedType, 实际: %v", err)
	}
	if !strings.Contains(err.Error(), "sheets") {
		t.Errorf("错误信息应包含实际类型: %v", err)
	}
}

// 飞书业务错误码（HTTP 200 + code != 0）：errors.As 可判别 APIError。
func TestFetchDocumentAPIError(t *testing.T) {
	srv, _ := newFakeFeishu(t, nil, nil, 7200) // docs 为空 -> 文档不存在 code 1770002
	c := newTestClient(t, srv.URL)

	_, err := c.FetchDocument(context.Background(), "doccNotExist")
	if err == nil {
		t.Fatal("文档不存在应返回错误")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("错误应为 *APIError, 实际: %v", err)
	}
	if apiErr.Code != 1770002 {
		t.Errorf("飞书错误码 = %d, 期望 1770002", apiErr.Code)
	}
	if apiErr.Op != opRawContent {
		t.Errorf("出错接口 = %q, 期望 %q", apiErr.Op, opRawContent)
	}
}

// 凭据错误（业务码）+ 错误文本脱敏：飞书回显 app_key 的场景不得泄漏进错误信息。
func TestFetchDocumentAPIErrorRedactsAppKey(t *testing.T) {
	srv, _ := newFakeFeishu(t, map[string]string{"doccX": "x"}, nil, 7200)
	c, err := NewClient(fakeAppID, "wrong-secret-key", srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.FetchDocument(context.Background(), "doccX")
	if err == nil {
		t.Fatal("错误凭据应返回错误")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("错误应为 *APIError, 实际: %v", err)
	}
	if apiErr.Code != 10003 {
		t.Errorf("飞书错误码 = %d, 期望 10003", apiErr.Code)
	}
	if strings.Contains(err.Error(), "wrong-secret-key") {
		t.Errorf("错误信息泄漏了 app_key: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Errorf("错误信息应包含脱敏占位: %v", err)
	}
}

// HTTP 层错误（非 2xx，如 401 token 失效）：错误信息包含状态码与响应摘要。
func TestFetchDocumentHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":99991663,"msg":"Access token is invalid"}`))
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL)

	_, err := c.FetchDocument(context.Background(), "doccX")
	if err == nil {
		t.Fatal("HTTP 401 应返回错误")
	}
	msg := err.Error()
	if !strings.Contains(msg, "401") {
		t.Errorf("错误信息应包含状态码 401: %v", err)
	}
	if !strings.Contains(msg, "invalid") {
		t.Errorf("错误信息应包含响应体摘要: %v", err)
	}
}

// 网络错误（连接失败）：与"凭据未配置"明确区分。
func TestFetchDocumentNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	baseURL := srv.URL
	srv.Close() // 先关闭制造连接失败
	c := newTestClient(t, baseURL)

	_, err := c.FetchDocument(context.Background(), "doccX")
	if err == nil {
		t.Fatal("连接失败应返回错误")
	}
	if !strings.Contains(err.Error(), "请求飞书接口失败") {
		t.Errorf("网络错误应标识为请求失败: %v", err)
	}
	if errors.Is(err, ErrNotConfigured) || errors.Is(err, ErrInvalidLink) {
		t.Errorf("网络错误不应被归类为配置/链接错误: %v", err)
	}
}

// 请求超时：WithTimeout 短超时下及时返回超时类型错误。
func TestFetchDocumentTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"x","expire":7200}`))
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL, WithTimeout(50*time.Millisecond))

	start := time.Now()
	_, err := c.FetchDocument(context.Background(), "doccX")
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

// SendGroupMessage 发送链路：取 token → POST im/v1/messages（receive_id_type=chat_id），
// 假服务侧校验 Bearer 与查询参数；请求体记录供 content 断言。
func TestSendGroupMessage(t *testing.T) {
	var msgs []string
	srv, tokenCalls := newFakeFeishuRecording(t, nil, nil, 7200, &msgs)
	c := newTestClient(t, srv.URL)

	if err := c.SendGroupMessage(context.Background(), "oc_test_chat", "【缺陷新建】登录页崩溃"); err != nil {
		t.Fatalf("发送群消息失败: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("messages 请求记录数 = %d, 期望 1", len(msgs))
	}
	// content 为字符串化 JSON：解析后应还原 {"text": "..."}（飞书 im/v1 约定）
	var content map[string]string
	if err := json.Unmarshal([]byte(msgs[0]), &content); err != nil {
		t.Fatalf("解析消息 content 失败: %v, 原文 %s", err, msgs[0])
	}
	if content["text"] != "【缺陷新建】登录页崩溃" {
		t.Errorf("消息 text = %q, 期望原文", content["text"])
	}
	if got := atomic.LoadInt32(tokenCalls); got != 1 {
		t.Errorf("token 接口请求数 = %d, 期望 1", got)
	}
}

// SendGroupMessage 与文档读取共享 token 缓存：先读文档再发消息只取一次 token。
func TestSendGroupMessageSharesTokenCache(t *testing.T) {
	srv, tokenCalls := newFakeFeishu(t, map[string]string{"doccOne": "内容一"}, nil, 7200)
	c := newTestClient(t, srv.URL)

	if _, err := c.FetchDocument(context.Background(), "doccOne"); err != nil {
		t.Fatalf("读取文档失败: %v", err)
	}
	if err := c.SendGroupMessage(context.Background(), "oc_test_chat", "第二条消息"); err != nil {
		t.Fatalf("发送群消息失败: %v", err)
	}
	if got := atomic.LoadInt32(tokenCalls); got != 1 {
		t.Errorf("token 接口请求数 = %d, 期望 1（共享缓存）", got)
	}
}

// SendGroupMessage 飞书业务错误（HTTP 200 + code != 0）：errors.As 可判别 APIError 且 Op 正确。
func TestSendGroupMessageAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"code":0,"msg":"ok","tenant_access_token":%q,"expire":7200}`, fakeToken)))
		default:
			// 群不存在 / 机器人不在群内：code 230002 类业务错误
			_, _ = w.Write([]byte(`{"code":230002,"msg":"chat not found"}`))
		}
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL)

	err := c.SendGroupMessage(context.Background(), "oc_missing", "消息")
	if err == nil {
		t.Fatal("群不存在应返回错误")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("错误应为 *APIError, 实际: %v", err)
	}
	if apiErr.Code != 230002 {
		t.Errorf("飞书错误码 = %d, 期望 230002", apiErr.Code)
	}
	if apiErr.Op != opSendMsg {
		t.Errorf("出错接口 = %q, 期望 %q", apiErr.Op, opSendMsg)
	}
}

// SendGroupMessage HTTP 层错误（非 2xx，如 500）：错误信息包含状态码与响应摘要。
func TestSendGroupMessageHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"code":0,"msg":"ok","tenant_access_token":%q,"expire":7200}`, fakeToken)))
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":99991400,"msg":"internal error"}`))
		}
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL)

	err := c.SendGroupMessage(context.Background(), "oc_test", "消息")
	if err == nil {
		t.Fatal("HTTP 500 应返回错误")
	}
	msg := err.Error()
	if !strings.Contains(msg, "500") || !strings.Contains(msg, opSendMsg) {
		t.Errorf("错误信息应包含状态码与接口标识: %v", msg)
	}
}
