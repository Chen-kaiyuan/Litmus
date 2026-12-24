package modelgateway_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	mg "github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
)

const liveToolName = "litmus_release_gate"

type liveGatewayConfig struct {
	BaseURL string
	APIKey  string
	Model   string
}

type liveRound struct {
	text  string
	calls []mg.ToolCall
	usage *mg.Usage
}

func liveConfig(t *testing.T, prefix, requireVariable string) liveGatewayConfig {
	t.Helper()
	values := make(map[string]string, 3)
	missing := make([]string, 0, 3)
	for _, suffix := range []string{"BASE_URL", "API_KEY", "MODEL"} {
		name := prefix + suffix
		value := strings.TrimSpace(os.Getenv(name))
		if value == "" {
			missing = append(missing, name)
			continue
		}
		values[suffix] = value
	}
	if len(missing) > 0 {
		if os.Getenv(requireVariable) == "1" {
			t.Fatalf("%s=1 requires %s; release gate is not satisfied", requireVariable, strings.Join(missing, ", "))
		}
		t.Skipf("SKIP: live provider acceptance requires %s; release gate remains BLOCKED", strings.Join(missing, ", "))
	}
	return liveGatewayConfig{BaseURL: values["BASE_URL"], APIKey: values["API_KEY"], Model: values["MODEL"]}
}

func liveText(text string) []mg.ContentPart {
	return []mg.ContentPart{{Type: "text", Text: text}}
}

func liveRequest(model string) mg.Request {
	return mg.Request{
		Model: model,
		Messages: []mg.Message{
			{Role: mg.RoleSystem, Content: liveText("You are a protocol acceptance agent. In the first response, write a short text update and then call the supplied tool exactly once. After receiving its tool result, reply with LITMUS_TOOL_RESULT_OK and do not call another tool.")},
			{Role: mg.RoleUser, Content: liveText("Check the production release gate. Call litmus_release_gate with environment=production and checks=[text,tool_call,tool_result,usage].")},
		},
		Tools: []mg.ToolSpec{{
			Name:        liveToolName,
			Description: "Records a release-gate check and returns an acknowledgement.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"environment":{"type":"string","enum":["production"]},"checks":{"type":"array","items":{"type":"string","enum":["text","tool_call","tool_result","usage"]},"minItems":4,"maxItems":4}},"required":["environment","checks"],"additionalProperties":false}`),
		}},
		ToolChoice: "required",
		MaxTokens:  512,
	}
}

func runLiveStream(ctx context.Context, gateway mg.Gateway, request mg.Request) ([]mg.StreamEvent, error) {
	var events []mg.StreamEvent
	err := gateway.Stream(ctx, request, func(event mg.StreamEvent) error {
		events = append(events, event)
		return nil
	})
	return events, err
}

func collectLiveRound(t *testing.T, gateway mg.Gateway, request mg.Request) (liveRound, error) {
	t.Helper()
	requireTextBeforeCall := request.ToolChoice == "required"
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	events, err := runLiveStream(ctx, gateway, request)
	if err != nil {
		return liveRound{}, err
	}
	var round liveRound
	hasText := false
	for _, event := range events {
		switch event.Type {
		case mg.StreamTextDelta:
			round.text += event.Text
			if strings.TrimSpace(event.Text) != "" {
				hasText = true
			}
		case mg.StreamToolCall:
			if event.ToolCall == nil {
				return liveRound{}, fmt.Errorf("tool_call event without a tool call")
			}
			if requireTextBeforeCall && !hasText {
				return liveRound{}, fmt.Errorf("tool_call arrived before non-empty text")
			}
			round.calls = append(round.calls, *event.ToolCall)
		case mg.StreamUsage:
			if event.Usage != nil {
				usage := *event.Usage
				round.usage = &usage
			}
		}
	}
	return round, nil
}

func assertLiveUsage(round liveRound) error {
	if round.usage == nil {
		return fmt.Errorf("usage event is missing")
	}
	if round.usage.TotalTokens <= 0 {
		return fmt.Errorf("total token count is not positive")
	}
	if round.usage.InputTokens <= 0 || round.usage.OutputTokens <= 0 {
		return fmt.Errorf("usage token counts are not positive")
	}
	return nil
}

