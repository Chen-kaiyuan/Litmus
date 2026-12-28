// 知识库（M5-1，设计见 docs/m5-plan.md §2 §3 与 design-decisions.md §7）：
// 项目级文档库 = 目录树（knowledge_nodes，语义与模块树一致：parent_id + 物化 path、
// 同父重名 409、非空拒删、移动 BFS 重算、根 NULL）+ MD 文档（knowledge_docs，node_id
// 可空=未归类、更新即覆盖并各写一行版本快照），外加三源检索（文档/缺陷/用例）与
// RAG 上下文。
//
// 文档版本链（knowledge_doc_versions，语义对齐用例版本链 service/versions.go）：
//   - 保存即快照：创建/更新/恢复每次落库后同事务写一行（version = doc 内最大 +1，
//     content 存保存后的新值——最新版本 = 文档当前内容；与用例保存后新值快照同款）
//   - 历史只增不改：恢复以目标版本内容写入新版本；存量文档（000016 前创建）无历史
//     可补（无版本号列），升级后首次保存从 v1 起记
//   - 权限：版本列表/快照读 = read 门；恢复 = 写门（同文档编辑）
//
// 权限（身份权限制，见 authz.go）：读 = 所有登录用户（身份门 knowledge:read 收窄）；
// 写/删 = 身份门 knowledge:write / knowledge:delete；PAT scope 资源 knowledge（ResKnowledge）。
//
// 三源检索（m5-plan §3）：doc 走 store 层 FTS5/ILIKE 抽象（internal/store/search.go，
// 中文分词限制的取舍见该文件头）；defect/case 实时 LIKE（缺陷 title+description、
// 用例 title+steps JSON 文本——规模小不做索引）；按类型分组各 top 5；snippet 为
// 首个命中关键词的上下文截取（80 字符）。
//
// RAG 注入（generation.go 调用）：RAGContext 按 PRD 提取的关键词取 doc 源 top 3 组装
// 「## 项目知识库参考」上下文段（标题+snippet），检索为空/失败返回空串由调用方跳过。
package service

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 检索源类型（SearchHit.Type 取值，与 OpenAPI 枚举一致）。
const (
	SearchTypeDoc    = "doc"
	SearchTypeDefect = "defect"
	SearchTypeCase   = "case"
)

// searchHitLimit 三源检索单源命中上限（按类型分组各 top 5）。
const searchHitLimit = 5

// snippetWidth snippet 截取宽度（rune 数）。
const snippetWidth = 80

// ragDocLimit RAG 注入取知识库文档条数上限（top 3）。
const ragDocLimit = 3

// maxDocContentMD 文档正文上限（200KB，与 PRD 快照上限一致）。
const maxDocContentMD = 200 << 10

// KnowledgeService 知识库服务。
type KnowledgeService struct {
	db *gorm.DB
}

// NewKnowledgeService 构造知识库服务。
func NewKnowledgeService(db *gorm.DB) *KnowledgeService { return &KnowledgeService{db: db} }

// authorize 知识库权限判定（资源 ResKnowledge；身份权限制见 authz.go）。
func (s *KnowledgeService) authorize(id *Identity, projectID int64, action string) error {
	return authorizeProjectResource(s.db, id, projectID, ResKnowledge, action)
}

// ---------------------------------------------------------------------------
// 目录树（语义完整复用模块树：同 parent 重名 409、非空拒删、移动 BFS 重算、根 NULL）
// ---------------------------------------------------------------------------

// validateNodeName 目录名校验（与模块名同款规则：非空、≤128 字符）。
func validateNodeName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: 目录名不能为空", ErrInvalidArgument)
	}
	if len([]rune(name)) > 128 {
		return fmt.Errorf("%w: 目录名不能超过 128 字符", ErrInvalidArgument)
	}
	return nil
}

// sameNodeNameTaken 同父级下是否已有同名目录（excludeID 用于改名时排除自身）。
func sameNodeNameTaken(db *gorm.DB, projectID int64, parentID *int64, name string, excludeID int64) (bool, error) {
	q := db.Model(&store.KnowledgeNode{}).Where("project_id = ? AND name = ?", projectID, name)
	if parentID != nil {
		q = q.Where("parent_id = ?", *parentID)
	} else {
		q = q.Where("parent_id IS NULL")
	}
	if excludeID != 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return false, fmt.Errorf("查重目录名: %w", err)
	}
	return count > 0, nil
}

