package figma

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

const (
	mcpProtocolVersion = "2024-11-05"
	designContextTool  = "get_design_context"
	screenshotTool     = "get_screenshot"

	maxDesignTextBytes  = 200 << 10
	maxScreenshotBytes  = 5 << 20
	maxRPCResponseBytes = 8 << 20
	errorSnippetLimit   = 512
)

var (
	ErrMCPUnavailable  = errors.New("Figma MCP 不可用")
	ErrMCPIncompatible = fmt.Errorf("%w: 工具不兼容", ErrMCPUnavailable)
	ErrInvalidDesign   = errors.New("Figma 设计稿无效")
	ErrDesignTooLarge  = fmt.Errorf("%w: 设计内容或截图过大", ErrInvalidDesign)
)

type DesignRef struct {
	URL     string
	FileKey string
	NodeID  string
}

type Snapshot struct {
	Ref            DesignRef
	Content        string
	Screenshot     []byte
	ScreenshotMIME string
}

type DesignFetcher interface {
	Ping(ctx context.Context) error
	FetchSnapshot(ctx context.Context, ref DesignRef) (*Snapshot, error)
}

// Client 是独立的 Figma 兼容 Streamable HTTP MCP 出站客户端。
// 配置在构造后不变，会话状态仅存在于单次 Ping 或 FetchSnapshot 调用内。
type Client struct {
	endpoint   string
	token      string
	httpClient *http.Client
}

func NewClient(endpoint, token string) *Client {
	return &Client{
		endpoint:   endpoint,
		token:      token,
		httpClient: &http.Client{Timeout: 60 * time.Second},
	}
}

type rpcRequest struct {
	JSONRPC string  `json:"jsonrpc"`
	ID      *uint64 `json:"id,omitempty"`
	Method  string  `json:"method"`
	Params  any     `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type mcpSession struct {
	client    *Client
	id        string
	nextRPCID uint64
}

type mcpTransportError struct {
	summary string
	cause   error
}

func (e *mcpTransportError) Error() string {
	return ErrMCPUnavailable.Error() + ": " + e.summary
}

func (e *mcpTransportError) Unwrap() []error {
	return []error{ErrMCPUnavailable, e.cause}
}

type toolResult struct {
	Content []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Data     string `json:"data"`
		MIMEType string `json:"mimeType"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func (c *Client) Ping(ctx context.Context) error {
	session, err := c.startSession(ctx)
	if err != nil {
		return err
	}
	var result struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := session.call(ctx, "tools/list", map[string]any{}, &result); err != nil {
		return err
	}
	available := make(map[string]bool, len(result.Tools))
	for _, tool := range result.Tools {
		available[tool.Name] = true
	}
	for _, name := range []string{designContextTool, screenshotTool} {
		if !available[name] {
			return fmt.Errorf("%w: MCP 服务缺少必需工具 %s", ErrMCPIncompatible, name)
		}
	}
	return nil
}

func (c *Client) FetchSnapshot(ctx context.Context, ref DesignRef) (*Snapshot, error) {
	if !validFileKey(ref.FileKey) || !validNodeID(ref.NodeID) {
		return nil, fmt.Errorf("%w: file key 或 node ID 非法", ErrInvalidDesign)
	}
	session, err := c.startSession(ctx)
	if err != nil {
		return nil, err
	}
	arguments := map[string]string{"fileKey": ref.FileKey, "nodeId": ref.NodeID}

	var designResult toolResult
	if err := session.call(ctx, "tools/call", toolCallParams(designContextTool, arguments), &designResult); err != nil {
		return nil, err
	}
	if designResult.IsError {
		return nil, session.toolError(designContextTool, designResult)
	}
	var content strings.Builder
	for _, block := range designResult.Content {
		if block.Type == "text" {
			content.WriteString(block.Text)
		}
	}
	text := content.String()
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: 设计上下文为空", ErrInvalidDesign)
	}
	if len(text) > maxDesignTextBytes {
		return nil, fmt.Errorf("%w: 设计上下文超过 %d 字节", ErrDesignTooLarge, maxDesignTextBytes)
	}

	var screenshotResult toolResult
	if err := session.call(ctx, "tools/call", toolCallParams(screenshotTool, arguments), &screenshotResult); err != nil {
		return nil, err
	}
	if screenshotResult.IsError {
		return nil, session.toolError(screenshotTool, screenshotResult)
	}
	var screenshot []byte
	var screenshotMIME string
	for _, block := range screenshotResult.Content {
		if block.Type != "image" {
			continue
		}
		if screenshot != nil {
			return nil, fmt.Errorf("%w: 截图响应包含多张图片", ErrInvalidDesign)
		}
		mime := strings.ToLower(strings.TrimSpace(block.MIMEType))
		switch mime {
		case "image/png", "image/jpeg", "image/webp":
		default:
			return nil, fmt.Errorf("%w: 不支持的截图 MIME %q", ErrInvalidDesign, c.redact(mime))
		}
		decoded, err := base64.StdEncoding.DecodeString(block.Data)
		if err != nil {
			return nil, fmt.Errorf("%w: 截图 base64 解码失败: %v", ErrInvalidDesign, err)
		}
		if len(decoded) == 0 {
			return nil, fmt.Errorf("%w: 截图为空", ErrInvalidDesign)
		}
		if len(decoded) > maxScreenshotBytes {
			return nil, fmt.Errorf("%w: 截图超过 %d 字节", ErrDesignTooLarge, maxScreenshotBytes)
		}
		screenshot = decoded
		screenshotMIME = mime
	}
	if len(screenshot) == 0 {
		return nil, fmt.Errorf("%w: 截图响应缺少图片内容", ErrInvalidDesign)
	}

	return &Snapshot{
		Ref:            ref,
		Content:        text,
		Screenshot:     screenshot,
		ScreenshotMIME: screenshotMIME,
	}, nil
}

