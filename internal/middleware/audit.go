package middleware

import (
	"log/slog"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 审计动作上下文键（SetAuditAction 使用，优先于路由映射）
const auditActionKey = "litmus_audit_action"

// routeActions 已知路由的语义化动作名（method + gin 路由模式 → action）。
// 登录/登出/PAT 创建吊销等重点动作在此语义化记录；未收录的请求降级为 "方法 路由模式"。
var routeActions = map[string]string{
	"GET /api/v1/health":                                                   "health.check",
	"POST /api/v1/auth/login":                                              "auth.login",
	"POST /api/v1/auth/logout":                                             "auth.logout",
	"GET /api/v1/auth/me":                                                  "auth.me",
	"POST /api/v1/pat":                                                     "pat.create",
	"GET /api/v1/pat":                                                      "pat.list",
	"DELETE /api/v1/pat/:id":                                               "pat.revoke",
	"POST /api/v1/users":                                                   "user.create",
	"GET /api/v1/users":                                                    "user.list",
	"PATCH /api/v1/users/:userId":                                          "user.update",
	"POST /api/v1/projects":                                                "project.create",
	"GET /api/v1/projects":                                                 "project.list",
	"GET /api/v1/projects/:projectId":                                      "project.get",
	"PATCH /api/v1/projects/:projectId":                                    "project.update",
	"DELETE /api/v1/projects/:projectId":                                   "project.delete",
	"POST /api/v1/projects/:projectId/members":                             "project.member.add",
	"GET /api/v1/projects/:projectId/members":                              "project.member.list",
	"PATCH /api/v1/projects/:projectId/members/:memberId":                  "project.member.update",
	"DELETE /api/v1/projects/:projectId/members/:memberId":                 "project.member.remove",
	"POST /api/v1/projects/:projectId/modules":                             "module.create",
	"GET /api/v1/projects/:projectId/modules":                              "module.list",
	"PATCH /api/v1/modules/:moduleId":                                      "module.update",
	"DELETE /api/v1/modules/:moduleId":                                     "module.delete",
	"POST /api/v1/projects/:projectId/cases":                               "case.create",
	"GET /api/v1/projects/:projectId/cases":                                "case.list",
	"GET /api/v1/cases/:caseId":                                            "case.get",
	"PATCH /api/v1/cases/:caseId":                                          "case.update",
	"DELETE /api/v1/cases/:caseId":                                         "case.delete",
	"GET /api/v1/cases/:caseId/versions":                                   "case.version.list",
	"GET /api/v1/cases/:caseId/versions/:version":                          "case.version.get",
	"GET /api/v1/cases/:caseId/versions/:version/diff":                     "case.version.diff",
	"POST /api/v1/cases/:caseId/restore":                                   "case.restore",
	"POST /api/v1/projects/:projectId/generations":                         "generation.create",
	"GET /api/v1/projects/:projectId/generations":                          "generation.list",
	"GET /api/v1/generations/:sessionId":                                   "generation.get",
	"DELETE /api/v1/generations/:sessionId":                                "generation.delete",
	"PATCH /api/v1/generations/:sessionId/plan-items/:itemId":              "plan_item.update",
	"POST /api/v1/generations/:sessionId/generate-cases":                   "cases.generate",
	"PATCH /api/v1/generations/:sessionId/case-drafts/:draftId":            "case_draft.update",
	"POST /api/v1/generations/:sessionId/regenerate":                       "generation.regenerate",
	"POST /api/v1/projects/:projectId/plans":                               "plan.create",
	"GET /api/v1/projects/:projectId/plans":                                "plan.list",
	"GET /api/v1/plans/:planId":                                            "plan.get",
	"PATCH /api/v1/plans/:planId":                                          "plan.update",
	"DELETE /api/v1/plans/:planId":                                         "plan.delete",
	"POST /api/v1/plans/:planId/items/:itemId/result":                      "plan.result.submit",
	"POST /api/v1/plans/:planId/items/:itemId/defect-draft":                "defect_draft.create",
	"GET /api/v1/plans/:planId/items/:itemId/attachments":                  "attachment.list",
	"GET /api/v1/projects/:projectId/defect-drafts":                        "defect_draft.list",
	"POST /api/v1/attachments":                                             "attachment.upload",
	"GET /api/v1/attachments/:id":                                          "attachment.download",
	"POST /api/v1/envs":                                                    "env.create",
	"GET /api/v1/envs":                                                     "env.list",
	"GET /api/v1/envs/:envId":                                              "env.get",
	"PATCH /api/v1/envs/:envId":                                            "env.update",
	"DELETE /api/v1/envs/:envId":                                           "env.delete",
	"POST /api/v1/envs/:envId/vars":                                        "env.var.create",
	"GET /api/v1/envs/:envId/vars":                                         "env.var.list",
	"DELETE /api/v1/envs/:envId/vars/:varId":                               "env.var.delete",
	"POST /api/v1/envs/:envId/projects/:projectId":                         "env.project.link",
	"DELETE /api/v1/envs/:envId/projects/:projectId":                       "env.project.unlink",
	"POST /api/v1/projects/:projectId/defects":                             "defect.create",
	"GET /api/v1/projects/:projectId/defects":                              "defect.list",
	"GET /api/v1/defects/:defectId":                                        "defect.get",
	"PATCH /api/v1/defects/:defectId":                                      "defect.update",
	"DELETE /api/v1/defects/:defectId":                                     "defect.delete",
	"POST /api/v1/defects/:defectId/comments":                              "defect.comment.create",
	"GET /api/v1/defects/:defectId/comments":                               "defect.comment.list",
	"POST /api/v1/defects/:defectId/case-links":                            "defect.link.create",
	"DELETE /api/v1/defects/:defectId/case-links/:linkId":                  "defect.link.delete",
	"POST /api/v1/defects/:defectId/ai-analysis":                           "ai.analysis",
	"GET /api/v1/defects/:defectId/ai-analyses":                            "ai.analysis.list",
	"POST /api/v1/defect-drafts/:draftId/convert":                          "draft.convert",
	"POST /api/v1/webhooks/gitlab":                                         "gitlab.webhook",
	"POST /api/v1/projects/:projectId/knowledge/nodes":                     "knowledge.node.create",
	"GET /api/v1/projects/:projectId/knowledge/nodes":                      "knowledge.node.list",
	"PATCH /api/v1/knowledge/nodes/:nodeId":                                "knowledge.node.update",
	"DELETE /api/v1/knowledge/nodes/:nodeId":                               "knowledge.node.delete",
	"POST /api/v1/projects/:projectId/knowledge/docs":                      "knowledge.doc.create",
	"GET /api/v1/projects/:projectId/knowledge/docs":                       "knowledge.doc.list",
	"GET /api/v1/knowledge/docs/:docId":                                    "knowledge.doc.get",
	"PATCH /api/v1/knowledge/docs/:docId":                                  "knowledge.doc.update",
	"DELETE /api/v1/knowledge/docs/:docId":                                 "knowledge.doc.delete",
	"GET /api/v1/knowledge/docs/:docId/versions":                           "knowledge.doc.version.list",
	"GET /api/v1/knowledge/docs/:docId/versions/:version":                  "knowledge.doc.version.get",
	"POST /api/v1/knowledge/docs/:docId/versions/:version/restore":         "knowledge.doc.restore",
	"GET /api/v1/projects/:projectId/knowledge/search":                     "knowledge.search",
	"GET /api/v1/projects/:projectId/dashboard":                            "dashboard.get",
	"POST /api/v1/projects/:projectId/code/analyses":                       "code.analysis.create",
	"GET /api/v1/projects/:projectId/code/analyses":                        "code.analysis.list",
	"GET /api/v1/projects/:projectId/code/analyses/:analysisId":            "code.analysis.get",
	"DELETE /api/v1/projects/:projectId/code/analyses/:analysisId":         "code.analysis.delete",
	"POST /api/v1/projects/:projectId/code/analyses/:analysisId/reanalyze": "code.analysis.reanalyze",
	"GET /api/v1/projects/:projectId/code/analyses/:analysisId/report":     "code.analysis.report",
	"GET /api/v1/code/dimensions":                                          "code.dimension.list",
	"POST /api/v1/code/dimensions":                                         "code.dimension.create",
	"PUT /api/v1/code/dimensions/:dimensionId":                             "code.dimension.update",
	"DELETE /api/v1/code/dimensions/:dimensionId":                          "code.dimension.delete",
	"POST /api/v1/mcp":                                                     "mcp.request",
}

// Audit 审计中间件：所有 /api/ 请求（含未命中路由的 404）落 audit_logs。
// source 取身份来源：web=session / api=PAT / 空=匿名；写入失败仅记日志，不影响已完成的响应。
// 挂载顺序需在 gin.Recovery 之外层（先 Use），panic 恢复后的 500 也能留痕。
func Audit(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		requestID := strings.TrimSpace(c.GetHeader("X-Request-ID"))
		if requestID == "" || len(requestID) > 128 {
			requestID = strconv.FormatInt(store.NewID(), 10)
		}
		c.Set("litmus_request_id", requestID)
		c.Writer.Header().Set("X-Request-ID", requestID)
		c.Next()

		if !strings.HasPrefix(c.Request.URL.Path, "/api/") {
			return
		}
		entry := store.AuditLog{
			Method:     c.Request.Method,
			Path:       c.Request.URL.Path,
			Action:     auditAction(c),
			StatusCode: c.Writer.Status(),
			ProjectID:  auditProjectID(c, db),
			RequestID:  requestID,
			IP:         c.ClientIP(),
			UserAgent:  c.Request.UserAgent(),
		}
		if id := GetIdentity(c); id != nil {
			uid := id.UserID
			entry.UserID = &uid
			entry.Source = id.Source
		}
		if err := db.Create(&entry).Error; err != nil {
			slog.Error("写入审计日志失败", "err", err, "method", entry.Method, "path", entry.Path)
		}
	}
}

