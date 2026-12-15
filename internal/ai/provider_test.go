package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

func TestNewFromConfigMock(t *testing.T) {
	cfg := config.AIConfig{
		Type:          "mock",
		MockResponses: []string{"计划 JSON", "用例 JSON"},
	}
	p, err := NewFromConfig(cfg)
	if err != nil {
		t.Fatalf("mock 类型构造失败: %v", err)
	}
	if _, ok := p.(*Mock); !ok {
		t.Fatalf("应返回 *Mock, 实际 %T", p)
	}
	got, err := p.ChatCompletion(context.Background(), nil)
	if err != nil || got != "计划 JSON" {
		t.Errorf("mock 响应 = (%q, %v), 期望首条注入响应", got, err)
	}
}

func TestNewFromConfigMockWithoutResponses(t *testing.T) {
	p, err := NewFromConfig(config.AIConfig{Type: "mock"})
	if err != nil {
		t.Fatalf("无 mock_responses 不应在构造时报错: %v", err)
	}
	if _, err := p.ChatCompletion(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "未配置响应") {
		t.Errorf("未配置响应的 mock 调用应返回明确错误, 实际: %v", err)
	}
}

func TestNewFromConfigOpenAICompat(t *testing.T) {
	cfg := config.AIConfig{
		Type:        "openai-compatible",
		BaseURL:     "http://localhost:8000/v1/",
		APIKey:      "sk-xxx",
		Model:       "deepseek-chat",
		Temperature: 0.3,
	}
	p, err := NewFromConfig(cfg)
	if err != nil {
		t.Fatalf("openai-compatible 构造失败: %v", err)
	}
	c, ok := p.(*OpenAICompatClient)
	if !ok {
		t.Fatalf("应返回 *OpenAICompatClient, 实际 %T", p)
	}
	if c.baseURL != "http://localhost:8000/v1" {
		t.Errorf("baseURL = %q, 期望去除尾部斜杠", c.baseURL)
	}
	if c.model != "deepseek-chat" || c.temperature != 0.3 {
		t.Errorf("模型/温度未按配置注入: model=%q temperature=%v", c.model, c.temperature)
	}
}

func TestNewFromConfigOpenAICompatMissingParams(t *testing.T) {
	cases := []struct {
		name   string
		cfg    config.AIConfig
		expect string
	}{
		{"缺 base_url", config.AIConfig{Type: "openai-compatible", APIKey: "k", Model: "m"}, "base_url"},
		{"缺 api_key", config.AIConfig{Type: "openai-compatible", BaseURL: "http://x", Model: "m"}, "api_key"},
		{"缺 model", config.AIConfig{Type: "openai-compatible", BaseURL: "http://x", APIKey: "k"}, "model"},
		{"全缺", config.AIConfig{Type: "openai-compatible"}, "base_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewFromConfig(tc.cfg)
			if err == nil {
				t.Fatal("缺参应返回错误")
			}
			if !strings.Contains(err.Error(), tc.expect) {
				t.Errorf("错误信息应指明缺失字段 %q: %v", tc.expect, err)
			}
		})
	}
}

func TestNewFromConfigInvalidType(t *testing.T) {
	// 空类型=AI 未配置：返回 nil Provider 走降级（启动不失败，生成时报 400），与「不支持的类型」报错区分
	p, err := NewFromConfig(config.AIConfig{Type: ""})
	if err != nil || p != nil {
		t.Errorf("空类型应返回 (nil, nil) 走降级, 实际: (%v, %v)", p, err)
	}
	if _, err := NewFromConfig(config.AIConfig{Type: "azure"}); err == nil || !strings.Contains(err.Error(), "azure") {
		t.Errorf("未知类型应返回明确错误并回显类型名, 实际: %v", err)
	}
}