func toolCallParams(name string, arguments map[string]string) any {
	return struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}{Name: name, Arguments: arguments}
}

func (c *Client) startSession(ctx context.Context) (*mcpSession, error) {
	session := &mcpSession{client: c, nextRPCID: 1}
	var initializeResult struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := session.call(ctx, "initialize", map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "litmus", "version": "1.0"},
	}, &initializeResult); err != nil {
		return nil, err
	}
	if initializeResult.ProtocolVersion != mcpProtocolVersion {
		return nil, fmt.Errorf("%w: initialize 未协商到协议版本 %s", ErrMCPUnavailable, mcpProtocolVersion)
	}
	if _, err := c.do(ctx, rpcRequest{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
	}, session); err != nil {
		return nil, err
	}
	return session, nil
}

func (s *mcpSession) call(ctx context.Context, method string, params any, out any) error {
	id := s.nextRPCID
	s.nextRPCID++
	result, err := s.client.do(ctx, rpcRequest{
		JSONRPC: "2.0",
		ID:      &id,
		Method:  method,
		Params:  params,
	}, s)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(result, out); err != nil {
		return fmt.Errorf("%w: 解析 %s result 失败: %v（响应摘要: %s）",
			ErrMCPUnavailable, method, err, s.client.responseSummary(result))
	}
	return nil
}

func (s *mcpSession) toolError(name string, result toolResult) error {
	var text strings.Builder
	for _, block := range result.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	return fmt.Errorf("%w: 工具 %s 返回错误: %s", ErrMCPUnavailable, name,
		s.client.responseSummary([]byte(text.String())))
}

func (c *Client) do(ctx context.Context, request rpcRequest, session *mcpSession) (json.RawMessage, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("%w: 构造 %s 请求失败: %v", ErrMCPUnavailable, request.Method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: 构造 %s 请求失败: %s", ErrMCPUnavailable, request.Method, c.redact(err.Error()))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if session != nil && session.id != "" {
		req.Header.Set("Mcp-Session-Id", session.id)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.transportError(fmt.Sprintf("%s 请求失败", request.Method), err)
	}
	defer resp.Body.Close()

	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices || request.ID == nil || mediaType != "text/event-stream" {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxRPCResponseBytes+1))
		if err != nil {
			return nil, c.transportError(fmt.Sprintf("读取 %s 响应失败", request.Method), err)
		}
		if len(body) > maxRPCResponseBytes {
			return nil, fmt.Errorf("%w: %s 响应超过 %d 字节", ErrMCPUnavailable, request.Method, maxRPCResponseBytes)
		}
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			return nil, fmt.Errorf("%w: %s 返回 HTTP %d（响应摘要: %s）",
				ErrMCPUnavailable, request.Method, resp.StatusCode, c.responseSummary(body))
		}
		if request.ID == nil {
			return nil, nil
		}
		result, err := c.parseJSONRPCResponse(body, *request.ID, request.Method)
		if err != nil {
			return nil, err
		}
		if request.Method == "initialize" && session != nil {
			session.id = resp.Header.Get("Mcp-Session-Id")
		}
		return result, nil
	}

	result, err := c.readSSEResponse(ctx, resp.Body, *request.ID, request.Method)
	if err != nil {
		return nil, err
	}
	if request.Method == "initialize" && session != nil {
		session.id = resp.Header.Get("Mcp-Session-Id")
	}
	return result, nil
}

