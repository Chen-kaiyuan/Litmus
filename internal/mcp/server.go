// Package mcp 提供 MCP HTTP endpoint（M5-4，设计见 docs/design-decisions.md §8 与
// docs/m5-plan.md §3）：POST /api/v1/mcp 上的无状态 JSON-RPC 2.0 服务——每次 POST
// 独立请求/响应，不做会话/SSE（复杂客户端后续按需补）。method 仅三个：
// initialize（握手）/ tools/list（工具清单）/ tools/call（调工具）。
//
// 鉴权仅 PAT：复用全局 Auth 中间件的 ResolvePAT 解析链路（Authorization: Bearer），
// 本包再拒绝 session 来源（MCP 端点不走 cookie）——无凭证/无效凭证/session 一律 401。
//
// 错误语义（与 REST 分层的差异，见 m5-plan §3）：协议层错误（JSON 解析失败 -32700 /
// 未知 method -32601 / 未知工具与参数结构非法 -32602 / 内部错误 -32603）走 JSON-RPC
// error；工具的业务错误（scope 拒绝、400/403/404/409 类）按 MCP 语义进 result：
// isError=true + content text 错误文案——本地 agent 需要可读的业务失败原因来决定
// 下一步动作，而不是协议层报错。
//
// 工具按资源分组手动注册（见 tools.go 的 buildTools）：读 12 个 + 写 3 个；
// tools/call 内部直调 service 层（不绕 HTTP 自调用），scope 前置校验复用
// service.CheckScopeIdentity（与 service 层的 scope → 角色 → 存在性三层校验叠加）。
// 审计：tools/call 记 mcp.tools.call（Path 追加工具名），由全局 Audit 中间件落库。
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// MCP 协议版本（initialize 返回；无状态一期按 JSON-RPC 最小实现，选广泛兼容版本号）。
const protocolVersion = "2024-11-05"

// 服务信息（initialize 返回的 serverInfo）。
const (
	serverName    = "litmus"
	serverVersion = "1.0.0"
)

// JSON-RPC 2.0 错误码（协议层错误；业务错误走 result.isError，见文件头）。
const (
	errCodeParse        = -32700 // JSON 解析失败
	errCodeMethod       = -32601 // 未知 method
	errCodeInvalidParam = -32602 // 未知工具 / tools/call 参数结构非法
	errCodeInternal     = -32603 // 工具执行中的内部错误（非业务哨兵）
)

// Server MCP endpoint 服务：持有各域 service，tools/call 直调它们。
type Server struct {
	projects   *service.ProjectService
	modules    *service.ModuleService
	cases      *service.CaseService
	plans      *service.PlanService
	defects    *service.DefectService
	knowledge  *service.KnowledgeService
	envs       *service.EnvService
	dashboards *service.DashboardService
	db         *gorm.DB
	feishu     *service.Holder[service.FeishuFetcher]
	figma      *service.Holder[figma.DesignFetcher]
	tools      []ToolDefinition
	catalog    []ToolDefinition
}

// AgentToolConfig 为 Harness 共享目录注入现有数据与外部上下文服务；HTTP 原有目录不受影响。
type AgentToolConfig struct {
	DB     *gorm.DB
	Feishu *service.Holder[service.FeishuFetcher]
	Figma  *service.Holder[figma.DesignFetcher]
}

// New 构造 MCP 服务（各 service 与 cmd/server 装配的同一批实例共享）。
func New(projects *service.ProjectService, modules *service.ModuleService, cases *service.CaseService,
	plans *service.PlanService, defects *service.DefectService, knowledge *service.KnowledgeService,
	envs *service.EnvService, dashboards *service.DashboardService, agent ...AgentToolConfig) *Server {
	s := &Server{
		projects: projects, modules: modules, cases: cases, plans: plans,
		defects: defects, knowledge: knowledge, envs: envs, dashboards: dashboards,
	}
	s.tools = s.buildTools()
	s.catalog = s.tools
	if len(agent) > 0 && agent[0].DB != nil {
		s.db, s.feishu, s.figma = agent[0].DB, agent[0].Feishu, agent[0].Figma
		s.catalog = s.buildAgentCatalog()
	}
	return s
}

