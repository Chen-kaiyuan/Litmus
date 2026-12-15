// Package ai 提供 AI Provider 抽象层：以最小接口 ChatCompletion 屏蔽具体厂商，
// 内置 Mock（测试用，队列式注入响应/错误）与 OpenAI 兼容 HTTP 客户端两种实现。
// 模型、温度等参数一律走构造函数，不进方法签名。
package ai

import (
	"context"
	"fmt"
	"strings"

	"github.com/Chen-kaiyuan/Litmus/internal/config"
)

// Provider 类型常量（对应 config ai 段的 type 字段）。
const (
	TypeMock         = "mock"
	TypeOpenAICompat = "openai-compatible"
)

// Message 单条对话消息；Role 取 system / user / assistant。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Provider AI 能力抽象：输入对话消息，返回模型回复文本。
type Provider interface {
	// ChatCompletion 发起一轮对话补全；ctx 控制取消与超时。
	ChatCompletion(ctx context.Context, messages []Message) (string, error)
}

// NewFromConfig 按配置构造 Provider：
//   - type=mock：返回注入 mock_responses 的 Mock；
//   - type=openai-compatible：要求 base_url/api_key/model 齐备，否则返回明确错误。
func NewFromConfig(cfg config.AIConfig) (Provider, error) {
	switch cfg.Type {
	case TypeMock:
		return NewMock(cfg.MockResponses), nil
	case TypeOpenAICompat:
		var missing []string
		if cfg.BaseURL == "" {
			missing = append(missing, "base_url")
		}
		if cfg.APIKey == "" {
			missing = append(missing, "api_key")
		}
		if cfg.Model == "" {
			missing = append(missing, "model")
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("openai-compatible 缺少必填配置: %s", strings.Join(missing, ", "))
		}
		return NewOpenAICompat(cfg.BaseURL, cfg.APIKey, cfg.Model, WithTemperature(cfg.Temperature))
	case "":
		// AI 未配置：返回 nil Provider（服务启动不因此失败，生成功能降级为明确报错——单二进制开箱即用承诺）
		return nil, nil
	default:
		return nil, fmt.Errorf("不支持的 AI provider 类型 %q（可选 mock / openai-compatible）", cfg.Type)
	}
}
