// 工具注册表（M5-4）：按资源分组手动注册（projects → modules → cases → plans →
// defects → knowledge → envs → dashboard），读 12 个 + 写 3 个。每个工具含：
//   - name：snake_case（与 REST 资源命名同语义，本地 agent 可按资源名推断）
//   - description：中文一句（LLM 选择工具的依据）
//   - Resource/Action：scope 前置校验用（CheckScopeIdentity，沿用 PAT scope 语义；
//     模块树属用例库域（ResCases）、看板沿用 projects:read，与 REST 侧一致）
//   - InputSchema：手写 JSON Schema（object + properties 类型 + required）
//   - Run：直调 service 层（参数映射见各函数；结果经 mcp 层结构体序列化——
//     ID 一律字符串化（store.ID，防 JS Number 精度丢失），字段命名 snake_case
//     与 REST 响应同构，agent 在两套接口间语义一致）
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// ToolDefinition 单个工具的可复用注册项，供 MCP HTTP 与 Harness 共用。
type ToolDefinition struct {
	Name        string
	Description string
	// Resource/Action scope 前置校验（service.CheckScopeIdentity）。
	Resource string
	Action   string
	// InputSchema JSON Schema（object）。
	InputSchema map[string]any
	// Run 工具执行体：直调 service；返回值 JSON 序列化为 content text。
	Run func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error)
}

// ExecutionContext 传递 Harness 单次调用信息；MCP HTTP 使用零值。
type ExecutionContext struct {
	SessionID int64
	RunID     int64
	DryRun    bool
}

type executionContextKey struct{}

// WithExecutionContext 标记 Harness 调用，供写工具执行无副作用模拟。
func WithExecutionContext(ctx context.Context, execution ExecutionContext) context.Context {
	return context.WithValue(ctx, executionContextKey{}, execution)
}

func executionFromContext(ctx context.Context) ExecutionContext {
	execution, _ := ctx.Value(executionContextKey{}).(ExecutionContext)
	return execution
}

var knownToolNames = func() map[string]struct{} {
	server := &Server{}
	definitions := append(server.buildTools(), server.buildAgentTools()...)
	names := make(map[string]struct{}, len(definitions))
	for _, definition := range definitions {
		names[definition.Name] = struct{}{}
	}
	return names
}()

// IsKnownTool 判定名称是否属于现有 MCP 或 Agent 适配目录。
func IsKnownTool(name string) bool {
	_, ok := knownToolNames[name]
	return ok
}

