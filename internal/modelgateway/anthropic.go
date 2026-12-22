package modelgateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const anthropicVersion = "2023-06-01"

type anthropicGateway struct {
	config Config
	client *http.Client
}

func NewAnthropic(config Config, client *http.Client) (Gateway, error) {
	config, client, err := normalizeGatewayConfig(config, client, "anthropic-messages")
	if err != nil {
		return nil, err
	}
	return &anthropicGateway{config: config, client: client}, nil
}

func (g *anthropicGateway) Stream(ctx context.Context, request Request, emit func(StreamEvent) error) error {
	if err := validateStreamRequest(request, emit); err != nil {
		return err
	}
	messages, system, err := encodeAnthropicMessages(request.Messages)
	if err != nil {
		return err
	}
	tools := make([]map[string]any, 0, len(request.Tools))
	for _, tool := range request.Tools {
		tools = append(tools, map[string]any{
			"name": tool.Name, "description": tool.Description, "input_schema": tool.InputSchema,
		})
	}
	maxTokens := request.MaxTokens
	if maxTokens == 0 {
		maxTokens = 8192
	}
	var toolChoice any
	if request.ToolChoice != "" {
		choice := request.ToolChoice
		if choice == "required" {
			choice = "any"
		}
		toolChoice = map[string]any{"type": choice}
	}
	body := struct {
		Model       string           `json:"model"`
		System      string           `json:"system,omitempty"`
		Messages    []map[string]any `json:"messages"`
		Tools       []map[string]any `json:"tools,omitempty"`
		ToolChoice  any              `json:"tool_choice,omitempty"`
		Temperature float64          `json:"temperature"`
		MaxTokens   int              `json:"max_tokens"`
		Stream      bool             `json:"stream"`
	}{request.Model, system, messages, tools, toolChoice, request.Temperature, maxTokens, true}
	response, err := openStreamingResponse(ctx, g.client, g.config.BaseURL+"/v1/messages", body, map[string]string{
		"x-api-key": g.config.APIKey, "anthropic-version": anthropicVersion,
	}, g.config.APIKey)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	type toolUseState struct {
		id, name     string
		initialInput string
		partialJSON  strings.Builder
	}
	calls := map[int]*toolUseState{}
	var order []int
	usage := &Usage{}
	hasUsage := false
	err = readSSE(ctx, response.Body, g.config.APIKey, func(data string) error {
		var event struct {
			Type    string          `json:"type"`
			Index   int             `json:"index"`
			Error   json.RawMessage `json:"error"`
			Message struct {
				Usage *Usage `json:"usage"`
			} `json:"message"`
			ContentBlock struct {
				Type  string          `json:"type"`
				Text  string          `json:"text"`
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
			} `json:"delta"`
			Usage *Usage `json:"usage"`
		}
		if err := decodeStreamJSON(data, &event, g.config.APIKey); err != nil {
			return err
		}
		if err := checkStreamError(event.Type, event.Error, data, g.config.APIKey); err != nil {
			return err
		}
		switch event.Type {
		case "message_start":
			if event.Message.Usage != nil {
				usage.InputTokens = event.Message.Usage.InputTokens
				usage.OutputTokens = event.Message.Usage.OutputTokens
				usage.TotalTokens = event.Message.Usage.TotalTokens
				hasUsage = true
			}
		case "content_block_start":
			if event.ContentBlock.Type == "text" && event.ContentBlock.Text != "" {
				return emit(StreamEvent{Type: StreamTextDelta, Text: event.ContentBlock.Text})
			}
			if event.ContentBlock.Type == "tool_use" {
				if _, ok := calls[event.Index]; !ok {
					order = append(order, event.Index)
				}
				state := &toolUseState{id: event.ContentBlock.ID, name: event.ContentBlock.Name}
				input := string(event.ContentBlock.Input)
				if input != "" && input != "null" && input != "{}" {
					state.initialInput = input
				}
				calls[event.Index] = state
			}
		case "content_block_delta":
			if event.Delta.Type == "text_delta" && event.Delta.Text != "" {
				return emit(StreamEvent{Type: StreamTextDelta, Text: event.Delta.Text})
			}
			if event.Delta.Type == "input_json_delta" {
				state, ok := calls[event.Index]
				if !ok {
					state = &toolUseState{}
					calls[event.Index] = state
					order = append(order, event.Index)
				}
				state.partialJSON.WriteString(event.Delta.PartialJSON)
			}
		case "message_delta":
			if event.Usage != nil {
				if event.Usage.InputTokens != 0 {
					usage.InputTokens = event.Usage.InputTokens
				}
				usage.OutputTokens = event.Usage.OutputTokens
				if event.Usage.TotalTokens != 0 {
					usage.TotalTokens = event.Usage.TotalTokens
				}
				hasUsage = true
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, index := range order {
		state := calls[index]
		arguments := state.initialInput
		if state.partialJSON.Len() > 0 {
			arguments = state.partialJSON.String()
		}
		if err := emit(StreamEvent{Type: StreamToolCall, ToolCall: &ToolCall{
			ID: state.id, Name: state.name, Arguments: rawToolArguments(arguments),
		}}); err != nil {
			return err
		}
	}
	if hasUsage {
		if usage.TotalTokens == 0 {
			usage.TotalTokens = usage.InputTokens + usage.OutputTokens
		}
		if err := emit(StreamEvent{Type: StreamUsage, Usage: usage}); err != nil {
			return err
		}
	}
	return nil
}

func encodeAnthropicMessages(messages []Message) ([]map[string]any, string, error) {
	encodedMessages := make([]map[string]any, 0, len(messages))
	var systemParts []string
	for _, message := range messages {
		if message.Role == RoleSystem {
			for _, part := range message.Content {
				if !isTextPart(part) {
					return nil, "", fmt.Errorf("modelgateway: unsupported system content part type %q", part.Type)
				}
				systemParts = append(systemParts, part.Text)
			}
			continue
		}
		role := message.Role
		if message.ToolResult != nil {
			role = RoleUser
		}
		content := make([]map[string]any, 0, len(message.Content)+len(message.ToolCalls)+1)
		for _, part := range message.Content {
			switch {
			case isTextPart(part):
				content = append(content, map[string]any{"type": "text", "text": part.Text})
			case isImagePart(part):
				content = append(content, map[string]any{"type": "image", "source": map[string]any{
					"type": "base64", "media_type": part.MIMEType,
					"data": dataURL(part)[len("data:"+part.MIMEType+";base64,"):],
				}})
			default:
				return nil, "", fmt.Errorf("modelgateway: unsupported content part type %q", part.Type)
			}
		}
		for _, call := range message.ToolCalls {
			content = append(content, map[string]any{
				"type": "tool_use", "id": call.ID, "name": call.Name, "input": call.Arguments,
			})
		}
		if message.ToolResult != nil {
			content = append(content, map[string]any{
				"type": "tool_result", "tool_use_id": message.ToolResult.ToolCallID,
				"content": message.ToolResult.Content, "is_error": message.ToolResult.IsError,
			})
		}
		encodedMessages = append(encodedMessages, map[string]any{"role": role, "content": content})
	}
	return encodedMessages, strings.Join(systemParts, "\n\n"), nil
}
