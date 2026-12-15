-- 测试计划三表（M3-1，设计见 docs/m3-plan.md §2 与 docs/design-decisions.md §4）：
-- 测试计划 = 用例库的引用快照（非复制）——创建计划时逐用例固化全量快照进 test_plan_items.snapshot，
-- 之后用例的任何修改（含删除）不影响已建快照；执行结果挂在"计划-用例实例"（plan item）上，历史互不污染。
-- 延续既有约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上可执行
-- BIGINT 主键由应用层生成（internal/store/id.go，雪花样式），保证跨库行为一致
-- snapshot 为 JSON 文本列（PlanSnapshot 序列化：case_no/title/precondition/priority/steps/tags）

-- test_plans：测试计划主表。状态机：创建=draft；首次提交任一 item 执行结果→in_progress；
-- 全部 items 均有 result → completed（结果只增不删，状态不回退）
CREATE TABLE IF NOT EXISTS test_plans (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id),
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_test_plans_project ON test_plans(project_id);

-- test_plan_items：计划的用例实例行。case_id 仅记录创建时引用的用例（不设外键——
-- 用例删除后快照仍需保留）；snapshot 为创建时刻的用例内容固化；
-- result 为 null/passed/failed/blocked/skipped（null=未执行）；
-- note/executed_by/executed_at 仅提交过结果后非空
CREATE TABLE IF NOT EXISTS test_plan_items (
    id BIGINT PRIMARY KEY,
    plan_id BIGINT NOT NULL REFERENCES test_plans(id) ON DELETE CASCADE,
    case_id BIGINT NOT NULL,
    snapshot TEXT NOT NULL,
    result TEXT,
    note TEXT,
    executed_by BIGINT,
    executed_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_test_plan_items_plan ON test_plan_items(plan_id);

-- test_plan_step_results：item 的步骤级执行结果（逐步骤一行；重复提交整体覆盖重写）。
-- no 对应快照步骤序号（由服务端校验必须命中快照步骤）；actual 为实际结果文本
CREATE TABLE IF NOT EXISTS test_plan_step_results (
    id BIGINT PRIMARY KEY,
    plan_item_id BIGINT NOT NULL REFERENCES test_plan_items(id) ON DELETE CASCADE,
    no INTEGER NOT NULL,
    result TEXT NOT NULL,
    actual TEXT,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_test_plan_step_results_item ON test_plan_step_results(plan_item_id);
