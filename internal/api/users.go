package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// CreateUser POST /api/v1/users：创建用户（仅全局管理员）。
func (s *Server) CreateUser(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.Username == "" || req.Password == nil || *req.Password == "" {
		c.JSON(http.StatusBadRequest, Error{Message: "用户名与密码不能为空"})
		return
	}
	displayName := ""
	if req.DisplayName != nil {
		displayName = *req.DisplayName
	}
	id := middleware.GetIdentity(c)
	user, err := s.Users.CreateUser(id, req.Username, *req.Password, displayName, req.JobRole)
	if err != nil {
		if errors.Is(err, service.ErrForbidden) {
			c.JSON(http.StatusForbidden, Error{Message: "仅全局管理员可管理用户"})
			return
		}
		if errors.Is(err, service.ErrUsernameTaken) {
			c.JSON(http.StatusConflict, Error{Message: err.Error()})
			return
		}
		if errors.Is(err, service.ErrInvalidArgument) {
			c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
			return
		}
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusCreated, userInfoOf(user))
}

// ListUsers GET /api/v1/users：query 提供=用户名/显示名前缀搜索（任何登录用户，
// 精简字段 UserBrief，≤20 条）；缺省=全量列表（管理员出 UserInfo，非管理员出 UserBrief——
// 项目成员制退役后，指派人选择/显示名解析需要全量用户简表）。
func (s *Server) ListUsers(c *gin.Context, params ListUsersParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	id := middleware.GetIdentity(c)
	if params.Query != nil {
		users, err := s.Users.SearchUsers(id, *params.Query)
		if err != nil {
			if !respondServiceError(c, err) {
				s.internalError(c, err)
			}
			return
		}
		out := make([]UserBrief, 0, len(users))
		for i := range users {
			out = append(out, userBriefOf(&users[i]))
		}
		c.JSON(http.StatusOK, out)
		return
	}
	users, err := s.Users.ListUsers(id)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	if id.IsAdmin {
		out := make([]UserInfo, 0, len(users))
		for _, u := range users {
			out = append(out, userInfoOf(&u))
		}
		c.JSON(http.StatusOK, out)
		return
	}
	out := make([]UserBrief, 0, len(users))
	for _, u := range users {
		out = append(out, userBriefOf(&u))
	}
	c.JSON(http.StatusOK, out)
}

// userBriefOf 用户精简视图（搜索场景：仅 id/username/display_name/job_role）。
func userBriefOf(u *store.User) UserBrief {
	return UserBrief{Id: store.ID(u.ID), Username: u.Username, DisplayName: u.DisplayName, JobRole: u.JobRole}
}

// UpdateUser PATCH /api/v1/users/{userId}：改显示名/身份 job_role/重置密码（仅全局管理员）。
// job_role 三态（同 UpdateProject 的 feishu_chat_id 模式）：
// 缺省不改 / 显式 null 清空 / 传值须非空且 ≤64 字符。
func (s *Server) UpdateUser(c *gin.Context, userId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	userID, err := store.ParseID(userId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用户 ID 格式非法"})
		return
	}
	var req UpdateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.DisplayName == nil && req.Password == nil && !req.JobRole.IsSpecified() {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供 display_name / job_role / password 之一"})
		return
	}
	if (req.DisplayName != nil && *req.DisplayName == "") || (req.Password != nil && *req.Password == "") {
		c.JSON(http.StatusBadRequest, Error{Message: "显示名与密码不能为空字符串"})
		return
	}
	// job_role 三态：缺省不改 / null 清空（clear）/ 传值配置（空串 400）
	var jobRole *string
	if req.JobRole.IsSpecified() && !req.JobRole.IsNull() {
		v, err := req.JobRole.Get()
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
		jobRole = &v
	}
	id := middleware.GetIdentity(c)
	user, err := s.Users.UpdateUser(id, userID, req.DisplayName, req.Password, jobRole, req.JobRole.IsNull())
	if err != nil {
		switch {
		case errors.Is(err, service.ErrForbidden):
			c.JSON(http.StatusForbidden, Error{Message: "仅全局管理员可管理用户"})
		case errors.Is(err, service.ErrNotFound):
			c.JSON(http.StatusNotFound, Error{Message: "用户不存在"})
		case errors.Is(err, service.ErrInvalidArgument):
			c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
		default:
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, userInfoOf(user))
}

// DeleteUser DELETE /api/v1/users/{userId}：删除用户（仅全局管理员；被数据引用 409 带明细；
// 禁删当前登录账号与最后一个管理员；成功时其全部会话一并注销，204）。
func (s *Server) DeleteUser(c *gin.Context, userId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	userID, err := store.ParseID(userId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用户 ID 格式非法"})
		return
	}
	if err := s.Users.DeleteUser(middleware.GetIdentity(c), userID); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}
