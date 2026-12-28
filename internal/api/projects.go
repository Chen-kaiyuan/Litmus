package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// respondServiceError 把 service 层权限/冲突类错误统一映射为标准错误响应，
// 未识别的错误返回 false 由调用方走 500。权限判定均在 service 层完成，handler 只做映射。
func respondServiceError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, service.ErrUnauthenticated):
		c.JSON(http.StatusUnauthorized, Error{Message: "登录状态已失效"})
	case errors.Is(err, service.ErrForbidden):
		c.JSON(http.StatusForbidden, Error{Message: "权限不足"})
	case errors.Is(err, service.ErrIdentityForbidden):
		// 身份权限不足（角色已放行但身份配置收窄），message 透出以区分两类 403
		c.JSON(http.StatusForbidden, Error{Message: err.Error()})
	case errors.Is(err, service.ErrNotFound):
		c.JSON(http.StatusNotFound, Error{Message: "资源不存在或无权访问"})
	case errors.Is(err, service.ErrConflict):
		c.JSON(http.StatusConflict, Error{Message: err.Error()})
	case errors.Is(err, service.ErrInvalidArgument):
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
	case errors.Is(err, service.ErrUnprocessable):
		c.JSON(http.StatusUnprocessableEntity, Error{Message: err.Error()})
	case errors.Is(err, service.ErrUnavailable):
		c.JSON(http.StatusServiceUnavailable, Error{Message: err.Error()})
	default:
		return false
	}
	return true
}

func projectInfoOf(p *store.Project) ProjectInfo {
	return ProjectInfo{
		Id: store.ID(p.ID), Name: p.Name, Code: p.Code,
		Description:     p.Description,
		ImpactEnds:      impactEndsOf(p.ImpactEnds),
		FeishuChatId:    p.FeishuChatID,
		GitlabProjectId: p.GitlabProjectID,
		CreatedBy:       store.ID(p.CreatedBy), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func (s *Server) projectView(p *store.Project) (ProjectInfo, error) {
	info := projectInfoOf(p)
	enabled, err := s.Projects.CaseDesignerEnabled(p.ID)
	info.CaseDesignerEnabled = enabled
	return info, err
}

// CreateProject POST /api/v1/projects：创建项目（仅全局管理员；code 缺省自动生成 P01/P02…）。
func (s *Server) CreateProject(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreateProjectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.Name == "" {
		c.JSON(http.StatusBadRequest, Error{Message: "项目名不能为空"})
		return
	}
	description := ""
	if req.Description != nil {
		description = *req.Description
	}
	code := ""
	if req.Code != nil {
		code = *req.Code
	}
	project, err := s.Projects.CreateProject(middleware.GetIdentity(c), req.Name, description, code)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	view, err := s.projectView(project)
	if err != nil {
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusCreated, view)
}

// ListProjects GET /api/v1/projects：项目列表（身份权限制：所有登录用户可见全部项目）。
func (s *Server) ListProjects(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projects, err := s.Projects.ListProjects(middleware.GetIdentity(c))
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]ProjectInfo, 0, len(projects))
	for i := range projects {
		view, err := s.projectView(&projects[i])
		if err != nil {
			s.internalError(c, err)
			return
		}
		out = append(out, view)
	}
	c.JSON(http.StatusOK, out)
}

// GetProject GET /api/v1/projects/{projectId}：项目详情（所有登录用户可见；不存在 404）。
func (s *Server) GetProject(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	project, err := s.Projects.GetProject(middleware.GetIdentity(c), projectID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	view, err := s.projectView(project)
	if err != nil {
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

// UpdateProject PATCH /api/v1/projects/{projectId}：改名称/描述/短码/影响端枚举/飞书群通知目标/
// GitLab 项目映射（仅全局管理员；impact_ends 为 M4-1 扩展字段，至少留一端；
// feishu_chat_id 为 M5-3 扩展字段、gitlab_project_id 为 M6 扩展字段：三态语义——
// 缺省不改 / null 清空 / 传值校验格式）。
func (s *Server) UpdateProject(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req UpdateProjectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.Name == nil && req.Description == nil && req.Code == nil && req.ImpactEnds == nil &&
		!req.FeishuChatId.IsSpecified() && !req.GitlabProjectId.IsSpecified() && req.CaseDesignerEnabled == nil {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供 name / description / code / impact_ends / feishu_chat_id / gitlab_project_id 之一"})
		return
	}
	var impactEnds []string // nil=未提供不改；非 nil 即替换（空数组由 service 拒绝）
	if req.ImpactEnds != nil {
		impactEnds = *req.ImpactEnds
	}
	// feishu_chat_id 三态（同 UpdateModule 的 parent_id 模式）：
	// 缺省不改 / 显式 null 清空（clear）/ 传值配置（service 校验 oc_ 前缀，空串 400）
	var feishuChatID *string
	if req.FeishuChatId.IsSpecified() && !req.FeishuChatId.IsNull() {
		v, err := req.FeishuChatId.Get()
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
		feishuChatID = &v
	}
	// gitlab_project_id 三态（M6，同 feishu_chat_id 模式）：
	// 缺省不改 / 显式 null 清空（clear，解除映射）/ 传值须正整数（service 校验）
	var gitlabProjectID *int64
	if req.GitlabProjectId.IsSpecified() && !req.GitlabProjectId.IsNull() {
		v, err := req.GitlabProjectId.Get()
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
		gitlabProjectID = &v
	}
	project, err := s.Projects.UpdateProjectWithDesigner(middleware.GetIdentity(c), projectID, req.Name, req.Description, req.Code, impactEnds, feishuChatID, req.FeishuChatId.IsNull(), gitlabProjectID, req.GitlabProjectId.IsNull(), req.CaseDesignerEnabled)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	view, err := s.projectView(project)
	if err != nil {
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

// DeleteProject DELETE /api/v1/projects/{projectId}：删除项目（级联删全部业务数据；仅全局管理员）。
func (s *Server) DeleteProject(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	if err := s.Projects.DeleteProject(middleware.GetIdentity(c), projectID); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}
