-- 附件与缺陷草稿两表（M3-2，设计见 docs/m3-plan.md §2 与 §3）：
-- 附件是执行域产物（挂在"计划-用例实例"plan item 上，也可暂不挂载），本地磁盘存储，
-- 库内仅记元数据；一键转缺陷草稿由失败/阻塞的计划项拼装复现步骤全文（快照 + 步骤结果），
-- M4 缺陷域落地后转正式缺陷。延续既有约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），
-- 同一份迁移在两种数据库上可执行；BIGINT 主键由应用层生成（internal/store/id.go，雪花样式）。

-- attachments：附件元数据行。plan_item_id 可空（未挂载=通用附件，可后挂到缺陷草稿）；
-- 挂载后随计划项删除自动摘挂（ON DELETE SET NULL，附件本体保留不级联删除）；
-- file_name 仅作展示与下载时的 Content-Disposition，磁盘文件名用生成 ID（防路径穿越），
-- storage_path 相对服务运行目录（默认 data/attachments/，目录不入库）
CREATE TABLE IF NOT EXISTS attachments (
    id BIGINT PRIMARY KEY,
    plan_item_id BIGINT REFERENCES test_plan_items(id) ON DELETE SET NULL,
    file_name TEXT NOT NULL,
    storage_path TEXT NOT NULL,
    size BIGINT NOT NULL,
    content_type TEXT NOT NULL,
    uploaded_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_attachments_item ON attachments(plan_item_id);

-- defect_drafts：缺陷草稿（预填复现步骤，等待 M4 转正式缺陷）。
-- source_item_id 仅记录来源计划项（不设外键——计划删除后草稿仍保留，repro_steps 已是全文快照）；
-- attachment_ids 为 JSON 文本列（ID 字符串数组，如 ["1","2"]，防 JS Number 精度丢失）
CREATE TABLE IF NOT EXISTS defect_drafts (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id),
    source_item_id BIGINT NOT NULL,
    title TEXT NOT NULL,
    repro_steps TEXT NOT NULL,
    attachment_ids TEXT NOT NULL DEFAULT '[]',
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_defect_drafts_project ON defect_drafts(project_id);
CREATE INDEX IF NOT EXISTS idx_defect_drafts_source_item ON defect_drafts(source_item_id);
