package ai

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// 默认请求超时（分块审查后单块 prompt 控制在 500KB 内，但大块 + 长输出 findings 的
// 生成仍可达 5 分钟以上——实测 GLM 300s 会撞「awaiting headers」超时）；可通过
// WithTimeout 覆盖（测试用短超时）。注意需小于分析执行的 ctx 上限（按块数伸缩，
// 最长 45 分钟，见 service/codeanalysis_chunk.go）。
const defaultTimeout = 600 * time.Second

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
	converted := make([]map[string]any, len(messages))
	for i, m := range messages {
		var content any = m.Content
		if len(m.Images) > 0 {
			parts := []any{map[string]any{"type": "text", "text": m.Content}}
			for _, img := range m.Images {
				parts = append(parts, map[string]any{
					"type": "image_url",
					"image_url": map[string]any{
						"url": "data:" + img.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(img.Data),
					},
				})
			}
			content = parts
		}
		converted[i] = map[string]any{"role": m.Role, "content": content}
	}

	var parsed chatResponse
	err := postJSON(ctx, c.client, c.baseURL+"/chat/completions", chatRequest{
		Model:       c.model,
		Messages:    converted,
		Temperature: c.temperature,
	}, &parsed, map[string]string{"Authorization": "Bearer " + c.apiKey}, c.apiKey)
	if err != nil {
		return "", err
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("AI 响应缺少 choices")
	}
	content := parsed.Choices[0].Message.Content
	if content == "" {
		return "", fmt.Errorf("AI 响应缺少 message.content")
	}
	return content, nil
}

// chatRequest OpenAI 兼容协议请求体。
type chatRequest struct {
	Model       string           `json:"model"`
	Messages    []map[string]any `json:"messages"`
	Temperature float64          `json:"temperature"`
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
