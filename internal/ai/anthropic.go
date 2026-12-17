package ai

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

const anthropicVersion = "2023-06-01"

// AnthropicClient 调用 Anthropic Messages API。
type AnthropicClient struct {
	baseURL     string
	apiKey      string
	model       string
	temperature float64
	client      *http.Client
}

// NewAnthropic 构造 Anthropic 客户端，实际请求 {base_url}/v1/messages。
func NewAnthropic(baseURL, apiKey, model string, temperature float64, client *http.Client) (*AnthropicClient, error) {
	if baseURL == "" || apiKey == "" || model == "" {
		return nil, errors.New("anthropic 客户端参数不完整：base_url/api_key/model 均不能为空")
	}
	if client == nil {
		return nil, errors.New("anthropic 客户端参数不完整：http client 不能为空")
	}
	return &AnthropicClient{
		baseURL:     strings.TrimSuffix(baseURL, "/"),
		apiKey:      apiKey,
		model:       model,
		temperature: temperature,
		client:      client,
	}, nil
}

// ChatCompletion 实现 Provider 接口，并按顺序拼接所有文本内容块。
func (c *AnthropicClient) ChatCompletion(ctx context.Context, messages []Message) (string, error) {
	systemMessages := make([]string, 0)
	anthropicMessages := make([]map[string]any, 0, len(messages))
	for _, m := range messages {
		if m.Role == "system" {
			systemMessages = append(systemMessages, m.Content)
			continue
		}
		var content any = m.Content
		if m.Role == "user" {
			parts := []any{map[string]any{"type": "text", "text": m.Content}}
			for _, img := range m.Images {
				parts = append(parts, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": img.MIMEType,
						"data":       base64.StdEncoding.EncodeToString(img.Data),
					},
				})
			}
			content = parts
		}
		anthropicMessages = append(anthropicMessages, map[string]any{"role": m.Role, "content": content})
	}

	var parsed anthropicResponse
	err := postJSON(ctx, c.client, c.baseURL+"/v1/messages", anthropicRequest{
		Model:       c.model,
		System:      strings.Join(systemMessages, "\n\n"),
		Messages:    anthropicMessages,
		Temperature: c.temperature,
		MaxTokens:   8192,
	}, &parsed, map[string]string{
		"x-api-key":         c.apiKey,
		"anthropic-version": anthropicVersion,
	}, c.apiKey)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for _, block := range parsed.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	if text.Len() == 0 {
		return "", fmt.Errorf("AI 响应缺少文本内容")
	}
	return text.String(), nil
}

type anthropicRequest struct {
	Model       string           `json:"model"`
	System      string           `json:"system,omitempty"`
	Messages    []map[string]any `json:"messages"`
	Temperature float64          `json:"temperature"`
	MaxTokens   int              `json:"max_tokens"`
}

type anthropicResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}
