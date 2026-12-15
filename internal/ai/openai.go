package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// 默认请求超时（分块审查后单块 prompt 控制在 500KB 内，但大块 + 长输出 findings 的
// 生成仍可达 5 分钟以上——实测 GLM 300s 会撞「awaiting headers」超时）；可通过
// WithTimeout 覆盖（测试用短超时）。注意需小于分析执行的 ctx 上限（按块数伸缩，
// 最长 45 分钟，见 service/codeanalysis_chunk.go）。
const defaultTimeout = 600 * time.Second

// 错误信息中响应体摘要的最大长度与响应体读取上限。
const (
	snippetLimit     = 512
	maxResponseBytes = 1 << 20
)

// OpenAICompatClient OpenAI 兼容协议客户端（DeepSeek/Qwen/GLM/Kimi 等均可对接），
// 仅使用标准库 net/http，不引第三方 SDK。
type OpenAICompatClient struct {
	baseURL     string
	apiKey      string
	model       string
	temperature float64
	client      *http.Client
}

// Option OpenAICompatClient 可选构造参数。
type Option func(*OpenAICompatClient)

// WithTimeout 覆盖默认 600s 请求超时。
func WithTimeout(d time.Duration) Option {
	return func(c *OpenAICompatClient) { c.client.Timeout = d }
}

// WithTemperature 设置采样温度（默认 0）。
func WithTemperature(t float64) Option {
	return func(c *OpenAICompatClient) { c.temperature = t }
}

// NewOpenAICompat 构造 OpenAI 兼容客户端；baseURL 填到版本根（如
// https://api.deepseek.com/v1），尾部斜杠会被去除，实际请求 {base_url}/chat/completions。
func NewOpenAICompat(baseURL, apiKey, model string, opts ...Option) (*OpenAICompatClient, error) {
	if baseURL == "" || apiKey == "" || model == "" {
		return nil, errors.New("openai-compatible 客户端参数不完整：base_url/api_key/model 均不能为空")
	}
	c := &OpenAICompatClient{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		client:  &http.Client{Timeout: defaultTimeout},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// ChatCompletion 实现 Provider 接口：POST {base_url}/chat/completions，
// 解析 choices[0].message.content。
func (c *OpenAICompatClient) ChatCompletion(ctx context.Context, messages []Message) (string, error) {
	reqBody, err := json.Marshal(chatRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: c.temperature,
	})
	if err != nil {
		return "", fmt.Errorf("构造 AI 请求失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(reqBody))
	if err != nil {
		return "", fmt.Errorf("构造 AI 请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 AI 接口失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("读取 AI 响应失败: %w", err)
	}

	// 错误信息与摘要一律脱敏密钥，避免泄漏进日志。
	summary := snippet(c.redact(string(body)))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("AI 服务返回非成功状态 %d: %s", resp.StatusCode, summary)
	}

	var parsed chatResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("解析 AI 响应失败: %w（响应摘要: %s）", err, summary)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("AI 响应缺少 choices（响应摘要: %s）", summary)
	}
	return parsed.Choices[0].Message.Content, nil
}

// redact 将文本中出现的 API 密钥替换为 ***（密钥可能被错误响应回显，防泄漏进日志）。
func (c *OpenAICompatClient) redact(s string) string {
	if c.apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, c.apiKey, "***")
}

// snippet 截断文本作为错误信息中的响应体摘要。
func snippet(s string) string {
	if len(s) > snippetLimit {
		return s[:snippetLimit] + "...（截断）"
	}
	return s
}

// chatRequest OpenAI 兼容协议请求体。
type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
}

// chatResponse OpenAI 兼容协议响应体（仅解析用到的字段）。
type chatResponse struct {
	Choices []struct {
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}
