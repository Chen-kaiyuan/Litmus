package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Chen-kaiyuan/Litmus/internal/mcp"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

type CallContext struct {
	Principal service.PrincipalRef
	SessionID int64
	RunID     int64
	DryRun    bool
}

type ToolResult = modelgateway.ToolResult

type IdentityResolver interface {
	Resolve(context.Context, service.PrincipalRef) (*service.Identity, error)
}

type CaseContextTools interface {
	ReadPRD(context.Context, *service.Identity, int64) (any, error)
	ReadFigmaContext(context.Context, *service.Identity, int64) (any, error)
	SearchKnowledge(context.Context, *service.Identity, int64, int64, string, string) (json.RawMessage, error)
}

type ToolRegistryOptions struct {
	Identities IdentityResolver
	Context    CaseContextTools
}

type ToolRegistry struct {
	definitions map[string]mcp.ToolDefinition
	policies    map[string]service.ToolPolicy
	identities  IdentityResolver
	context     CaseContextTools
}

var agentToolPolicies = map[string]service.ToolPolicy{
	"read_prd":         service.PolicyAllow,
	"figma_context":    service.PolicyAllow,
	"search_knowledge": service.PolicyAllow,
	"list_modules":     service.PolicyAllow,
	"list_cases":       service.PolicyAllow,
	"get_case":         service.PolicyAllow,
	"propose_plan":     service.PolicyAsk,
	"create_case":      service.PolicyAsk,
}

var errToolApprovalRequired = errors.New("工具调用需要人工审批")

func NewToolRegistry(catalog []mcp.ToolDefinition) (*ToolRegistry, error) {
	registry := &ToolRegistry{
		definitions: make(map[string]mcp.ToolDefinition, len(agentToolPolicies)),
		policies:    make(map[string]service.ToolPolicy, len(agentToolPolicies)),
	}
	for name, policy := range agentToolPolicies {
		registry.policies[name] = policy
	}
	for _, definition := range catalog {
		if _, allowed := agentToolPolicies[definition.Name]; !allowed {
			if !mcp.IsKnownTool(definition.Name) {
				return nil, fmt.Errorf("%w: 未知 MCP 工具 %q", service.ErrInvalidArgument, definition.Name)
			}
			continue
		}
		if definition.Run == nil {
			return nil, fmt.Errorf("%w: 工具 %s 缺少执行器", service.ErrInvalidArgument, definition.Name)
		}
		if _, err := compileToolSchema(definition.Name, definition.InputSchema); err != nil {
			return nil, err
		}
		if _, duplicate := registry.definitions[definition.Name]; duplicate {
			return nil, fmt.Errorf("%w: 工具 %s 重复注册", service.ErrInvalidArgument, definition.Name)
		}
		registry.definitions[definition.Name] = definition
	}
	for name := range agentToolPolicies {
		if _, ok := registry.definitions[name]; !ok {
			return nil, fmt.Errorf("%w: 缺少 Agent 工具 %s", service.ErrInvalidArgument, name)
		}
	}
	return registry, nil
}

func NewToolRegistryWithOptions(catalog []mcp.ToolDefinition, options ToolRegistryOptions) (*ToolRegistry, error) {
	registry, err := NewToolRegistry(catalog)
	if err != nil {
		return nil, err
	}
	registry.identities = options.Identities
	registry.context = options.Context
	return registry, nil
}

func (r *ToolRegistry) Specs() []modelgateway.ToolSpec {
	names := make([]string, 0, len(r.definitions))
	for name := range r.definitions {
		names = append(names, name)
	}
	sort.Strings(names)
	specs := make([]modelgateway.ToolSpec, 0, len(names))
	for _, name := range names {
		definition := r.definitions[name]
		schema, err := json.Marshal(definition.InputSchema)
		if err != nil {
			continue
		}
		specs = append(specs, modelgateway.ToolSpec{
			Name: definition.Name, Description: definition.Description, InputSchema: schema,
		})
	}
	return specs
}

func (r *ToolRegistry) Policy(name string) service.ToolPolicy {
	if policy, ok := r.policies[name]; ok {
		return policy
	}
	return service.PolicyDeny
}

func validateToolPrincipal(ref service.PrincipalRef) error {
	if ref.UserID <= 0 {
		return fmt.Errorf("%w: 用户引用无效", service.ErrUnauthenticated)
	}
	switch ref.Source {
	case service.SourceWeb:
		if ref.SessionID == "" {
			return fmt.Errorf("%w: Web Session 引用为空", service.ErrUnauthenticated)
		}
	case service.SourceAPI:
		if ref.PATID <= 0 {
			return fmt.Errorf("%w: PAT 引用无效", service.ErrUnauthenticated)
		}
	default:
		return fmt.Errorf("%w: 身份来源无效", service.ErrUnauthenticated)
	}
	return nil
}

func toolFailure(callID string, err error) (ToolResult, error) {
	return ToolResult{ToolCallID: callID, Content: err.Error(), IsError: true}, err
}

