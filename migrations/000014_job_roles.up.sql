-- 身份字典（严格模式）：users.job_role 由自由文本收紧为字典强校验（创建/更新用户时必须 ∈ 本表）。
-- 表由全局管理员经 /api/v1/job-roles 维护；启动种子 = 默认六项（产品/研发/测试/设计/运维/其他）
-- 并入 users.job_role 的存量非空值（幂等：逐项查 name 不存在才插入），见 service/jobroles.go。
-- users.job_role 不建外键（存量与改名同步由应用层维护：字典改名同步 UPDATE users.job_role，
-- 被引用的字典项禁删）。沿用既有约定：类型避开 SQLite/PG 专有特性，同一份迁移在两种数据库上可执行。
CREATE TABLE IF NOT EXISTS job_roles (
    id BIGINT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    created_by BIGINT REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
