package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/api"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/docssite"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/harness"
	"github.com/Chen-kaiyuan/Litmus/internal/mcp"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"github.com/Chen-kaiyuan/Litmus/web"
)

func main() {
	configPath := flag.String("config", "config.yaml", "配置文件路径（不存在时使用默认值+环境变量）")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("加载配置失败", "err", err)
		os.Exit(1)
	}

	db, err := store.Open(cfg.Database)
	if err != nil {
		slog.Error("初始化数据库失败", "err", err)
		os.Exit(1)
	}
	if err := store.Migrate(db); err != nil {
		slog.Error("执行数据库迁移失败", "err", err)
		os.Exit(1)
	}
	// 知识库 FTS5 索引运行时惰性创建（SQLite only，PG 检索走 ILIKE——不进迁移，见 store/search.go）
	if err := store.EnsureKnowledgeFTS(db); err != nil {
		slog.Error("初始化知识库全文索引失败", "err", err)
		os.Exit(1)
	}

	// users 表为空时创建初始管理员（密码未配置则随机生成并打印一次）
	if err := service.EnsureAdmin(db, cfg.Admin.Username, cfg.Admin.Password); err != nil {
		slog.Error("创建初始管理员失败", "err", err)
		os.Exit(1)
	}
	// 身份字典种子（严格模式）：默认六项 + users.job_role 存量值收编（幂等）
	if err := service.EnsureJobRoles(db); err != nil {
		slog.Error("初始化身份字典失败", "err", err)
		os.Exit(1)
	}
	// 代码分析维度字典种子（M7 页面设置）：客户端/版本 两项（幂等）
	if err := service.EnsureAnalysisDims(db); err != nil {
		slog.Error("初始化代码分析维度字典失败", "err", err)
		os.Exit(1)
	}

	authSvc := service.New(db)
	userSvc := service.NewUserService(db)
	jobRoleSvc := service.NewJobRoleService(db)
	projectSvc := service.NewProjectService(db)
	moduleSvc := service.NewModuleService(db)
	caseSvc := service.NewCaseService(db)

	// 系统集成配置（M6）：settings 表 + Holder 热重建容器。首启种子把 config.yaml 的
	// AI/飞书/GitLab 凭据幂等导入库（DB 有值不覆盖）并把存量单项目 GitLab 映射迁移到
	// projects.gitlab_project_id；随后按快照重建三组客户端注入 Holder（此后管理员经
	// PATCH /api/v1/integrations 修改，保存即时生效，无需重启）。
	integrationHolders := service.NewIntegrationHolders()
	settingsSvc := service.NewSettingsService(db, cfg.Security, cfg, integrationHolders)
	if err := settingsSvc.EnsureSettings(cfg); err != nil {
		slog.Error("初始化系统集成配置失败", "err", err)
		os.Exit(1)
	}

	// 飞书群通知（M5-3）：凭据未配置（Holder 内容 nil）→ 通知整体降级跳过（见 service/notify.go
	// 文件头）；配置后复用同一客户端实例（token 缓存与 FeishuFetcher 文档读取共享）
	notifySvc := service.NewNotifyService(db, integrationHolders.FeishuClient)
	if integrationHolders.FeishuClient.Get() == nil {
		slog.Warn("飞书凭据未配置，群通知关闭（缺陷/计划事件不通知；系统设置-系统集成 配置后即时启用）")
	}
	planSvc := service.NewPlanService(db, notifySvc)
	attachmentSvc := service.NewAttachmentService(db, "data/attachments")
	defectDraftSvc := service.NewDefectDraftService(db)

	// AI Provider 装配：type=mock 时 mock_responses 非空即可全流程无 key 跑通（浏览器冒烟依赖此）；
	// 会话/缺陷分析落库 provider_type 与 model（mock 或配置的模型名）。飞书凭据配置后注入文档拉取函数。
	knowledgeSvc := service.NewKnowledgeService(db)
	if integrationHolders.AI.Get().Provider == nil {
		slog.Warn("AI Provider 未配置，生成功能与缺陷分析不可用（其余功能正常；系统设置-系统集成 配置后即时启用）")
	}
	genSvc := service.NewGenerationService(db, integrationHolders.AI, integrationHolders.FeishuFetch,
		caseSvc, knowledgeSvc, integrationHolders.Figma)
	// GitLab 双向同步（M4-3，M6 多项目映射）：出向客户端来自 settings 快照（base_url+api_token
	// 配置即启用，项目级映射见 projects.gitlab_project_id）；入向 webhook secret 走 config
	// gitlab 段（未配置 → webhook 一律 401，页面只读提示）——出向与入向独立启停
	gitlabSync := service.NewGitlabSyncService(db, integrationHolders.Gitlab, cfg.Gitlab.WebhookSecret)
	if integrationHolders.Gitlab.Get() != nil {
		slog.Info("GitLab 出向同步已启用（按项目 gitlab_project_id 映射路由）",
			"base_url", integrationHolders.Gitlab.Get().BaseURL())
	} else {
		slog.Warn("GitLab 出向未配置，同步关闭（本地缺陷功能不受影响；系统设置-系统集成 配置后即时启用）")
	}
	if cfg.Gitlab.WebhookSecret == "" {
		slog.Warn("GitLab webhook secret 未配置，入向事件一律 401（config.yaml 配置 gitlab.webhook_secret 后启用）")
	}
	// 缺陷域服务（M4-2 起注入 AI Provider：手动分析 + 转正式自动预生成，未配置时降级为明确 400/跳过；
	// M4-3 起注入 GitLab 同步：建缺陷/评论/状态变更后出向（按项目映射，未映射/未配置不触发）；
	// M5-3 起注入飞书通知：建缺陷/状态/指派变更后异步发群消息，未配置不触发）
	defectSvc := service.NewDefectService(db, integrationHolders.AI, gitlabSync, notifySvc)
	// 敏感值加密密钥：未配置不阻塞启动，环境敏感变量写入时由 service 报明确 400（M3-3 语义）
	envSvc := service.NewEnvService(db, cfg.Security)
	// 度量看板（M5-2：纯读聚合，无外部依赖）
	dashboardSvc := service.NewDashboardService(db)
	// AI 代码分析（M7）：AI Provider 与 GitLab 出向客户端均来自集成 Holder（均未配置时
	// 发起分析 400 明确提示）；分析异步执行，前端轮询状态。SSH 数据源通道（M7 补充）：
	// config.yaml gitlab 段的 ssh_base_url+ssh_key_path 注入（静态配置，不走 settings 热
	// 替换），配置完整且分析以完整 MR URL 发起时 MR 数据改走 SSH 拉取——服务器到 GitLab
	// HTTPS 不通但 SSH 可达的环境使用（deploy key 在目标项目只读授权）；纯 IID/重新分析
	// 仍走 REST API
	codeAnalysisSvc := service.NewCodeAnalysisService(db, integrationHolders.AI, integrationHolders.Gitlab)
	codeAnalysisSvc.SetSSHFetchConfig(gitlab.SSHFetchConfig{
		BaseURL: cfg.Gitlab.SSHBaseURL, KeyPath: cfg.Gitlab.SSHKeyPath,
	})
	if cfg.Gitlab.SSHBaseURL != "" && cfg.Gitlab.SSHKeyPath != "" {
		slog.Info("代码分析 SSH 通道已启用（完整 MR URL 发起的分析走 SSH 拉取 MR）")
	}
	codeDimSvc := service.NewAnalysisDimService(db)
	// Lark OAuth 登录：凭据取自 settings 飞书配置（与 PRD 读取同源，热生效）、
	// 回调地址取自 config feishu.redirect_uri（静态，须与飞书开放平台登记一致）
	larkAuthSvc := service.NewLarkAuth(db, settingsSvc, cfg)

	identityResolver := service.NewIdentityResolver(db)
	agentSvc := service.NewAgentService(db)
	agentSessionSvc := service.NewAgentSessionService(db)
	agentEventSvc := service.NewAgentEventService(db)
	agentRunSvc := service.NewAgentRunService(db, agentEventSvc)
	pendingActionSvc := service.NewPendingActionService(db, agentEventSvc)
	sessionFileRoot := "data/agent-session-files"
	if err := os.MkdirAll(sessionFileRoot, 0o700); err != nil {
		slog.Error("初始化 Agent Session 文件目录失败", "err", err)
		os.Exit(1)
	}
	sessionFileSvc := service.NewSessionFileService(db, sessionFileRoot, agentEventSvc)
	contextProvider := service.NewCaseDesignerContextProvider(db, integrationHolders.FeishuFetch, integrationHolders.Figma, knowledgeSvc)
	caseDesignerSvc := service.NewCaseDesignerService(db, caseSvc, pendingActionSvc, agentEventSvc, sessionFileSvc, identityResolver, contextProvider)
	if err := caseDesignerSvc.CleanupOrphanedFiles(); err != nil {
		slog.Error("清理 Agent Session 孤儿文件失败", "err", err)
		os.Exit(1)
	}
	agentCatalog := mcp.New(projectSvc, moduleSvc, caseSvc, planSvc, defectSvc, knowledgeSvc, envSvc, dashboardSvc, mcp.AgentToolConfig{
		DB: db, Feishu: integrationHolders.FeishuFetch, Figma: integrationHolders.Figma,
	})
	toolRegistry, err := harness.NewToolRegistryWithOptions(agentCatalog.Definitions(), harness.ToolRegistryOptions{
		Identities: identityResolver, Context: caseDesignerSvc,
	})
	if err != nil {
		slog.Error("初始化 Agent ToolRegistry 失败", "err", err)
		os.Exit(1)
	}
	runner, err := harness.NewRunner(harness.RunnerConfig{
		DB: db, Gateways: integrationHolders.ModelGateway, Identities: identityResolver, Tools: toolRegistry,
		Actions: pendingActionSvc, Cases: caseDesignerSvc, Events: agentEventSvc, Runs: agentRunSvc,
	})
	onRunCreated := func(runID int64) {
		if startErr := runner.Start(runID); startErr != nil {
			slog.Warn("启动 Agent Run 失败", "run_id", runID, "err", startErr)
		}
	}
	if err != nil {
		slog.Error("初始化 Agent Runner 失败", "err", err)
		os.Exit(1)
	}
	startupCtx, cancelStartup := context.WithTimeout(context.Background(), 30*time.Second)
	reconcileErr := runner.ReconcileStartup(startupCtx)
	cancelStartup()
	if reconcileErr != nil {
		slog.Error("接管 Agent Run 状态失败", "err", reconcileErr)
		os.Exit(1)
	}

	gin.SetMode(gin.ReleaseMode)
	iterationModelResolver := evaluationJudgeProvider(db, integrationHolders.ModelGateway)
	vaultKey, err := vaultEncryptionKey()
	if err != nil {
		slog.Error("初始化 Vault 密钥失败", "err", err)
		os.Exit(1)
	}
	engine := gin.New()
	watchPlanSvc := service.NewWatchPlanService(db)
	// Audit 位于 Recovery 之外层：panic 被恢复后的 500 也能留审计痕
	engine.Use(middleware.RequestLogger(), middleware.Audit(db), gin.Recovery())

	// 每个操作级中间件：先解析身份（session/PAT 双通道，匿名不拒绝）；
	// webhook 路由同挂此链但 handler 不消费身份（X-Gitlab-Token 独立校验，见 api/gitlab.go）
	api.RegisterHandlersWithOptions(engine, &api.Server{
		Auth: authSvc, Users: userSvc, Projects: projectSvc, Modules: moduleSvc, Cases: caseSvc,
		Plans: planSvc, Generations: genSvc, Attachments: attachmentSvc, DefectDrafts: defectDraftSvc,
		Defects: defectSvc, GitlabSync: gitlabSync, Envs: envSvc, Knowledge: knowledgeSvc,
		Skills:      service.NewSkillsService(db),
		Evaluations: service.NewEvaluationService(db, iterationModelResolver),
		Iterations:  service.NewIterationService(db, iterationModelResolver),
		Vault:       service.NewVaultService(db, vaultKey),
		Workers:     service.NewWorkerService(db),
		Watchplans:  watchPlanSvc,
		Audit:       service.NewAuditService(db),
		Dashboards:  dashboardSvc, JobRoles: jobRoleSvc, Settings: settingsSvc,
		CodeAnalyses: codeAnalysisSvc, CodeDims: codeDimSvc, LarkAuth: larkAuthSvc,
		Agents: agentSvc, Sessions: agentSessionSvc, Runs: agentRunSvc, Instructions: service.NewAgentInstructionService(db), Actions: pendingActionSvc,
		Files: sessionFileSvc, CaseDesigner: caseDesignerSvc, AgentEvents: agentEventSvc,
		OnActionDecided: runner.NotifyDecided, OnRunCancel: runner.CancelRun, OnRunCreated: onRunCreated,
	}, api.GinServerOptions{
		Middlewares: []api.MiddlewareFunc{api.MiddlewareFunc(middleware.Auth(authSvc))},
	})

	// MCP HTTP endpoint（M5-4）：POST /api/v1/mcp 无状态 JSON-RPC（initialize/tools list/call）。
	// 独立于 REST spec 实现（不进 openapi.yaml）：鉴权仅 PAT——复用 Auth 的 Bearer 解析，
	// handler 内拒绝 session 来源；tools/call 直调上面同一批 service 实例（不绕 HTTP）。
	// 审计：tools/call 记 mcp.tools.call（Path 追加工具名），其余请求记 mcp.request。
	mcpServer := mcp.New(projectSvc, moduleSvc, caseSvc, planSvc, defectSvc, knowledgeSvc, envSvc, dashboardSvc)
	engine.POST("/api/v1/mcp", middleware.Auth(authSvc), mcpServer.GinHandler())
	// 开发者文档站（公开只读 /docs：API 参考 + MCP 指南 + V1.0.0 更新内容）。
	docssite.Register(engine)
	registerStatic(engine)

	runCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runner.StartDispatcher(runCtx)
	watchPlanSvc.StartScheduler(runCtx, time.Minute)
	httpServer := &http.Server{Addr: cfg.Server.Addr, Handler: engine}
	serveErr := make(chan error, 1)
	go func() {
		slog.Info("litmus 服务启动", "addr", cfg.Server.Addr, "db", cfg.Database.Type)
		serveErr <- httpServer.ListenAndServe()
	}()
	var exitErr error
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			exitErr = err
		}
		stop()
	case <-runCtx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		exitErr = errors.Join(exitErr, err)
	}
	if err := runner.Close(shutdownCtx); err != nil {
		exitErr = errors.Join(exitErr, err)
	}
	if exitErr != nil {
		slog.Error("服务退出", "err", exitErr)
		os.Exit(1)
	}
}

