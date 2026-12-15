-- 身份绑权限（可配置，交集收窄）：job_roles 增加权限列表列（JSON 字符串数组，元素形如
-- cases:write / *，权限点与 PAT scope 同一套：8 资源 × read/write/delete）。
-- 语义（生效权限 = 项目角色允许 ∧ 身份允许，身份只收窄不放大）：
--   - permissions 为 NULL / 空数组 = 不限制（按项目角色矩阵正常行权）
--   - 配置后仅放行命中的资源与动作（<资源>:<read|write|delete> 或 *）
--   - 全局管理员不受身份限制（全放行）；users.job_role 为 NULL 的用户不受限
-- 配置由全局管理员经 PATCH /api/v1/job-roles/{id} 维护（传数组替换、传 null 清空回未配置），
-- /auth/me 以 identity_permissions 透出。沿用既有约定：类型避开 SQLite/PG 专有特性，
-- 同一份迁移在两种数据库上可执行。
ALTER TABLE job_roles ADD COLUMN permissions TEXT;
