package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// 错误信息中响应体摘要的最大长度与响应体读取上限。
const (
	snippetLimit     = 512
	maxResponseBytes = 1 << 20
)

// postJSON 发送 JSON 请求并解析受限大小的 JSON 响应，错误摘要中的密钥一律脱敏。
func postJSON(ctx context.Context, client *http.Client, url string, requestBody, responseBody any, headers map[string]string, secrets ...string) error {
	reqBody, err := json.Marshal(requestBody)
	if err != nil {
		return fmt.Errorf("构造 AI 请求失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("构造 AI 请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("请求 AI 接口失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("读取 AI 响应失败: %w", err)
	}
	summary := snippet(redactSecrets(string(body), secrets...))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("AI 服务返回非成功状态 %d: %s", resp.StatusCode, summary)
	}
	if err := json.Unmarshal(body, responseBody); err != nil {
		return fmt.Errorf("解析 AI 响应失败: %w（响应摘要: %s）", err, summary)
	}
	return nil
}

func redactSecrets(s string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "***")
		}
	}
	return s
}

// snippet 截断文本作为错误信息中的响应体摘要。
func snippet(s string) string {
	if len(s) > snippetLimit {
		return s[:snippetLimit] + "...（截断）"
	}
	return s
}
