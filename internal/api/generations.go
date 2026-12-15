package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 生成会话接口（M2-3）：权限在 service 层判定（GenerationService.authorize，业务数据矩阵——
// 读=任意项目成员；写/删=project_manager+tester），handler 只做参数解析、审计动作与错误映射。
// 飞书来源的两类失败在 handler 特判：凭据未配置（service 包 ErrInvalidArgument）→ 400；
// 拉取失败（ErrFeishuFetch）→ 502。

// respondGenerationError 生成会话接口统一错误映射：Figma 错误使用固定文案，
// 避免将可能包含上游敏感信息的错误正文返回给项目用户或写入未脱敏日志。
func respondGenerationError(c *gin.Context, s *Server, err error) {
	if errors.Is(err, service.ErrFeishuFetch) {
		c.JSON(http.StatusBadGateway, Error{Message: err.Error()})
		return
	}
	if errors.Is(err, figma.ErrDesignTooLarge) {
		c.JSON(http.StatusRequestEntityTooLarge, Error{Message: "Figma 设计文本或截图过大"})
		return
	}
	if errors.Is(err, figma.ErrMCPIncompatible) {
		c.JSON(http.StatusBadRequest, Error{Message: "Figma MCP 工具不兼容"})
		return
	}
	if errors.Is(err, figma.ErrInvalidDesign) {
		c.JSON(http.StatusBadRequest, Error{Message: "Figma 设计 URL 或内容无法处理"})
		return
	}
	if errors.Is(err, figma.ErrMCPUnavailable) {
		c.JSON(http.StatusBadGateway, Error{Message: "Figma MCP 不可用或响应异常"})
		return
	}
	if !respondServiceError(c, err) {
		s.internalError(c, err)
	}
}

// generationInfoOf 会话基本信息 → API 模型。
func generationInfoOf(g *store.AIGenerationSession) GenerationInfo {
	out := GenerationInfo{
		Id: store.ID(g.ID), ProjectId: store.ID(g.ProjectID), CreatedBy: store.ID(g.CreatedBy),
		PrdSource: GenerationSource(g.PRDSource), PrdRef: g.PRDRef,
		Status: GenerationStatus(g.Status), ProviderType: g.ProviderType, Model: g.Model,
		Error: g.Error, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt,
	}
	if g.ModelID != nil {
		modelID := store.ID(*g.ModelID)
		out.ModelId = &modelID
	}
	return out
}

// planItemInfoOf 计划行 → API 模型。
func planItemInfoOf(p *store.AIPlanItem) PlanItemInfo {
	return PlanItemInfo{
		Id: store.ID(p.ID), SessionId: store.ID(p.SessionID),
		ModuleName: p.ModuleName, Scope: p.Scope,
		Priority: CasePriority(p.Priority), Notes: p.Notes, Adopted: p.Adopted,
		CreatedAt: p.CreatedAt,
	}
}

// caseDraftInfoOf 草稿 → API 模型（caseNo 为采纳后创建的正式用例编号，无则不输出）。
func caseDraftInfoOf(d store.AICaseDraft, caseNo string) CaseDraftInfo {
	info := CaseDraftInfo{
		Id: store.ID(d.ID), SessionId: store.ID(d.SessionID), PlanItemId: store.ID(d.PlanItemID),
		Title: d.Title, Precondition: d.Precondition, Priority: CasePriority(d.Priority),
		Tags: []string(d.Tags), Steps: d.Steps, Adopted: d.Adopted,
		AdoptedCaseId: nil, CreatedAt: d.CreatedAt,
	}
	if d.AdoptedCaseID != nil {
		id := store.ID(*d.AdoptedCaseID)
		info.AdoptedCaseId = &id
	}
	if caseNo != "" {
		info.CaseNo = &caseNo
	}
	return info
}

