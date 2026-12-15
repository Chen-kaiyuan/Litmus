-- 模块树与用例（MR-4）：projects.code / modules / test_cases
-- 延续既有约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上可执行
-- BIGINT 主键由应用层生成（internal/store/id.go，雪花样式），保证跨库行为一致

-- projects：新增项目短码 code（用例编号前缀；全局唯一，大写字母+数字）
-- 空串不参与唯一约束：迁移执行窗口内 ALTER 与回填 UPDATE 之间、以及并发自动生成重试期间可能短暂存在空值
ALTER TABLE projects ADD COLUMN code TEXT NOT NULL DEFAULT '';

-- 回填：已有项目按创建顺序（id 升序——雪花 ID 时间有序）生成 P01/P02…
-- substr(CAST(x AS TEXT), 2) 在两种库上语义一致：101..199 取后两位得 01..99；第 100 个起不再补零
UPDATE projects SET code = 'P' ||
    CASE
        WHEN (SELECT COUNT(*) FROM projects p2 WHERE p2.id < projects.id) + 1 <= 99
            THEN substr(CAST(101 + (SELECT COUNT(*) FROM projects p2 WHERE p2.id < projects.id) AS TEXT), 2)
        ELSE CAST((SELECT COUNT(*) FROM projects p2 WHERE p2.id < projects.id) + 1 AS TEXT)
    END
WHERE code = '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_code ON projects(code) WHERE code <> '';

-- modules：模块树。parent_id + 物化路径 path（名称以 "." 连接，仅展示；组树/父子判定走 parent_id）
-- 同 parent 下 name 唯一由应用层校验（跨库约束写法不统一，且需要给出业务化 409 文案）
CREATE TABLE IF NOT EXISTS modules (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    parent_id BIGINT REFERENCES modules(id),
    name TEXT NOT NULL,
    path TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_modules_project_id ON modules(project_id);
CREATE INDEX IF NOT EXISTS idx_modules_parent_id ON modules(parent_id);

-- test_cases：测试用例。case_no 业务编号 {项目code}-TC-{3位序号}，项目内唯一、可编辑（撞号 409）
-- tags/steps 为 JSON 文本列（禁用 PG jsonb，保持跨库一致）；优先级四档；所有关联走内部 ID，编号调整不破坏引用
CREATE TABLE IF NOT EXISTS test_cases (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    module_id BIGINT NOT NULL REFERENCES modules(id),
    case_no TEXT NOT NULL,
    title TEXT NOT NULL,
    precondition TEXT NOT NULL DEFAULT '',
    priority TEXT NOT NULL CHECK (priority IN ('P0', 'P1', 'P2', 'P3')),
    tags TEXT NOT NULL DEFAULT '[]',
    requirement TEXT NOT NULL DEFAULT '',
    steps TEXT NOT NULL DEFAULT '[]',
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (project_id, case_no)
);
CREATE INDEX IF NOT EXISTS idx_test_cases_project_id ON test_cases(project_id);
CREATE INDEX IF NOT EXISTS idx_test_cases_module_id ON test_cases(module_id);
