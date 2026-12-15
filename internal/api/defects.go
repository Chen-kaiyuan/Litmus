package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 缺陷域接口（M4-1 + M4-2）：权限在 service 层判定（DefectService，业务矩阵——
// 读=任意项目成员；创建+评论=manager+tester+developer；业务写（含 AI 分析触发）=manager+tester；
// 删除=manager；非成员 404 不泄露存在性），handler 只做参数解析与错误映射。
// 状态机（合法迁移表非法 409）、影响端枚举校验、草稿转正式与 AI 分析语义见 service/defects.go 文件头。

// respondDefectError 缺陷接口统一错误映射：AI 分析生成失败 500 带错误摘要，其余走业务错误骨架。
func respondDefectError(c *gin.Context, s *Server, err error) {
	if errors.Is(err, service.ErrDefectAnalysis) {
		c.JSON(http.StatusInternalServerError, Error{Message: err.Error()})
		return
	}
	if !respondServiceError(c, err) {
		s.internalError(c, err)
	}
}

// defectInfoOf 缺陷基本信息 → API 模型（tags/impact_ends 保证非 nil，避免 JSON 出 null）。
func defectInfoOf(d *store.Defect) DefectInfo {
	info := DefectInfo{
		Id: store.ID(d.ID), ProjectId: store.ID(d.ProjectID), Title: d.Title, Description: d.Description,
		Severity: DefectSeverity(d.Severity), Priority: DefectPriority(d.Priority),
		Status: DefectStatus(d.Status), Milestone: d.Milestone,
		Tags: tagsOf(d.Tags), ImpactEnds: impactEndsOf(d.ImpactEnds),
		CreatedBy: store.ID(d.CreatedBy), CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if d.AssigneeID != nil {
		v := store.ID(*d.AssigneeID)
		info.AssigneeId = &v
	}
	if d.GitlabIssueIid != nil {
		v := int(*d.GitlabIssueIid)
		info.GitlabIssueIid = &v
	}
	return info
}

// defectDetailOf 缺陷详情 → API 模型（链接含用例编号/标题；评论含作者名；空列表保证非 nil；
// latest_analysis 为最新一条 AI 分析全文，无记录为 null）。
func defectDetailOf(d *service.DefectDetail) DefectDetail {
	info := defectInfoOf(&d.Defect)
	detail := DefectDetail{
		Id: info.Id, ProjectId: info.ProjectId, Title: info.Title, Description: info.Description,
		Severity: info.Severity, Priority: info.Priority, Status: info.Status, AssigneeId: info.AssigneeId,
		Milestone: info.Milestone, Tags: info.Tags, ImpactEnds: info.ImpactEnds,
		GitlabIssueIid: info.GitlabIssueIid, CreatedBy: info.CreatedBy,
		CreatedAt: info.CreatedAt, UpdatedAt: info.UpdatedAt,
		CaseLinks: func() []DefectCaseLinkInfo {
			out := make([]DefectCaseLinkInfo, 0, len(d.Links))
			for i := range d.Links {
				out = append(out, defectCaseLinkInfoOf(d.Links[i]))
			}
			return out
		}(),
		Comments: func() []DefectCommentInfo {
			out := make([]DefectCommentInfo, 0, len(d.Comments))
			for i := range d.Comments {
				out = append(out, defectCommentInfoOf(d.Comments[i]))
			}
			return out
		}(),
	}
	if d.LatestAnalysis != nil {
		latest := defectAnalysisInfoOf(d.LatestAnalysis)
		detail.LatestAnalysis = &latest
	}
	return detail
}

// defectAnalysisInfoOf AI 缺陷分析 → API 模型（content_md 为 MD 存储源全文）。
func defectAnalysisInfoOf(a *store.DefectAIAnalysis) DefectAIAnalysisInfo {
	return DefectAIAnalysisInfo{
		Id: store.ID(a.ID), DefectId: store.ID(a.DefectID), ContentMd: a.ContentMD,
		ProviderType: a.ProviderType, Model: a.Model,
		CreatedBy: store.ID(a.CreatedBy), CreatedAt: a.CreatedAt,
	}
}

// defectCaseLinkInfoOf 关联链接视图 → API 模型。
func defectCaseLinkInfoOf(v service.DefectCaseLinkView) DefectCaseLinkInfo {
	return DefectCaseLinkInfo{
		Id: store.ID(v.Link.ID), DefectId: store.ID(v.Link.DefectID), CaseId: store.ID(v.Link.CaseID),
		CaseNo: v.CaseNo, CaseTitle: v.CaseTitle, LinkType: DefectCaseLinkType(v.Link.LinkType),
		CreatedBy: store.ID(v.Link.CreatedBy), CreatedAt: v.Link.CreatedAt,
	}
}

// defectCommentInfoOf 评论视图 → API 模型。
func defectCommentInfoOf(v service.DefectCommentView) DefectCommentInfo {
	info := DefectCommentInfo{
		Id: store.ID(v.Comment.ID), DefectId: store.ID(v.Comment.DefectID),
		Source: DefectCommentSource(v.Comment.Source), Content: v.Comment.Content,
		AuthorName: v.AuthorName, CreatedAt: v.Comment.CreatedAt,
	}
	if v.Comment.AuthorID != nil {
		author := store.ID(*v.Comment.AuthorID)
		info.AuthorId = &author
	}
	return info
}

// tagsOf 标签列表保证非 nil（JSON 序列化为 [] 而非 null）。
func tagsOf(tags store.TagList) []string {
	out := []string(tags)
	if out == nil {
		return []string{}
	}
	return out
}

// impactEndsOf 影响端列表保证非 nil（同 tagsOf）。
func impactEndsOf(ends store.ImpactEndList) []string {
	out := []string(ends)
	if out == nil {
		return []string{}
	}
	return out
}

// parseDefectID 解析路径中的缺陷 ID（非法 400）。
func parseDefectID(c *gin.Context) (int64, bool) {
	defectID, err := store.ParseID(c.Param("defectId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "缺陷 ID 格式非法"})
		return 0, false
	}
	return defectID, true
}

// CreateDefect POST /api/v1/projects/{projectId}/defects：创建缺陷（初始 open；
// 可带 discovered_case_id 一并建立发现自关联）。
func (s *Server) CreateDefect(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req CreateDefectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.DefectInput{
		Title: req.Title, Severity: string(req.Severity), Priority: string(req.Priority), // 合法性由 service 校验
	}
	if req.Description != nil {
		in.Description = *req.Description
	}
	if req.Milestone != nil {
		in.Milestone = *req.Milestone
	}
	if req.Tags != nil {
		in.Tags = *req.Tags
	}
	if req.ImpactEnds != nil {
		in.ImpactEnds = *req.ImpactEnds
	}
	if req.AssigneeId != nil {
		v := int64(*req.AssigneeId)
		in.AssigneeID = &v
	}
	if req.DiscoveredCaseId != nil {
		v := int64(*req.DiscoveredCaseId)
		in.DiscoveredCaseID = &v
	}
	detail, err := s.Defects.CreateDefect(middleware.GetIdentity(c), projectID, in)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, defectDetailOf(detail))
}

// ListDefects GET /api/v1/projects/{projectId}/defects：分页列表 + 过滤（+total）。
func (s *Server) ListDefects(c *gin.Context, projectId string, params ListDefectsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	q := service.DefectListQuery{}
	if params.Status != nil {
		q.Status = string(*params.Status)
	}
	if params.Severity != nil {
		q.Severity = string(*params.Severity)
	}
	if params.Keyword != nil {
		q.Keyword = *params.Keyword
	}
	if params.AssigneeId != nil {
		v := int64(*params.AssigneeId)
		q.AssigneeID = &v
	}
	if params.Limit != nil {
		q.Limit = *params.Limit
	}
	if params.Offset != nil {
		q.Offset = *params.Offset
	}
	defects, total, err := s.Defects.ListDefects(middleware.GetIdentity(c), projectID, q)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	out := DefectListResponse{
		Items: make([]DefectInfo, 0, len(defects)), Total: int(total),
	}
	for i := range defects {
		out.Items = append(out.Items, defectInfoOf(&defects[i]))
	}
	c.JSON(http.StatusOK, out)
}

// GetDefect GET /api/v1/defects/{defectId}：详情（关联用例/评论/影响端/gitlab iid）。
func (s *Server) GetDefect(c *gin.Context, defectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	detail, err := s.Defects.GetDefect(middleware.GetIdentity(c), defectID)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, defectDetailOf(detail))
}

