package modelgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type ContentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	MIMEType string `json:"mime_type"`
	Data     []byte `json:"data"`
}

type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	Content    string `json:"content"`
	IsError    bool   `json:"is_error"`
	Simulated  bool   `json:"simulated"`
}

type Message struct {
	Role       Role          `json:"role"`
	Content    []ContentPart `json:"content"`
	ToolCalls  []ToolCall    `json:"tool_calls"`
	ToolResult *ToolResult   `json:"tool_result"`
}

type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

type StreamEventType string

const (
	StreamTextDelta StreamEventType = "text_delta"
	StreamToolCall  StreamEventType = "tool_call"
	StreamUsage     StreamEventType = "usage"
)

type StreamEvent struct {
	Type     StreamEventType `json:"type"`
	Text     string          `json:"text"`
	ToolCall *ToolCall       `json:"tool_call"`
	Usage    *Usage          `json:"usage"`
}

func (e StreamEvent) Validate() error {
	switch e.Type {
	case StreamTextDelta:
		return nil
	case StreamToolCall:
		if e.ToolCall == nil {
			return errors.New("modelgateway: tool_call event requires a tool call")
		}
		return nil
	case StreamUsage:
		if e.Usage == nil {
			return errors.New("modelgateway: usage event requires usage")
		}
		return nil
	default:
		return fmt.Errorf("modelgateway: unknown stream event type %q", e.Type)
	}
}

type Request struct {
	Model       string     `json:"model"`
	Messages    []Message  `json:"messages"`
	Tools       []ToolSpec `json:"tools"`
	ToolChoice  string     `json:"tool_choice"`
	Temperature float64    `json:"temperature"`
	MaxTokens   int        `json:"max_tokens"`
}

func (r Request) Validate() error {
	if r.Model == "" {
		return errors.New("modelgateway: request model is required")
	}
	return nil
}

type Gateway interface {
	Stream(ctx context.Context, req Request, emit func(StreamEvent) error) error
}

type Config struct {
	APIFormat   string  `json:"api_format"`
	Model       string  `json:"model"`
	BaseURL     string  `json:"base_url"`
	APIKey      string  `json:"api_key"`
	Temperature float64 `json:"temperature"`
	// CredentialSHA256 must be computed from the current api_key_ciphertext, never APIKey.
	CredentialSHA256 string `json:"credential_sha256"`
}

type RuntimeSnapshot struct {
	ModelID     int64   `json:"model_id"`
	APIFormat   string  `json:"api_format"`
	Model       string  `json:"model"`
	BaseURL     string  `json:"base_url"`
	Temperature float64 `json:"temperature"`
}

type ResolvedRuntime struct {
	Gateway          Gateway         `json:"-"`
	Snapshot         RuntimeSnapshot `json:"snapshot"`
	CredentialSHA256 string          `json:"credential_sha256"`
}

type Script struct {
	Events []StreamEvent `json:"events"`
	Err    error         `json:"-"`
}
