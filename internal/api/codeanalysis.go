package api

import (
	"fmt"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// AI 代码分析接口（M7）：权限判定均在 service 层（ResCodes 业务矩阵——读=任意项目成员；
// 发起/重新分析=manager+tester+developer；删除=manager；非成员 404 不泄露存在性），
// handler 只做参数解析、错误映射与视图组装。异步状态机与截断保护语义见
// service/codeanalysis.go 文件头；HTML 报告由 service 渲染（内嵌模板）。

// codeAnalysisInfoOf 分析记录 → API 模型（dimensions/findings 保证非 nil，避免 JSON 出 null）。
func codeAnalysisInfoOf(a *store.CodeAnalysis) CodeAnalysisInfo {
	info := CodeAnalysisInfo{
		Id: store.ID(a.ID), ProjectId: store.ID(a.ProjectID),
		GitlabMrIid: int(a.GitlabMRIID), Branch: a.Branch, MrTitle: a.MRTitle, MrAuthor: a.MRAuthor,
		SourceBranch: a.SourceBranch, TargetBranch: a.TargetBranch, BaseBranch: a.BaseBranch,
		Dimensions: dimensionSnapsOf(a.Dimensions), Status: CodeAnalysisStatus(a.Status),
		SummaryMd: a.SummaryMD, Findings: findingsOf(a.Findings),
		ProviderType: a.ProviderType, Model: a.Model,
		DiffFiles: a.DiffFiles, DiffLines: a.DiffLines, Truncated: a.Truncated,
		CreatedBy: store.ID(a.CreatedBy), CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
	if a.GitlabProjectID != nil {
		v := *a.GitlabProjectID
		info.GitlabProjectId = &v
	}
	if a.Error != nil {
		info.Error = a.Error
	}
	return info
}

// dimensionSnapsOf 维度快照保证非 nil（JSON 序列化为 [] 而非 null）。
func dimensionSnapsOf(dims store.DimensionList) []DimensionSnapshot {
	out := []DimensionSnapshot(dims)
	if out == nil {
		return []DimensionSnapshot{}
	}
	return out
}

// findingsOf 问题清单保证非 nil（同上）。
func findingsOf(list store.FindingList) []CodeFinding {
	out := []store.Finding(list)
	if out == nil {
		return []store.Finding{}
	}
	return out
}

// dimensionOptionsOf 枚举值列表保证非 nil（同上）。
func dimensionOptionsOf(opts store.DimensionOptionList) []DimensionOption {
	out := []DimensionOption(opts)
	if out == nil {
		return []DimensionOption{}
	}
	return out
}

// parseCodeAnalysisIDs 解析路径中的项目与分析 ID（非法 400）。
func parseCodeAnalysisIDs(c *gin.Context) (int64, int64, bool) {
	projectID, err := store.ParseID(c.Param("projectId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return 0, 0, false
	}
	analysisID, err := store.ParseID(c.Param("analysisId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "分析 ID 格式非法"})
		return 0, 0, false
	}
	return projectID, analysisID, true
}

// respondCodeAnalysisError 代码分析接口统一错误映射（走业务错误骨架）。
func respondCodeAnalysisError(c *gin.Context, s *Server, err error) {
	if !respondServiceError(c, err) {
		s.internalError(c, err)
	}
}

// CreateCodeAnalysis POST /api/v1/projects/{projectId}/code/analyses：发起分析
// （建 pending 记录返回，异步执行；前端轮询状态）。
func (s *Server) CreateCodeAnalysis(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req CreateCodeAnalysisRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.CodeAnalysisInput{MRRef: req.MrRef}
	if req.BaseBranch != nil {
		in.BaseBranch = *req.BaseBranch
	}
	if req.Dimensions != nil {
		in.Dimensions = make([]service.DimensionChoice, 0, len(*req.Dimensions))
		for _, d := range *req.Dimensions {
			choice := service.DimensionChoice{Key: d.Key}
			if d.Value != nil {
				choice.Value = *d.Value
			}
			in.Dimensions = append(in.Dimensions, choice)
		}
	}
	analysis, err := s.CodeAnalyses.CreateAnalysis(middleware.GetIdentity(c), projectID, in)
	if err != nil {
		respondCodeAnalysisError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, codeAnalysisInfoOf(analysis))
}

// ListCodeAnalyses GET /api/v1/projects/{projectId}/code/analyses：分页列表 +
// 过滤（status/keyword/dimension）+ total。
func (s *Server) ListCodeAnalyses(c *gin.Context, projectId string, params ListCodeAnalysesParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	q := service.CodeAnalysisListQuery{}
	if params.Status != nil {
		q.Status = string(*params.Status)
	}
	if params.Keyword != nil {
		q.Keyword = *params.Keyword
	}
	if params.Dimension != nil {
		q.Dimension = *params.Dimension
	}
	if params.Limit != nil {
		q.Limit = *params.Limit
	}
	if params.Offset != nil {
		q.Offset = *params.Offset
	}
	items, total, err := s.CodeAnalyses.ListCodeAnalyses(middleware.GetIdentity(c), projectID, q)
	if err != nil {
		respondCodeAnalysisError(c, s, err)
		return
	}
	out := CodeAnalysisListResponse{
		Items: make([]CodeAnalysisInfo, 0, len(items)), Total: int(total),
	}
	for i := range items {
		out.Items = append(out.Items, codeAnalysisInfoOf(&items[i]))
	}
	c.JSON(http.StatusOK, out)
}

// GetCodeAnalysis GET /api/v1/projects/{projectId}/code/analyses/{analysisId}：详情
// （MR 元信息/维度快照/findings/汇总/错误）。
func (s *Server) GetCodeAnalysis(c *gin.Context, projectId string, analysisId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, analysisID, ok := parseCodeAnalysisIDs(c)
	if !ok {
		return
	}
	analysis, err := s.CodeAnalyses.GetCodeAnalysis(middleware.GetIdentity(c), projectID, analysisID)
	if err != nil {
		respondCodeAnalysisError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, codeAnalysisInfoOf(analysis))
}

// DeleteCodeAnalysis DELETE /api/v1/projects/{projectId}/code/analyses/{analysisId}：
// 删除分析记录（仅 manager）。
func (s *Server) DeleteCodeAnalysis(c *gin.Context, projectId string, analysisId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, analysisID, ok := parseCodeAnalysisIDs(c)
	if !ok {
		return
	}
	if err := s.CodeAnalyses.DeleteCodeAnalysis(middleware.GetIdentity(c), projectID, analysisID); err != nil {
		respondCodeAnalysisError(c, s, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ReanalyzeCodeAnalysis POST /api/v1/projects/{projectId}/code/analyses/{analysisId}/reanalyze：
// 重新分析（复制原记录参数建新 pending 记录，历史保留）。
func (s *Server) ReanalyzeCodeAnalysis(c *gin.Context, projectId string, analysisId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, analysisID, ok := parseCodeAnalysisIDs(c)
	if !ok {
		return
	}
	analysis, err := s.CodeAnalyses.ReanalyzeCodeAnalysis(middleware.GetIdentity(c), projectID, analysisID)
	if err != nil {
		respondCodeAnalysisError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, codeAnalysisInfoOf(analysis))
}

// GetCodeAnalysisReport GET /api/v1/projects/{projectId}/code/analyses/{analysisId}/report：
// 自包含 HTML 报告（内联样式单文件；?download=1 时 Content-Disposition attachment，
// 文件名 code-analysis-{id}.html——照附件下载写法）。
func (s *Server) GetCodeAnalysisReport(c *gin.Context, projectId string, analysisId string, params GetCodeAnalysisReportParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, analysisID, ok := parseCodeAnalysisIDs(c)
	if !ok {
		return
	}
	html, err := s.CodeAnalyses.RenderAnalysisReport(middleware.GetIdentity(c), projectID, analysisID)
	if err != nil {
		respondCodeAnalysisError(c, s, err)
		return
	}
	if params.Download != nil && *params.Download {
		// 附件下载（照 attachments.go 的下载写法，Data 无 headers 形参故先设 Header 再落体）
		c.Header("Content-Disposition", mime.FormatMediaType("attachment",
			map[string]string{"filename": fmt.Sprintf("code-analysis-%d.html", analysisID)}))
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", html)
}