func runLiveConversation(t *testing.T, gateway mg.Gateway, config liveGatewayConfig) {
	t.Helper()
	firstRequest := liveRequest(config.Model)
	first, err := collectLiveRound(t, gateway, firstRequest)
	if err != nil {
		t.Fatalf("first live request failed: %s", redactLiveError(err, config))
	}
	if strings.TrimSpace(first.text) == "" {
		t.Fatal("first live response did not contain text before the tool call")
	}
	if len(first.calls) != 1 {
		t.Fatalf("first live response returned %d tool calls, want exactly one", len(first.calls))
	}
	call := first.calls[0]
	if call.ID == "" || call.Name != liveToolName {
		t.Fatalf("first live response returned an unexpected tool call (name %q, empty ID=%t)", call.Name, call.ID == "")
	}
	var arguments struct {
		Environment string   `json:"environment"`
		Checks      []string `json:"checks"`
	}
	if err := json.Unmarshal(call.Arguments, &arguments); err != nil {
		t.Fatalf("tool arguments are not valid JSON: %s", redactLiveError(err, config))
	}
	if arguments.Environment != "production" || len(arguments.Checks) != 4 {
		t.Fatalf("tool arguments did not preserve the requested values (environment=%q, check count=%d)", arguments.Environment, len(arguments.Checks))
	}
	if err := assertLiveUsage(first); err != nil {
		t.Fatalf("first live response: %v", err)
	}

	secondRequest := firstRequest
	secondRequest.ToolChoice = "none"
	secondRequest.Messages = append(append([]mg.Message(nil), firstRequest.Messages...),
		mg.Message{Role: mg.RoleAssistant, Content: liveText(first.text), ToolCalls: []mg.ToolCall{call}},
		mg.Message{Role: mg.RoleTool, ToolResult: &mg.ToolResult{
			ToolCallID: call.ID,
			Content:    `{"status":"ok","acknowledgement":"LITMUS_TOOL_RESULT_OK","environment":"production","checks":["text","tool_call","tool_result","usage"]}`,
		}},
	)
	second, err := collectLiveRound(t, gateway, secondRequest)
	if err != nil {
		t.Fatalf("second live request with ToolResult failed: %s", redactLiveError(err, config))
	}
	if strings.TrimSpace(second.text) == "" {
		t.Fatal("second live response did not contain final text after ToolResult")
	}
	if !strings.Contains(second.text, "LITMUS_TOOL_RESULT_OK") {
		t.Fatal("second live response did not acknowledge the returned ToolResult")
	}
	if len(second.calls) != 0 {
		t.Fatalf("second live response unexpectedly returned %d tool calls with ToolChoice=none", len(second.calls))
	}
	if err := assertLiveUsage(second); err != nil {
		t.Fatalf("second live response: %v", err)
	}
}

func redactLiveError(err error, config liveGatewayConfig) string {
	message := err.Error()
	baseURL := strings.TrimSpace(config.BaseURL)
	normalizedBaseURL := strings.TrimRight(baseURL, "/")
	derived := []string{config.APIKey, config.Model, baseURL, normalizedBaseURL}
	if parsed, parseErr := url.Parse(normalizedBaseURL); parseErr == nil && parsed.Host != "" {
		derived = append(derived, parsed.Host, parsed.Scheme+"://"+parsed.Host)
	}
	for _, value := range derived {
		if value != "" {
			message = strings.ReplaceAll(message, value, "[REDACTED]")
		}
	}
	return message
}

func TestLiveErrorRedactsNormalizedBaseURL(t *testing.T) {
	config := liveGatewayConfig{
		BaseURL: "http://127.0.0.1:1/v1//",
		APIKey:  "litmus-local-redaction-key",
		Model:   "litmus-local-redaction-model",
	}
	gateway, err := mg.NewOpenAIChat(mg.Config{
		APIFormat: "openai-chat", BaseURL: config.BaseURL, APIKey: config.APIKey, Model: config.Model,
	}, &http.Client{Timeout: time.Second})
	if err != nil {
		t.Fatal("construct local redaction fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, streamErr := runLiveStream(ctx, gateway, liveRequest(config.Model))
	if streamErr == nil {
		t.Fatal("local connection failure fixture unexpectedly succeeded")
	}
	message := redactLiveError(streamErr, config)
	for index, secret := range []string{config.APIKey, config.Model, config.BaseURL, strings.TrimRight(config.BaseURL, "/")} {
		if strings.Contains(message, secret) {
			t.Fatalf("redacted connection error still contains secret material (index %d)", index)
		}
	}
	if strings.Contains(message, "127.0.0.1:1") {
		t.Fatal("redacted connection error still exposes the normalized endpoint host")
	}
}

func TestLiveOpenAIChat(t *testing.T) {
	config := liveConfig(t, "LITMUS_LIVE_OPENAI_CHAT_", "LITMUS_REQUIRE_LIVE_OPENAI_CHAT")
	gateway, err := mg.NewOpenAIChat(mg.Config{APIFormat: "openai-chat", BaseURL: config.BaseURL, APIKey: config.APIKey, Model: config.Model}, &http.Client{Timeout: 60 * time.Second})
	if err != nil {
		t.Fatalf("construct OpenAI Chat gateway: %s", redactLiveError(err, config))
	}
	runLiveConversation(t, gateway, config)
}

func TestLiveOpenAIResponses(t *testing.T) {
	config := liveConfig(t, "LITMUS_LIVE_OPENAI_RESPONSES_", "LITMUS_REQUIRE_LIVE_OPENAI_RESPONSES")
	gateway, err := mg.NewOpenAIResponses(mg.Config{APIFormat: "openai-responses", BaseURL: config.BaseURL, APIKey: config.APIKey, Model: config.Model}, &http.Client{Timeout: 60 * time.Second})
	if err != nil {
		t.Fatalf("construct OpenAI Responses gateway: %s", redactLiveError(err, config))
	}
	runLiveConversation(t, gateway, config)
}

func TestLiveAnthropic(t *testing.T) {
	config := liveConfig(t, "LITMUS_LIVE_ANTHROPIC_", "LITMUS_REQUIRE_LIVE_ANTHROPIC")
	gateway, err := mg.NewAnthropic(mg.Config{APIFormat: "anthropic-messages", BaseURL: config.BaseURL, APIKey: config.APIKey, Model: config.Model}, &http.Client{Timeout: 60 * time.Second})
	if err != nil {
		t.Fatalf("construct Anthropic gateway: %s", redactLiveError(err, config))
	}
	runLiveConversation(t, gateway, config)
}