// buildTools 构建工具注册表（New 时调用一次）。
func (s *Server) buildTools() []ToolDefinition {
	return []ToolDefinition{
		// --- 项目 ---
		{
			Name:        "list_projects",
			Description: "列出全部项目",
			Resource:    service.ResProjects, Action: service.ScopeRead,
			InputSchema: objSchema(nil),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				views, err := s.projects.ListProjects(id)
				if err != nil {
					return nil, err
				}
				return map[string]any{"items": projectInfos(views)}, nil
			},
		},
		{
			Name:        "get_project",
			Description: "查询单个项目详情（名称/短码/描述/影响端枚举）",
			Resource:    service.ResProjects, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{"project_id": idProp("项目 ID")}, "project_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				view, err := s.projects.GetProject(id, projectID)
				if err != nil {
					return nil, err
				}
				return projectInfoOf(view), nil
			},
		},
		// --- 模块（用例库域）---
		{
			Name:        "list_modules",
			Description: "列出项目内模块树平铺列表（含 parent_id 与物化路径 path）",
			Resource:    service.ResCases, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{"project_id": idProp("项目 ID")}, "project_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				modules, err := s.modules.ListModules(id, projectID)
				if err != nil {
					return nil, err
				}
				return map[string]any{"items": moduleInfos(modules)}, nil
			},
		},
		// --- 用例 ---
		{
			Name:        "list_cases",
			Description: "列出项目内测试用例（支持关键字/优先级/模块过滤与 limit/offset 分页）",
			Resource:    service.ResCases, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{
				"project_id": idProp("项目 ID"),
				"keyword":    strProp("标题关键字（模糊匹配）"),
				"priority":   strProp("优先级过滤（P0/P1/P2/P3）"),
				"module_id":  idProp("模块 ID 过滤"),
				"limit":      intProp("分页大小（默认 20，最大 100）"),
				"offset":     intProp("分页偏移（默认 0）"),
			}, "project_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				q := service.ListCasesQuery{ProjectID: projectID}
				q.Keyword = args.string("keyword")
				q.Priority = args.string("priority")
				if q.ModuleID, err = args.idOpt("module_id"); err != nil {
					return nil, err
				}
				if q.Limit, err = args.intOpt("limit"); err != nil {
					return nil, err
				}
				if q.Offset, err = args.intOpt("offset"); err != nil {
					return nil, err
				}
				page, err := s.cases.ListCases(id, q)
				if err != nil {
					return nil, err
				}
				return map[string]any{"items": caseInfos(page.Items), "total": page.Total}, nil
			},
		},
		{
			Name:        "get_case",
			Description: "查询用例详情（含全量字段与版本链摘要）",
			Resource:    service.ResCases, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{"case_id": idProp("用例 ID")}, "case_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				caseID, err := args.idValue("case_id")
				if err != nil {
					return nil, err
				}
				tc, err := s.cases.GetCase(id, caseID)
				if err != nil {
					return nil, err
				}
				versions, err := s.cases.ListVersions(id, caseID)
				if err != nil {
					return nil, err
				}
				out := caseDetailOf(tc)
				out.Versions = versionBriefs(versions)
				return out, nil
			},
		},
		{
			Name:        "create_case",
			Description: "在项目内创建测试用例（编号自动生成，创建即进入版本链 v1）",
			Resource:    service.ResCases, Action: service.ScopeWrite,
			InputSchema: objSchema(map[string]any{
				"project_id":   idProp("项目 ID"),
				"module_id":    idProp("所属模块 ID"),
				"title":        map[string]any{"type": "string", "description": "用例标题", "minLength": 1, "maxLength": 256},
				"priority":     map[string]any{"type": "string", "description": "优先级（P0/P1/P2/P3）", "enum": []string{"P0", "P1", "P2", "P3"}},
				"steps":        stepsProp(),
				"precondition": strProp("前置条件（可选）"),
				"tags":         strArrProp("标签（可选）"),
				"requirement":  strProp("关联需求（可选）"),
			}, "project_id", "module_id", "title", "priority", "steps"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				in := service.CaseInput{
					Title:    args.string("title"),
					Priority: args.string("priority"),
				}
				if in.ModuleID, err = args.idValue("module_id"); err != nil {
					return nil, err
				}
				if in.Precondition, err = deref(args.stringOpt("precondition")); err != nil {
					return nil, err
				}
				if in.Tags, err = args.stringSlice("tags"); err != nil {
					return nil, err
				}
				if in.Requirement, err = deref(args.stringOpt("requirement")); err != nil {
					return nil, err
				}
				if in.Steps, err = args.caseSteps("steps"); err != nil {
					return nil, err
				}
				if executionFromContext(ctx).DryRun {
					return s.simulateCreateCase(projectID, in)
				}
				tc, err := s.cases.CreateCase(id, projectID, in)
				if err != nil {
					return nil, err
				}
				return caseInfoOf(tc), nil
			},
		},
		// --- 计划 ---
		{
			Name:        "list_plans",
			Description: "列出项目内测试计划（含各计划执行进度统计）",
			Resource:    service.ResPlans, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{"project_id": idProp("项目 ID")}, "project_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				summaries, err := s.plans.ListPlans(id, projectID)
				if err != nil {
					return nil, err
				}
				return map[string]any{"items": planSummaries(summaries)}, nil
			},
		},
		{
			Name:        "get_plan",
			Description: "查询计划详情（含计划项快照、执行结果汇总与逐步骤结果）",
			Resource:    service.ResPlans, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{"plan_id": idProp("计划 ID")}, "plan_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				planID, err := args.idValue("plan_id")
				if err != nil {
					return nil, err
				}
				detail, err := s.plans.GetPlan(id, planID)
				if err != nil {
					return nil, err
				}
				return planDetailOf(detail), nil
			},
		},
		// --- 缺陷 ---
		{
			Name:        "list_defects",
			Description: "列出项目内缺陷（支持状态/严重级/关键字/指派人过滤与分页）",
			Resource:    service.ResDefects, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{
				"project_id":  idProp("项目 ID"),
				"status":      strProp("状态过滤（open/confirmed/resolved/verified/rejected/closed）"),
				"severity":    strProp("严重级过滤（S0~S3）"),
				"keyword":     strProp("标题关键字（模糊匹配）"),
				"assignee_id": idProp("指派人 ID 过滤"),
				"limit":       intProp("分页大小（默认 20，最大 100）"),
				"offset":      intProp("分页偏移（默认 0）"),
			}, "project_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				q := service.DefectListQuery{}
				q.Status = args.string("status")
				q.Severity = args.string("severity")
				q.Keyword = args.string("keyword")
				if q.AssigneeID, err = args.idOpt("assignee_id"); err != nil {
					return nil, err
				}
				if q.Limit, err = args.intOpt("limit"); err != nil {
					return nil, err
				}
				if q.Offset, err = args.intOpt("offset"); err != nil {
					return nil, err
				}
				defects, total, err := s.defects.ListDefects(id, projectID, q)
				if err != nil {
					return nil, err
				}
				return map[string]any{"items": defectInfos(defects), "total": total}, nil
			},
		},
		{
			Name:        "get_defect",
			Description: "查询缺陷详情（含关联用例链接、评论时间线与最新 AI 分析）",
			Resource:    service.ResDefects, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{"defect_id": idProp("缺陷 ID")}, "defect_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				defectID, err := args.idValue("defect_id")
				if err != nil {
					return nil, err
				}
				detail, err := s.defects.GetDefect(id, defectID)
				if err != nil {
					return nil, err
				}
				return defectDetailOf(detail), nil
			},
		},
		{
			Name:        "create_defect",
			Description: "在项目内创建缺陷（初始状态 open；可携带影响端与发现自用例关联）",
			Resource:    service.ResDefects, Action: service.ScopeWrite,
			InputSchema: objSchema(map[string]any{
				"project_id":         idProp("项目 ID"),
				"title":              strProp("缺陷标题"),
				"severity":           strProp("严重级（S0~S3）"),
				"priority":           strProp("优先级（P0~P3）"),
				"description":        strProp("描述/复现步骤 MD（可选）"),
				"impact_ends":        strArrProp("影响端（项目枚举内取值，可选）"),
				"tags":               strArrProp("标签（可选）"),
				"milestone":          strProp("里程碑（可选）"),
				"assignee_id":        idProp("指派人 ID（可选）"),
				"discovered_case_id": idProp("发现自哪个用例（可选，建 discovered 关联）"),
			}, "project_id", "title", "severity", "priority"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				in := service.DefectInput{
					Title:    args.string("title"),
					Severity: args.string("severity"),
					Priority: args.string("priority"),
				}
				if in.Description, err = deref(args.stringOpt("description")); err != nil {
					return nil, err
				}
				if in.Milestone, err = deref(args.stringOpt("milestone")); err != nil {
					return nil, err
				}
				if in.Tags, err = args.stringSlice("tags"); err != nil {
					return nil, err
				}
				if in.ImpactEnds, err = args.stringSlice("impact_ends"); err != nil {
					return nil, err
				}
				if in.AssigneeID, err = args.idOpt("assignee_id"); err != nil {
					return nil, err
				}
				if in.DiscoveredCaseID, err = args.idOpt("discovered_case_id"); err != nil {
					return nil, err
				}
				detail, err := s.defects.CreateDefect(id, projectID, in)
				if err != nil {
					return nil, err
				}
				return defectDetailOf(detail), nil
			},
		},
		{
			Name:        "convert_defect_draft",
			Description: "将缺陷草稿转为正式缺陷（discovered 关联自动建立；severity/priority 缺省 S2/P2）",
			Resource:    service.ResDefects, Action: service.ScopeWrite,
			InputSchema: objSchema(map[string]any{
				"draft_id":    idProp("草稿 ID"),
				"severity":    strProp("覆盖严重级（可选，缺省 S2）"),
				"priority":    strProp("覆盖优先级（可选，缺省 P2）"),
				"impact_ends": strArrProp("影响端（可选）"),
				"assignee_id": idProp("指派人 ID（可选）"),
			}, "draft_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				draftID, err := args.idValue("draft_id")
				if err != nil {
					return nil, err
				}
				in := service.DefectDraftConvertInput{}
				if in.Severity, err = deref(args.stringOpt("severity")); err != nil {
					return nil, err
				}
				if in.Priority, err = deref(args.stringOpt("priority")); err != nil {
					return nil, err
				}
				if in.ImpactEnds, err = args.stringSlice("impact_ends"); err != nil {
					return nil, err
				}
				if in.AssigneeID, err = args.idOpt("assignee_id"); err != nil {
					return nil, err
				}
				detail, err := s.defects.ConvertDraft(ctx, id, draftID, in)
				if err != nil {
					return nil, err
				}
				return defectDetailOf(detail), nil
			},
		},
		// --- 知识库 ---
		{
			Name:        "search_knowledge",
			Description: "检索项目知识库（三源：文档/缺陷/用例，各源 top 5）",
			Resource:    service.ResKnowledge, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{
				"project_id": idProp("项目 ID"),
				"q":          strProp("检索关键词"),
				"type":       strProp("单一源过滤（doc/defect/case，缺省三源全查）"),
			}, "project_id", "q"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				hits, err := s.knowledge.Search(id, projectID, args.string("q"), args.string("type"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"items": searchHits(hits)}, nil
			},
		},
		// --- 环境 ---
		{
			Name:        "list_envs",
			Description: "列出全部测试环境（关联项目数与变量数统计；变量值不返回——脱敏）",
			Resource:    service.ResEnvs, Action: service.ScopeRead,
			InputSchema: objSchema(nil),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				summaries, err := s.envs.ListEnvs(id)
				if err != nil {
					return nil, err
				}
				return map[string]any{"items": envSummaries(summaries)}, nil
			},
		},
		// --- 看板 ---
		{
			Name:        "get_dashboard",
			Description: "查询项目度量看板（模块×用例数 / 计划通过率 / 缺陷分布三 section）",
			Resource:    service.ResProjects, Action: service.ScopeRead,
			InputSchema: objSchema(map[string]any{"project_id": idProp("项目 ID")}, "project_id"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				d, err := s.dashboards.GetDashboard(id, projectID)
				if err != nil {
					return nil, err
				}
				return dashboardOf(d), nil
			},
		},
	}
}

