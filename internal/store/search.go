// 知识库文档检索层（M5-1）：统一接口抹平 SQLite/PG 的全文检索差异。
//
// 取舍说明（设计基线 m5-plan §3「三源检索」+ §7 风险）：
//   - SQLite：FTS5 external content 虚表（BM25 排序）+ 触发器同步；因 SQLite 默认 unicode61
//     分词把连续 CJK 文本切成整句单 token（实测 MATCH '登录' 无法命中「用户登录功能」，
//     trigram 分词又要求 ≥3 字符），故查询走「FTS 与 LIKE 双路合并」——FTS 兜住英文/独立词
//     的 BM25 排序，LIKE 兜住中文子串命中（小规模下可接受，BM25 退化风险已在 m5-plan §7 列明）
//   - PG：无 FTS5，ILIKE 单路（向量检索为切 PG + pgvector 后的后续增强）
//   - FTS5 虚表与触发器不进迁移（PG 分支无法执行），由 EnsureKnowledgeFTS 在启动时按
//     db 类型惰性创建（幂等 IF NOT EXISTS）
package store

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// DocHit 知识库文档检索命中行（ContentMd 供 service 层生成关键词上下文 snippet）。
type DocHit struct {
	ID        int64
	Title     string
	ContentMd string `gorm:"column:content_md"`
}

// defaultSearchLimit 单源检索缺省上限。
const defaultSearchLimit = 5

// ftsStatements SQLite 侧 FTS5 惰性建表语句（external content 模式：索引列直连
// knowledge_docs 行，触发器在增删改时双向同步；content_rowid 用隐式 rowid——
// knowledge_docs 主键为应用层雪花 ID，非 INTEGER PRIMARY KEY）。
var ftsStatements = []string{
	`CREATE VIRTUAL TABLE IF NOT EXISTS knowledge_docs_fts USING fts5(
		title, content_md,
		content='knowledge_docs', content_rowid='rowid'
	)`,
	`CREATE TRIGGER IF NOT EXISTS knowledge_docs_fts_ai AFTER INSERT ON knowledge_docs BEGIN
		INSERT INTO knowledge_docs_fts(rowid, title, content_md) VALUES (new.rowid, new.title, new.content_md);
	END`,
	`CREATE TRIGGER IF NOT EXISTS knowledge_docs_fts_ad AFTER DELETE ON knowledge_docs BEGIN
		INSERT INTO knowledge_docs_fts(knowledge_docs_fts, rowid, title, content_md)
		VALUES ('delete', old.rowid, old.title, old.content_md);
	END`,
	`CREATE TRIGGER IF NOT EXISTS knowledge_docs_fts_au AFTER UPDATE ON knowledge_docs BEGIN
		INSERT INTO knowledge_docs_fts(knowledge_docs_fts, rowid, title, content_md)
		VALUES ('delete', old.rowid, old.title, old.content_md);
		INSERT INTO knowledge_docs_fts(rowid, title, content_md) VALUES (new.rowid, new.title, new.content_md);
	END`,
}

// EnsureKnowledgeFTS 初始化知识库 FTS5 索引（SQLite only，幂等）：建虚表与同步触发器。
// PG 返回 nil（检索走 ILIKE）。调用时机：服务启动迁移完成后（cmd/server 与测试夹具）。
func EnsureKnowledgeFTS(db *gorm.DB) error {
	if db.Dialector == nil || db.Dialector.Name() != "sqlite" {
		return nil
	}
	for _, stmt := range ftsStatements {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("初始化知识库 FTS5（%q…）: %w", stmt[:40], err)
		}
	}
	return nil
}

// SearchKnowledgeDocs 项目内文档关键词检索（OR 语义：任一关键词命中即返回）。
// sqlite 走 FTS5 + LIKE 双路合并（FTS 命中排前，去重）；pg 走 ILIKE 单路。
// keywords 为空返回空；limit ≤0 时取缺省 5。
func SearchKnowledgeDocs(db *gorm.DB, projectID int64, keywords []string, limit int) ([]DocHit, error) {
	keywords = cleanKeywords(keywords)
	if len(keywords) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	if isPostgres(db) {
		return searchDocsILIKE(db, projectID, keywords, limit)
	}
	return searchDocsSQLite(db, projectID, keywords, limit)
}

