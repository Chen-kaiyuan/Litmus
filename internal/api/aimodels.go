package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func aiModelInfoOf(model *service.AIModelView) AIModelInfo {
	return AIModelInfo{
		Id: store.ID(model.ID), ApiFormat: model.APIFormat, ModelId: model.ModelID,
		DisplayName: model.DisplayName, BaseUrl: model.BaseURL, ApiKey: model.APIKey,
		Temperature: model.Temperature, VisionEnabled: model.VisionEnabled,
		Enabled: model.Enabled, IsDefault: model.IsDefault,
		CreatedAt: model.CreatedAt, UpdatedAt: model.UpdatedAt,
	}
}

// ListAIModels GET /api/v1/ai-models：全量模型管理列表（仅全局管理员）。
func (s *Server) ListAIModels(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	models, err := s.Settings.ListAIModels(middleware.GetIdentity(c))
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]AIModelInfo, 0, len(models))
	for i := range models {
		out = append(out, aiModelInfoOf(&models[i]))
	}
	c.JSON(http.StatusOK, out)
}

// CreateAIModel POST /api/v1/ai-models：创建并热发布模型（仅全局管理员）。
func (s *Server) CreateAIModel(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreateAIModelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	var displayName string
	if req.DisplayName != nil {
		displayName = *req.DisplayName
	}
	model, err := s.Settings.CreateAIModel(middleware.GetIdentity(c), service.AIModelInput{
		APIFormat: req.ApiFormat, ModelID: req.ModelId, DisplayName: displayName,
		BaseURL: req.BaseUrl, APIKey: req.ApiKey, Temperature: req.Temperature,
		VisionEnabled: req.VisionEnabled, Enabled: req.Enabled,
	})
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusCreated, aiModelInfoOf(model))
}

// UpdateAIModel PATCH /api/v1/ai-models/{modelId}：更新模型并热重建。
func (s *Server) UpdateAIModel(c *gin.Context, modelId Id) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req UpdateAIModelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	patch := service.AIModelPatch{
		APIFormat: req.ApiFormat, ModelID: req.ModelId, DisplayName: req.DisplayName,
		BaseURL: req.BaseUrl, APIKey: req.ApiKey, Temperature: req.Temperature,
		VisionEnabled: req.VisionEnabled, Enabled: req.Enabled,
	}
	if patch.APIFormat == nil && patch.ModelID == nil && patch.DisplayName == nil && patch.BaseURL == nil &&
		patch.APIKey == nil && patch.Temperature == nil && patch.VisionEnabled == nil && patch.Enabled == nil {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供一个模型配置字段"})
		return
	}
	model, err := s.Settings.UpdateAIModel(middleware.GetIdentity(c), int64(modelId), patch)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, aiModelInfoOf(model))
}

// DeleteAIModel DELETE /api/v1/ai-models/{modelId}：删除未被引用且非默认的模型。
func (s *Server) DeleteAIModel(c *gin.Context, modelId Id) {
	if !middleware.RequireIdentity(c) {
		return
	}
	if err := s.Settings.DeleteAIModel(middleware.GetIdentity(c), int64(modelId)); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

// SetDefaultAIModel POST /api/v1/ai-models/{modelId}/default：设置唯一默认启用模型。
func (s *Server) SetDefaultAIModel(c *gin.Context, modelId Id) {
	if !middleware.RequireIdentity(c) {
		return
	}
	if err := s.Settings.SetDefaultAIModel(middleware.GetIdentity(c), int64(modelId)); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

// TestAIModelCandidate POST /api/v1/ai-models/test：真实测试未保存候选配置。
func (s *Server) TestAIModelCandidate(c *gin.Context) {
	s.testAIModel(c, 0)
}

// TestSavedAIModel POST /api/v1/ai-models/{modelId}/test：测试已保存模型，可复用原密钥。
func (s *Server) TestSavedAIModel(c *gin.Context, modelId Id) {
	s.testAIModel(c, int64(modelId))
}

func (s *Server) testAIModel(c *gin.Context, savedModelID int64) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req TestAIModelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.AIModelInput{APIFormat: req.ApiFormat, ModelID: req.ModelId, BaseURL: req.BaseUrl}
	if req.DisplayName != nil {
		in.DisplayName = *req.DisplayName
	}
	if req.ApiKey != nil {
		in.APIKey = *req.ApiKey
	}
	if req.Temperature != nil {
		in.Temperature = *req.Temperature
	}
	if err := s.Settings.TestAIModel(middleware.GetIdentity(c), savedModelID, in); err != nil {
		if !respondServiceError(c, err) {
			// 上游错误可能含响应摘要；统一返回固定文案，避免密钥进入响应或内部错误日志。
			c.JSON(http.StatusBadGateway, Error{Message: "AI 模型连接测试失败"})
		}
		return
	}
	c.Status(http.StatusNoContent)
}

// GetGenerationOptions GET /api/v1/generation-options：登录用户读取安全生成选项。
func (s *Server) GetGenerationOptions(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	options, err := s.Settings.GenerationOptions(middleware.GetIdentity(c))
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := GenerationOptions{Models: make([]AIModelOption, 0, len(options.Models)), FigmaMcpEnabled: options.FigmaMCPEnabled}
	for _, model := range options.Models {
		out.Models = append(out.Models, AIModelOption{
			Id: store.ID(model.ID), DisplayName: model.DisplayName, ModelId: model.ModelID,
			IsDefault: model.IsDefault, VisionEnabled: model.VisionEnabled,
		})
	}
	c.JSON(http.StatusOK, out)
}
