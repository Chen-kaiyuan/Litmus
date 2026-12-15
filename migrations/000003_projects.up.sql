-- 项目与权限（MR-3）：projects / project_members
-- 延续既有约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上可执行
-- BIGINT 主键由应用层生成（internal/store/id.go，雪花样式），保证跨库行为一致

-- projects：项目表。name 不做全局唯一（同名项目允许，内部以 id 引用）
CREATE TABLE IF NOT EXISTS projects (
    id BIGINT PRIMARY KEY,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- project_members：项目成员与角色。role 四值：project_manager / tester / developer / viewer
-- project_id + user_id 唯一（一人一项目一角色）；删除项目时级联清理成员
CREATE TABLE IF NOT EXISTS project_members (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id),
    role TEXT NOT NULL CHECK (role IN ('project_manager', 'tester', 'developer', 'viewer')),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (project_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_project_members_project_id ON project_members(project_id);
CREATE INDEX IF NOT EXISTS idx_project_members_user_id ON project_members(user_id);