// searchDocsSQLite FTS5（BM25 排序）+ LIKE 兜底双路合并：FTS 命中排前，
// LIKE 命中去重追加，截断到 limit。FTS 查询错误（关键词含特殊语法）降级只走 LIKE。
func searchDocsSQLite(db *gorm.DB, projectID int64, keywords []string, limit int) ([]DocHit, error) {
	var fts []DocHit
	err := db.Raw(`SELECT d.id, d.title, d.content_md
		FROM knowledge_docs_fts f JOIN knowledge_docs d ON d.rowid = f.rowid
		WHERE d.project_id = ? AND knowledge_docs_fts MATCH ?
		ORDER BY f.rank LIMIT ?`, projectID, ftsMatchExpr(keywords), limit).Scan(&fts).Error
	if err != nil {
		fts = nil // FTS 语法容错降级：MATCH 表达式异常时只走 LIKE 兜底
	}
	like, err := searchDocsLIKE(db, projectID, keywords, limit)
	if err != nil {
		return nil, err
	}
	return mergeDocHits(fts, like, limit), nil
}

// searchDocsILIKE PG 单路：ILIKE 不区分大小写（LIKE 侧 ESCAPE '\' + 转义 % _ \，语义同用例库过滤）。
func searchDocsILIKE(db *gorm.DB, projectID int64, keywords []string, limit int) ([]DocHit, error) {
	conds, args := likeConds("ILIKE", keywords)
	args = append([]any{projectID}, args...)
	args = append(args, limit)
	var hits []DocHit
	err := db.Raw(`SELECT id, title, content_md FROM knowledge_docs
		WHERE project_id = ? AND (`+strings.Join(conds, " OR ")+`) ORDER BY id LIMIT ?`, args...).Scan(&hits).Error
	if err != nil {
		return nil, fmt.Errorf("PG 检索知识库文档: %w", err)
	}
	return hits, nil
}

// searchDocsLIKE SQLite LIKE 兜底路（title + content_md，多关键词 OR）。
func searchDocsLIKE(db *gorm.DB, projectID int64, keywords []string, limit int) ([]DocHit, error) {
	conds, args := likeConds("LIKE", keywords)
	args = append([]any{projectID}, args...)
	args = append(args, limit)
	var hits []DocHit
	err := db.Raw(`SELECT id, title, content_md FROM knowledge_docs
		WHERE project_id = ? AND (`+strings.Join(conds, " OR ")+`) ORDER BY id LIMIT ?`, args...).Scan(&hits).Error
	if err != nil {
		return nil, fmt.Errorf("LIKE 检索知识库文档: %w", err)
	}
	return hits, nil
}

// likeConds 生成每个关键词一组的 (title OP ? OR content_md OP ?) 条件与参数。
// 注意 raw string 内 '\' 即单反斜杠（ESCAPE 子句要求单字符转义符）。
func likeConds(op string, keywords []string) (conds []string, args []any) {
	conds = make([]string, 0, len(keywords))
	args = make([]any, 0, len(keywords)*2)
	for _, k := range keywords {
		p := likePattern(k)
		conds = append(conds, `(title `+op+` ? ESCAPE '\' OR content_md `+op+` ? ESCAPE '\')`)
		args = append(args, p, p)
	}
	return conds, args
}

// ftsMatchExpr 构造 FTS5 MATCH 表达式：关键词以双引号包裹为短语字面量（内部双引号
// 转义为两个双引号），OR 连接——包裹后保留字（OR/AND/NOT）与操作符不再参与语法解析。
func ftsMatchExpr(keywords []string) string {
	parts := make([]string, 0, len(keywords))
	for _, k := range keywords {
		parts = append(parts, `"`+strings.ReplaceAll(k, `"`, `""`)+`"`)
	}
	return strings.Join(parts, " OR ")
}

// mergeDocHits 合并双路命中（首参优先排前，按 ID 去重，截断 limit）。
func mergeDocHits(primary, secondary []DocHit, limit int) []DocHit {
	seen := make(map[int64]struct{}, len(primary)+len(secondary))
	out := make([]DocHit, 0, limit)
	for _, group := range [][]DocHit{primary, secondary} {
		for _, h := range group {
			if _, ok := seen[h.ID]; ok {
				continue
			}
			seen[h.ID] = struct{}{}
			out = append(out, h)
			if len(out) == limit {
				return out
			}
		}
	}
	return out
}

// cleanKeywords 去空白、去空串。
func cleanKeywords(keywords []string) []string {
	out := make([]string, 0, len(keywords))
	for _, k := range keywords {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// likePattern 构造 LIKE/ILIKE 模糊匹配串（转义元字符 \ % _，配合 SQL 侧 ESCAPE '\'）。
func likePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

// isPostgres 当前连接是否 PG。
func isPostgres(db *gorm.DB) bool {
	return db.Dialector != nil && db.Dialector.Name() == "postgres"
}