// buildAgentCatalog 复用原定义并为 Harness 增加 Session 项目边界，不改 HTTP 工具行为。
func (s *Server) buildAgentCatalog() []ToolDefinition {
	catalog := append([]ToolDefinition(nil), s.tools...)
	for index := range catalog {
		switch catalog[index].Name {
		case "list_modules", "list_cases", "get_case", "search_knowledge", "create_case":
			name, run := catalog[index].Name, catalog[index].Run
			catalog[index].Run = func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				if err := s.checkAgentToolProject(ctx, name, args); err != nil {
					return nil, err
				}
				return run(ctx, id, args)
			}
		}
	}
	return append(catalog, s.buildAgentTools()...)
}

func (s *Server) checkAgentToolProject(ctx context.Context, name string, args ToolArgs) error {
	sessionID := executionFromContext(ctx).SessionID
	if sessionID <= 0 {
		return fmt.Errorf("%w: 工具 %s 缺少有效 Agent Session", service.ErrInvalidArgument, name)
	}
	var session store.AgentSession
	if err := s.db.Select("id", "project_id").First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return service.ErrNotFound
		}
		return fmt.Errorf("查询 Agent Session: %w", err)
	}
	var projectID int64
	if name == "get_case" {
		caseID, err := args.idValue("case_id")
		if err != nil {
			return err
		}
		var testCase store.TestCase
		if err := s.db.Select("id", "project_id").First(&testCase, caseID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return service.ErrNotFound
			}
			return fmt.Errorf("查询用例项目: %w", err)
		}
		projectID = testCase.ProjectID
	} else {
		var err error
		projectID, err = args.idValue("project_id")
		if err != nil {
			return err
		}
		var project store.Project
		if err := s.db.Select("id").First(&project, projectID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return service.ErrNotFound
			}
			return fmt.Errorf("查询工具项目: %w", err)
		}
	}
	if projectID != session.ProjectID {
		return fmt.Errorf("%w: 工具 %s 不得访问当前 Agent Session 之外的项目", service.ErrForbidden, name)
	}
	return nil
}

