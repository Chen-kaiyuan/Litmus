package modelgateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	maxSSELineBytes       = 1 << 20
	maxSSEEventBytes      = maxSSELineBytes
	scannerMaxTokenBytes  = maxSSELineBytes + 2
	maxErrorResponseBytes = 1 << 20
	errorSnippetBytes     = 512
)

var errStreamDone = errors.New("modelgateway: stream done")

type openAIChatGateway struct {
	config Config
	client *http.Client
}

func NewOpenAIChat(config Config, client *http.Client) (Gateway, error) {
	config, client, err := normalizeGatewayConfig(config, client, "openai-chat")
	if err != nil {
		return nil, err
	}
	return &openAIChatGateway{config: config, client: client}, nil
}

func (g *openAIChatGateway) Stream(ctx context.Context, request Request, emit func(StreamEvent) error) error {
	if err := validateStreamRequest(request, emit); err != nil {
		return err
	}
	messages := make([]map[string]any, 0, len(request.Messages))
	for _, message := range request.Messages {
		encoded, err := encodeOpenAIChatMessage(message)
		if err != nil {
			return err
		}
		messages = append(messages, encoded)
	}
	tools := make([]map[string]any, 0, len(request.Tools))
	for _, tool := range request.Tools {
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name": tool.Name, "description": tool.Description, "parameters": tool.InputSchema,
			},
		})
	}
	body := struct {
		Model         string           `json:"model"`
		Messages      []map[string]any `json:"messages"`
		Tools         []map[string]any `json:"tools,omitempty"`
		ToolChoice    string           `json:"tool_choice,omitempty"`
		Temperature   float64          `json:"temperature"`
		MaxTokens     int              `json:"max_tokens,omitempty"`
		Stream        bool             `json:"stream"`
		StreamOptions struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}{Model: request.Model, Messages: messages, Tools: tools, ToolChoice: request.ToolChoice, Temperature: request.Temperature, MaxTokens: request.MaxTokens, Stream: true}
	body.StreamOptions.IncludeUsage = true
	response, err := openStreamingResponse(ctx, g.client, g.config.BaseURL+"/chat/completions", body,
		map[string]string{"Authorization": "Bearer " + g.config.APIKey}, g.config.APIKey)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	type toolCallState struct {
		id        strings.Builder
		name      strings.Builder
		arguments strings.Builder
	}
	calls := map[int]*toolCallState{}
	var order []int
	var usage *Usage
	err = readSSE(ctx, response.Body, g.config.APIKey, func(data string) error {
		if data == "[DONE]" {
			return errStreamDone
		}
		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				InputTokens  int `json:"prompt_tokens"`
				OutputTokens int `json:"completion_tokens"`
				TotalTokens  int `json:"total_tokens"`
			} `json:"usage"`
		}
		if err := decodeStreamJSON(data, &chunk, g.config.APIKey); err != nil {
			return err
		}
		if err := checkStreamError("", chunk.Error, data, g.config.APIKey); err != nil {
			return err
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				if err := emit(StreamEvent{Type: StreamTextDelta, Text: choice.Delta.Content}); err != nil {
					return err
				}
			}
			for _, delta := range choice.Delta.ToolCalls {
				state, ok := calls[delta.Index]
				if !ok {
					state = &toolCallState{}
					calls[delta.Index] = state
					order = append(order, delta.Index)
				}
				state.id.WriteString(delta.ID)
				state.name.WriteString(delta.Function.Name)
				state.arguments.WriteString(delta.Function.Arguments)
			}
		}
		if chunk.Usage != nil {
			usage = &Usage{InputTokens: chunk.Usage.InputTokens, OutputTokens: chunk.Usage.OutputTokens, TotalTokens: chunk.Usage.TotalTokens}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, index := range order {
		state := calls[index]
		if err := emit(StreamEvent{Type: StreamToolCall, ToolCall: &ToolCall{
			ID: state.id.String(), Name: state.name.String(), Arguments: rawToolArguments(state.arguments.String()),
		}}); err != nil {
			return err
		}
	}
	if usage != nil {
		if err := emit(StreamEvent{Type: StreamUsage, Usage: usage}); err != nil {
			return err
		}
	}
	return nil
}