func (r *ToolRegistry) Execute(ctx context.Context, call CallContext, input modelgateway.ToolCall) (ToolResult, error) {
	if err := validateToolPrincipal(call.Principal); err != nil {
		return toolFailure(input.ID, err)
	}
	if r.identities == nil {
		return toolFailure(input.ID, fmt.Errorf("%w: 未配置身份解析器", service.ErrUnauthenticated))
	}
	actor, err := r.identities.Resolve(ctx, call.Principal)
	if err != nil {
		return toolFailure(input.ID, err)
	}
	if actor == nil || actor.UserID <= 0 {
		return toolFailure(input.ID, fmt.Errorf("%w: 当前身份不可用", service.ErrUnauthenticated))
	}

	definition, ok := r.definitions[input.Name]
	if !ok {
		return toolFailure(input.ID, fmt.Errorf("%w: 未知 Agent 工具 %q", service.ErrInvalidArgument, input.Name))
	}
	canonical, _, err := CanonicalArguments(input.Arguments)
	if err != nil {
		return toolFailure(input.ID, err)
	}
	if err := validateToolArguments(definition, canonical); err != nil {
		return toolFailure(input.ID, err)
	}
	if !service.CheckScopeIdentity(actor, definition.Resource, definition.Action) {
		return toolFailure(input.ID, fmt.Errorf("%w: 工具 %s 需要 %s:%s", service.ErrForbidden,
			input.Name, definition.Resource, definition.Action))
	}
	if !actor.IsAdmin && !service.CheckScope(actor.JobRolePermissions, definition.Resource, definition.Action) {
		return toolFailure(input.ID, fmt.Errorf("%w: 工具 %s 需要 %s:%s", service.ErrIdentityForbidden,
			input.Name, definition.Resource, definition.Action))
	}
	policy := r.Policy(input.Name)
	if policy == service.PolicyDeny {
		return toolFailure(input.ID, fmt.Errorf("%w: Agent 策略已拒绝工具 %s", service.ErrForbidden, input.Name))
	}
	if policy == service.PolicyAsk && (definition.Action == service.ScopeRead || !call.DryRun) {
		return toolFailure(input.ID, fmt.Errorf("%w: %s", errToolApprovalRequired, input.Name))
	}
	if definition.Action != service.ScopeRead && !call.DryRun {
		return toolFailure(input.ID, fmt.Errorf("%w: %s", errToolApprovalRequired, input.Name))
	}

	var args mcp.ToolArgs
	if err := json.Unmarshal(canonical, &args); err != nil {
		return toolFailure(input.ID, fmt.Errorf("%w: 解码工具参数", service.ErrInvalidArgument))
	}
	var result any
	if r.context != nil {
		switch input.Name {
		case "read_prd":
			result, err = r.context.ReadPRD(ctx, actor, call.SessionID)
		case "figma_context":
			result, err = r.context.ReadFigmaContext(ctx, actor, call.SessionID)
		case "search_knowledge":
			var projectID int64
			if raw, ok := args["project_id"]; ok {
				projectID, err = toolProjectID(raw)
			}
			if err == nil {
				query, _ := args["q"].(string)
				if query == "" {
					query, _ = args["query"].(string)
				}
				typ, _ := args["type"].(string)
				var rawJSON json.RawMessage
				rawJSON, err = r.context.SearchKnowledge(ctx, actor, call.SessionID, projectID, query, typ)
				if err == nil {
					result = rawJSON
				}
			}
		}
	}
	if r.context == nil || (input.Name != "read_prd" && input.Name != "figma_context" && input.Name != "search_knowledge") {
		result, err = definition.Run(mcp.WithExecutionContext(ctx, mcp.ExecutionContext{
			SessionID: call.SessionID, RunID: call.RunID, DryRun: call.DryRun,
		}), actor, args)
	}
	if err != nil {
		return toolFailure(input.ID, err)
	}
	content, err := json.Marshal(result)
	if err != nil {
		return toolFailure(input.ID, fmt.Errorf("序列化工具结果: %w", err))
	}
	return ToolResult{
		ToolCallID: input.ID, Content: string(content), Simulated: call.DryRun && definition.Action != service.ScopeRead,
	}, nil
}

func toolProjectID(value any) (int64, error) {
	var text string
	switch typed := value.(type) {
	case string:
		text = typed
	case json.Number:
		text = typed.String()
	case float64:
		text = strconv.FormatInt(int64(typed), 10)
	default:
		return 0, fmt.Errorf("%w: project_id 非法", service.ErrInvalidArgument)
	}
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: project_id 非法", service.ErrInvalidArgument)
	}
	return id, nil
}

func CanonicalArguments(raw json.RawMessage) (json.RawMessage, string, error) {
	return service.CanonicalArguments(raw)
}

func compileToolSchema(name string, input map[string]any) (*jsonschema.Schema, error) {
	if input == nil {
		return nil, fmt.Errorf("%w: 工具 %s 缺少 InputSchema", service.ErrInvalidArgument, name)
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("%w: 工具 %s Schema 无法序列化", service.ErrInvalidArgument, name)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: 工具 %s Schema 非法: %v", service.ErrInvalidArgument, name, err)
	}
	location := "urn:litmus:tool:" + name
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(location, document); err != nil {
		return nil, fmt.Errorf("%w: 工具 %s Schema 注册失败: %v", service.ErrInvalidArgument, name, err)
	}
	compiled, err := compiler.Compile(location)
	if err != nil {
		return nil, fmt.Errorf("%w: 工具 %s Schema 编译失败: %v", service.ErrInvalidArgument, name, err)
	}
	return compiled, nil
}

func validateToolArguments(definition mcp.ToolDefinition, canonical json.RawMessage) error {
	compiled, err := compileToolSchema(definition.Name, definition.InputSchema)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(canonical))
	decoder.UseNumber()
	var arguments any
	if err := decoder.Decode(&arguments); err != nil {
		return fmt.Errorf("%w: 工具参数不是有效 JSON", service.ErrInvalidArgument)
	}
	if err := compiled.Validate(arguments); err != nil {
		return fmt.Errorf("%w: 工具 %s 参数校验失败: %v", service.ErrInvalidArgument, definition.Name, err)
	}
	return nil
}