// Definitions 返回共享工具目录副本；MCP HTTP 与 Harness 使用同一批定义。
func (s *Server) Definitions() []ToolDefinition {
	return append([]ToolDefinition(nil), s.catalog...)
}

func (s *Server) simulateCreateCase(projectID int64, input service.CaseInput) (any, error) {
	if s.db == nil {
		return nil, fmt.Errorf("%w: dry-run 未配置数据库", service.ErrInvalidArgument)
	}
	var project store.Project
	if err := s.db.Select("id").First(&project, projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, service.ErrNotFound
		}
		return nil, fmt.Errorf("查询项目: %w", err)
	}
	var module store.Module
	if err := s.db.Select("id").Where("id = ? AND project_id = ?", input.ModuleID, projectID).First(&module).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, service.ErrNotFound
		}
		return nil, fmt.Errorf("查询模块: %w", err)
	}
	steps := make([]store.CaseStep, len(input.Steps))
	for index, step := range input.Steps {
		steps[index] = store.CaseStep{No: index + 1, Step: step.Step, Expected: step.Expected}
	}
	return map[string]any{
		"case": map[string]any{
			"project_id": store.ID(projectID), "module_id": store.ID(input.ModuleID),
			"title": input.Title, "precondition": input.Precondition, "priority": input.Priority,
			"tags": input.Tags, "requirement": input.Requirement, "steps": steps,
		},
		"dry_run": true,
	}, nil
}

// GinHandler 返回 /api/v1/mcp 的 gin 处理器。鉴权中间件（middleware.Auth，PAT 优先）
// 由调用方挂载在前；本 handler 再做 PAT-only 校验（session 来源拒绝——401）。
func (s *Server) GinHandler() gin.HandlerFunc { return s.handle }

// rpcRequest JSON-RPC 请求（ID 原样透传：string/number/null 均合法）。
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// rpcError JSON-RPC 错误对象。
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpcResponse JSON-RPC 响应（result 与 error 互斥）。
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// callParams tools/call 的 params。
type callParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// toolContent MCP content 元素（一期纯文本）。
type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// callResult tools/call 的 result：业务错误也走这里（isError=true，见文件头错误语义）。
type callResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError"`
}