func (c *Client) parseJSONRPCResponse(body []byte, requestID uint64, method string) (json.RawMessage, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, fmt.Errorf("%w: %s 返回空响应", ErrMCPUnavailable, method)
	}
	var parsed rpcResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("%w: 解析 %s 响应失败: %v（响应摘要: %s）",
			ErrMCPUnavailable, method, err, c.responseSummary(body))
	}
	var responseID uint64
	if err := json.Unmarshal(parsed.ID, &responseID); err != nil || responseID != requestID {
		return nil, fmt.Errorf("%w: %s 响应 ID 不匹配", ErrMCPUnavailable, method)
	}
	return c.validateRPCResponse(parsed, method)
}

func (c *Client) validateRPCResponse(parsed rpcResponse, method string) (json.RawMessage, error) {
	if parsed.JSONRPC != "2.0" {
		return nil, fmt.Errorf("%w: %s 响应 JSON-RPC 版本非法", ErrMCPUnavailable, method)
	}
	if parsed.Error != nil {
		return nil, fmt.Errorf("%w: %s 返回 JSON-RPC 错误 %d: %s",
			ErrMCPUnavailable, method, parsed.Error.Code, c.responseSummary([]byte(parsed.Error.Message)))
	}
	if len(parsed.Result) == 0 || bytes.Equal(bytes.TrimSpace(parsed.Result), []byte("null")) {
		return nil, fmt.Errorf("%w: %s 响应缺少 result", ErrMCPUnavailable, method)
	}
	return parsed.Result, nil
}

// readSSEResponse 按事件边界增量读取，匹配响应到达后不等待流关闭。
func (c *Client) readSSEResponse(ctx context.Context, body io.Reader, requestID uint64, method string) (json.RawMessage, error) {
	reader := bufio.NewReader(body)
	var dataLines []string
	var consumed int64
	for {
		line, tooLarge, err := readSSELine(reader, &consumed)
		if tooLarge {
			return nil, fmt.Errorf("%w: %s 响应超过 %d 字节", ErrMCPUnavailable, method, maxRPCResponseBytes)
		}
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, c.transportError(fmt.Sprintf("读取 %s 响应失败", method), ctxErr)
			}
			if errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("%w: %s SSE 流在目标响应到达前结束", ErrMCPUnavailable, method)
			}
			return nil, c.transportError(fmt.Sprintf("读取 %s 响应失败", method), err)
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if len(dataLines) == 0 {
				continue
			}
			data := strings.Join(dataLines, "\n")
			dataLines = dataLines[:0]
			var parsed rpcResponse
			if err := json.Unmarshal([]byte(data), &parsed); err != nil {
				return nil, fmt.Errorf("%w: 解析 %s SSE 响应失败: %v（响应摘要: %s）",
					ErrMCPUnavailable, method, err, c.responseSummary([]byte(data)))
			}
			if len(parsed.ID) == 0 {
				continue
			}
			var responseID uint64
			if err := json.Unmarshal(parsed.ID, &responseID); err != nil {
				return nil, fmt.Errorf("%w: %s SSE 响应 ID 非法", ErrMCPUnavailable, method)
			}
			if responseID != requestID {
				continue
			}
			return c.validateRPCResponse(parsed, method)
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			field, value = line, ""
		}
		value = strings.TrimPrefix(value, " ")
		if field == "data" {
			dataLines = append(dataLines, value)
		}
	}
}

// readSSELine 限制已消费字节，避免无换行的恶意流绕过响应上限。
func readSSELine(reader *bufio.Reader, consumed *int64) (string, bool, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		*consumed += int64(len(fragment))
		if *consumed > maxRPCResponseBytes {
			return "", true, nil
		}
		line = append(line, fragment...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return string(line), false, err
	}
}

func (c *Client) transportError(operation string, cause error) error {
	return &mcpTransportError{
		summary: operation + ": " + c.redact(cause.Error()),
		cause:   cause,
	}
}

func (c *Client) redact(value string) string {
	if c.token != "" {
		return strings.ReplaceAll(value, c.token, "***")
	}
	return value
}

func (c *Client) responseSummary(body []byte) string {
	value := c.redact(string(body))
	if len(value) > errorSnippetLimit {
		return value[:errorSnippetLimit] + "...（截断）"
	}
	return value
}