// buildAgentTools 仅追加 Harness 白名单所需适配；原 MCP HTTP 目录保持不变。
func (s *Server) buildAgentTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name: "read_prd", Description: "读取当前 Agent Session 的 PRD 正文",
			Resource: service.ResCases, Action: service.ScopeRead, InputSchema: objSchema(nil),
			Run: func(ctx context.Context, id *service.Identity, _ ToolArgs) (any, error) {
				session, input, snapshot, err := s.loadAgentToolSession(ctx, id)
				if err != nil {
					return nil, err
				}
				if snapshot.PRD != nil && snapshot.PRD.Content != "" {
					return snapshot.PRD, nil
				}
				switch service.PRDSource(input.PRDSource) {
				case service.PRDSourceText, service.PRDSourceUpload:
					if strings.TrimSpace(input.PRDContent) == "" {
						return nil, fmt.Errorf("%w: PRD 正文为空", service.ErrInvalidArgument)
					}
					return map[string]any{"source": input.PRDSource, "ref": input.PRDRef, "content": input.PRDContent}, nil
				case service.PRDSourceFeishu:
					var fetcher service.FeishuFetcher
					if s.feishu != nil {
						fetcher = s.feishu.Get()
					}
					if fetcher == nil {
						return nil, fmt.Errorf("%w: 未配置飞书文档读取", service.ErrInvalidArgument)
					}
					content, err := fetcher(ctx, input.PRDRef)
					if err != nil {
						return nil, err
					}
					return map[string]any{"source": input.PRDSource, "ref": input.PRDRef, "content": content}, nil
				case "url":
					return nil, fmt.Errorf("%w: Session %d 的 URL PRD 缺少持久快照，请先完成 EnsureContextSnapshot", service.ErrInvalidArgument, session.ID)
				default:
					return nil, fmt.Errorf("%w: Session %d 没有可读取的 PRD", service.ErrInvalidArgument, session.ID)
				}
			},
		},
		{
			Name: "figma_context", Description: "读取当前 Agent Session 的 Figma 设计上下文",
			Resource: service.ResCases, Action: service.ScopeRead, InputSchema: objSchema(nil),
			Run: func(ctx context.Context, id *service.Identity, _ ToolArgs) (any, error) {
				_, input, snapshot, err := s.loadAgentToolSession(ctx, id)
				if err != nil {
					return nil, err
				}
				if snapshot.Figma != nil && snapshot.Figma.Content != "" {
					return snapshot.Figma, nil
				}
				var fetcher figma.DesignFetcher
				if s.figma != nil {
					fetcher = s.figma.Get()
				}
				if fetcher == nil {
					return nil, fmt.Errorf("%w: 未配置 Figma 设计读取", service.ErrInvalidArgument)
				}
				ref, err := figma.ParseDesignURL(input.DesignRef)
				if err != nil {
					return nil, err
				}
				design, err := fetcher.FetchSnapshot(ctx, ref)
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"ref": input.DesignRef, "content": design.Content,
					"screenshot": design.Screenshot, "screenshot_mime": design.ScreenshotMIME,
				}, nil
			},
		},
		{
			Name: "propose_plan", Description: "提交用例设计计划供审批；dry-run 仅规范化与校验，不写用例",
			Resource: service.ResCases, Action: service.ScopeWrite,
			InputSchema: objSchema(map[string]any{
				"project_id": idProp("项目 ID"),
				"modules":    map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			}, "project_id", "modules"),
			Run: func(ctx context.Context, id *service.Identity, args ToolArgs) (any, error) {
				session, _, _, err := s.loadAgentToolSession(ctx, id)
				if err != nil {
					return nil, err
				}
				projectID, err := args.idValue("project_id")
				if err != nil {
					return nil, err
				}
				if projectID != session.ProjectID {
					return nil, fmt.Errorf("%w: 计划项目不属于当前 Agent Session", service.ErrForbidden)
				}
				return map[string]any{
					"project_id": store.ID(projectID), "modules": args["modules"],
					"session_id": store.ID(session.ID), "dry_run": executionFromContext(ctx).DryRun,
				}, nil
			},
		},
	}
}

