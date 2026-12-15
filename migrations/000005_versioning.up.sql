-- 版本链与乐观锁（MR-5）：test_case_versions + test_cases.version
-- 延续既有约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上可执行
-- BIGINT 主键由应用层生成（internal/store/id.go，雪花样式），保证跨库行为一致

-- test_case_versions：用例版本链。每次保存（创建/更新/回滚）各写一行全量快照，历史只增不改；
-- snapshot 为 JSON 文本（module_id/case_no/title/precondition/priority/tags/requirement/steps），
-- 由应用层序列化（迁移不做 SQL 拼接构造 JSON，规避跨库 JSON 函数差异与转义陷阱）
CREATE TABLE IF NOT EXISTS test_case_versions (
    id BIGINT PRIMARY KEY,
    case_id BIGINT NOT NULL REFERENCES test_cases(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    snapshot TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (case_id, version)
);
CREATE INDEX IF NOT EXISTS idx_test_case_versions_case_id ON test_case_versions(case_id);

-- test_cases.version：当前版本号（乐观锁基准，保存成功后 +1）
-- 存量用例回填策略：置 0 表示"尚未进入版本链"，首次保存时由应用层补写 v1 快照（迁移前内容）
-- 再生成 v2（保存后内容）——历史不丢；新用例由应用层创建即 version=1 并写 v1 快照
ALTER TABLE test_cases ADD COLUMN version INTEGER NOT NULL DEFAULT 0;