// initializeResult initialize 的 result（capabilities 一期仅声明 tools）。
type initializeResult struct {
	ProtocolVersion string `json:"protocolVersion"`
	Capabilities    struct {
		Tools struct {
			ListChanged bool `json:"listChanged"`
		} `json:"tools"`
	} `json:"capabilities"`
	ServerInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"serverInfo"`
}

// toolDesc tools/list 返回的工具描述（inputSchema 为 JSON Schema object）。
type toolDesc struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// handle POST /api/v1/mcp 入口：PAT-only 校验 → 解析 JSON-RPC → 按 method 分发。
func (s *Server) handle(c *gin.Context) {
	id := middleware.GetIdentity(c)
	if id == nil || id.Source != service.SourceAPI {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"message": "MCP 端点仅支持 PAT 鉴权（Authorization: Bearer <token>）",
		})
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		s.writeRPC(c, nil, nil, &rpcError{Code: errCodeParse, Message: "读取请求体失败"})
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		s.writeRPC(c, nil, nil, &rpcError{Code: errCodeParse, Message: "JSON 解析失败"})
		return
	}
	switch req.Method {
	case "initialize":
		s.handleInitialize(c, req)
	case "tools/list":
		s.handleToolsList(c, req)
	case "tools/call":
		s.handleToolsCall(c, req, id)
	case "":
		s.writeRPC(c, req.ID, nil, &rpcError{Code: errCodeMethod, Message: "缺少 method"})
	default:
		s.writeRPC(c, req.ID, nil, &rpcError{Code: errCodeMethod,
			Message: fmt.Sprintf("未知 method %q（可用：initialize / tools/list / tools/call）", req.Method)})
	}
}

// handleInitialize initialize 握手：返回协议版本/capabilities/serverInfo（params 忽略——无状态实现）。
func (s *Server) handleInitialize(c *gin.Context, req rpcRequest) {
	result := initializeResult{ProtocolVersion: protocolVersion}
	result.Capabilities.Tools.ListChanged = false
	result.ServerInfo.Name = serverName
	result.ServerInfo.Version = serverVersion
	s.writeRPC(c, req.ID, result, nil)
}

// handleToolsList tools/list：返回注册表全部工具（name/description/inputSchema）。
func (s *Server) handleToolsList(c *gin.Context, req rpcRequest) {
	tools := make([]toolDesc, 0, len(s.tools))
	for _, t := range s.tools {
		tools = append(tools, toolDesc{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	s.writeRPC(c, req.ID, map[string]any{"tools": tools}, nil)
}

// handleToolsCall tools/call：解析工具名与参数 → scope 前置校验 → 直调 service。
// 业务错误（scope 拒绝 / service 4xx 哨兵）进 result.isError；未知工具 / 参数结构
// 非法 / 内部错误走 JSON-RPC error（见文件头错误语义）。
func (s *Server) handleToolsCall(c *gin.Context, req rpcRequest, id *service.Identity) {
	// 审计：tools/call 一律记 mcp.tools.call，Path 追加工具名（在 handler 内重写，
	// 路由匹配已完成不影响分发；Audit 中间件在响应后读取）
	middleware.SetAuditAction(c, "mcp.tools.call")
	var params callParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			s.writeRPC(c, req.ID, nil, &rpcError{Code: errCodeInvalidParam, Message: "tools/call 参数结构非法"})
			return
		}
	}
	if params.Name == "" {
		s.writeRPC(c, req.ID, nil, &rpcError{Code: errCodeInvalidParam, Message: "缺少工具名 name"})
		return
	}
	c.Request.URL.Path = "/api/v1/mcp/" + params.Name

	var target *ToolDefinition
	for i := range s.tools {
		if s.tools[i].Name == params.Name {
			target = &s.tools[i]
			break
		}
	}
	if target == nil {
		s.writeRPC(c, req.ID, nil, &rpcError{Code: errCodeInvalidParam,
			Message: fmt.Sprintf("未知工具 %q", params.Name)})
		return
	}
	// scope 前置校验（PAT 空集合默认全开，语义同 REST；session 身份不达此处——已 401）
	if !service.CheckScopeIdentity(id, target.Resource, target.Action) {
		s.writeRPC(c, req.ID, s.errorResult(
			fmt.Sprintf("令牌权限不足：工具 %s 需要 %s:%s 权限", params.Name, target.Resource, target.Action)), nil)
		return
	}
	ctx := c.Request.Context()
	result, err := target.Run(ctx, id, ToolArgs(params.Arguments))
	if err != nil {
		// 业务哨兵（4xx 类）→ result.isError；其余为内部错误 → JSON-RPC -32603
		if isBusinessError(err) {
			s.writeRPC(c, req.ID, s.errorResult(err.Error()), nil)
			return
		}
		c.Error(err) // 记入 gin 错误链（Recovery/logger 可见），响应用协议层错误
		s.writeRPC(c, req.ID, nil, &rpcError{Code: errCodeInternal, Message: "工具执行内部错误"})
		return
	}
	data, err := json.Marshal(result)
	if err != nil {
		c.Error(fmt.Errorf("序列化工具 %s 结果: %w", params.Name, err))
		s.writeRPC(c, req.ID, nil, &rpcError{Code: errCodeInternal, Message: "结果序列化失败"})
		return
	}
	s.writeRPC(c, req.ID, callResult{Content: []toolContent{{Type: "text", Text: string(data)}}}, nil)
}

// errorResult 组装业务错误 result（isError=true + 错误文案）。
func (s *Server) errorResult(msg string) callResult {
	return callResult{Content: []toolContent{{Type: "text", Text: msg}}, IsError: true}
}

// isBusinessError 判定 service 层业务错误哨兵（HTTP 4xx 类，进 result.isError）；
// 其余（数据库/IO 等）视为内部错误走 JSON-RPC error。
func isBusinessError(err error) bool {
	for _, sentinel := range []error{
		service.ErrInvalidArgument, service.ErrForbidden, service.ErrNotFound, service.ErrConflict,
	} {
		if errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}

// writeRPC 写 JSON-RPC 响应（HTTP 恒 200——协议错误在 body 的 error 中表达）。
func (s *Server) writeRPC(c *gin.Context, id json.RawMessage, result any, rpcErr *rpcError) {
	c.JSON(http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: id, Result: result, Error: rpcErr})
}

// ToolArgs 工具参数（JSON object 反序列化后的 map）访问辅助。
// ID 类参数与 REST 语义一致以十进制字符串出现，同时容忍数字。
type ToolArgs map[string]any

// string 取字符串参数（缺省/类型不符返回空串——必填性由 service 校验兜底）。
func (a ToolArgs) string(name string) string {
	if v, ok := a[name].(string); ok {
		return v
	}
	return ""
}

// stringOpt 可选字符串参数（未提供返回 nil；提供但非字符串视为非法）。
func (a ToolArgs) stringOpt(name string) (*string, error) {
	v, ok := a[name]
	if !ok || v == nil {
		return nil, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("%w: 参数 %s 必须是字符串", service.ErrInvalidArgument, name)
	}
	return &s, nil
}

// idValue 取 ID 参数（必填：字符串或数字；统一转 int64）。
func (a ToolArgs) idValue(name string) (int64, error) {
	v, ok := a[name]
	if !ok || v == nil {
		return 0, fmt.Errorf("%w: 缺少参数 %s", service.ErrInvalidArgument, name)
	}
	return parseIDValue(name, v)
}

// idOpt 可选 ID 参数（未提供返回 nil）。
func (a ToolArgs) idOpt(name string) (*int64, error) {
	v, ok := a[name]
	if !ok || v == nil {
		return nil, nil
	}
	n, err := parseIDValue(name, v)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// parseIDValue 单值解析（字符串十进制 / JSON number 整数）。
func parseIDValue(name string, v any) (int64, error) {
	switch t := v.(type) {
	case string:
		n, err := parseI64(strings.TrimSpace(t))
		if err != nil {
			return 0, fmt.Errorf("%w: 参数 %s 必须是十进制整数字符串", service.ErrInvalidArgument, name)
		}
		return n, nil
	case float64:
		if t != float64(int64(t)) {
			return 0, fmt.Errorf("%w: 参数 %s 必须是整数", service.ErrInvalidArgument, name)
		}
		return int64(t), nil
	default:
		return 0, fmt.Errorf("%w: 参数 %s 类型非法", service.ErrInvalidArgument, name)
	}
}

// intOpt 可选整数参数（limit/offset 等；未提供返回 0）。
func (a ToolArgs) intOpt(name string) (int, error) {
	v, ok := a[name]
	if !ok || v == nil {
		return 0, nil
	}
	f, ok := v.(float64)
	if !ok || f != float64(int64(f)) {
		return 0, fmt.Errorf("%w: 参数 %s 必须是整数", service.ErrInvalidArgument, name)
	}
	return int(f), nil
}

// stringSlice 字符串数组参数（tags/impact_ends 等；未提供返回 nil）。
func (a ToolArgs) stringSlice(name string) ([]string, error) {
	v, ok := a[name]
	if !ok || v == nil {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: 参数 %s 必须是字符串数组", service.ErrInvalidArgument, name)
	}
	out := make([]string, 0, len(arr))
	for i, it := range arr {
		s, ok := it.(string)
		if !ok {
			return nil, fmt.Errorf("%w: 参数 %s 的第 %d 项必须是字符串", service.ErrInvalidArgument, name, i+1)
		}
		out = append(out, s)
	}
	return out, nil
}

// caseSteps 步骤数组参数（create_case 的 steps；每项 {step, expected}，序号由服务端重编）。
func (a ToolArgs) caseSteps(name string) ([]store.CaseStep, error) {
	v, ok := a[name]
	if !ok || v == nil {
		return nil, fmt.Errorf("%w: 缺少参数 %s", service.ErrInvalidArgument, name)
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: 参数 %s 必须是步骤数组", service.ErrInvalidArgument, name)
	}
	if len(arr) == 0 {
		return nil, fmt.Errorf("%w: 参数 %s 至少需要 1 条步骤", service.ErrInvalidArgument, name)
	}
	out := make([]store.CaseStep, 0, len(arr))
	for i, it := range arr {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: 参数 %s 的第 %d 项必须是对象", service.ErrInvalidArgument, name, i+1)
		}
		step, _ := m["step"].(string)
		expected, _ := m["expected"].(string)
		out = append(out, store.CaseStep{Step: step, Expected: expected})
	}
	return out, nil
}

// parseI64 十进制整数字符串解析。
func parseI64(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}
