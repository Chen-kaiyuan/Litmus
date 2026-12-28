package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func skillIDPtr(id *int64) *Id {
	if id == nil {
		return nil
	}
	value := store.ID(*id)
	return &value
}

func parseSkillIDs(c *gin.Context, raw ...Id) ([]int64, bool) {
	ids := make([]int64, len(raw))
	for i, value := range raw {
		id := int64(value)
		if id <= 0 {
			c.JSON(http.StatusBadRequest, Error{Message: "ID 格式非法"})
			return nil, false
		}
		ids[i] = id
	}
	return ids, true
}

func skillFilesOf(files []SkillFile) []service.SkillFile {
	out := make([]service.SkillFile, 0, len(files))
	for _, file := range files {
		out = append(out, service.SkillFile{Path: file.Path, Content: file.Content})
	}
	return out
}

func skillFilesAPI(files []service.SkillFile) []SkillFile {
	out := make([]SkillFile, 0, len(files))
	for _, file := range files {
		out = append(out, SkillFile{Path: file.Path, Content: file.Content})
	}
	return out
}

func skillInfoAPI(info service.SkillInfo) SkillInfo {
	return SkillInfo{
		Id: store.ID(info.ID), ProjectId: store.ID(info.ProjectID), Name: info.Name, Description: info.Description,
		Origin: SkillOrigin(info.Origin), From: info.From, SourceDocumentId: skillIDPtr(info.SourceDocumentID),
		CurrentVersion: info.CurrentVersion, MarketEntryId: skillIDPtr(info.MarketEntryID), MarketVersion: info.MarketVersion,
		CreatedBy: store.ID(info.CreatedBy), CreatedAt: info.CreatedAt, UpdatedAt: info.UpdatedAt,
	}
}

func skillVersionInfoAPI(skill service.SkillInfo, version service.SkillVersionInfo) SkillVersionInfo {
	return SkillVersionInfo{
		Id: store.ID(version.ID), SkillId: store.ID(version.SkillID), ProjectId: store.ID(skill.ProjectID), Name: skill.Name,
		Description: skill.Description, Origin: SkillOrigin(skill.Origin), From: skill.From,
		SourceDocumentId: skillIDPtr(skill.SourceDocumentID), CurrentVersion: skill.CurrentVersion,
		Version: version.Version, ContentMd: version.ContentMD, Files: skillFilesAPI(version.Files),
		CreatedBy: store.ID(version.CreatedBy), CreatedAt: version.CreatedAt,
	}
}

func skillMountInfoAPI(info service.SkillMountInfo) SkillMountInfo {
	return SkillMountInfo{
		Id: store.ID(info.ID), ProjectId: store.ID(info.ProjectID), AgentId: store.ID(info.AgentID), AgentName: info.AgentName,
		SkillId: store.ID(info.SkillID), SkillName: info.SkillName, SkillVersion: info.SkillVersion,
		CreatedBy: store.ID(info.CreatedBy), CreatedAt: info.CreatedAt,
	}
}

func skillMarketVersionAPI(info service.SkillMarketVersionInfo) SkillMarketVersionInfo {
	return SkillMarketVersionInfo{
		Id: store.ID(info.ID), EntryId: store.ID(info.EntryID), Version: info.Version, Changelog: info.Changelog,
		ContentMd: info.ContentMD, Files: skillFilesAPI(info.Files), Permissions: info.Permissions, CreatedAt: info.CreatedAt,
	}
}

func skillMarketEntryAPI(info service.SkillMarketEntryInfo) SkillMarketEntryInfo {
	out := SkillMarketEntryInfo{
		Id: store.ID(info.ID), Slug: info.Slug, Name: info.Name, Publisher: info.Publisher,
		Description: info.Description, Permissions: info.Permissions, LatestVersion: info.LatestVersion,
		CreatedAt: info.CreatedAt, UpdatedAt: info.UpdatedAt,
	}
	if info.Versions != nil {
		versions := make([]SkillMarketVersionInfo, 0, len(info.Versions))
		for _, version := range info.Versions {
			versions = append(versions, skillMarketVersionAPI(version))
		}
		out.Versions = &versions
	}
	return out
}

func unifiedSkillDiff(lines []service.SkillDiffLine) string {
	changed := false
	var out strings.Builder
	for _, line := range lines {
		prefix := " "
		switch line.Type {
		case "add":
			prefix = "+"
			changed = true
		case "remove":
			prefix = "-"
			changed = true
		}
		out.WriteString(prefix + line.Text + "\n")
	}
	if !changed {
		return ""
	}
	return "--- a/SKILL.md\n+++ b/SKILL.md\n" + out.String()
}

func (s *Server) skillError(c *gin.Context, err error) {
	if !respondServiceError(c, err) {
		s.internalError(c, err)
	}
}

