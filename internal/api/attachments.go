package api

import (
	"errors"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 附件与缺陷草稿接口（M3-2）：权限在 service 层判定（业务数据矩阵——上传/生成草稿=
// project_manager+tester，下载/列表=成员，非成员 404），handler 只做参数解析与错误映射。
// POST /attachments 是全站唯一 multipart 端点（请求体上限 = 附件上限 + 1MB 表单开销）。

// attachmentInfoOf 附件元数据 → API 模型。
func attachmentInfoOf(a *store.Attachment) AttachmentInfo {
	out := AttachmentInfo{
		Id: store.ID(a.ID), FileName: a.FileName, Size: a.Size, ContentType: a.ContentType,
		UploadedBy: store.ID(a.UploadedBy), CreatedAt: a.CreatedAt,
	}
	if a.PlanItemID != nil {
		v := store.ID(*a.PlanItemID)
		out.PlanItemId = &v
	}
	return out
}

// defectDraftInfoOf 缺陷草稿 → API 模型（repro_steps 含全文，前端展示与复制；
// status/converted_defect_id 为 M4-1 转正式配套字段）。
func defectDraftInfoOf(d *store.DefectDraft) DefectDraftInfo {
	ids := make([]Id, 0, len(d.AttachmentIDs))
	for _, v := range d.AttachmentIDs {
		ids = append(ids, Id(v))
	}
	out := DefectDraftInfo{
		Id: store.ID(d.ID), ProjectId: store.ID(d.ProjectID), SourceItemId: store.ID(d.SourceItemID),
		Title: d.Title, ReproSteps: d.ReproSteps, AttachmentIds: ids,
		Status: DefectDraftStatus(d.Status),
		CreatedBy: store.ID(d.CreatedBy), CreatedAt: d.CreatedAt,
	}
	if d.ConvertedDefectID != nil {
		v := store.ID(*d.ConvertedDefectID)
		out.ConvertedDefectId = &v
	}
	return out
}

// respondAttachmentError 附件/草稿接口统一错误映射（业务错误骨架）。
func respondAttachmentError(c *gin.Context, s *Server, err error) {
	if !respondServiceError(c, err) {
		s.internalError(c, err)
	}
}

// UploadAttachment POST /api/v1/attachments：multipart 上传（字段 file + 可选 plan_item_id）。
func (s *Server) UploadAttachment(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	// 请求体硬上限（附件上限 + 1MB 表单开销）：超限在解析阶段即拒绝，避免超大请求先落临时盘
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxAttachmentSize+1<<20)
	fh, err := c.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusBadRequest, Error{Message: "附件大小超过 10MB 上限"})
		} else {
			c.JSON(http.StatusBadRequest, Error{Message: "请求必须为 multipart/form-data 且包含 file 字段"})
		}
		return
	}
	var planItemID *int64
	if raw := strings.TrimSpace(c.PostForm("plan_item_id")); raw != "" {
		v, err := store.ParseID(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "plan_item_id 格式非法"})
			return
		}
		planItemID = &v
	}
	f, err := fh.Open()
	if err != nil {
		s.internalError(c, err)
		return
	}
	defer f.Close()
	att, err := s.Attachments.Upload(middleware.GetIdentity(c), service.UploadInput{
		FileName: fh.Filename, Size: fh.Size, Content: f, PlanItemID: planItemID,
	})
	if err != nil {
		respondAttachmentError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, attachmentInfoOf(att))
}

// DownloadAttachment GET /api/v1/attachments/{id}：流式下载（Content-Type 用记录的 MIME，
// Content-Disposition 用原始 file_name）。
func (s *Server) DownloadAttachment(c *gin.Context, id string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	attachmentID, err := store.ParseID(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "附件 ID 格式非法"})
		return
	}
	att, f, err := s.Attachments.Download(middleware.GetIdentity(c), attachmentID)
	if err != nil {
		respondAttachmentError(c, s, err)
		return
	}
	defer f.Close()
	c.DataFromReader(http.StatusOK, att.Size, att.ContentType, f, map[string]string{
		"Content-Disposition": mime.FormatMediaType("attachment", map[string]string{"filename": att.FileName}),
	})
}

// ListPlanItemAttachments GET /api/v1/plans/{planId}/items/{itemId}/attachments：按执行项列
// 附件（按上传序，复用附件既有响应结构；读=计划所属项目任意成员，非成员 404）。
func (s *Server) ListPlanItemAttachments(c *gin.Context, planId string, itemId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	planID, ok := parsePlanID(c)
	if !ok {
		return
	}
	itemID, err := store.ParseID(itemId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "计划项 ID 格式非法"})
		return
	}
	atts, err := s.Attachments.ListByPlanItem(middleware.GetIdentity(c), planID, itemID)
	if err != nil {
		respondAttachmentError(c, s, err)
		return
	}
	out := make([]AttachmentInfo, 0, len(atts))
	for i := range atts {
		out = append(out, attachmentInfoOf(&atts[i]))
	}
	c.JSON(http.StatusOK, out)
}

// CreateDefectDraft POST /api/v1/plans/{planId}/items/{itemId}/defect-draft：一键转缺陷草稿
// （请求体可省略；带 attachment_ids 指定附件，缺省自动取挂在该项上的附件）。
func (s *Server) CreateDefectDraft(c *gin.Context, planId string, itemId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	planID, ok := parsePlanID(c)
	if !ok {
		return
	}
	itemID, err := store.ParseID(itemId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "计划项 ID 格式非法"})
		return
	}
	var req CreateDefectDraftRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
	}
	in := service.DefectDraftInput{}
	if req.AttachmentIds != nil {
		in.AttachmentIDs = make([]int64, 0, len(*req.AttachmentIds))
		for _, v := range *req.AttachmentIds {
			in.AttachmentIDs = append(in.AttachmentIDs, int64(v))
		}
	}
	draft, err := s.DefectDrafts.CreateFromItem(middleware.GetIdentity(c), planID, itemID, in)
	if err != nil {
		respondAttachmentError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, defectDraftInfoOf(draft))
}

// ListDefectDrafts GET /api/v1/projects/{projectId}/defect-drafts：项目内草稿列表（按创建倒序）。
func (s *Server) ListDefectDrafts(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	drafts, err := s.DefectDrafts.ListByProject(middleware.GetIdentity(c), projectID)
	if err != nil {
		respondAttachmentError(c, s, err)
		return
	}
	out := make([]DefectDraftInfo, 0, len(drafts))
	for i := range drafts {
		out = append(out, defectDraftInfoOf(&drafts[i]))
	}
	c.JSON(http.StatusOK, out)
}
