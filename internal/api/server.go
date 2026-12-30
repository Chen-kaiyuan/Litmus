package api

import (
	"log/slog"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

// Server 实现 oapi-codegen 生成的 ServerInterface（路由与类型见 gen.go）。
type Server struct {
	Auth            *service.AuthService
	Users           *service.UserService
	Projects        *service.ProjectService
	Modules         *service.ModuleService
	Cases           *service.CaseService
	Plans           *service.PlanService
	Generations     *service.GenerationService
	AgentEvents     *service.AgentEventService
	Agents          *service.AgentService
	Sessions        *service.AgentSessionService
	Runs            *service.AgentRunService
	Instructions    *service.AgentInstructionService
	Actions         *service.PendingActionService
	Files           *service.SessionFileService
	CaseDesigner    *service.CaseDesignerService
	OnActionDecided func(int64)
	OnRunCancel     func(int64)
	OnRunCreated    func(int64)
	Attachments     *service.AttachmentService
	DefectDrafts    *service.DefectDraftService
	Defects         *service.DefectService
	// GitlabSync GitLab 双向同步服务（webhook 入向 + DefectService 出向持有同一实例；
	// nil=未配置，webhook 一律 401、出向不触发）
	GitlabSync *service.GitlabSyncService
	Envs       *service.EnvService
	// JobRoles 身份字典服务（严格模式：users.job_role 的合法取值集维护）
	JobRoles *service.JobRoleService
	// Knowledge 知识库服务（M5-1：目录树/文档 CRUD/三源检索；GenerationService 的
	// RAG 注入持有独立实例，本字段服务 HTTP 接口）
	Knowledge   *service.KnowledgeService
	Skills      *service.SkillsService
	Evaluations *service.EvaluationService
	Iterations  *service.IterationService
	Vault       *service.VaultService
	Workers     *service.WorkerService
	Watchplans  *service.WatchPlanService
	Audit       *service.AuditService
	// Dashboards 度量看板服务（M5-2：三 section 纯读聚合）
	Dashboards *service.DashboardService
	// Settings 系统集成配置服务（M6：settings KV 读写 + 保存后 AI/飞书/GitLab 客户端热重建；
	// GET/PATCH /integrations 仅全局管理员）
	Settings *service.SettingsService
	// CodeAnalyses AI 代码分析服务（M7：发起/轮询/重新分析/删除 + HTML 报告渲染；
	// GitLab 出向客户端与 AI Provider 均来自集成 Holder，未配置时发起 400）
	CodeAnalyses *service.CodeAnalysisService
	// CodeDims 代码分析维度字典服务（M7 页面设置，admin-only CRUD）
	CodeDims *service.AnalysisDimService
	// LarkAuth Lark OAuth 登录服务（凭据取自 settings 飞书配置、回调地址取自 config；
	// 未配置时登录页按钮隐藏、start 端点 404）
	LarkAuth *service.LarkAuthService
}

// internalError 统一记录并返回 500，避免内部错误细节外泄。
func (s *Server) internalError(c *gin.Context, err error) {
	slog.Error("接口内部错误", "err", err, "method", c.Request.Method, "path", c.Request.URL.Path)
	c.AbortWithStatusJSON(500, Error{Message: "服务器内部错误"})
}
