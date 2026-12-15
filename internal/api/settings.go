package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/oapi-codegen/nullable"

	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
)

// 系统集成配置接口（M6）：GET/PATCH /api/v1/integrations（仅全局管理员，权限在
// SettingsService 判定——同 users 管理域模式，handler 只做错误映射）。
// 敏感字段读恒脱敏（前 4 后 4 掩码，未配置 null），无明文回读；PATCH 保存后由
// service 触发 AI/飞书/GitLab 客户端热重建（即时生效）。

// integrationInfoOf service 脱敏视图 → API 视图。
func integrationInfoOf(v *service.IntegrationView) IntegrationInfo {
	info := IntegrationInfo{}
	info.Ai.BaseUrl = v.AI.BaseURL
	info.Ai.Model = v.AI.Model
	info.Ai.ApiKey = v.AI.APIKey
	info.Ai.Enabled = v.AI.Enabled
	info.Feishu.AppId = v.Feishu.AppID
	info.Feishu.AppSecret = v.Feishu.AppSecret
	info.Feishu.Enabled = v.Feishu.Enabled
	info.Gitlab.BaseUrl = v.Gitlab.BaseURL
	info.Gitlab.ApiToken = v.Gitlab.APIToken
	info.Gitlab.Enabled = v.Gitlab.Enabled
	info.FigmaMcp.Url = v.Figma.URL
	info.FigmaMcp.AccessToken = v.Figma.AccessToken
	info.FigmaMcp.Enabled = v.Figma.Enabled
	return info
}

// respondSettingsError 集成配置接口错误映射（403/400 透出文案，其余 500）。
func (s *Server) respondSettingsError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, service.ErrForbidden):
		c.JSON(http.StatusForbidden, Error{Message: "仅全局管理员可管理系统集成配置"})
	case errors.Is(err, service.ErrInvalidArgument):
		c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
	default:
		return false
	}
	return true
}

// GetIntegrations GET /api/v1/integrations：三组集成配置脱敏视图（未配置敏感字段为 null）。
func (s *Server) GetIntegrations(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	view, err := s.Settings.IntegrationView(middleware.GetIdentity(c))
	if err != nil {
		if !s.respondSettingsError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, integrationInfoOf(view))
}

// UpdateIntegrations PATCH /api/v1/integrations：修改集成配置并热重建。
// 敏感字段三态（nullable）：缺省/空串=不修改、null=清空（禁用）、传值=更新；
// 非敏感字段（*string）：缺省不修改、传值覆盖（含空串清空）。
func (s *Server) UpdateIntegrations(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req UpdateIntegrationsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	patch := integrationsPatchOf(&req)
	figmaTokenProvided := req.FigmaMcp != nil && req.FigmaMcp.AccessToken.IsSpecified()
	if patch.AI.BaseURL == nil && patch.AI.Model == nil && patch.AI.APIKey == nil &&
		patch.Feishu.AppID == nil && patch.Feishu.AppSecret == nil &&
		patch.Gitlab.BaseURL == nil && patch.Gitlab.APIToken == nil &&
		patch.Figma.URL == nil && patch.Figma.AccessToken == nil && !figmaTokenProvided {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供 ai / feishu / gitlab / figma_mcp 之一的配置字段"})
		return
	}
	view, err := s.Settings.UpdateIntegrations(middleware.GetIdentity(c), patch)
	if err != nil {
		if !s.respondSettingsError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, integrationInfoOf(view))
}

// integrationsPatchOf API 请求 → service 补丁：敏感 nullable 字段缺省/空串归并为不修改
// （nil），显式 null 与传值转为 *string（"" = 清空）。
func integrationsPatchOf(req *UpdateIntegrationsRequest) service.IntegrationsPatch {
	var patch service.IntegrationsPatch
	sensitive := func(f nullable.Nullable[string]) *string {
		if !f.IsSpecified() {
			return nil // 缺省：不修改
		}
		if f.IsNull() {
			v := "" // 显式 null：清空（禁用该集成）
			return &v
		}
		v, err := f.Get()
		if err != nil || v == "" {
			return nil // 空串与缺省同义：不修改
		}
		return &v
	}
	if req.Ai != nil {
		patch.AI.BaseURL = req.Ai.BaseUrl
		patch.AI.Model = req.Ai.Model
		patch.AI.APIKey = sensitive(req.Ai.ApiKey)
	}
	if req.Feishu != nil {
		patch.Feishu.AppID = req.Feishu.AppId
		patch.Feishu.AppSecret = sensitive(req.Feishu.AppSecret)
	}
	if req.Gitlab != nil {
		patch.Gitlab.BaseURL = req.Gitlab.BaseUrl
		patch.Gitlab.APIToken = sensitive(req.Gitlab.ApiToken)
	}
	if req.FigmaMcp != nil {
		patch.Figma.URL = req.FigmaMcp.Url
		patch.Figma.AccessToken = sensitive(req.FigmaMcp.AccessToken)
	}
	return patch
}

// TestFigmaMCPConnection POST /api/v1/integrations/figma_mcp/test：真实检查候选或已保存配置。
func (s *Server) TestFigmaMCPConnection(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req TestFigmaMCPRequest
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
	}
	var url, token string
	if req.Url != nil {
		url = *req.Url
	}
	if req.AccessToken != nil {
		token = *req.AccessToken
	}
	err := s.Settings.TestFigmaMCP(middleware.GetIdentity(c), url, token)
	if err == nil {
		c.Status(http.StatusNoContent)
		return
	}
	switch {
	case errors.Is(err, service.ErrForbidden):
		c.JSON(http.StatusForbidden, Error{Message: "仅全局管理员可测试系统集成连接"})
	case errors.Is(err, service.ErrInvalidArgument), errors.Is(err, figma.ErrMCPIncompatible):
		c.JSON(http.StatusBadRequest, Error{Message: "Figma MCP 配置非法或工具不兼容"})
	case errors.Is(err, figma.ErrMCPUnavailable):
		c.JSON(http.StatusBadGateway, Error{Message: "Figma MCP 连接测试失败"})
	default:
		s.internalError(c, err)
	}
}