type agentToolSessionInput struct {
	PRDSource  string `json:"prd_source"`
	PRDRef     string `json:"prd_ref"`
	PRDContent string `json:"prd_content"`
	DesignRef  string `json:"design_ref"`
}

type agentToolContextSnapshot struct {
	PRD *struct {
		Source  string `json:"source"`
		Ref     string `json:"ref"`
		Content string `json:"content"`
	} `json:"prd"`
	Figma *struct {
		Ref            string `json:"ref"`
		Content        string `json:"content"`
		Screenshot     []byte `json:"screenshot,omitempty"`
		ScreenshotMIME string `json:"screenshot_mime,omitempty"`
	} `json:"figma"`
}

func (s *Server) loadAgentToolSession(ctx context.Context, id *service.Identity) (
	*store.AgentSession, *agentToolSessionInput, *agentToolContextSnapshot, error,
) {
	execution := executionFromContext(ctx)
	if execution.SessionID <= 0 || s.db == nil {
		return nil, nil, nil, fmt.Errorf("%w: 工具缺少有效 Agent Session", service.ErrInvalidArgument)
	}
	if _, err := service.NewAgentSessionService(s.db).Get(id, execution.SessionID); err != nil {
		return nil, nil, nil, err
	}
	var session store.AgentSession
	if err := s.db.First(&session, execution.SessionID).Error; err != nil {
		return nil, nil, nil, err
	}
	var input agentToolSessionInput
	if err := json.Unmarshal([]byte(session.InputJSON), &input); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: Session 输入不是有效 JSON", service.ErrInvalidArgument)
	}
	snapshot := &agentToolContextSnapshot{}
	if strings.TrimSpace(session.ContextSnapshotJSON) != "" {
		if err := json.Unmarshal([]byte(session.ContextSnapshotJSON), snapshot); err != nil {
			return nil, nil, nil, fmt.Errorf("%w: Session 上下文不是有效 JSON", service.ErrInvalidArgument)
		}
	}
	return &session, &input, snapshot, nil
}

// ---------------------------------------------------------------------------
// JSON Schema 构造辅助（手写注册表用，保持 tools 声明紧凑）
// ---------------------------------------------------------------------------

// objSchema object schema（props 为 nil 表示无参数工具）。
func objSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func idProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc + "（十进制字符串）"}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func strArrProp(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

// stepsProp create_case 的 steps schema（array of {step, expected}）。
func stepsProp() map[string]any {
	return map[string]any{
		"type":        "array",
		"minItems":    1,
		"maxItems":    100,
		"description": "步骤表（序号由服务端按数组顺序生成）",
		"items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"step":     map[string]any{"type": "string", "description": "操作步骤", "minLength": 1, "maxLength": 2048},
				"expected": map[string]any{"type": "string", "description": "预期结果", "minLength": 1, "maxLength": 2048},
			},
			"required": []string{"step", "expected"},
		},
	}
}

// ---------------------------------------------------------------------------
// 响应映射（store/service 结构 → snake_case + ID 字符串化的 MCP JSON）
// ---------------------------------------------------------------------------