func encodeOpenAIChatMessage(message Message) (map[string]any, error) {
	if message.ToolResult != nil {
		return map[string]any{
			"role": "tool", "tool_call_id": message.ToolResult.ToolCallID, "content": message.ToolResult.Content,
		}, nil
	}
	encoded := map[string]any{"role": message.Role}
	if len(message.Content) == 1 && isTextPart(message.Content[0]) {
		encoded["content"] = message.Content[0].Text
	} else {
		parts := make([]map[string]any, 0, len(message.Content))
		for _, part := range message.Content {
			switch {
			case isTextPart(part):
				parts = append(parts, map[string]any{"type": "text", "text": part.Text})
			case isImagePart(part):
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{
					"url": dataURL(part),
				}})
			default:
				return nil, fmt.Errorf("modelgateway: unsupported content part type %q", part.Type)
			}
		}
		encoded["content"] = parts
	}
	if len(message.ToolCalls) > 0 {
		calls := make([]map[string]any, 0, len(message.ToolCalls))
		for _, call := range message.ToolCalls {
			calls = append(calls, map[string]any{
				"id": call.ID, "type": "function",
				"function": map[string]any{"name": call.Name, "arguments": string(call.Arguments)},
			})
		}
		encoded["tool_calls"] = calls
	}
	return encoded, nil
}

func normalizeGatewayConfig(config Config, client *http.Client, format string) (Config, *http.Client, error) {
	if config.APIFormat != format {
		return Config{}, nil, fmt.Errorf("modelgateway: API format must be %q", format)
	}
	config.Model = strings.TrimSpace(config.Model)
	config.BaseURL = strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if config.Model == "" || config.BaseURL == "" || config.APIKey == "" {
		return Config{}, nil, errors.New("modelgateway: model, base URL and API key are required")
	}
	parsed, err := url.Parse(config.BaseURL)
	if err != nil || !parsed.IsAbs() || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return Config{}, nil, errors.New("modelgateway: base URL must be an absolute HTTP(S) URL without userinfo")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return Config{}, nil, errors.New("modelgateway: base URL must not contain query or fragment")
	}
	if client == nil {
		client = http.DefaultClient
	}
	return config, client, nil
}

func validateStreamRequest(request Request, emit func(StreamEvent) error) error {
	if err := request.Validate(); err != nil {
		return err
	}
	if emit == nil {
		return errors.New("modelgateway: nil emit callback")
	}
	return nil
}

func openStreamingResponse(ctx context.Context, client *http.Client, endpoint string, body any, headers map[string]string, secret string) (*http.Response, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("modelgateway: encode request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("modelgateway: create request: %s", redactSecret(err.Error(), secret))
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("modelgateway: request failed: %s", redactSecret(err.Error(), secret))
	}
	if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
		return response, nil
	}
	defer response.Body.Close()
	bodyBytes, readErr := io.ReadAll(io.LimitReader(response.Body, maxErrorResponseBytes))
	if readErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("modelgateway: read HTTP %d error response: %s", response.StatusCode, redactSecret(readErr.Error(), secret))
	}
	summary := safeResponseSnippet(bodyBytes, secret)
	return nil, fmt.Errorf("modelgateway: upstream returned HTTP %d: %s", response.StatusCode, summary)
}