func auditProjectID(c *gin.Context, db *gorm.DB) *int64 {
	if raw := c.Param("projectId"); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			var existingID int64
			if err := db.Table("projects").Select("id").Where("id = ?", id).Limit(1).Scan(&existingID).Error; err == nil && existingID == id {
				return &id
			}
			return nil
		}
	}
	parts := strings.Split(strings.Trim(c.Request.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "api" || parts[1] != "v1" {
		return nil
	}
	resource, rawID := parts[2], parts[3]
	if resource == "vault" && len(parts) >= 5 && parts[3] == "secrets" {
		resource, rawID = "vault_secrets", parts[4]
	}
	tables := map[string]string{"watch-plans": "watch_plans", "watch-runs": "watch_runs", "workers": "workers", "agents": "agents", "eval-sets": "eval_sets", "eval-runs": "eval_runs", "iteration-tasks": "iteration_tasks", "vault_secrets": "vault_secrets"}
	table := tables[resource]
	if table == "" {
		return nil
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		return nil
	}
	var projectID int64
	if err := db.Table(table).Select("project_id").Where("id = ?", id).Limit(1).Scan(&projectID).Error; err != nil || projectID <= 0 {
		return nil
	}
	return &projectID
}

// SetAuditAction 为请求设置语义化审计动作（优先于路由映射，供后续 MR 记录带上下文的动态动作）。
func SetAuditAction(c *gin.Context, action string) { c.Set(auditActionKey, action) }

// auditAction 解析请求的审计动作：显式设置 > 路由映射 > "方法 路由模式"。
func auditAction(c *gin.Context) string {
	if v, ok := c.Get(auditActionKey); ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	if a, ok := routeActions[c.Request.Method+" "+c.FullPath()]; ok {
		return a
	}
	pattern := c.FullPath()
	if pattern == "" {
		pattern = c.Request.URL.Path // 未命中路由的请求按实际路径记录
	}
	return strings.ToLower(c.Request.Method) + " " + pattern
}
