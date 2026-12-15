-- 知识库文档版本链：knowledge_doc_versions。语义对齐用例版本链（migrations/000005）：
-- 每次保存（创建/更新/恢复）各写一行内容快照，历史只增不改；恢复以目标版本内容生成
-- 新版本（不破坏历史）。content 存保存后的新值（最新版本 = 文档当前内容），MD 全文直存
-- 文本（无 JSON 序列化，文档版本只跟内容）；doc_id + version 唯一。存量文档无历史可补
-- （knowledge_docs 无版本号列）：升级后首次保存从 v1 起记。
-- 延续既有约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种
-- 数据库上可执行；BIGINT 主键由应用层生成（internal/store/id.go，雪花样式）。
CREATE TABLE IF NOT EXISTS knowledge_doc_versions (
    id BIGINT PRIMARY KEY,
    doc_id BIGINT NOT NULL REFERENCES knowledge_docs(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    content TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (doc_id, version)
);
CREATE INDEX IF NOT EXISTS idx_knowledge_doc_versions_doc_id ON knowledge_doc_versions(doc_id);