func (s *Server) skillVersionResponse(c *gin.Context, rawProjectID, rawSkillID Id, version int) (SkillVersionInfo, bool) {
	ids, ok := parseSkillIDs(c, rawProjectID, rawSkillID)
	if !ok {
		return SkillVersionInfo{}, false
	}
	skill, err := s.Skills.GetSkill(middleware.GetIdentity(c), ids[0], ids[1])
	if err != nil {
		s.skillError(c, err)
		return SkillVersionInfo{}, false
	}
	row, err := s.Skills.GetSkillVersion(middleware.GetIdentity(c), ids[0], ids[1], version)
	if err != nil {
		s.skillError(c, err)
		return SkillVersionInfo{}, false
	}
	return skillVersionInfoAPI(*skill, *row), true
}

func (s *Server) ListSkills(c *gin.Context, projectId Id, params ListSkillsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	query, origin := "", ""
	if params.Q != nil {
		query = *params.Q
	}
	if params.Origin != nil {
		origin = string(*params.Origin)
	}
	ids, ok := parseSkillIDs(c, projectId)
	if !ok {
		return
	}
	items, err := s.Skills.ListSkills(middleware.GetIdentity(c), ids[0], query, origin)
	if err != nil {
		s.skillError(c, err)
		return
	}
	out := make([]SkillInfo, 0, len(items))
	for _, item := range items {
		out = append(out, skillInfoAPI(item))
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) CreateSkill(c *gin.Context, projectId Id) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreateSkillRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.SkillInput{Name: req.Name, ContentMD: req.ContentMd}
	if req.Description != nil {
		in.Description = *req.Description
	}
	if req.Files != nil {
		in.Files = skillFilesOf(*req.Files)
	}
	ids, ok := parseSkillIDs(c, projectId)
	if !ok {
		return
	}
	item, err := s.Skills.CreateSkill(middleware.GetIdentity(c), ids[0], in)
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusCreated, skillInfoAPI(*item))
}

func (s *Server) GetSkill(c *gin.Context, skillId Id, params GetSkillParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	item, ok := s.skillVersionResponse(c, params.ProjectId, skillId, 0)
	if ok {
		c.JSON(http.StatusOK, item)
	}
}

func (s *Server) ListSkillVersions(c *gin.Context, skillId Id, params ListSkillVersionsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	ids, ok := parseSkillIDs(c, params.ProjectId, skillId)
	if !ok {
		return
	}
	skill, err := s.Skills.GetSkill(middleware.GetIdentity(c), ids[0], ids[1])
	if err != nil {
		s.skillError(c, err)
		return
	}
	items, err := s.Skills.ListSkillVersions(middleware.GetIdentity(c), ids[0], ids[1])
	if err != nil {
		s.skillError(c, err)
		return
	}
	out := make([]SkillVersionInfo, 0, len(items))
	for _, item := range items {
		out = append(out, skillVersionInfoAPI(*skill, item))
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) CreateSkillVersion(c *gin.Context, skillId Id, params CreateSkillVersionParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreateSkillVersionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.SkillVersionInput{ContentMD: req.ContentMd}
	if req.Files != nil {
		in.Files = skillFilesOf(*req.Files)
	}
	ids, ok := parseSkillIDs(c, params.ProjectId, skillId)
	if !ok {
		return
	}
	if _, err := s.Skills.CreateSkillVersion(middleware.GetIdentity(c), ids[0], ids[1], in); err != nil {
		s.skillError(c, err)
		return
	}
	item, ok := s.skillVersionResponse(c, params.ProjectId, skillId, 0)
	if ok {
		c.JSON(http.StatusCreated, item)
	}
}

func (s *Server) GetSkillVersion(c *gin.Context, skillId Id, version int, params GetSkillVersionParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	item, ok := s.skillVersionResponse(c, params.ProjectId, skillId, version)
	if ok {
		c.JSON(http.StatusOK, item)
	}
}

func (s *Server) DiffSkillVersions(c *gin.Context, skillId Id, params DiffSkillVersionsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	ids, ok := parseSkillIDs(c, params.ProjectId, skillId)
	if !ok {
		return
	}
	diff, err := s.Skills.DiffSkillVersions(middleware.GetIdentity(c), ids[0], ids[1], params.FromVersion, params.ToVersion)
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusOK, ContentDiffInfo{FromVersion: diff.FromVersion, ToVersion: diff.ToVersion, UnifiedDiff: unifiedSkillDiff(diff.Lines)})
}

