-- Lark OAuth 登录：users.lark_open_id 记录飞书/Lark open_id 绑定（可空，未绑定 Lark 的用户为 NULL）。
-- 唯一索引保证一个 Lark 身份至多绑定一个平台账号；SQLite/PG 唯一索引对多行 NULL 均放行。
-- 登录关联策略（service 层）：open_id 命中直接登录 → 用户名=Lark 邮箱命中则绑定 → 否则自动建号。
ALTER TABLE users ADD COLUMN lark_open_id TEXT;
CREATE UNIQUE INDEX idx_users_lark_open_id ON users(lark_open_id) WHERE lark_open_id IS NOT NULL;