type mcpProject struct {
	Id           store.ID  `json:"id"`
	Name         string    `json:"name"`
	Code         string    `json:"code"`
	Description  string    `json:"description"`
	ImpactEnds   []string  `json:"impact_ends"`
	FeishuChatId *string   `json:"feishu_chat_id"`
	CreatedBy    store.ID  `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func projectInfoOf(p *store.Project) mcpProject {
	return mcpProject{
		Id: store.ID(p.ID), Name: p.Name, Code: p.Code,
		Description: p.Description, ImpactEnds: nonNilImpactEnds(p.ImpactEnds),
		FeishuChatId: p.FeishuChatID,
		CreatedBy:    store.ID(p.CreatedBy), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func projectInfos(projects []store.Project) []mcpProject {
	out := make([]mcpProject, 0, len(projects))
	for i := range projects {
		out = append(out, projectInfoOf(&projects[i]))
	}
	return out
}

type mcpModule struct {
	Id        store.ID  `json:"id"`
	ProjectId store.ID  `json:"project_id"`
	ParentId  *store.ID `json:"parent_id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	CreatedBy store.ID  `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

func moduleInfoOf(m *store.Module) mcpModule {
	out := mcpModule{
		Id: store.ID(m.ID), ProjectId: store.ID(m.ProjectID), Name: m.Name, Path: m.Path,
		CreatedBy: store.ID(m.CreatedBy), CreatedAt: m.CreatedAt,
	}
	if m.ParentID != nil {
		p := store.ID(*m.ParentID)
		out.ParentId = &p
	}
	return out
}

func moduleInfos(modules []store.Module) []mcpModule {
	out := make([]mcpModule, 0, len(modules))
	for i := range modules {
		out = append(out, moduleInfoOf(&modules[i]))
	}
	return out
}

type mcpCase struct {
	Id           store.ID         `json:"id"`
	ProjectId    store.ID         `json:"project_id"`
	ModuleId     store.ID         `json:"module_id"`
	CaseNo       string           `json:"case_no"`
	Title        string           `json:"title"`
	Precondition string           `json:"precondition"`
	Priority     string           `json:"priority"`
	Tags         []string         `json:"tags"`
	Requirement  string           `json:"requirement"`
	Steps        []store.CaseStep `json:"steps"`
	Version      int              `json:"version"`
	CreatedBy    store.ID         `json:"created_by"`
	CreatedAt    time.Time        `json:"created_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

func caseInfoOf(tc *store.TestCase) mcpCase {
	return mcpCase{
		Id: store.ID(tc.ID), ProjectId: store.ID(tc.ProjectID), ModuleId: store.ID(tc.ModuleID),
		CaseNo: tc.CaseNo, Title: tc.Title, Precondition: tc.Precondition, Priority: tc.Priority,
		Tags: nonNilStrings(tc.Tags), Requirement: tc.Requirement, Steps: nonNilSteps(tc.Steps),
		Version: tc.Version, CreatedBy: store.ID(tc.CreatedBy),
		CreatedAt: tc.CreatedAt, UpdatedAt: tc.UpdatedAt,
	}
}

func caseInfos(items []store.TestCase) []mcpCase {
	out := make([]mcpCase, 0, len(items))
	for i := range items {
		out = append(out, caseInfoOf(&items[i]))
	}
	return out
}

// mcpCaseDetail get_case 结果：用例字段平铺 + versions 版本链摘要。
type mcpCaseDetail struct {
	mcpCase
	Versions []mcpVersionBrief `json:"versions"`
}

type mcpVersionBrief struct {
	Version   int       `json:"version"`
	Title     string    `json:"title"`
	CreatedBy store.ID  `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

func caseDetailOf(tc *store.TestCase) mcpCaseDetail {
	return mcpCaseDetail{mcpCase: caseInfoOf(tc), Versions: []mcpVersionBrief{}}
}

func versionBriefs(items []service.VersionBrief) []mcpVersionBrief {
	out := make([]mcpVersionBrief, 0, len(items))
	for _, v := range items {
		out = append(out, mcpVersionBrief{
			Version: v.Version, Title: v.Title,
			CreatedBy: store.ID(v.CreatedBy), CreatedAt: v.CreatedAt,
		})
	}
	return out
}

type mcpPlanSummary struct {
	Id          store.ID  `json:"id"`
	ProjectId   store.ID  `json:"project_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	ItemsTotal  int       `json:"items_total"`
	ItemsDone   int       `json:"items_done"`
	CreatedBy   store.ID  `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func planSummaries(items []service.PlanSummary) []mcpPlanSummary {
	out := make([]mcpPlanSummary, 0, len(items))
	for i := range items {
		p := &items[i].Plan
		out = append(out, mcpPlanSummary{
			Id: store.ID(p.ID), ProjectId: store.ID(p.ProjectID), Name: p.Name,
			Description: p.Description, Status: p.Status,
			ItemsTotal: int(items[i].ItemsTotal), ItemsDone: int(items[i].ItemsDone),
			CreatedBy: store.ID(p.CreatedBy), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		})
	}
	return out
}

// mcpPlanDetail get_plan 结果：计划字段平铺 + items（快照 + 结果 + 步骤结果）。
type mcpPlanDetail struct {
	Id          store.ID      `json:"id"`
	ProjectId   store.ID      `json:"project_id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Status      string        `json:"status"`
	ItemsTotal  int           `json:"items_total"`
	ItemsDone   int           `json:"items_done"`
	CreatedBy   store.ID      `json:"created_by"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
	Items       []mcpPlanItem `json:"items"`
}

type mcpPlanItem struct {
	Id         store.ID           `json:"id"`
	CaseId     store.ID           `json:"case_id"`
	Snapshot   store.PlanSnapshot `json:"snapshot"`
	Result     *string            `json:"result"`
	Note       *string            `json:"note"`
	ExecutedBy *store.ID          `json:"executed_by"`
	ExecutedAt *time.Time         `json:"executed_at"`
	Steps      []mcpStepResult    `json:"steps"`
}

type mcpStepResult struct {
	No     int     `json:"no"`
	Result string  `json:"result"`
	Actual *string `json:"actual"`
}

func planDetailOf(d *service.PlanDetail) mcpPlanDetail {
	out := mcpPlanDetail{
		Id: store.ID(d.Plan.ID), ProjectId: store.ID(d.Plan.ProjectID),
		Name: d.Plan.Name, Description: d.Plan.Description, Status: d.Plan.Status,
		CreatedBy: store.ID(d.Plan.CreatedBy), CreatedAt: d.Plan.CreatedAt, UpdatedAt: d.Plan.UpdatedAt,
		Items: make([]mcpPlanItem, 0, len(d.Items)),
	}
	for i := range d.Items {
		it := &d.Items[i]
		item := mcpPlanItem{
			Id: store.ID(it.Item.ID), CaseId: store.ID(it.Item.CaseID),
			Snapshot: it.Snapshot, Result: it.Item.Result, Note: it.Item.Note,
			Steps: make([]mcpStepResult, 0, len(it.Steps)),
		}
		if it.Item.ExecutedBy != nil {
			v := store.ID(*it.Item.ExecutedBy)
			item.ExecutedBy = &v
		}
		if it.Item.ExecutedAt != nil {
			item.ExecutedAt = it.Item.ExecutedAt
		}
		if it.Item.Result != nil {
			out.ItemsDone++
		}
		for _, st := range it.Steps {
			item.Steps = append(item.Steps, mcpStepResult{No: st.No, Result: st.Result, Actual: st.Actual})
		}
		out.Items = append(out.Items, item)
	}
	out.ItemsTotal = len(d.Items)
	return out
}

type mcpDefect struct {
	Id             store.ID  `json:"id"`
	ProjectId      store.ID  `json:"project_id"`
	Title          string    `json:"title"`
	Description    string    `json:"description"`
	Severity       string    `json:"severity"`
	Priority       string    `json:"priority"`
	Status         string    `json:"status"`
	AssigneeId     *store.ID `json:"assignee_id"`
	Milestone      string    `json:"milestone"`
	Tags           []string  `json:"tags"`
	ImpactEnds     []string  `json:"impact_ends"`
	GitlabIssueIid *int64    `json:"gitlab_issue_iid"`
	CreatedBy      store.ID  `json:"created_by"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func defectInfoOf(d *store.Defect) mcpDefect {
	out := mcpDefect{
		Id: store.ID(d.ID), ProjectId: store.ID(d.ProjectID),
		Title: d.Title, Description: d.Description,
		Severity: d.Severity, Priority: d.Priority, Status: d.Status,
		Milestone: d.Milestone, Tags: nonNilStrings(d.Tags), ImpactEnds: nonNilImpactEnds(d.ImpactEnds),
		GitlabIssueIid: d.GitlabIssueIid,
		CreatedBy:      store.ID(d.CreatedBy), CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if d.AssigneeID != nil {
		v := store.ID(*d.AssigneeID)
		out.AssigneeId = &v
	}
	return out
}

func defectInfos(defects []store.Defect) []mcpDefect {
	out := make([]mcpDefect, 0, len(defects))
	for i := range defects {
		out = append(out, defectInfoOf(&defects[i]))
	}
	return out
}

// mcpDefectDetail get_defect / create_defect / convert_defect_draft 结果：
// 缺陷字段平铺 + case_links + comments + latest_analysis。
type mcpDefectDetail struct {
	mcpDefect
	CaseLinks      []mcpCaseLink    `json:"case_links"`
	Comments       []mcpComment     `json:"comments"`
	LatestAnalysis *mcpAnalysisInfo `json:"latest_analysis"`
}

type mcpCaseLink struct {
	Id        store.ID  `json:"id"`
	DefectId  store.ID  `json:"defect_id"`
	CaseId    store.ID  `json:"case_id"`
	CaseNo    string    `json:"case_no"`
	CaseTitle string    `json:"case_title"`
	LinkType  string    `json:"link_type"`
	CreatedAt time.Time `json:"created_at"`
}

type mcpComment struct {
	Id         store.ID  `json:"id"`
	AuthorId   *store.ID `json:"author_id"`
	AuthorName string    `json:"author_name"`
	Source     string    `json:"source"`
	Content    string    `json:"content"`
	CreatedAt  time.Time `json:"created_at"`
}

type mcpAnalysisInfo struct {
	Id           store.ID  `json:"id"`
	ContentMd    string    `json:"content_md"`
	ProviderType string    `json:"provider_type"`
	Model        string    `json:"model"`
	CreatedAt    time.Time `json:"created_at"`
}

func defectDetailOf(d *service.DefectDetail) mcpDefectDetail {
	out := mcpDefectDetail{
		mcpDefect: defectInfoOf(&d.Defect),
		CaseLinks: make([]mcpCaseLink, 0, len(d.Links)),
		Comments:  make([]mcpComment, 0, len(d.Comments)),
	}
	for i := range d.Links {
		v := &d.Links[i]
		link := mcpCaseLink{
			Id: store.ID(v.Link.ID), DefectId: store.ID(v.Link.DefectID), CaseId: store.ID(v.Link.CaseID),
			CaseNo: v.CaseNo, CaseTitle: v.CaseTitle, LinkType: v.Link.LinkType,
			CreatedAt: v.Link.CreatedAt,
		}
		out.CaseLinks = append(out.CaseLinks, link)
	}
	for i := range d.Comments {
		v := &d.Comments[i]
		comment := mcpComment{
			Id: store.ID(v.Comment.ID), AuthorName: v.AuthorName,
			Source: v.Comment.Source, Content: v.Comment.Content, CreatedAt: v.Comment.CreatedAt,
		}
		if v.Comment.AuthorID != nil {
			a := store.ID(*v.Comment.AuthorID)
			comment.AuthorId = &a
		}
		out.Comments = append(out.Comments, comment)
	}
	if d.LatestAnalysis != nil {
		out.LatestAnalysis = &mcpAnalysisInfo{
			Id: store.ID(d.LatestAnalysis.ID), ContentMd: d.LatestAnalysis.ContentMD,
			ProviderType: d.LatestAnalysis.ProviderType, Model: d.LatestAnalysis.Model,
			CreatedAt: d.LatestAnalysis.CreatedAt,
		}
	}
	return out
}

type mcpSearchHit struct {
	Type    string   `json:"type"`
	Id      store.ID `json:"id"`
	Title   string   `json:"title"`
	Snippet string   `json:"snippet"`
}

func searchHits(hits []service.SearchHit) []mcpSearchHit {
	out := make([]mcpSearchHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, mcpSearchHit{Type: h.Type, Id: store.ID(h.ID), Title: h.Title, Snippet: h.Snippet})
	}
	return out
}

type mcpEnvSummary struct {
	Id           store.ID  `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Status       string    `json:"status"`
	ProjectCount int       `json:"project_count"`
	VarCount     int       `json:"var_count"`
	CreatedBy    store.ID  `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

func envSummaries(items []service.EnvSummary) []mcpEnvSummary {
	out := make([]mcpEnvSummary, 0, len(items))
	for i := range items {
		e := &items[i].Env
		out = append(out, mcpEnvSummary{
			Id: store.ID(e.ID), Name: e.Name, Description: e.Description, Status: e.Status,
			ProjectCount: int(items[i].ProjectCount), VarCount: int(items[i].VarCount),
			CreatedBy: store.ID(e.CreatedBy), CreatedAt: e.CreatedAt,
		})
	}
	return out
}

// mcpDashboard get_dashboard 结果（三 section；与 REST DashboardResponse 同构，
// pass_rate 由本层计算——与 api 层 passRateOf 同语义）。
type mcpDashboard struct {
	ModuleCaseCounts   []mcpModuleCaseCount `json:"module_case_counts"`
	PlanTrends         []mcpPlanTrend       `json:"plan_trends"`
	DefectDistribution struct {
		ByStatus    map[string]int64 `json:"by_status"`
		BySeverity  map[string]int64 `json:"by_severity"`
		ByImpactEnd map[string]int64 `json:"by_impact_end"`
	} `json:"defect_distribution"`
}

type mcpModuleCaseCount struct {
	ModuleId  store.ID `json:"module_id"`
	Name      string   `json:"name"`
	Path      string   `json:"path"`
	CaseCount int      `json:"case_count"`
}

type mcpPlanTrend struct {
	PlanId   store.ID `json:"plan_id"`
	Name     string   `json:"name"`
	Status   string   `json:"status"`
	Total    int      `json:"total"`
	Passed   int      `json:"passed"`
	Failed   int      `json:"failed"`
	Blocked  int      `json:"blocked"`
	Skipped  int      `json:"skipped"`
	PassRate *float32 `json:"pass_rate"`
}

func dashboardOf(d *service.Dashboard) mcpDashboard {
	out := mcpDashboard{}
	out.ModuleCaseCounts = make([]mcpModuleCaseCount, 0, len(d.ModuleCaseCounts))
	for _, mc := range d.ModuleCaseCounts {
		out.ModuleCaseCounts = append(out.ModuleCaseCounts, mcpModuleCaseCount{
			ModuleId: store.ID(mc.Module.ID), Name: mc.Module.Name, Path: mc.Module.Path,
			CaseCount: int(mc.CaseCount),
		})
	}
	out.PlanTrends = make([]mcpPlanTrend, 0, len(d.PlanTrends))
	for _, pt := range d.PlanTrends {
		out.PlanTrends = append(out.PlanTrends, mcpPlanTrend{
			PlanId: store.ID(pt.Plan.ID), Name: pt.Plan.Name, Status: pt.Plan.Status,
			Total: int(pt.Total), Passed: int(pt.Passed), Failed: int(pt.Failed),
			Blocked: int(pt.Blocked), Skipped: int(pt.Skipped),
			PassRate: passRateOf(pt.Passed, pt.Total),
		})
	}
	out.DefectDistribution.ByStatus = d.DefectDistribution.ByStatus
	out.DefectDistribution.BySeverity = d.DefectDistribution.BySeverity
	out.DefectDistribution.ByImpactEnd = d.DefectDistribution.ByImpactEnd
	return out
}

// passRateOf passed/total 四舍五入两位（与 api 层同语义；total=0 返回 nil）。
func passRateOf(passed, total int64) *float32 {
	if total == 0 {
		return nil
	}
	v := float32(math.Round(float64(passed)/float64(total)*100) / 100)
	return &v
}

// ---------------------------------------------------------------------------
// 杂项辅助
// ---------------------------------------------------------------------------

// deref 可选字符串参数解引用（*string → string；nil 传 nil 时返回零值）。
func deref(s *string, err error) (string, error) {
	if err != nil || s == nil {
		return "", err
	}
	return *s, nil
}

// nonNilStrings 标签类 JSON 列表列保证非 nil（序列化为 [] 而非 null）。
func nonNilStrings(in store.TagList) []string {
	out := []string(in)
	if out == nil {
		return []string{}
	}
	return out
}

// nonNilImpactEnds 影响端列表保证非 nil（同 nonNilStrings）。
func nonNilImpactEnds(in store.ImpactEndList) []string {
	out := []string(in)
	if out == nil {
		return []string{}
	}
	return out
}

// nonNilSteps 步骤列表保证非 nil。
func nonNilSteps(in store.StepList) []store.CaseStep {
	out := []store.CaseStep(in)
	if out == nil {
		return []store.CaseStep{}
	}
	return out
}