// loadNodeInProject 加载属于指定项目的目录（不存在或不属于该项目 → 404）。
func loadNodeInProject(db *gorm.DB, nodeID, projectID int64) (*store.KnowledgeNode, error) {
	var n store.KnowledgeNode
	err := db.Where("id = ? AND project_id = ?", nodeID, projectID).First(&n).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询目录: %w", err)
	}
	return &n, nil
}

// CreateKnowledgeNode 创建目录（parentID 为 nil 表示根）。同父下重名 409；
// 父目录不存在或不属于本项目 404。目录名校验与模块名一致（非空、≤128 字符）。
func (s *KnowledgeService) CreateKnowledgeNode(id *Identity, projectID int64, name string, parentID *int64) (*store.KnowledgeNode, error) {
	if err := s.authorize(id, projectID, ScopeWrite); err != nil {
		return nil, err
	}
	if err := validateNodeName(name); err != nil {
		return nil, err
	}
	var node store.KnowledgeNode
	err := s.db.Transaction(func(tx *gorm.DB) error {
		path := name
		if parentID != nil {
			parent, err := loadNodeInProject(tx, *parentID, projectID)
			if err != nil {
				return err
			}
			path = parent.Path + pathSep + name
		}
		taken, err := sameNodeNameTaken(tx, projectID, parentID, name, 0)
		if err != nil {
			return err
		}
		if taken {
			return fmt.Errorf("%w: 同级下已存在同名目录 %q", ErrConflict, name)
		}
		node = store.KnowledgeNode{
			ProjectID: projectID, ParentID: parentID, Name: name, Path: path, CreatedBy: id.UserID,
		}
		if err := tx.Create(&node).Error; err != nil {
			return fmt.Errorf("创建目录: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// ListKnowledgeNodes 平铺列表（含 parent_id 与 path，前端组树；按创建顺序）。
func (s *KnowledgeService) ListKnowledgeNodes(id *Identity, projectID int64) ([]store.KnowledgeNode, error) {
	if err := s.authorize(id, projectID, ScopeRead); err != nil {
		return nil, err
	}
	var nodes []store.KnowledgeNode
	if err := s.db.Where("project_id = ?", projectID).Order("id").Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("查询目录列表: %w", err)
	}
	return nodes, nil
}

// UpdateKnowledgeNode 改名与/或移动（任一变更都会重算自身与整棵子树的 path）。
// parent 三态由 parentSet 编码：false 不动父级；true 且 parent=nil 移回根级；否则移到 *parent 下。
// 移动到自身或其后代下 400（防环）；新父目录不存在或不属于同项目 404；目标父级下重名 409。
func (s *KnowledgeService) UpdateKnowledgeNode(id *Identity, nodeID int64, name *string, parent *int64, parentSet bool) (*store.KnowledgeNode, error) {
	var node store.KnowledgeNode
	if err := s.db.First(&node, nodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询目录: %w", err)
	}
	if err := s.authorize(id, node.ProjectID, ScopeWrite); err != nil {
		return nil, err
	}
	if name == nil && !parentSet {
		return nil, fmt.Errorf("%w: 至少提供 name / parent_id 之一", ErrInvalidArgument)
	}
	newName := node.Name
	if name != nil {
		if err := validateNodeName(*name); err != nil {
			return nil, err
		}
		newName = *name
	}
	newParent := node.ParentID
	if parentSet {
		if parent == nil {
			newParent = nil // 显式 null：移回根级
		} else {
			if *parent == nodeID {
				return nil, fmt.Errorf("%w: 不能把目录移动到自身下面", ErrInvalidArgument)
			}
			parentNode, err := loadNodeInProject(s.db, *parent, node.ProjectID)
			if err != nil {
				return nil, err
			}
			inAncestry, err := s.nodeInAncestry(parentNode.ID, nodeID)
			if err != nil {
				return nil, err
			}
			if inAncestry {
				return nil, fmt.Errorf("%w: 不能把目录移动到其后代下面", ErrInvalidArgument)
			}
			p := parentNode.ID
			newParent = &p
		}
	}
	taken, err := sameNodeNameTaken(s.db, node.ProjectID, newParent, newName, nodeID)
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, fmt.Errorf("%w: 目标同级下已存在同名目录 %q", ErrConflict, newName)
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		path := newName
		if newParent != nil {
			var parent store.KnowledgeNode
			if err := tx.First(&parent, *newParent).Error; err != nil {
				return fmt.Errorf("查询新父目录: %w", err)
			}
			path = parent.Path + pathSep + newName
		}
		updates := map[string]any{"name": newName, "path": path, "updated_at": time.Now()}
		if parentSet {
			if newParent != nil {
				updates["parent_id"] = *newParent
			} else {
				updates["parent_id"] = nil // 移回根级：parent 置 NULL
			}
		}
		if err := tx.Model(&store.KnowledgeNode{}).Where("id = ?", nodeID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新目录: %w", err)
		}
		node.Name, node.Path, node.ParentID = newName, path, newParent
		return recomputeNodeSubtreePaths(tx, nodeID)
	})
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// DeleteKnowledgeNode 删除目录。非空目录——有子目录或直挂文档——409 拒绝（防止误删）。
func (s *KnowledgeService) DeleteKnowledgeNode(id *Identity, nodeID int64) error {
	var node store.KnowledgeNode
	if err := s.db.First(&node, nodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("查询目录: %w", err)
	}
	if err := s.authorize(id, node.ProjectID, ScopeDelete); err != nil {
		return err
	}
	var count int64
	if err := s.db.Model(&store.KnowledgeNode{}).Where("parent_id = ?", nodeID).Count(&count).Error; err != nil {
		return fmt.Errorf("查询子目录数: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: 目录下有 %d 个子目录，不能删除", ErrConflict, count)
	}
	if err := s.db.Model(&store.KnowledgeDoc{}).Where("node_id = ?", nodeID).Count(&count).Error; err != nil {
		return fmt.Errorf("查询目录下文档数: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: 目录下直挂 %d 篇文档，不能删除", ErrConflict, count)
	}
	res := s.db.Delete(&store.KnowledgeNode{}, nodeID)
	if res.Error != nil {
		return fmt.Errorf("删除目录: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// nodeInAncestry 判断 nodeID 是否在 from 的祖先链上（含 from 自身），用于移动防环。
func (s *KnowledgeService) nodeInAncestry(from, nodeID int64) (bool, error) {
	cur := from
	for {
		if cur == nodeID {
			return true, nil
		}
		var n store.KnowledgeNode
		err := s.db.Select("id", "parent_id").First(&n, cur).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("查询祖先链: %w", err)
		}
		if n.ParentID == nil {
			return false, nil
		}
		cur = *n.ParentID
	}
}

// recomputeNodeSubtreePaths 重算 nodeID 整棵子树的 path（不含自身——自身已由调用方写入）。
// 按 parent_id 逐层 BFS 下探，path = 父 path + "." + 本节点名（同模块树算法）。
func recomputeNodeSubtreePaths(tx *gorm.DB, nodeID int64) error {
	var self store.KnowledgeNode
	if err := tx.First(&self, nodeID).Error; err != nil {
		return fmt.Errorf("查询目录: %w", err)
	}
	type node struct {
		id   int64
		path string
	}
	queue := []node{}
	var children []store.KnowledgeNode
	if err := tx.Where("parent_id = ?", nodeID).Find(&children).Error; err != nil {
		return fmt.Errorf("查询子目录: %w", err)
	}
	for _, ch := range children {
		path := self.Path + pathSep + ch.Name
		if err := updateNodePath(tx, ch.ID, path); err != nil {
			return err
		}
		queue = append(queue, node{ch.ID, path})
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		var kids []store.KnowledgeNode
		if err := tx.Where("parent_id = ?", cur.id).Find(&kids).Error; err != nil {
			return fmt.Errorf("查询子目录: %w", err)
		}
		for _, ch := range kids {
			path := cur.path + pathSep + ch.Name
			if err := updateNodePath(tx, ch.ID, path); err != nil {
				return err
			}
			queue = append(queue, node{ch.ID, path})
		}
	}
	return nil
}

// updateNodePath 写回单个目录的重算路径（顺带更新 updated_at——行内容已变更）。
func updateNodePath(tx *gorm.DB, nodeID int64, path string) error {
	if err := tx.Model(&store.KnowledgeNode{}).Where("id = ?", nodeID).
		Updates(map[string]any{"path": path, "updated_at": time.Now()}).Error; err != nil {
		return fmt.Errorf("重算目录路径: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 文档 CRUD
// ---------------------------------------------------------------------------

// DocInput 创建文档入参。
type DocInput struct {
	Title     string
	ContentMd string
	NodeID    *int64 // nil=未归类
}

// DocPatch 更新文档入参（提供即覆盖）。NodeID 三态：NodeSet=false 不动
// 归属；NodeSet=true 且 NodeID=nil 移到未归类；否则归到 *NodeID 下。
type DocPatch struct {
	Title     *string
	ContentMd *string
	NodeID    *int64
	NodeSet   bool
}

// validateDocTitle 文档标题校验（非空、≤128 字符）。
func validateDocTitle(title string) error {
	if strings.TrimSpace(title) == "" {
		return fmt.Errorf("%w: 文档标题不能为空", ErrInvalidArgument)
	}
	if len([]rune(title)) > 128 {
		return fmt.Errorf("%w: 文档标题不能超过 128 字符", ErrInvalidArgument)
	}
	return nil
}

// validateDocContent 正文校验（≤200KB）。
func validateDocContent(content string) error {
	if len(content) > maxDocContentMD {
		return fmt.Errorf("%w: 文档正文超过 %d KB 上限", ErrInvalidArgument, maxDocContentMD>>10)
	}
	return nil
}

// loadDocForAuth 加载文档并按其所属项目鉴权（不存在 → 404，不泄露存在性）。
func (s *KnowledgeService) loadDocForAuth(id *Identity, docID int64, action string) (*store.KnowledgeDoc, error) {
	var doc store.KnowledgeDoc
	if err := s.db.First(&doc, docID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("查询文档: %w", err)
	}
	if err := s.authorize(id, doc.ProjectID, action); err != nil {
		return nil, err
	}
	if err := s.db.Model(&store.KnowledgeDocVersion{}).Where("doc_id = ?", docID).
		Select("COALESCE(MAX(version), 0)").Scan(&doc.CurrentVersion).Error; err != nil {
		return nil, err
	}
	return &doc, nil
}

// CreateKnowledgeDoc 创建文档（node_id 可空=未归类；title 非空、content_md ≤200KB）。
// 落库后由 FTS 触发器自动同步索引（sqlite）；同事务写首版本 v1（内容=创建后内容）。
func (s *KnowledgeService) CreateKnowledgeDoc(id *Identity, projectID int64, in DocInput) (*store.KnowledgeDoc, error) {
	if err := s.authorize(id, projectID, ScopeWrite); err != nil {
		return nil, err
	}
	if err := validateDocTitle(in.Title); err != nil {
		return nil, err
	}
	if err := validateDocContent(in.ContentMd); err != nil {
		return nil, err
	}
	if in.NodeID != nil {
		if _, err := loadNodeInProject(s.db, *in.NodeID, projectID); err != nil {
			return nil, err
		}
	}
	doc := store.KnowledgeDoc{
		ProjectID: projectID, NodeID: in.NodeID, Title: in.Title, ContentMd: in.ContentMd, CurrentVersion: 1, CreatedBy: id.UserID,
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&doc).Error; err != nil {
			return fmt.Errorf("创建文档: %w", err)
		}
		return insertDocVersion(tx, doc.ID, 1, in.ContentMd, id.UserID)
	}); err != nil {
		return nil, err
	}
	return &doc, nil
}

// ListDocsQuery 文档列表过滤（node_id 过滤 + keyword 标题模糊）。
type ListDocsQuery struct {
	ProjectID int64
	NodeID    *int64
	Keyword   string
}

// ListKnowledgeDocs 文档元数据列表（不返回正文 content_md——单篇可达 200KB，
// 正文走详情接口；按创建顺序）。
func (s *KnowledgeService) ListKnowledgeDocs(id *Identity, q ListDocsQuery) ([]store.KnowledgeDoc, error) {
	if err := s.authorize(id, q.ProjectID, ScopeRead); err != nil {
		return nil, err
	}
	base := s.db.Model(&store.KnowledgeDoc{}).Select("id", "project_id", "node_id", "title", "created_by", "created_at", "updated_at").
		Where("project_id = ?", q.ProjectID)
	if q.NodeID != nil {
		base = base.Where("node_id = ?", *q.NodeID)
	}
	if q.Keyword != "" {
		base = base.Where("title LIKE ? ESCAPE '\\'", likePattern(q.Keyword))
	}
	var docs []store.KnowledgeDoc
	if err := base.Order("id").Find(&docs).Error; err != nil {
		return nil, fmt.Errorf("查询文档列表: %w", err)
	}
	for i := range docs {
		if err := s.db.Model(&store.KnowledgeDocVersion{}).Where("doc_id = ?", docs[i].ID).
			Select("COALESCE(MAX(version), 0)").Scan(&docs[i].CurrentVersion).Error; err != nil {
			return nil, err
		}
	}
	return docs, nil
}

// GetKnowledgeDoc 文档详情（含正文）。
func (s *KnowledgeService) GetKnowledgeDoc(id *Identity, docID int64) (*store.KnowledgeDoc, error) {
	return s.loadDocForAuth(id, docID, ScopeRead)
}

// UpdateKnowledgeDoc 更新文档（覆盖语义）。至少提供 title / content_md /
// node_id 之一；node 三态见 DocPatch。保存即快照：同事务写一行新版本
// （version = 最大 +1，content = 保存后的新内容——与用例保存快照同款）。
func (s *KnowledgeService) UpdateKnowledgeDoc(id *Identity, docID int64, p DocPatch) (*store.KnowledgeDoc, error) {
	doc, err := s.loadDocForAuth(id, docID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if p.Title == nil && p.ContentMd == nil && !p.NodeSet {
		return nil, fmt.Errorf("%w: 至少提供 title / content_md / node_id 之一", ErrInvalidArgument)
	}
	updates := map[string]any{}
	if p.Title != nil {
		if err := validateDocTitle(*p.Title); err != nil {
			return nil, err
		}
		updates["title"] = *p.Title
		doc.Title = *p.Title
	}
	if p.ContentMd != nil {
		if err := validateDocContent(*p.ContentMd); err != nil {
			return nil, err
		}
		updates["content_md"] = *p.ContentMd
		doc.ContentMd = *p.ContentMd
	}
	if p.NodeSet {
		if p.NodeID != nil {
			if _, err := loadNodeInProject(s.db, *p.NodeID, doc.ProjectID); err != nil {
				return nil, err
			}
			updates["node_id"] = *p.NodeID
			doc.NodeID = p.NodeID
		} else {
			updates["node_id"] = nil // 显式 null：移到未归类
			doc.NodeID = nil
		}
	}
	if len(updates) == 0 {
		return nil, fmt.Errorf("%w: 未提供任何要修改的字段", ErrInvalidArgument)
	}
	now := time.Now()
	updates["updated_at"] = now
	version := 0
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&store.KnowledgeDoc{}).Where("id = ?", docID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新文档: %w", err)
		}
		// 保存即快照：版本号在事务内取最大 +1（并发撞号由 UNIQUE(doc_id, version) 兜底回滚）
		version, err = nextDocVersion(tx, docID)
		if err != nil {
			return err
		}
		return insertDocVersion(tx, docID, version, doc.ContentMd, id.UserID)
	})
	if err != nil {
		return nil, err
	}
	doc.UpdatedAt = now
	doc.CurrentVersion = version
	return doc, nil
}

// DeleteKnowledgeDoc 删除文档（FTS 索引由触发器同步清理；版本链随 doc_id 级联删除）。
func (s *KnowledgeService) DeleteKnowledgeDoc(id *Identity, docID int64) error {
	_, err := s.loadDocForAuth(id, docID, ScopeDelete)
	if err != nil {
		return err
	}
	res := s.db.Delete(&store.KnowledgeDoc{}, docID)
	if res.Error != nil {
		return fmt.Errorf("删除文档: %w", res.Error)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 文档版本链（语义对齐用例版本链 service/versions.go：保存即快照、历史只增不改）
// ---------------------------------------------------------------------------

// DocVersionBrief 文档版本概要（列表元素：version/created_by/created_at）。
type DocVersionBrief struct {
	Version   int
	CreatedBy int64
	CreatedAt time.Time
}

// DocVersionDetail 文档版本详情（含保存时刻的 MD 全文快照）。
type DocVersionDetail struct {
	Version   int
	CreatedBy int64
	CreatedAt time.Time
	ContentMd string
}

// ListDocVersions 文档版本概要列表（按版本号降序，同用例版本列表习惯；读=任意项目成员）。
func (s *KnowledgeService) ListDocVersions(id *Identity, docID int64) ([]DocVersionBrief, error) {
	if _, err := s.loadDocForAuth(id, docID, ScopeRead); err != nil {
		return nil, err
	}
	var rows []store.KnowledgeDocVersion
	if err := s.db.Where("doc_id = ?", docID).Order("version DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询文档版本列表: %w", err)
	}
	out := make([]DocVersionBrief, 0, len(rows))
	for _, r := range rows {
		out = append(out, DocVersionBrief{Version: r.Version, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// GetDocVersion 文档版本详情（含保存时刻 MD 全文；读=任意项目成员；版本不存在 404）。
func (s *KnowledgeService) GetDocVersion(id *Identity, docID int64, version int) (*DocVersionDetail, error) {
	if _, err := s.loadDocForAuth(id, docID, ScopeRead); err != nil {
		return nil, err
	}
	row, err := s.loadDocVersionRow(docID, version)
	if err != nil {
		return nil, err
	}
	return &DocVersionDetail{Version: row.Version, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt, ContentMd: row.Content}, nil
}

// KnowledgeDocDiff 两个知识文档不可变快照的逐行差异。
type KnowledgeDocDiff struct {
	FromVersion int
	ToVersion   int
	Lines       []SkillDiffLine
}

func (s *KnowledgeService) DiffKnowledgeDocVersions(id *Identity, docID int64, fromVersion, toVersion int) (*KnowledgeDocDiff, error) {
	if fromVersion < 1 || toVersion < 1 {
		return nil, fmt.Errorf("%w: diff versions must be positive", ErrInvalidArgument)
	}
	from, err := s.GetDocVersion(id, docID, fromVersion)
	if err != nil {
		return nil, err
	}
	to, err := s.GetDocVersion(id, docID, toVersion)
	if err != nil {
		return nil, err
	}
	return &KnowledgeDocDiff{FromVersion: fromVersion, ToVersion: toVersion, Lines: diffSkillLines(from.ContentMd, to.ContentMd)}, nil
}

// RestoreDocVersion 恢复指定版本：把该版本内容保存为文档当前内容并生成新版本
// （历史不删不改）；权限同文档编辑（写门）。FTS 索引随触发器同步（sqlite）。
func (s *KnowledgeService) RestoreDocVersion(id *Identity, docID int64, version int) (*store.KnowledgeDoc, error) {
	doc, err := s.loadDocForAuth(id, docID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	row, err := s.loadDocVersionRow(docID, version)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	newVersion := 0
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&store.KnowledgeDoc{}).Where("id = ?", docID).
			Updates(map[string]any{"content_md": row.Content, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("恢复文档版本: %w", err)
		}
		newVersion, err = nextDocVersion(tx, docID)
		if err != nil {
			return err
		}
		return insertDocVersion(tx, docID, newVersion, row.Content, id.UserID)
	})
	if err != nil {
		return nil, err
	}
	doc.ContentMd = row.Content
	doc.UpdatedAt = now
	doc.CurrentVersion = newVersion
	return doc, nil
}

// insertDocVersion 在事务内写入一条文档版本快照（version 号由调用方计算）。
func insertDocVersion(tx *gorm.DB, docID int64, version int, content string, userID int64) error {
	row := store.KnowledgeDocVersion{DocID: docID, Version: version, Content: content, CreatedBy: userID}
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("写入文档版本快照: %w", err)
	}
	return nil
}

// nextDocVersion 取文档下一版本号（事务内最大 version + 1；存量文档无记录时从 1 起。
// 并发撞号由 UNIQUE(doc_id, version) 约束兜底回滚整次保存）。
func nextDocVersion(tx *gorm.DB, docID int64) (int, error) {
	var max int
	if err := tx.Raw("SELECT COALESCE(MAX(version), 0) FROM knowledge_doc_versions WHERE doc_id = ?", docID).
		Scan(&max).Error; err != nil {
		return 0, fmt.Errorf("查询文档最大版本号: %w", err)
	}
	return max + 1, nil
}

// loadDocVersionRow 加载指定文档版本记录（不存在 → ErrNotFound）。
func (s *KnowledgeService) loadDocVersionRow(docID int64, version int) (*store.KnowledgeDocVersion, error) {
	var row store.KnowledgeDocVersion
	if err := s.db.Where("doc_id = ? AND version = ?", docID, version).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: 版本 %d 不存在", ErrNotFound, version)
		}
		return nil, fmt.Errorf("查询文档版本: %w", err)
	}
	return &row, nil
}

// ---------------------------------------------------------------------------
// 三源检索
// ---------------------------------------------------------------------------

// SearchHit 三源检索单条命中。
type SearchHit struct {
	Type    string // doc | defect | case
	ID      int64
	Title   string
	Snippet string
}

// Search 三源检索：文档（FTS5/ILIKE，见 store/search.go）+ 缺陷（title+description 实时
// LIKE）+ 用例（title+steps JSON 文本实时 LIKE），按类型分组各 top 5，doc → defect →
// case 顺序返回。typ 过滤单一源（空 = 三源全查）。
func (s *KnowledgeService) Search(id *Identity, projectID int64, q, typ string) ([]SearchHit, error) {
	if err := s.authorize(id, projectID, ScopeRead); err != nil {
		return nil, err
	}
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, fmt.Errorf("%w: 检索关键词 q 不能为空", ErrInvalidArgument)
	}
	switch typ {
	case "", SearchTypeDoc, SearchTypeDefect, SearchTypeCase:
	default:
		return nil, fmt.Errorf("%w: type 取值非法（可选 doc/defect/case）", ErrInvalidArgument)
	}
	keywords := []string{q}
	var out []SearchHit
	if typ == "" || typ == SearchTypeDoc {
		hits, err := store.SearchKnowledgeDocs(s.db, projectID, keywords, searchHitLimit)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			out = append(out, SearchHit{
				Type: SearchTypeDoc, ID: h.ID, Title: h.Title,
				Snippet: snippetAround(h.ContentMd, h.Title, keywords),
			})
		}
	}
	if typ == "" || typ == SearchTypeDefect {
		var defects []store.Defect
		if err := s.searchRows(&store.Defect{}, projectID, []string{"title", "description"}, keywords, &defects).Error; err != nil {
			return nil, err
		}
		for i := range defects {
			out = append(out, SearchHit{
				Type: SearchTypeDefect, ID: defects[i].ID, Title: defects[i].Title,
				Snippet: snippetAround(defects[i].Description, defects[i].Title, keywords),
			})
		}
	}
	if typ == "" || typ == SearchTypeCase {
		var cases []store.TestCase
		if err := s.searchRows(&store.TestCase{}, projectID, []string{"title", "steps"}, keywords, &cases).Error; err != nil {
			return nil, err
		}
		for i := range cases {
			out = append(out, SearchHit{
				Type: SearchTypeCase, ID: cases[i].ID, Title: cases[i].Title,
				Snippet: snippetAround(caseSearchText(&cases[i]), cases[i].Title, keywords),
			})
		}
	}
	return out, nil
}

// searchRows 缺陷/用例实时 LIKE 检索（OR 语义，任一列命中任一关键词即返回，按 id 序
// 截断 limit）。PG 侧换 ILIKE（大小写语义与 SQLite LIKE 的 ASCII 折叠对齐）。
func (s *KnowledgeService) searchRows(model any, projectID int64, cols, keywords []string, out any) *gorm.DB {
	op := "LIKE"
	if s.db.Dialector != nil && s.db.Dialector.Name() == "postgres" {
		op = "ILIKE"
	}
	conds := make([]string, 0, len(keywords))
	args := make([]any, 0, len(keywords)*len(cols))
	for _, k := range keywords {
		var colConds []string
		for _, col := range cols {
			colConds = append(colConds, col+" "+op+" ? ESCAPE '\\'")
			args = append(args, likePattern(k))
		}
		conds = append(conds, "("+strings.Join(colConds, " OR ")+")")
	}
	return s.db.Model(model).Where("project_id = ?", projectID).
		Where(strings.Join(conds, " OR "), args...).
		Order("id").Limit(searchHitLimit).Find(out)
}

// caseSearchText 用例的可检索纯文本（标题 + 各步骤 step/expected——steps 列为 JSON
// 文本，snippet 从拼好的纯文本截取以免带出 JSON 结构）。
func caseSearchText(tc *store.TestCase) string {
	var b strings.Builder
	b.WriteString(tc.Title)
	for _, st := range tc.Steps {
		b.WriteString("\n")
		b.WriteString(st.Step)
		b.WriteString(st.Expected)
	}
	return b.String()
}

// snippetAround 从 text 中截取首个命中关键词的上下文片段（宽度 snippetWidth 字符，
// 命中点居中、边界收敛、被截断侧加省略号；大小写不敏感）。text 无命中时截取
// fallback 的前段（标题本身通常即关键词所在）。
func snippetAround(text, fallback string, keywords []string) string {
	runes := []rune(text)
	lower := strings.ToLower(text)
	for _, k := range keywords {
		idx := strings.Index(lower, strings.ToLower(k))
		if idx < 0 {
			continue
		}
		hitIdx := len([]rune(text[:idx]))
		hitLen := len([]rune(k))
		half := (snippetWidth - hitLen) / 2
		if half < 0 {
			half = 0
		}
		start, end := hitIdx-half, hitIdx-half+snippetWidth
		if start < 0 {
			start = 0
		}
		if end > len(runes) {
			end = len(runes)
		}
		var b strings.Builder
		if start > 0 {
			b.WriteString("…")
		}
		b.WriteString(string(runes[start:end]))
		if end < len(runes) {
			b.WriteString("…")
		}
		return b.String()
	}
	if len(runes) <= snippetWidth {
		return string(runes)
	}
	return string(runes[:snippetWidth]) + "…"
}

// ---------------------------------------------------------------------------
// RAG 注入上下文（generation.go 在 buildPlanPrompts 前调用）
// ---------------------------------------------------------------------------

// ragKeywordScanRunes 关键词提取扫描窗口（PRD 前 256 字符——开头通常承载主题）。
const ragKeywordScanRunes = 256

// ragMaxKeywords RAG 检索关键词数上限。
const ragMaxKeywords = 8

// RAGContext 按 PRD 提取关键词并检索项目知识库文档 top 3，组装 RAG 注入上下文段
// （「标题：snippet」逐行）。命中为空返回空串；检索失败降级为空串（WARN 不阻断生成）。
// 内部系统行为（AI 生成链路调用），不经权限矩阵。
func (s *KnowledgeService) RAGContext(projectID int64, prd string) string {
	return s.ragContext(projectID, extractKeywords(prd))
}

// ragContextForSources 分别提取各来源关键词后轮询去重合并，避免长文本挤占其他来源的预算。
func (s *KnowledgeService) ragContextForSources(projectID int64, sources ...string) string {
	keywordSets := make([][]string, len(sources))
	for i, source := range sources {
		keywordSets[i] = extractKeywords(source)
	}
	return s.ragContext(projectID, interleaveRAGKeywords(keywordSets))
}

// interleaveRAGKeywords 按来源轮询合并关键词，保持原有总上限；单来源为空时其他来源不受影响。
func interleaveRAGKeywords(keywordSets [][]string) []string {
	out := make([]string, 0, ragMaxKeywords)
	seen := make(map[string]struct{}, ragMaxKeywords)
	for i := 0; i < ragMaxKeywords && len(out) < ragMaxKeywords; i++ {
		for _, keywords := range keywordSets {
			if i >= len(keywords) {
				continue
			}
			keyword := keywords[i]
			if _, ok := seen[keyword]; ok {
				continue
			}
			seen[keyword] = struct{}{}
			out = append(out, keyword)
			if len(out) == ragMaxKeywords {
				return out
			}
		}
	}
	return out
}

func (s *KnowledgeService) ragContext(projectID int64, keywords []string) string {
	if len(keywords) == 0 {
		return ""
	}
	hits, err := store.SearchKnowledgeDocs(s.db, projectID, keywords, ragDocLimit)
	if err != nil {
		slog.Warn("RAG 知识库检索失败，跳过注入", "err", err, "project_id", projectID)
		return ""
	}
	if len(hits) == 0 {
		return ""
	}
	var b strings.Builder
	for i, h := range hits {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("- ")
		b.WriteString(h.Title)
		b.WriteString("：")
		b.WriteString(snippetAround(h.ContentMd, h.Title, keywords))
	}
	return b.String()
}

// extractKeywords 从 PRD 提取检索关键词（简化实现，见文件头说明）：前 256 rune 内按
// 词元边界切段；ASCII 词（≥2 字符、非纯数字）整词保留；CJK 连续段切 2 字滑窗（真实
// 中文词多为 2 字，滑窗保证命中面——C 段内无空格分不出词，滑窗是保守的近邻组合）。
// 去重后取前 8 个（顺序即提取顺序）。
func extractKeywords(prd string) []string {
	runes := []rune(prd)
	if len(runes) > ragKeywordScanRunes {
		runes = runes[:ragKeywordScanRunes]
	}
	var out []string
	seen := map[string]struct{}{}
	add := func(k string) {
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	var buf []rune // 当前段（连续字母/数字/汉字；汉字串与 ASCII 串互斥分段）
	flush := func() {
		if len(buf) == 0 {
			return
		}
		if isHan(buf[0]) {
			for i := 0; i+1 < len(buf); i++ { // CJK 段 2 字滑窗
				add(string(buf[i : i+2]))
			}
		} else if len(buf) >= 2 && !allDigits(buf) {
			add(string(buf))
		}
		buf = buf[:0]
	}
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if len(buf) > 0 && isHan(r) != isHan(buf[0]) {
				flush() // 汉字与 ASCII 词元互斥分段
			}
			buf = append(buf, r)
		} else {
			flush()
		}
	}
	flush()
	if len(out) > ragMaxKeywords {
		out = out[:ragMaxKeywords]
	}
	return out
}

// isHan 是否汉字（CJK 段判定）。
func isHan(r rune) bool { return unicode.Is(unicode.Han, r) }

// allDigits 是否全数字（纯数字词元无检索价值，丢弃）。
func allDigits(runes []rune) bool {
	for _, r := range runes {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
