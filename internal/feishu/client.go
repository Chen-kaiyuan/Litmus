// Package feishu 提供飞书开放平台客户端（纯库，不依赖 API 路由）：
//   - 文档读取（M2-2）：docx 文档链接与 wiki 知识库链接（解析 obj_token 后按 docx 读取）；
//   - 群消息发送（M5-3）：SendGroupMessage 向指定群发文本通知。
//
// 仅用标准库直调开放 API——tenant_access_token 自动缓存（过期前刷新，并发安全），
// 两类能力共享同一 token 缓存。错误按类别区分：未配置凭据 / 链接非法 / 类型不支持 /
// 飞书业务错误 / HTTP 错误 / 网络错误，错误文本对 app_key 脱敏，便于上层直接透出给用户。
package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

// 默认开放平台地址、请求超时、token 过期前刷新提前量。
const (
	DefaultBaseURL   = "https://open.feishu.cn"
	defaultTimeout   = 30 * time.Second
	tokenRefreshLead = 5 * time.Minute
)

// 错误摘要与响应体读取上限（文档内容可能较大，放宽到 4MB）。
const (
	snippetLimit     = 512
	maxResponseBytes = 4 << 20
)

// 分类哨兵错误，调用方用 errors.Is 区分错误类别：
//   - ErrNotConfigured：凭据未配置（配置缺失，与网络错误严格区分）
//   - ErrInvalidLink：链接格式非法（非 docx/wiki 链接，也不是合法裸 token）
//   - ErrUnsupportedType：wiki 节点指向的文档类型不支持（仅支持 docx）
var (
	ErrNotConfigured   = errors.New("飞书凭据未配置：请在 config feishu 段或环境变量 LITMUS_FEISHU_APP_ID / LITMUS_FEISHU_APP_KEY 提供 app_id/app_key")
	ErrInvalidLink     = errors.New("链接格式非法：仅支持 https://<域名>/docx/<token>、https://<域名>/wiki/<token> 或裸 token（按 docx 处理）")
	ErrUnsupportedType = errors.New("不支持的文档类型：仅支持 docx 文档")
)

// APIError 飞书业务错误：HTTP 200 但响应 code != 0（如权限不足、文档不存在）。
type APIError struct {
	// Op 出错接口标识（tenant_access_token / wiki_get_node / docx_raw_content）
	Op string
	// Code 飞书错误码
	Code int
	// Msg 飞书错误信息
	Msg string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("飞书业务错误（%s）: code=%d, msg=%s", e.Op, e.Code, e.Msg)
}

// 接口标识（用于错误定位与 APIError.Op）。
const (
	opToken      = "tenant_access_token"
	opGetNode    = "wiki_get_node"
	opRawContent = "docx_raw_content"
	opSendMsg    = "im_send_message"
)

// Client 飞书文档读取客户端；token 全实例共享缓存，方法可并发调用。
type Client struct {
	appID   string
	appKey  string
	baseURL string
	http    *http.Client

	mu       sync.Mutex
	token    string    // tenant_access_token 缓存
	tokenExp time.Time // token 过期时间点
}

// Option Client 可选构造参数。
type Option func(*Client)

// WithTimeout 覆盖默认 30s 请求超时。
func WithTimeout(d time.Duration) Option {
	return func(c *Client) { c.http.Timeout = d }
}

