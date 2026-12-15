-- 知识库（M5-1，设计见 docs/m5-plan.md §2）：项目级文档库（目录树 + MD 文档），
-- 为三源检索（文档/缺陷/用例）与 AI 生成 RAG 注入提供语料。延续既有约定：
-- 类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上可执行；
-- BIGINT 主键由应用层生成（internal/store/id.go，雪花样式）。
--
-- FTS5 虚表不进迁移（PG 无 FTS5，且 golang-migrate 单文件多语句在两种库上的兼容面不同）：
-- SQLite 的 knowledge_docs_fts（external content 模式 + 触发器同步）由 store 层启动时惰性创建
-- （internal/store/search.go 的 EnsureKnowledgeFTS），PG 跳过、检索走 ILIKE 兜底。

-- knowledge_nodes：知识库目录树。语义完全沿用模块树（modules）：parent_id + 物化路径 path
-- （名称以 "." 连接，仅展示；组树/父子判定一律走 parent_id）；根节点 parent_id 为 NULL；
-- 同 parent 下 name 唯一由应用层校验（重名 409）；非空节点（有子节点或直挂文档）拒绝删除。
CREATE TABLE IF NOT EXISTS knowledge_nodes (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    parent_id BIGINT REFERENCES knowledge_nodes(id),
    name TEXT NOT NULL,
    path TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_knowledge_nodes_project ON knowledge_nodes(project_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_nodes_parent ON knowledge_nodes(parent_id);

-- knowledge_docs：知识库 MD 文档。node_id 可空（NULL=未归类）；版本链不做
-- （更新即覆盖，沿用 git 式编辑即可，见 m5-plan §2）；title 非空、content_md ≤200KB
-- 由应用层校验。文档为三源检索的 doc 源（SQLite 侧 FTS5 同步、PG 侧 ILIKE）。
CREATE TABLE IF NOT EXISTS knowledge_docs (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    node_id BIGINT REFERENCES knowledge_nodes(id),
    title TEXT NOT NULL,
    content_md TEXT NOT NULL DEFAULT '',
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_knowledge_docs_project ON knowledge_docs(project_id);
CREATE INDEX IF NOT EXISTS idx_knowledge_docs_node ON knowledge_docs(node_id);