func vaultEncryptionKey() ([]byte, error) {
	value := strings.TrimSpace(os.Getenv("LITMUS_VAULT_ENCRYPTION_KEY"))
	if value == "" {
		// 未配置时保留服务启动能力，Vault 写操作会明确返回 unavailable。
		return nil, nil
	}
	if decoded, err := hex.DecodeString(value); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return nil, errors.New("LITMUS_VAULT_ENCRYPTION_KEY 必须是 32 字节的 hex 或 base64")
	}
	return decoded, nil
}

// registerStatic 挂载内嵌前端静态资源（web/dist），未命中文件时回退 index.html（SPA 路由）。
// 未构建前端时 dist 仅有占位文件，页面返回 404，但不影响 API。
func registerStatic(engine *gin.Engine) {
	registerStaticFS(engine, web.Dist)
}

func registerStaticFS(engine *gin.Engine, webFS fs.FS) {
	dist, err := fs.Sub(webFS, "dist")
	if err != nil {
		slog.Error("装载前端资源失败", "err", err)
		os.Exit(1)
	}
	fileServer := http.FileServer(http.FS(dist))
	engine.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"message": "接口不存在"})
			return
		}
		if name := strings.TrimPrefix(path, "/"); name != "" {
			if st, err := fs.Stat(dist, name); err == nil && !st.IsDir() {
				// 构建产物（文件名带 hash）：内容变即换名，永久缓存安全
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
				fileServer.ServeHTTP(c.Writer, c.Request)
				return
			}
		}
		// /assets/ 未命中直接 404：不回退 index.html——回退会让旧页面会话的动态
		// import 拿到 HTML 触发 MIME 错误，表现为发版后点击懒加载页面打不开
		if strings.HasPrefix(path, "/assets/") {
			c.String(http.StatusNotFound, "404 page not found")
			return
		}
		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			c.String(http.StatusNotFound, "404 page not found")
			return
		}
		// SPA 入口禁强缓存：发版后浏览器立即拿到新 chunk 引用
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", index)
	})
}
