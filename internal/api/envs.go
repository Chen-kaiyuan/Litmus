package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 环境管理接口（M3-3）：权限在 service 层判定（EnvService.loadEnvForAuth 环境矩阵——
// 读=全局管理员/创建者/任一关联项目成员；写=全局管理员/创建者/任一关联项目经理），
// handler 只做参数解析与错误映射。
// 脱敏铁律：任何响应不携带敏感明文——service 层 EnvVarView.Value 已脱敏（敏感=****），
// value_cipher 不出 service 层。

// parseEnvID 解析路径中的环境 ID（非法 400）。
func parseEnvID(c *gin.Context) (int64, bool) {
	envID, err := store.ParseID(c.Param("envId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "环境 ID 格式非法"})
		return 0, false
	}
	return envID, true
}

// respondEnvError 环境接口统一错误映射（业务错误骨架）。
func respondEnvError(c *gin.Context, s *Server, err error) {
	if !respondServiceError(c, err) {
		s.internalError(c, err)
	}
}

// envInfoOf 环境基本信息 + 统计 → API 模型。
func envInfoOf(e *store.Env, projectCount, varCount int64) EnvInfo {
	return EnvInfo{
		Id: store.ID(e.ID), Name: e.Name, Description: e.Description,
		Status: EnvStatus(e.Status), CreatedBy: store.ID(e.CreatedBy),
		CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt,
		ProjectCount: int(projectCount), VarCount: int(varCount),
	}
}

// envVarInfoOf 变量视图 → API 模型（Value 已由 service 脱敏：敏感=****，非敏感=明文）。
func envVarInfoOf(v service.EnvVarView) EnvVarInfo {
	return EnvVarInfo{
		Id: store.ID(v.Var.ID), EnvId: store.ID(v.Var.EnvID), Key: v.Var.Key, Value: v.Value,
		IsSensitive: v.Var.IsSensitive, Remark: v.Var.Remark,
		CreatedAt: v.Var.CreatedAt, UpdatedAt: v.Var.UpdatedAt,
	}
}

// envProjectInfoOf 关联项目视图 → API 模型。
func envProjectInfoOf(p service.EnvProjectView) EnvProjectInfo {
	return EnvProjectInfo{
		ProjectId: store.ID(p.Link.ProjectID), ProjectName: p.ProjectName, CreatedAt: p.Link.CreatedAt,
	}
}

// envDetailOf 环境详情 → API 模型（统计由详情元素现算：关联项目数/变量数）。
func envDetailOf(d *service.EnvDetail) EnvDetail {
	info := envInfoOf(&d.Env, int64(len(d.Projects)), int64(len(d.Vars)))
	return EnvDetail{
		Id: info.Id, Name: info.Name, Description: info.Description, Status: info.Status,
		CreatedBy: info.CreatedBy, CreatedAt: info.CreatedAt, UpdatedAt: info.UpdatedAt,
		ProjectCount: info.ProjectCount, VarCount: info.VarCount,
		Vars: func() []EnvVarInfo {
			out := make([]EnvVarInfo, 0, len(d.Vars))
			for i := range d.Vars {
				out = append(out, envVarInfoOf(d.Vars[i]))
			}
			return out
		}(),
		Projects: func() []EnvProjectInfo {
			out := make([]EnvProjectInfo, 0, len(d.Projects))
			for i := range d.Projects {
				out = append(out, envProjectInfoOf(d.Projects[i]))
			}
			return out
		}(),
	}
}

// CreateEnv POST /api/v1/envs：创建环境（初始 enabled；name 全局唯一）。
func (s *Server) CreateEnv(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreateEnvRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.EnvInput{Name: req.Name} // 空名由 service 校验拒绝（400）
	if req.Description != nil {
		in.Description = *req.Description
	}
	detail, err := s.Envs.CreateEnv(middleware.GetIdentity(c), in)
	if err != nil {
		respondEnvError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, envDetailOf(detail))
}

// ListEnvs GET /api/v1/envs：环境列表（全局管理员看全部，普通用户看自己可见的）。
func (s *Server) ListEnvs(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	summaries, err := s.Envs.ListEnvs(middleware.GetIdentity(c))
	if err != nil {
		respondEnvError(c, s, err)
		return
	}
	out := make([]EnvInfo, 0, len(summaries))
	for i := range summaries {
		out = append(out, envInfoOf(&summaries[i].Env, summaries[i].ProjectCount, summaries[i].VarCount))
	}
	c.JSON(http.StatusOK, out)
}

// GetEnv GET /api/v1/envs/{envId}：环境详情（变量脱敏 + 关联项目）。
func (s *Server) GetEnv(c *gin.Context, envId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	envID, ok := parseEnvID(c)
	if !ok {
		return
	}
	detail, err := s.Envs.GetEnv(middleware.GetIdentity(c), envID)
	if err != nil {
		respondEnvError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, envDetailOf(detail))
}

// UpdateEnv PATCH /api/v1/envs/{envId}：改环境名/描述/状态（status 仅标识）。
func (s *Server) UpdateEnv(c *gin.Context, envId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	envID, ok := parseEnvID(c)
	if !ok {
		return
	}
	var req UpdateEnvRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	p := service.EnvPatch{Name: req.Name, Description: req.Description}
	if req.Status != nil {
		st := string(*req.Status)
		p.Status = &st
	}
	if p.Name == nil && p.Description == nil && p.Status == nil {
		c.JSON(http.StatusBadRequest, Error{Message: "未提供任何要修改的字段"})
		return
	}
	detail, err := s.Envs.UpdateEnv(middleware.GetIdentity(c), envID, p)
	if err != nil {
		respondEnvError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, envDetailOf(detail))
}

// DeleteEnv DELETE /api/v1/envs/{envId}：删除环境（级联删变量与关联）。
func (s *Server) DeleteEnv(c *gin.Context, envId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	envID, ok := parseEnvID(c)
	if !ok {
		return
	}
	if err := s.Envs.DeleteEnv(middleware.GetIdentity(c), envID); err != nil {
		respondEnvError(c, s, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// CreateEnvVar POST /api/v1/envs/{envId}/vars：创建变量（敏感值加密落库，返回脱敏值；
// 未配置加密密钥 → 400 提示配置 LITMUS_ENCRYPTION_KEY）。
func (s *Server) CreateEnvVar(c *gin.Context, envId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	envID, ok := parseEnvID(c)
	if !ok {
		return
	}
	var req CreateEnvVarRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.EnvVarInput{Key: req.Key, Value: req.Value} // key/value 合法性由 service 校验
	if req.IsSensitive != nil {
		in.IsSensitive = *req.IsSensitive
	}
	if req.Remark != nil {
		in.Remark = *req.Remark
	}
	view, err := s.Envs.CreateEnvVar(middleware.GetIdentity(c), envID, in)
	if err != nil {
		respondEnvError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, envVarInfoOf(*view))
}

// ListEnvVars GET /api/v1/envs/{envId}/vars：变量列表（脱敏）。
func (s *Server) ListEnvVars(c *gin.Context, envId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	envID, ok := parseEnvID(c)
	if !ok {
		return
	}
	vars, err := s.Envs.ListEnvVars(middleware.GetIdentity(c), envID)
	if err != nil {
		respondEnvError(c, s, err)
		return
	}
	out := make([]EnvVarInfo, 0, len(vars))
	for i := range vars {
		out = append(out, envVarInfoOf(vars[i]))
	}
	c.JSON(http.StatusOK, out)
}

// DeleteEnvVar DELETE /api/v1/envs/{envId}/vars/{varId}：删除变量（修改变量=删旧建新）。
func (s *Server) DeleteEnvVar(c *gin.Context, envId string, varId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	envID, ok := parseEnvID(c)
	if !ok {
		return
	}
	varID, err := store.ParseID(varId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "变量 ID 格式非法"})
		return
	}
	if err := s.Envs.DeleteEnvVar(middleware.GetIdentity(c), envID, varID); err != nil {
		respondEnvError(c, s, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// LinkEnvProject POST /api/v1/envs/{envId}/projects/{projectId}：环境关联项目。
func (s *Server) LinkEnvProject(c *gin.Context, envId string, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	envID, ok := parseEnvID(c)
	if !ok {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	view, err := s.Envs.LinkEnvProject(middleware.GetIdentity(c), envID, projectID)
	if err != nil {
		respondEnvError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, envProjectInfoOf(*view))
}

// UnlinkEnvProject DELETE /api/v1/envs/{envId}/projects/{projectId}：解除项目关联。
func (s *Server) UnlinkEnvProject(c *gin.Context, envId string, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	envID, ok := parseEnvID(c)
	if !ok {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	if err := s.Envs.UnlinkEnvProject(middleware.GetIdentity(c), envID, projectID); err != nil {
		respondEnvError(c, s, err)
		return
	}
	c.Status(http.StatusNoContent)
}
