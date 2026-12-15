-- 环境管理三表（M3-3，设计见 docs/m3-plan.md §2 与 §3）：环境 = 跨项目共享的变量容器，
-- 经 env_projects 关联多个项目（多项目共享一套环境配置），env_vars 存环境变量。
-- 延续既有约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上
-- 可执行；BIGINT 主键由应用层生成（internal/store/id.go，雪花样式）。
--
-- value_cipher 语义：敏感值（is_sensitive=true）存 base64(nonce||AES-256-GCM 密文)
-- （密钥来自 config security.encryption_key，环境变量 LITMUS_ENCRYPTION_KEY 覆盖，零密钥入库）；
-- 非敏感值直接存明文原文（读接口原样返回）。任何读接口对敏感值恒返回 ****（无明文回读接口）。

-- envs：环境主表。name 全局唯一；status（enabled/disabled）仅作标识（M4 执行时引用检查用，
-- 本期不做强约束）
CREATE TABLE IF NOT EXISTS envs (
    id BIGINT PRIMARY KEY,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_envs_name ON envs(name);
CREATE INDEX IF NOT EXISTS idx_envs_created_by ON envs(created_by);

-- env_projects：环境与项目的关联（多项目共享）。env 删除时级联解除关联；
-- env_id + project_id 唯一（重复关联由应用层 409 + 库级唯一索引兜底）
CREATE TABLE IF NOT EXISTS env_projects (
    id BIGINT PRIMARY KEY,
    env_id BIGINT NOT NULL REFERENCES envs(id) ON DELETE CASCADE,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_env_projects_env_project ON env_projects(env_id, project_id);
CREATE INDEX IF NOT EXISTS idx_env_projects_project ON env_projects(project_id);

-- env_vars：环境变量。value_cipher 见文件头注释；env_id + key 唯一（重复 key 409）；
-- 修改变量 = 删旧建新（无 PATCH 端点）
CREATE TABLE IF NOT EXISTS env_vars (
    id BIGINT PRIMARY KEY,
    env_id BIGINT NOT NULL REFERENCES envs(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    value_cipher TEXT NOT NULL,
    is_sensitive BOOLEAN NOT NULL DEFAULT FALSE,
    remark TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_env_vars_env_key ON env_vars(env_id, key);
