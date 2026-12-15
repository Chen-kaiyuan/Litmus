package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 身份字典管理接口（严格模式）：权限判定均在 service 层（RequireAdmin），
// handler 只做参数解析、错误映射（respondServiceError）与视图组装。

// jobRoleInfoOf 字典视图 → API 模型（Id 用 store.ID 字符串化，防 JS Number 精度丢失）。
// permissions 透出：NULL/空数组 → nil（JSON null = 不限制）；非空 → 数组。
func jobRoleInfoOf(v service.JobRoleView) JobRoleInfo {
	info := JobRoleInfo{
		Id: store.ID(v.Role.ID), Name: v.Role.Name, UserCount: int(v.UserCount),
		CreatedAt: v.Role.CreatedAt, UpdatedAt: v.Role.UpdatedAt,
	}
	if len(v.Role.Permissions) > 0 {
		perms := []string(v.Role.Permissions)
		info.Permissions = &perms
	}
	if v.Role.CreatedBy != nil {
		by := store.ID(*v.Role.CreatedBy)
		info.CreatedBy = &by
	}
	return info
}

// ListJobRoles GET /api/v1/job-roles：身份字典列表（仅全局管理员）。
func (s *Server) ListJobRoles(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	views, err := s.JobRoles.ListJobRoles(middleware.GetIdentity(c))
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]JobRoleInfo, 0, len(views))
	for _, v := range views {
		out = append(out, jobRoleInfoOf(v))
	}
	c.JSON(http.StatusOK, out)
}

// CreateJobRole POST /api/v1/job-roles：新增身份（仅全局管理员；撞名 409）。
func (s *Server) CreateJobRole(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreateJobRoleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.Name == "" {
		c.JSON(http.StatusBadRequest, Error{Message: "身份名不能为空"})
		return
	}
	role, err := s.JobRoles.CreateJobRole(middleware.GetIdentity(c), req.Name)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusCreated, jobRoleInfoOf(service.JobRoleView{Role: *role}))
}

// UpdateJobRole PATCH /api/v1/job-roles/{roleId}：身份改名/权限配置（仅全局管理员）。
// name / permissions 均可选但至少其一（否则 400）：
//   - name 传值（非空 ≤64）：改名并同步引用用户 job_role
//   - permissions 三态（同 users.go PATCH 的 job_role 模式）：传数组整体替换 /
//     显式 null 清空（回未配置=不限制，service 归一落 NULL）/ 省略不改
func (s *Server) UpdateJobRole(c *gin.Context, roleId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	roleID, err := store.ParseID(roleId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "身份 ID 格式非法"})
		return
	}
	var req UpdateJobRoleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.Name == nil && !req.Permissions.IsSpecified() {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供 name / permissions 之一"})
		return
	}
	if req.Name != nil && *req.Name == "" {
		c.JSON(http.StatusBadRequest, Error{Message: "身份名不能为空"})
		return
	}
	// permissions 三态：缺省不改 / null 清空（转空数组，service 归一落 NULL）/ 传数组替换
	var permissions *[]string
	if req.Permissions.IsSpecified() {
		if req.Permissions.IsNull() {
			empty := []string{}
			permissions = &empty
		} else {
			v, err := req.Permissions.Get()
			if err != nil {
				c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
				return
			}
			permissions = &v
		}
	}
	role, err := s.JobRoles.UpdateJobRole(middleware.GetIdentity(c), roleID, req.Name, permissions)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, jobRoleInfoOf(service.JobRoleView{Role: *role}))
}

// DeleteJobRole DELETE /api/v1/job-roles/{roleId}：删除身份（被用户引用 409 带使用人数）。
func (s *Server) DeleteJobRole(c *gin.Context, roleId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	roleID, err := store.ParseID(roleId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "身份 ID 格式非法"})
		return
	}
	if err := s.JobRoles.DeleteJobRole(middleware.GetIdentity(c), roleID); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}