func (s *Server) DownloadSkillVersion(c *gin.Context, skillId Id, params DownloadSkillVersionParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	version := 0
	if params.Version != nil {
		version = *params.Version
	}
	ids, ok := parseSkillIDs(c, params.ProjectId, skillId)
	if !ok {
		return
	}
	download, err := s.Skills.DownloadSkillVersion(middleware.GetIdentity(c), ids[0], ids[1], version)
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="`+download.FileName+`"`)
	c.Data(http.StatusOK, download.ContentType, download.Data)
}

func (s *Server) ListSkillMounts(c *gin.Context, projectId Id) {
	if !middleware.RequireIdentity(c) {
		return
	}
	ids, ok := parseSkillIDs(c, projectId)
	if !ok {
		return
	}
	items, err := s.Skills.ListSkillMounts(middleware.GetIdentity(c), ids[0])
	if err != nil {
		s.skillError(c, err)
		return
	}
	out := make([]SkillMountInfo, 0, len(items))
	for _, item := range items {
		out = append(out, skillMountInfoAPI(item))
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) MountSkill(c *gin.Context, projectId Id) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req MountSkillRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	ids, ok := parseSkillIDs(c, projectId, req.AgentId, req.SkillId)
	if !ok {
		return
	}
	item, err := s.Skills.MountSkill(middleware.GetIdentity(c), ids[0], ids[1], ids[2])
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusCreated, skillMountInfoAPI(*item))
}

func (s *Server) UnmountSkill(c *gin.Context, projectId Id, agentId Id, skillId Id) {
	if !middleware.RequireIdentity(c) {
		return
	}
	ids, ok := parseSkillIDs(c, projectId, agentId, skillId)
	if !ok {
		return
	}
	if err := s.Skills.UnmountSkill(middleware.GetIdentity(c), ids[0], ids[1], ids[2]); err != nil {
		s.skillError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) ListSkillMarket(c *gin.Context, projectId Id, params ListSkillMarketParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	query := ""
	if params.Q != nil {
		query = *params.Q
	}
	ids, ok := parseSkillIDs(c, projectId)
	if !ok {
		return
	}
	items, err := s.Skills.ListSkillMarket(middleware.GetIdentity(c), ids[0], query)
	if err != nil {
		s.skillError(c, err)
		return
	}
	out := make([]SkillMarketEntryInfo, 0, len(items))
	for _, item := range items {
		out = append(out, skillMarketEntryAPI(item))
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) GetSkillMarketEntry(c *gin.Context, entryId Id, params GetSkillMarketEntryParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	ids, ok := parseSkillIDs(c, params.ProjectId, entryId)
	if !ok {
		return
	}
	item, err := s.Skills.GetSkillMarketEntry(middleware.GetIdentity(c), ids[0], ids[1])
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusOK, skillMarketEntryAPI(*item))
}

func (s *Server) GetSkillMarketVersion(c *gin.Context, entryId Id, version int, params GetSkillMarketVersionParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	ids, ok := parseSkillIDs(c, params.ProjectId, entryId)
	if !ok {
		return
	}
	item, err := s.Skills.GetSkillMarketVersion(middleware.GetIdentity(c), ids[0], ids[1], version)
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusOK, skillMarketVersionAPI(*item))
}

func (s *Server) InstallSkillMarket(c *gin.Context, entryId Id, params InstallSkillMarketParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	version := 0
	if c.Request.ContentLength != 0 {
		var req InstallSkillMarketRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
		if req.Version != nil {
			version = *req.Version
		}
	}
	ids, ok := parseSkillIDs(c, params.ProjectId, entryId)
	if !ok {
		return
	}
	item, err := s.Skills.InstallSkillMarket(middleware.GetIdentity(c), ids[0], ids[1], version)
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusCreated, skillInfoAPI(*item))
}

func knowledgeDocID(c *gin.Context, raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, Error{Message: "文档 ID 格式非法"})
		return 0, false
	}
	return id, true
}

func (s *Server) DiffKnowledgeDocVersions(c *gin.Context, docId string, params DiffKnowledgeDocVersionsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, ok := knowledgeDocID(c, docId)
	if !ok {
		return
	}
	diff, err := s.Knowledge.DiffKnowledgeDocVersions(middleware.GetIdentity(c), docID, params.FromVersion, params.ToVersion)
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusOK, ContentDiffInfo{FromVersion: diff.FromVersion, ToVersion: diff.ToVersion, UnifiedDiff: unifiedSkillDiff(diff.Lines)})
}

func (s *Server) DistillKnowledgeSkillPreview(c *gin.Context, docId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, ok := knowledgeDocID(c, docId)
	if !ok {
		return
	}
	draft, err := s.Skills.DistillSkillPreview(middleware.GetIdentity(c), docID)
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusOK, SkillDistillationPreview{
		SourceDocumentId: store.ID(draft.DocumentID), SourceTitle: draft.DocumentTitle, Name: draft.Name,
		ContentMd: draft.ContentMD, ChecklistCount: len(draft.Checklist),
	})
}

func (s *Server) CreateSkillFromKnowledge(c *gin.Context, docId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, ok := knowledgeDocID(c, docId)
	if !ok {
		return
	}
	var req CreateSkillFromKnowledgeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	doc, err := s.Knowledge.GetKnowledgeDoc(middleware.GetIdentity(c), docID)
	if err != nil {
		s.skillError(c, err)
		return
	}
	in := service.KnowledgeSkillInput{DocumentID: docID, Name: req.Name, ContentMD: req.ContentMd}
	if req.Description != nil {
		in.Description = *req.Description
	}
	if req.Files != nil {
		in.Files = skillFilesOf(*req.Files)
	}
	item, err := s.Skills.CreateSkillFromKnowledge(middleware.GetIdentity(c), doc.ProjectID, in)
	if err != nil {
		s.skillError(c, err)
		return
	}
	c.JSON(http.StatusCreated, skillInfoAPI(*item))
}
