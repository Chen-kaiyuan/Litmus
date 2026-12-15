package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 模块树接口：权限在 service 层判定（ModuleService.authorizeModule，业务数据矩阵——
// 读=任意项目成员；写/删=project_manager+tester，与用例写角色一致），handler 只做参数解析与错误映射。

func moduleInfoOf(m *store.Module) ModuleInfo {
	info := ModuleInfo{
		Id: store.ID(m.ID), ProjectId: store.ID(m.ProjectID), Name: m.Name, Path: m.Path,
		CreatedBy: store.ID(m.CreatedBy), CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
	if m.ParentID != nil {
		pid := store.ID(*m.ParentID)
		info.ParentId = &pid
	}
	return info
}

// CreateModule POST /api/v1/projects/{projectId}/modules：创建模块（parent_id 缺省为根模块）。
func (s *Server) CreateModule(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req CreateModuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	var parentID *int64
	if req.ParentId != nil {
		v := int64(*req.ParentId)
		parentID = &v
	}
	module, err := s.Modules.CreateModule(middleware.GetIdentity(c), projectID, req.Name, parentID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusCreated, moduleInfoOf(module))
}

// ListModules GET /api/v1/projects/{projectId}/modules：平铺列表（前端组树）。
func (s *Server) ListModules(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	modules, err := s.Modules.ListModules(middleware.GetIdentity(c), projectID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]ModuleInfo, 0, len(modules))
	for i := range modules {
		out = append(out, moduleInfoOf(&modules[i]))
	}
	c.JSON(http.StatusOK, out)
}

// UpdateModule PATCH /api/v1/modules/{moduleId}：改名或移动（整棵子树 path 重算）。
// parent_id 三态：缺省不移动；显式 null 移回根级；传 ID 移到指定父模块。
func (s *Server) UpdateModule(c *gin.Context, moduleId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	moduleID, err := store.ParseID(moduleId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "模块 ID 格式非法"})
		return
	}
	var req UpdateModuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	parentProvided := req.ParentId.IsSpecified()
	if req.Name == nil && !parentProvided {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供 name / parent_id 之一"})
		return
	}
	var parentID *int64 // parentProvided 且非 null 时为目标父模块；显式 null 时保持 nil（移回根级）
	if parentProvided && !req.ParentId.IsNull() {
		raw, err := req.ParentId.Get()
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
		v := int64(raw)
		parentID = &v
	}
	module, err := s.Modules.UpdateModule(middleware.GetIdentity(c), moduleID, req.Name, parentID, parentProvided)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, moduleInfoOf(module))
}

// DeleteModule DELETE /api/v1/modules/{moduleId}：删除（非空模块 409 拒绝）。
func (s *Server) DeleteModule(c *gin.Context, moduleId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	moduleID, err := store.ParseID(moduleId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "模块 ID 格式非法"})
		return
	}
	if err := s.Modules.DeleteModule(middleware.GetIdentity(c), moduleID); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}