// NewClient 构造飞书客户端：凭据缺失返回 ErrNotConfigured（与网络错误区分）；
// baseURL 为空时使用 https://open.feishu.cn，尾部斜杠会被去除。
func NewClient(appID, appKey, baseURL string, opts ...Option) (*Client, error) {
	if appID == "" || appKey == "" {
		return nil, ErrNotConfigured
	}
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	c := &Client{
		appID:   appID,
		appKey:  appKey,
		baseURL: strings.TrimSuffix(baseURL, "/"),
		http:    &http.Client{Timeout: defaultTimeout},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// NewFromConfig 按配置构造飞书客户端；凭据缺失返回 ErrNotConfigured。
func NewFromConfig(cfg config.FeishuConfig) (*Client, error) {
	return NewClient(cfg.AppID, cfg.AppKey, cfg.BaseURL)
}

// SendGroupMessage 向指定群（chat_id，oc_ 前缀）发送文本消息（M5-3 群通知）：
// POST /open-apis/im/v1/messages?receive_id_type=chat_id，Bearer tenant token。
// content 为消息 JSON 的字符串化形态（飞书 im/v1 约定：content 字段是序列化后的 JSON 文本）。
// 消息形态取 msg_type=text 纯文本（简文一行/少量换行，不引富文本卡片——通知以到达为先，
// 卡片模板留后续增强）。错误分类沿用文档读取：APIError（HTTP 200 但 code != 0）/
// HTTP 非 2xx / 网络错误，错误文本对 app_key 脱敏。
func (c *Client) SendGroupMessage(ctx context.Context, chatID, text string) error {
	token, err := c.tenantAccessToken(ctx)
	if err != nil {
		return err
	}
	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return fmt.Errorf("构造飞书消息 content 失败: %w", err)
	}
	body, err := json.Marshal(map[string]string{
		"receive_id": chatID,
		"msg_type":   "text",
		"content":    string(content),
	})
	if err != nil {
		return fmt.Errorf("构造飞书发消息请求失败: %w", err)
	}
	u := c.baseURL + "/open-apis/im/v1/messages?receive_id_type=chat_id"
	b, err := c.do(ctx, opSendMsg, http.MethodPost, u, token, body)
	if err != nil {
		return err
	}
	var parsed sendMessageResponse
	if err := json.Unmarshal(b, &parsed); err != nil {
		return fmt.Errorf("解析飞书发消息响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if parsed.Code != 0 {
		return &APIError{Op: opSendMsg, Code: parsed.Code, Msg: c.redact(parsed.Msg)}
	}
	return nil
}

// FetchDocument 统一入口：解析链接或裸 token 后读取文档纯文本内容。
//   - docx 链接 / 裸 token：直接读取文档；
//   - wiki 链接：先调 get_node 取 obj_token，obj_type=docx 才继续读取，
//     其他类型（表格/思维笔记等）返回 ErrUnsupportedType。
func (c *Client) FetchDocument(ctx context.Context, urlOrToken string) (string, error) {
	ref, err := ParseRef(urlOrToken)
	if err != nil {
		return "", err
	}
	docID := ref.Token
	if ref.Type == TypeWiki {
		node, err := c.getWikiNode(ctx, ref.Token)
		if err != nil {
			return "", err
		}
		if node.ObjType != TypeDocx {
			return "", fmt.Errorf("%w: wiki 节点实际类型为 %q", ErrUnsupportedType, node.ObjType)
		}
		docID = node.ObjToken
	}
	return c.fetchDocxContent(ctx, docID)
}

// tenantAccessToken 取 tenant_access_token：缓存到期前 5 分钟自动刷新。
// 取 token 请求全程持锁，避免并发调用下重复请求 token 接口
// （内部工具量级，持锁网络调用可接受，换取实现简单可靠）。
func (c *Client) tenantAccessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.tokenExp.Add(-tokenRefreshLead)) {
		return c.token, nil
	}
	body, err := json.Marshal(map[string]string{
		"app_id":     c.appID,
		"app_secret": c.appKey,
	})
	if err != nil {
		return "", fmt.Errorf("构造飞书取 token 请求失败: %w", err)
	}
	b, err := c.do(ctx, opToken, http.MethodPost, c.baseURL+"/open-apis/auth/v3/tenant_access_token/internal", "", body)
	if err != nil {
		return "", err
	}
	var parsed tokenResponse
	if err := json.Unmarshal(b, &parsed); err != nil {
		return "", fmt.Errorf("解析飞书取 token 响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if parsed.Code != 0 {
		return "", &APIError{Op: opToken, Code: parsed.Code, Msg: c.redact(parsed.Msg)}
	}
	if parsed.TenantAccessToken == "" || parsed.Expire <= 0 {
		return "", fmt.Errorf("飞书取 token 响应缺少 tenant_access_token/expire（响应摘要: %s）", snippet(c.redact(string(b))))
	}
	c.token = parsed.TenantAccessToken
	c.tokenExp = time.Now().Add(time.Duration(parsed.Expire) * time.Second)
	return c.token, nil
}

// wikiNode wiki 节点解析结果。
type wikiNode struct {
	ObjToken string `json:"obj_token"`
	ObjType  string `json:"obj_type"`
}

// getWikiNode 解析 wiki 知识库节点（GET spaces/get_node），返回其实际文档 token 与类型。
func (c *Client) getWikiNode(ctx context.Context, nodeToken string) (wikiNode, error) {
	token, err := c.tenantAccessToken(ctx)
	if err != nil {
		return wikiNode{}, err
	}
	u := c.baseURL + "/open-apis/wiki/v2/spaces/get_node?token=" + url.QueryEscape(nodeToken) + "&obj_type=wiki"
	b, err := c.do(ctx, opGetNode, http.MethodGet, u, token, nil)
	if err != nil {
		return wikiNode{}, err
	}
	var parsed getNodeResponse
	if err := json.Unmarshal(b, &parsed); err != nil {
		return wikiNode{}, fmt.Errorf("解析飞书 wiki 节点响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if parsed.Code != 0 {
		return wikiNode{}, &APIError{Op: opGetNode, Code: parsed.Code, Msg: c.redact(parsed.Msg)}
	}
	if parsed.Data.Node.ObjToken == "" || parsed.Data.Node.ObjType == "" {
		return wikiNode{}, fmt.Errorf("飞书 wiki 节点响应缺少 obj_token/obj_type（响应摘要: %s）", snippet(c.redact(string(b))))
	}
	return parsed.Data.Node, nil
}

// fetchDocxContent 读取 docx 文档纯文本内容（GET raw_content）。
func (c *Client) fetchDocxContent(ctx context.Context, docID string) (string, error) {
	token, err := c.tenantAccessToken(ctx)
	if err != nil {
		return "", err
	}
	u := c.baseURL + "/open-apis/docx/v1/documents/" + url.PathEscape(docID) + "/raw_content"
	b, err := c.do(ctx, opRawContent, http.MethodGet, u, token, nil)
	if err != nil {
		return "", err
	}
	var parsed rawContentResponse
	if err := json.Unmarshal(b, &parsed); err != nil {
		return "", fmt.Errorf("解析飞书文档响应失败: %w（响应摘要: %s）", err, snippet(c.redact(string(b))))
	}
	if parsed.Code != 0 {
		return "", &APIError{Op: opRawContent, Code: parsed.Code, Msg: c.redact(parsed.Msg)}
	}
	return parsed.Data.Content, nil
}

// do 发送请求并返回响应体：authToken 非空时附带 Bearer 头，body 非空时按 JSON 发送。
// HTTP 非 2xx 或读流失败返回带脱敏摘要的错误；网络错误由 client.Do 透传（errors.As 可判超时等）。
func (c *Client) do(ctx context.Context, op, method, u, authToken string, body []byte) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return nil, fmt.Errorf("构造飞书请求失败（%s）: %w", op, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if authToken != "" {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求飞书接口失败（%s）: %w", op, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("读取飞书响应失败（%s）: %w", op, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("飞书接口（%s）返回非成功状态 %d: %s", op, resp.StatusCode, snippet(c.redact(string(b))))
	}
	return b, nil
}

// redact 将 app_key 替换为 ***（密钥可能被错误响应回显，防泄漏进日志）。
func (c *Client) redact(s string) string {
	if c.appKey == "" {
		return s
	}
	return strings.ReplaceAll(s, c.appKey, "***")
}

// snippet 截断文本作为错误信息中的响应体摘要。
func snippet(s string) string {
	if len(s) > snippetLimit {
		return s[:snippetLimit] + "...（截断）"
	}
	return s
}

// tokenResponse 取 tenant_access_token 的响应体（仅解析用到的字段）。
type tokenResponse struct {
	Code              int    `json:"code"`
	Msg               string `json:"msg"`
	TenantAccessToken string `json:"tenant_access_token"`
	Expire            int64  `json:"expire"` // 有效期，秒
}

// rawContentResponse 读取 docx 文档纯文本的响应体。
type rawContentResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		Content string `json:"content"`
	} `json:"data"`
}

// getNodeResponse 解析 wiki 节点的响应体。
type getNodeResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		Node wikiNode `json:"node"`
	} `json:"data"`
}

// sendMessageResponse 发送群消息（im/v1/messages）的响应体（仅解析状态字段，
// 消息 ID 等数据不消费）。
type sendMessageResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}
