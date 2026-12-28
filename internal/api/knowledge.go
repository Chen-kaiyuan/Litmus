package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 知识库接口（M5-1）：权限在 service 层判定（KnowledgeService.authorize，业务数据矩阵——
// 读=任意项目成员；写/删=project_manager+tester），handler 只做参数解析与错误映射。
// 目录树与文档语义（重名 409 / 非空拒删 / 移动重算 / node_id 三态）见 service/knowledge.go 文件头。

func knowledgeNodeInfoOf(n *store.KnowledgeNode) KnowledgeNodeInfo {
	info := KnowledgeNodeInfo{
		Id: store.ID(n.ID), ProjectId: store.ID(n.ProjectID), Name: n.Name, Path: n.Path,
		CreatedBy: store.ID(n.CreatedBy), CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
	}
	if n.ParentID != nil {
		pid := store.ID(*n.ParentID)
		info.ParentId = &pid
	}
	return info
}

// CreateKnowledgeNode POST /api/v1/projects/{projectId}/knowledge/nodes：创建目录（parent_id 缺省为根）。
func (s *Server) CreateKnowledgeNode(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req CreateKnowledgeNodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	var parentID *int64
	if req.ParentId != nil {
		v := int64(*req.ParentId)
		parentID = &v
	}
	node, err := s.Knowledge.CreateKnowledgeNode(middleware.GetIdentity(c), projectID, req.Name, parentID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusCreated, knowledgeNodeInfoOf(node))
}

// ListKnowledgeNodes GET /api/v1/projects/{projectId}/knowledge/nodes：平铺列表（前端组树）。
func (s *Server) ListKnowledgeNodes(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	nodes, err := s.Knowledge.ListKnowledgeNodes(middleware.GetIdentity(c), projectID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]KnowledgeNodeInfo, 0, len(nodes))
	for i := range nodes {
		out = append(out, knowledgeNodeInfoOf(&nodes[i]))
	}
	c.JSON(http.StatusOK, out)
}

// UpdateKnowledgeNode PATCH /api/v1/knowledge/nodes/{nodeId}：改名或移动（整棵子树 path 重算）。
// parent_id 三态：缺省不移动；显式 null 移回根级；传 ID 移到指定父目录。
func (s *Server) UpdateKnowledgeNode(c *gin.Context, nodeId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	nodeID, err := store.ParseID(nodeId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "目录 ID 格式非法"})
		return
	}
	var req UpdateKnowledgeNodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	parentProvided := req.ParentId.IsSpecified()
	if req.Name == nil && !parentProvided {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供 name / parent_id 之一"})
		return
	}
	var parentID *int64 // parentProvided 且非 null 时为目标父目录；显式 null 时保持 nil（移回根级）
	if parentProvided && !req.ParentId.IsNull() {
		raw, err := req.ParentId.Get()
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
		v := int64(raw)
		parentID = &v
	}
	node, err := s.Knowledge.UpdateKnowledgeNode(middleware.GetIdentity(c), nodeID, req.Name, parentID, parentProvided)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, knowledgeNodeInfoOf(node))
}

// DeleteKnowledgeNode DELETE /api/v1/knowledge/nodes/{nodeId}：删除（非空目录 409 拒绝）。
func (s *Server) DeleteKnowledgeNode(c *gin.Context, nodeId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	nodeID, err := store.ParseID(nodeId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "目录 ID 格式非法"})
		return
	}
	if err := s.Knowledge.DeleteKnowledgeNode(middleware.GetIdentity(c), nodeID); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

func knowledgeDocInfoOf(d *store.KnowledgeDoc) KnowledgeDocInfo {
	info := KnowledgeDocInfo{
		Id: store.ID(d.ID), ProjectId: store.ID(d.ProjectID), Title: d.Title, ContentMd: d.ContentMd,
		CurrentVersion: d.CurrentVersion,
		CreatedBy:      store.ID(d.CreatedBy), CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if d.NodeID != nil {
		nid := store.ID(*d.NodeID)
		info.NodeId = &nid
	}
	return info
}

func knowledgeDocSummaryOf(d *store.KnowledgeDoc) KnowledgeDocSummary {
	summary := KnowledgeDocSummary{
		Id: store.ID(d.ID), ProjectId: store.ID(d.ProjectID), Title: d.Title,
		CurrentVersion: d.CurrentVersion,
		CreatedBy:      store.ID(d.CreatedBy), CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if d.NodeID != nil {
		nid := store.ID(*d.NodeID)
		summary.NodeId = &nid
	}
	return summary
}

// CreateKnowledgeDoc POST /api/v1/projects/{projectId}/knowledge/docs：创建文档
// （node_id 缺省/null = 未归类）。
func (s *Server) CreateKnowledgeDoc(c *gin.Context, projectId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	var req CreateKnowledgeDocRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.DocInput{Title: req.Title}
	if req.ContentMd != nil {
		in.ContentMd = *req.ContentMd
	}
	if req.NodeId != nil {
		v := int64(*req.NodeId)
		in.NodeID = &v
	}
	doc, err := s.Knowledge.CreateKnowledgeDoc(middleware.GetIdentity(c), projectID, in)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusCreated, knowledgeDocInfoOf(doc))
}

// ListKnowledgeDocs GET /api/v1/projects/{projectId}/knowledge/docs：文档元数据列表
// （node_id 与 keyword 可选过滤；keyword 匹配标题）。
func (s *Server) ListKnowledgeDocs(c *gin.Context, projectId string, params ListKnowledgeDocsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	q := service.ListDocsQuery{ProjectID: projectID}
	if params.NodeId != nil {
		nodeID, err := store.ParseID(*params.NodeId)
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "node_id 格式非法"})
			return
		}
		q.NodeID = &nodeID
	}
	if params.Keyword != nil {
		q.Keyword = *params.Keyword
	}
	docs, err := s.Knowledge.ListKnowledgeDocs(middleware.GetIdentity(c), q)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]KnowledgeDocSummary, 0, len(docs))
	for i := range docs {
		out = append(out, knowledgeDocSummaryOf(&docs[i]))
	}
	c.JSON(http.StatusOK, out)
}

