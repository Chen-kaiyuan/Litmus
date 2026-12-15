-- 飞书群通知（M5-3，设计见 docs/m5-plan.md §2 与 §3）：projects 增加 feishu_chat_id
--（可空，project_manager 经 PATCH /projects/{id} 配置，飞书群通知目标群 chat_id，
-- 取值需 oc_ 前缀——应用层校验）。全局凭据（config feishu 段）+ 项目 chat_id 均就绪
-- 才实际发通知；任一未配置 → 跳过（降级不阻断业务）。沿用既有约定：类型避开
-- SQLite/PG 专有特性，同一份迁移在两种数据库上可执行。
ALTER TABLE projects ADD COLUMN feishu_chat_id TEXT;