// generationDetailOf 会话详情 → API 模型（GenerationDetail 由 allOf 平铺生成，
// 字段与 GenerationInfo 一致 + plan_items / case_drafts；草稿附带正式用例编号）。
func generationDetailOf(d *service.GenerationDetail) GenerationDetail {
	info := generationInfoOf(&d.Session)
	out := GenerationDetail{
		Id: info.Id, ProjectId: info.ProjectId, CreatedBy: info.CreatedBy,
		PrdSource: info.PrdSource, PrdRef: info.PrdRef, Status: info.Status,
		ProviderType: info.ProviderType, Model: info.Model, ModelId: info.ModelId, Error: info.Error,
		CreatedAt: info.CreatedAt, UpdatedAt: info.UpdatedAt,
		PlanItems:  make([]PlanItemInfo, 0, len(d.PlanItems)),
		CaseDrafts: make([]CaseDraftInfo, 0, len(d.CaseDrafts)),
	}
	if d.Design != nil {
		out.Design = &GenerationDesignInfo{
			DesignRef: d.Design.DesignRef, FileKey: d.Design.FileKey, NodeId: d.Design.NodeID,
			Content: d.Design.Content, Mime: d.Design.ScreenshotMIME, CreatedAt: d.Design.CreatedAt,
		}
	}
	for i := range d.PlanItems {
		out.PlanItems = append(out.PlanItems, planItemInfoOf(&d.PlanItems[i]))
	}
	for i := range d.CaseDrafts {
		out.CaseDrafts = append(out.CaseDrafts, caseDraftInfoOf(d.CaseDrafts[i], d.CaseNos[d.CaseDrafts[i].ID]))
	}
	return out
}

// parseSessionID 解析路径中的会话 ID（非法 400）。
func parseSessionID(c *gin.Context) (int64, bool) {
	sessionID, err := store.ParseID(c.Param("sessionId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "会话 ID 格式非法"})
		return 0, false
	}
	return sessionID, true
}

// CreateGeneration POST /api/v1/projects/{projectId}/generations：发起生成（同步生成计划，
// 返回时已为 plan_review 或 failed——failed 时 error 字段说明原因）。
func (s *Server) CreateGeneration(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req CreateGenerationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	source := service.PRDSource(req.Source)
	if source != service.PRDSourceNone {
		source, err = service.ValidatePRDSource(string(req.Source))
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
			return
		}
	}
	in := service.GenerationInput{Source: source}
	if req.ModelId != nil {
		modelID, err := store.ParseID(req.ModelId.String())
		if err != nil || modelID < 1 {
			c.JSON(http.StatusBadRequest, Error{Message: "model_id 必须是大于等于 1 的十进制 ID 字符串；缺省表示使用默认模型"})
			return
		}
		in.ModelID = modelID
	}
	if req.Ref != nil {
		in.Ref = *req.Ref
	}
	if req.Content != nil {
		in.Content = *req.Content
	}
	if req.DesignRef != nil {
		in.DesignRef = *req.DesignRef
	}
	detail, err := s.Generations.CreateGeneration(c.Request.Context(), middleware.GetIdentity(c), projectID, in)
	if err != nil {
		respondGenerationError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, generationDetailOf(detail))
}

// ListGenerations GET /api/v1/projects/{projectId}/generations：会话列表（倒序）。
func (s *Server) ListGenerations(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	items, err := s.Generations.ListGenerations(middleware.GetIdentity(c), projectID)
	if err != nil {
		respondGenerationError(c, s, err)
		return
	}
	out := make([]GenerationInfo, 0, len(items))
	for i := range items {
		out = append(out, generationInfoOf(&items[i]))
	}
	c.JSON(http.StatusOK, out)
}

// GetGeneration GET /api/v1/generations/{sessionId}：会话详情（计划行 + 草稿）。
func (s *Server) GetGeneration(c *gin.Context, sessionId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	sessionID, ok := parseSessionID(c)
	if !ok {
		return
	}
	detail, err := s.Generations.GetGeneration(middleware.GetIdentity(c), sessionID)
	if err != nil {
		respondGenerationError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, generationDetailOf(detail))
}