// GetKnowledgeDoc GET /api/v1/knowledge/docs/{docId}：文档详情（含 MD 全文）。
func (s *Server) GetKnowledgeDoc(c *gin.Context, docId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, err := store.ParseID(docId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "文档 ID 格式非法"})
		return
	}
	doc, err := s.Knowledge.GetKnowledgeDoc(middleware.GetIdentity(c), docID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, knowledgeDocInfoOf(doc))
}

// UpdateKnowledgeDoc PATCH /api/v1/knowledge/docs/{docId}：覆盖式更新。
// node_id 三态：缺省不动归属；显式 null 移到未归类；传 ID 归到指定目录。
func (s *Server) UpdateKnowledgeDoc(c *gin.Context, docId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, err := store.ParseID(docId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "文档 ID 格式非法"})
		return
	}
	var req UpdateKnowledgeDocRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	nodeProvided := req.NodeId.IsSpecified()
	if req.Title == nil && req.ContentMd == nil && !nodeProvided {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供 title / content_md / node_id 之一"})
		return
	}
	p := service.DocPatch{Title: req.Title, ContentMd: req.ContentMd, NodeSet: nodeProvided}
	if nodeProvided && !req.NodeId.IsNull() {
		raw, err := req.NodeId.Get()
		if err != nil {
			c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
			return
		}
		v := int64(raw)
		p.NodeID = &v
	}
	doc, err := s.Knowledge.UpdateKnowledgeDoc(middleware.GetIdentity(c), docID, p)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, knowledgeDocInfoOf(doc))
}

// DeleteKnowledgeDoc DELETE /api/v1/knowledge/docs/{docId}：删除文档。
func (s *Server) DeleteKnowledgeDoc(c *gin.Context, docId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, err := store.ParseID(docId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "文档 ID 格式非法"})
		return
	}
	if err := s.Knowledge.DeleteKnowledgeDoc(middleware.GetIdentity(c), docID); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

// ListKnowledgeDocVersions GET /api/v1/knowledge/docs/{docId}/versions：版本概要列表
// （按版本号降序；读=任意项目成员）。
func (s *Server) ListKnowledgeDocVersions(c *gin.Context, docId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, err := store.ParseID(docId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "文档 ID 格式非法"})
		return
	}
	items, err := s.Knowledge.ListDocVersions(middleware.GetIdentity(c), docID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]KnowledgeDocVersionInfo, 0, len(items))
	for _, it := range items {
		out = append(out, KnowledgeDocVersionInfo{
			Version: it.Version, CreatedBy: store.ID(it.CreatedBy), CreatedAt: it.CreatedAt,
		})
	}
	c.JSON(http.StatusOK, out)
}

// GetKnowledgeDocVersion GET /api/v1/knowledge/docs/{docId}/versions/{version}：
// 版本快照（含保存时刻 MD 全文；读=任意项目成员）。
func (s *Server) GetKnowledgeDocVersion(c *gin.Context, docId string, version int) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, err := store.ParseID(docId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "文档 ID 格式非法"})
		return
	}
	detail, err := s.Knowledge.GetDocVersion(middleware.GetIdentity(c), docID, version)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, KnowledgeDocVersionDetail{
		Version: detail.Version, CreatedBy: store.ID(detail.CreatedBy),
		CreatedAt: detail.CreatedAt, ContentMd: detail.ContentMd,
	})
}

// RestoreKnowledgeDocVersion POST /api/v1/knowledge/docs/{docId}/versions/{version}/restore：
// 恢复指定版本（内容保存为最新并生成新版本，历史不破坏；写=project_manager+tester）。
func (s *Server) RestoreKnowledgeDocVersion(c *gin.Context, docId string, version int) {
	if !middleware.RequireIdentity(c) {
		return
	}
	docID, err := store.ParseID(docId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "文档 ID 格式非法"})
		return
	}
	doc, err := s.Knowledge.RestoreDocVersion(middleware.GetIdentity(c), docID, version)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, knowledgeDocInfoOf(doc))
}

// SearchKnowledge GET /api/v1/projects/{projectId}/knowledge/search?q=&type=：三源检索
// （q 必填；type 可选过滤单一源，缺省三源全查）。
func (s *Server) SearchKnowledge(c *gin.Context, projectId string, params SearchKnowledgeParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	projectID, err := store.ParseID(projectId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "项目 ID 格式非法"})
		return
	}
	typ := ""
	if params.Type != nil {
		typ = string(*params.Type)
	}
	hits, err := s.Knowledge.Search(middleware.GetIdentity(c), projectID, params.Q, typ)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]KnowledgeSearchResult, 0, len(hits))
	for _, h := range hits {
		out = append(out, KnowledgeSearchResult{
			Type: KnowledgeSearchType(h.Type), Id: store.ID(h.ID), Title: h.Title, Snippet: h.Snippet,
		})
	}
	c.JSON(http.StatusOK, out)
}
