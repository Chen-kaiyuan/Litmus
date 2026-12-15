-- AI 生成会话三表（M2-3）：会话即草稿容器，状态机 draft → plan_review → generating
-- → cases_review → adopted / failed（详见 internal/service/generation.go 文件头）
-- 延续既有约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上可执行
-- BIGINT 主键由应用层生成（internal/store/id.go，雪花样式），保证跨库行为一致
-- steps/tags 为 JSON 文本列，由应用层序列化（复用 test_cases 的 jsonList 模式）

-- ai_generation_sessions：生成会话主表。
-- prd_source：feishu/upload/text；prd_ref 为链接或文件名（可空）；
-- prd_content 为发起时刻的 PRD 快照文本（风格样本与重生成均以此为准，不二次拉取）；
-- provider_type/model 记录发起时装配的 Provider 与模型名（mock 或配置的模型名）；
-- error 仅 failed 状态使用（Provider 错误 / 解析失败），其余状态为 NULL
CREATE TABLE IF NOT EXISTS ai_generation_sessions (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id),
    created_by BIGINT NOT NULL REFERENCES users(id),
    prd_source TEXT NOT NULL,
    prd_ref TEXT,
    prd_content TEXT NOT NULL,
    status TEXT NOT NULL,
    provider_type TEXT NOT NULL,
    model TEXT NOT NULL,
    error TEXT,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_ai_generation_sessions_project ON ai_generation_sessions(project_id);

-- ai_plan_items：AI 生成的测试计划行。module_name 是 AI 建议文本（非绑定 modules.id，
-- 归属模块在采纳草稿时由用户指定）；adopted 三态：NULL=未处理 / true=采纳 / false=拒绝，
-- generate-cases 仅消费 adopted=true 的行
CREATE TABLE IF NOT EXISTS ai_plan_items (
    id BIGINT PRIMARY KEY,
    session_id BIGINT NOT NULL REFERENCES ai_generation_sessions(id) ON DELETE CASCADE,
    module_name TEXT NOT NULL,
    scope TEXT NOT NULL,
    priority TEXT NOT NULL,
    notes TEXT NOT NULL,
    adopted BOOLEAN,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_ai_plan_items_session ON ai_plan_items(session_id);

-- ai_case_drafts：AI 生成的用例草稿。plan_item_id 关联生成所依据的计划行（regenerate plan
-- 级联删除计划行时草稿一并清除）；steps/tags 结构与 test_cases 一致（JSON 文本列）；
-- adopted 三态同计划行；adopted_case_id 在采纳（adopted=true）后回填正式用例 ID
CREATE TABLE IF NOT EXISTS ai_case_drafts (
    id BIGINT PRIMARY KEY,
    session_id BIGINT NOT NULL REFERENCES ai_generation_sessions(id) ON DELETE CASCADE,
    plan_item_id BIGINT NOT NULL REFERENCES ai_plan_items(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    precondition TEXT NOT NULL,
    priority TEXT NOT NULL,
    steps TEXT NOT NULL,
    tags TEXT NOT NULL,
    adopted BOOLEAN,
    adopted_case_id BIGINT,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_ai_case_drafts_session ON ai_case_drafts(session_id);