// DeleteGeneration DELETE /api/v1/generations/{sessionId}：删除会话（级联删计划行与草稿）。
func (s *Server) DeleteGeneration(c *gin.Context, sessionId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	sessionID, ok := parseSessionID(c)
	if !ok {
		return
	}
	if err := s.Generations.DeleteGeneration(middleware.GetIdentity(c), sessionID); err != nil {
		respondGenerationError(c, s, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// UpdatePlanItem PATCH /api/v1/generations/{sessionId}/plan-items/{itemId}：勾选计划行。
func (s *Server) UpdatePlanItem(c *gin.Context, sessionId string, itemId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	sessionID, ok := parseSessionID(c)
	if !ok {
		return
	}
	itemID, err := store.ParseID(itemId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "计划行 ID 格式非法"})
		return
	}
	var req UpdatePlanItemRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	item, err := s.Generations.UpdatePlanItem(middleware.GetIdentity(c), sessionID, itemID, req.Adopted)
	if err != nil {
		respondGenerationError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, planItemInfoOf(item))
}

// GenerateCases POST /api/v1/generations/{sessionId}/generate-cases：基于已采纳计划行生成草稿。
func (s *Server) GenerateCases(c *gin.Context, sessionId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	sessionID, ok := parseSessionID(c)
	if !ok {
		return
	}
	detail, err := s.Generations.GenerateCases(c.Request.Context(), middleware.GetIdentity(c), sessionID)
	if err != nil {
		respondGenerationError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, generationDetailOf(detail))
}

// UpdateCaseDraft PATCH /api/v1/generations/{sessionId}/case-drafts/{draftId}：采纳（建正式用例）
// 或拒绝草稿；审计动作按决策细分（draft.adopt / draft.reject）。
func (s *Server) UpdateCaseDraft(c *gin.Context, sessionId string, draftId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	sessionID, ok := parseSessionID(c)
	if !ok {
		return
	}
	draftID, err := store.ParseID(draftId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "草稿 ID 格式非法"})
		return
	}
	var req UpdateCaseDraftRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	dec := service.DraftDecision{Adopted: req.Adopted}
	if req.ModuleId != nil {
		dec.ModuleID = int64(*req.ModuleId)
	}
	if req.Adopted && dec.ModuleID == 0 {
		// 采纳必填 module_id（建用例需归属模块）——在请求侧即拒绝，给出直白提示
		c.JSON(http.StatusBadRequest, Error{Message: "采纳草稿时 module_id 必填（正式用例需归属模块）"})
		return
	}
	if req.Adopted {
		middleware.SetAuditAction(c, "draft.adopt")
	} else {
		middleware.SetAuditAction(c, "draft.reject")
	}
	result, err := s.Generations.UpdateCaseDraft(middleware.GetIdentity(c), sessionID, draftID, dec)
	if err != nil {
		respondGenerationError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, caseDraftInfoOf(result.Draft, result.CaseNo))
}

// RegenerateGeneration POST /api/v1/generations/{sessionId}/regenerate：整批重生成
// （target=plan / cases）；审计动作按目标细分（generation.regenerate_plan / _cases）。
func (s *Server) RegenerateGeneration(c *gin.Context, sessionId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	sessionID, ok := parseSessionID(c)
	if !ok {
		return
	}
	var req RegenerateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	target := string(req.Target)
	switch target {
	case service.RegenerateTargetPlan:
		middleware.SetAuditAction(c, "generation.regenerate_plan")
	case service.RegenerateTargetCases:
		middleware.SetAuditAction(c, "generation.regenerate_cases")
	}
	detail, err := s.Generations.Regenerate(c.Request.Context(), middleware.GetIdentity(c), sessionID, target)
	if err != nil {
		respondGenerationError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, generationDetailOf(detail))
}
