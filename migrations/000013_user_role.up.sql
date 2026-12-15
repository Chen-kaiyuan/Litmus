-- 用户身份（试用反馈第二轮）：users 增加 job_role（TEXT 可空）。
-- 取值为自由文本，常用：产品/研发/测试/设计/运维/其他；仅全局管理员经 PATCH /users/{id}
-- 维护（显式传 null 清空），GET /users、/auth/me 与项目成员列表透出，供成员管理与顶栏身份标签展示。
-- 沿用既有约定：类型避开 SQLite/PG 专有特性，同一份迁移在两种数据库上可执行。
ALTER TABLE users ADD COLUMN job_role TEXT;