// UpdateDefect PATCH /api/v1/defects/{defectId}：改字段（状态走合法迁移表，非法 409；
// assignee_id 三态：缺省不改 / 显式 null 清空 / 传值指派）。
func (s *Server) UpdateDefect(c *gin.Context, defectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	var req UpdateDefectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	p := service.DefectPatch{
		Title: req.Title, Description: req.Description, Milestone: req.Milestone,
	}
	if req.Severity != nil {
		p.Severity = new(string)
		*p.Severity = string(*req.Severity)
	}
	if req.Priority != nil {
		p.Priority = new(string)
		*p.Priority = string(*req.Priority)
	}
	if req.Status != nil {
		p.Status = new(string)
		*p.Status = string(*req.Status)
	}
	if req.Tags != nil {
		p.Tags = *req.Tags
	}
	if req.ImpactEnds != nil {
		p.ImpactEnds = *req.ImpactEnds
	}
	// assignee 三态：缺省不改（AssigneeSet=false）；显式 null 清空；传值指派
	if req.AssigneeId.IsSpecified() {
		p.AssigneeSet = true
		if !req.AssigneeId.IsNull() {
			raw, err := req.AssigneeId.Get()
			if err != nil {
				c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
				return
			}
			v := int64(raw)
			p.Assignee = &v
		}
	}
	if p.Title == nil && p.Description == nil && p.Severity == nil && p.Priority == nil && p.Status == nil &&
		p.Milestone == nil && p.Tags == nil && p.ImpactEnds == nil && !p.AssigneeSet {
		c.JSON(http.StatusBadRequest, Error{Message: "未提供任何要修改的字段"})
		return
	}
	detail, err := s.Defects.UpdateDefect(middleware.GetIdentity(c), defectID, p)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, defectDetailOf(detail))
}

