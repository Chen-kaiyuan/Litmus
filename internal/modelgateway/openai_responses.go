package modelgateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type openAIResponsesGateway struct {
	config Config
	client *http.Client
}

func NewOpenAIResponses(config Config, client *http.Client) (Gateway, error) {
	config, client, err := normalizeGatewayConfig(config, client, "openai-responses")
	if err != nil {
		return nil, err
	}
	return &openAIResponsesGateway{config: config, client: client}, nil
}

func (g *openAIResponsesGateway) Stream(ctx context.Context, request Request, emit func(StreamEvent) error) error {
	if err := validateStreamRequest(request, emit); err != nil {
		return err
	}
	input, instructions, err := encodeOpenAIResponsesInput(request.Messages)
	if err != nil {
		return err
	}
	tools := make([]map[string]any, 0, len(request.Tools))
	for _, tool := range request.Tools {
		tools = append(tools, map[string]any{
			"type": "function", "name": tool.Name, "description": tool.Description, "parameters": tool.InputSchema,
		})
	}
	body := struct {
		Model           string           `json:"model"`
		Instructions    string           `json:"instructions,omitempty"`
		Input           []map[string]any `json:"input"`
		Tools           []map[string]any `json:"tools,omitempty"`
		ToolChoice      string           `json:"tool_choice,omitempty"`
		Temperature     float64          `json:"temperature"`
		MaxOutputTokens int              `json:"max_output_tokens,omitempty"`
		Stream          bool             `json:"stream"`
	}{request.Model, instructions, input, tools, request.ToolChoice, request.Temperature, request.MaxTokens, true}
	response, err := openStreamingResponse(ctx, g.client, g.config.BaseURL+"/responses", body,
		map[string]string{"Authorization": "Bearer " + g.config.APIKey}, g.config.APIKey)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	type responsesItem struct {
		ID        string `json:"id"`
		Type      string `json:"type"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	type callState struct {
		id, callID, name string
		arguments        strings.Builder
		doneArguments    string
	}
	calls := map[string]*callState{}
	var order []string
	stateFor := func(key string) *callState {
		if state, ok := calls[key]; ok {
			return state
		}
		state := &callState{}
		calls[key] = state
		order = append(order, key)
		return state
	}
	applyItem := func(item responsesItem, outputIndex int) {
		if item.Type != "function_call" {
			return
		}
		key := item.ID
		if key == "" {
			key = fmt.Sprintf("index:%d", outputIndex)
		}
		state := stateFor(key)
		state.id = item.ID
		if item.CallID != "" {
			state.callID = item.CallID
		}
		if item.Name != "" {
			state.name = item.Name
		}
		if item.Arguments != "" {
			state.arguments.Reset()
			state.arguments.WriteString(item.Arguments)
			state.doneArguments = item.Arguments
		}
	}
	var usage *Usage
	err = readSSE(ctx, response.Body, g.config.APIKey, func(data string) error {
		if data == "[DONE]" {
			return errStreamDone
		}
		var event struct {
			Type        string          `json:"type"`
			Delta       string          `json:"delta"`
			ItemID      string          `json:"item_id"`
			OutputIndex int             `json:"output_index"`
			Arguments   string          `json:"arguments"`
			Item        *responsesItem  `json:"item"`
			Error       json.RawMessage `json:"error"`
			Response    struct {
				Output []responsesItem `json:"output"`
				Usage  *Usage          `json:"usage"`
				Error  json.RawMessage `json:"error"`
			} `json:"response"`
		}
		if err := decodeStreamJSON(data, &event, g.config.APIKey); err != nil {
			return err
		}
		streamError := event.Error
		if len(streamError) == 0 {
			streamError = event.Response.Error
		}
		if err := checkStreamError(event.Type, streamError, data, g.config.APIKey); err != nil {
			return err
		}
		switch event.Type {
		case "response.output_text.delta":
			if event.Delta != "" {
				if err := emit(StreamEvent{Type: StreamTextDelta, Text: event.Delta}); err != nil {
					return err
				}
			}
		case "response.output_item.added", "response.output_item.done":
			if event.Item != nil {
				applyItem(*event.Item, event.OutputIndex)
			}
		case "response.function_call_arguments.delta", "response.function_call_arguments.done":
			key := event.ItemID
			if key == "" {
				key = fmt.Sprintf("index:%d", event.OutputIndex)
			}
			state := stateFor(key)
			if event.Type == "response.function_call_arguments.done" && event.Arguments != "" {
				state.doneArguments = event.Arguments
			} else {
				state.arguments.WriteString(event.Delta)
			}
		case "response.completed":
			for _, item := range event.Response.Output {
				applyItem(item, 0)
			}
			if event.Response.Usage != nil {
				usage = event.Response.Usage
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, key := range order {
		state := calls[key]
		arguments := state.arguments.String()
		if state.doneArguments != "" {
			arguments = state.doneArguments
		}
		id := state.callID
		if id == "" {
			id = state.id
		}
		if err := emit(StreamEvent{Type: StreamToolCall, ToolCall: &ToolCall{
			ID: id, Name: state.name, Arguments: rawToolArguments(arguments),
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

func encodeOpenAIResponsesInput(messages []Message) ([]map[string]any, string, error) {
	input := make([]map[string]any, 0, len(messages))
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
		if message.ToolResult != nil {
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": message.ToolResult.ToolCallID, "output": message.ToolResult.Content,
			})
			continue
		}
		if len(message.Content) > 0 || len(message.ToolCalls) == 0 {
			parts := make([]map[string]any, 0, len(message.Content))
			for _, part := range message.Content {
				switch {
				case isTextPart(part):
					partType := "input_text"
					if message.Role == RoleAssistant {
						partType = "output_text"
					}
					parts = append(parts, map[string]any{"type": partType, "text": part.Text})
				case isImagePart(part):
					parts = append(parts, map[string]any{"type": "input_image", "image_url": dataURL(part)})
				default:
					return nil, "", fmt.Errorf("modelgateway: unsupported content part type %q", part.Type)
				}
			}
			input = append(input, map[string]any{"role": message.Role, "content": parts})
		}
		for _, call := range message.ToolCalls {
			input = append(input, map[string]any{
				"type": "function_call", "call_id": call.ID, "name": call.Name, "arguments": string(call.Arguments),
			})
		}
	}
	return input, strings.Join(systemParts, "\n\n"), nil
}