func readSSE(ctx context.Context, reader io.Reader, secret string, handle func(string) error) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), scannerMaxTokenBytes)
	var eventData strings.Builder
	hasData := false
	dispatch := func() error {
		if !hasData {
			return nil
		}
		data := eventData.String()
		eventData.Reset()
		hasData = false
		return handle(data)
	}
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Text()
		if len(line) > maxSSELineBytes {
			return fmt.Errorf("modelgateway: SSE line exceeds %d bytes", maxSSELineBytes)
		}
		if line == "" {
			if err := dispatch(); err != nil {
				if errors.Is(err, errStreamDone) {
					return nil
				}
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			value = ""
		} else if strings.HasPrefix(value, " ") {
			value = value[1:]
		}
		if field == "data" {
			separatorBytes := 0
			if hasData {
				separatorBytes = 1
			}
			if eventData.Len()+separatorBytes+len(value) > maxSSEEventBytes {
				return fmt.Errorf("modelgateway: SSE event exceeds %d bytes", maxSSEEventBytes)
			}
			if hasData {
				eventData.WriteByte('\n')
			}
			eventData.WriteString(value)
			hasData = true
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("modelgateway: read event stream: %s", redactSecret(err.Error(), secret))
	}
	if err := dispatch(); err != nil && !errors.Is(err, errStreamDone) {
		return err
	}
	return nil
}

func decodeStreamJSON(data string, target any, secret string) error {
	if err := json.Unmarshal([]byte(data), target); err != nil {
		return fmt.Errorf("modelgateway: malformed stream JSON: %w (response: %s)", err, safeResponseSnippet([]byte(data), secret))
	}
	return nil
}

func checkStreamError(eventType string, rawError json.RawMessage, data, secret string) error {
	hasError := len(rawError) > 0 && string(rawError) != "null"
	if eventType != "error" && eventType != "response.failed" && !hasError {
		return nil
	}
	return fmt.Errorf("modelgateway: upstream stream error: %s", safeResponseSnippet([]byte(data), secret))
}

func safeResponseSnippet(body []byte, secret string) string {
	body = append([]byte(nil), body...)
	redacted := redactSecret(string(body), secret)
	if len(redacted) > errorSnippetBytes {
		return redacted[:errorSnippetBytes] + "..."
	}
	return redacted
}

func redactSecret(value, secret string) string {
	if secret == "" {
		return value
	}
	variants := []string{secret, url.QueryEscape(secret), url.PathEscape(secret)}
	for _, escaped := range append([]string(nil), variants...) {
		variants = append(variants, swapHexEscapeCase(escaped))
	}
	for _, variant := range variants {
		if variant != "" && variant != secret {
			value = strings.ReplaceAll(value, variant, "***")
		}
	}
	value = strings.ReplaceAll(value, secret, "***")
	return value
}

func swapHexEscapeCase(value string) string {
	var swapped strings.Builder
	for i := 0; i < len(value); i++ {
		if i+2 < len(value) && value[i] == '%' && isHexDigit(value[i+1]) && isHexDigit(value[i+2]) {
			swapped.WriteByte('%')
			swapped.WriteByte(swapASCIICase(value[i+1]))
			swapped.WriteByte(swapASCIICase(value[i+2]))
			i += 2
			continue
		}
		swapped.WriteByte(value[i])
	}
	return swapped.String()
}

func isHexDigit(value byte) bool {
	return value >= '0' && value <= '9' || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F'
}

func swapASCIICase(value byte) byte {
	switch {
	case value >= 'a' && value <= 'z':
		return value - ('a' - 'A')
	case value >= 'A' && value <= 'Z':
		return value + ('a' - 'A')
	default:
		return value
	}
}

func rawToolArguments(arguments string) json.RawMessage {
	if strings.TrimSpace(arguments) == "" {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(arguments)
}

func isTextPart(part ContentPart) bool {
	return part.Type == "" || part.Type == "text" || part.Type == "input_text" || part.Type == "output_text"
}

func isImagePart(part ContentPart) bool {
	return part.Type == "image" || part.Type == "image_url" || part.Type == "input_image"
}

func dataURL(part ContentPart) string {
	return "data:" + part.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(part.Data)
}