// DeleteDefect DELETE /api/v1/defects/{defectId}：删除（级联删链接/评论/分析；仅 manager）。
func (s *Server) DeleteDefect(c *gin.Context, defectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	if err := s.Defects.DeleteDefect(middleware.GetIdentity(c), defectID); err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// CreateDefectComment POST /api/v1/defects/{defectId}/comments：发表评论（web 源）。
func (s *Server) CreateDefectComment(c *gin.Context, defectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	var req CreateDefectCommentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	view, err := s.Defects.CreateComment(middleware.GetIdentity(c), defectID, req.Content)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, defectCommentInfoOf(*view))
}

// ListDefectComments GET /api/v1/defects/{defectId}/comments：评论时间线（按创建顺序）。
func (s *Server) ListDefectComments(c *gin.Context, defectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	views, err := s.Defects.ListComments(middleware.GetIdentity(c), defectID)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	out := make([]DefectCommentInfo, 0, len(views))
	for i := range views {
		out = append(out, defectCommentInfoOf(views[i]))
	}
	c.JSON(http.StatusOK, out)
}

// CreateDefectCaseLink POST /api/v1/defects/{defectId}/case-links：建立关联
//（discovered=发现自 / regression=衍生回归；同 defect+case+type 唯一，重复 409）。
func (s *Server) CreateDefectCaseLink(c *gin.Context, defectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	var req CreateDefectCaseLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	view, err := s.Defects.CreateCaseLink(middleware.GetIdentity(c), defectID, int64(req.CaseId), string(req.LinkType))
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, defectCaseLinkInfoOf(*view))
}

// DeleteDefectCaseLink DELETE /api/v1/defects/{defectId}/case-links/{linkId}：解除关联。
func (s *Server) DeleteDefectCaseLink(c *gin.Context, defectId string, linkId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	linkID, err := store.ParseID(linkId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "关联 ID 格式非法"})
		return
	}
	if err := s.Defects.DeleteCaseLink(middleware.GetIdentity(c), defectID, linkID); err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ConvertDefectDraft POST /api/v1/defect-drafts/{draftId}/convert：草稿转正式缺陷
//（discovered 链接自动建立；severity/priority 缺省 S2/P2 可覆盖；转正式后草稿标记 converted；
// AI Provider 已配置时转正式后自动预生成一次缺陷分析——失败不阻断转正式；
// 请求体整体可省略——同 CreateDefectDraft 模式）。
func (s *Server) ConvertDefectDraft(c *gin.Context, draftId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	draftID, err := store.ParseID(draftId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "草稿 ID 格式非法"})
		return
	}
	var req ConvertDefectDraftRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
	}
	in := service.DefectDraftConvertInput{}
	if req.Severity != nil {
		in.Severity = string(*req.Severity)
	}
	if req.Priority != nil {
		in.Priority = string(*req.Priority)
	}
	if req.ImpactEnds != nil {
		in.ImpactEnds = *req.ImpactEnds
	}
	if req.AssigneeId != nil {
		v := int64(*req.AssigneeId)
		in.AssigneeID = &v
	}
	detail, err := s.Defects.ConvertDraft(c.Request.Context(), middleware.GetIdentity(c), draftID, in)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, defectDetailOf(detail))
}

// AnalyzeDefect POST /api/v1/defects/{defectId}/ai-analysis：手动触发 AI 缺陷分析
//（同步生成并落历史表，返回分析 MD 全文；Provider 未配置 400；生成失败 500 带错误摘要不落表；
// 写=manager+tester，developer/viewer 403）。
func (s *Server) AnalyzeDefect(c *gin.Context, defectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	analysis, err := s.Defects.AnalyzeDefect(c.Request.Context(), middleware.GetIdentity(c), defectID)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, defectAnalysisInfoOf(analysis))
}

// ListDefectAnalyses GET /api/v1/defects/{defectId}/ai-analyses：分析历史列表
//（按创建倒序，含每条全文；读=任意项目成员）。
func (s *Server) ListDefectAnalyses(c *gin.Context, defectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	defectID, ok := parseDefectID(c)
	if !ok {
		return
	}
	items, err := s.Defects.ListAnalyses(middleware.GetIdentity(c), defectID)
	if err != nil {
		respondDefectError(c, s, err)
		return
	}
	out := make([]DefectAIAnalysisInfo, 0, len(items))
	for i := range items {
		out = append(out, defectAnalysisInfoOf(&items[i]))
	}
	c.JSON(http.StatusOK, out)
}
