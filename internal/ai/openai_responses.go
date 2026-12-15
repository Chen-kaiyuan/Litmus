package ai

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// OpenAIResponsesClient 调用 OpenAI Responses API。
type OpenAIResponsesClient struct {
	baseURL     string
	apiKey      string
	model       string
	temperature float64
	client      *http.Client
}

// NewOpenAIResponses 构造 Responses API 客户端，实际请求 {base_url}/responses。
func NewOpenAIResponses(baseURL, apiKey, model string, temperature float64, client *http.Client) (*OpenAIResponsesClient, error) {
	if baseURL == "" || apiKey == "" || model == "" {
		return nil, errors.New("openai-responses 客户端参数不完整：base_url/api_key/model 均不能为空")
	}
	if client == nil {
		return nil, errors.New("openai-responses 客户端参数不完整：http client 不能为空")
	}
	return &OpenAIResponsesClient{
		baseURL:     strings.TrimSuffix(baseURL, "/"),
		apiKey:      apiKey,
		model:       model,
		temperature: temperature,
		client:      client,
	}, nil
}

// ChatCompletion 实现 Provider 接口，兼容顶层 output_text 与 output 内容块。
func (c *OpenAIResponsesClient) ChatCompletion(ctx context.Context, messages []Message) (string, error) {
	input := make([]map[string]any, len(messages))
	for i, m := range messages {
		var content any = m.Content
		if m.Role == "user" {
			parts := []any{map[string]any{"type": "input_text", "text": m.Content}}
			for _, img := range m.Images {
				parts = append(parts, map[string]any{
					"type":      "input_image",
					"image_url": "data:" + img.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(img.Data),
				})
			}
			content = parts
		}
		input[i] = map[string]any{"role": m.Role, "content": content}
	}

	var parsed responsesResponse
	err := postJSON(ctx, c.client, c.baseURL+"/responses", responsesRequest{
		Model:       c.model,
		Input:       input,
		Temperature: c.temperature,
	}, &parsed, map[string]string{"Authorization": "Bearer " + c.apiKey}, c.apiKey)
	if err != nil {
		return "", err
	}
	if parsed.OutputText != "" {
		return parsed.OutputText, nil
	}
	var text strings.Builder
	for _, output := range parsed.Output {
		for _, content := range output.Content {
			if content.Type == "output_text" && content.Text != "" {
				text.WriteString(content.Text)
			}
		}
	}
	if text.Len() == 0 {
		return "", fmt.Errorf("AI 响应缺少 output_text")
	}
	return text.String(), nil
}

type responsesRequest struct {
	Model       string           `json:"model"`
	Input       []map[string]any `json:"input"`
	Temperature float64          `json:"temperature"`
}

type responsesResponse struct {
	OutputText string `json:"output_text"`
	Output     []struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
}
