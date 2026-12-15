-- 账号基座（MR-2）：users 补齐密码字段；新增 sessions / personal_access_tokens / audit_logs
-- 延续 000001 约定：类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上可执行
-- BIGINT 主键由应用层生成（internal/store/id.go，雪花样式），保证跨库行为一致

-- users：000001 占位表已含 username/display_name/is_admin/created_at/updated_at，此处仅补密码哈希
ALTER TABLE users ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';

-- sessions：服务端会话。id = 会话 token 的 SHA-256 十六进制（不存明文），存库保证重启不丢
CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id),
    expires_at TIMESTAMP NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- personal_access_tokens：PAT 库内只存明文的 SHA-256 哈希；scopes 为 JSON 字符串数组
CREATE TABLE IF NOT EXISTS personal_access_tokens (
    id BIGINT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id),
    name TEXT NOT NULL DEFAULT '',
    token_hash TEXT NOT NULL,
    scopes TEXT NOT NULL DEFAULT '[]',
    last_used_at TIMESTAMP,
    revoked_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_personal_access_tokens_user_id ON personal_access_tokens(user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_personal_access_tokens_token_hash ON personal_access_tokens(token_hash);

-- audit_logs：全量审计。user_id 可空（匿名请求，如登录失败）；source：web=session / api=PAT / 空=匿名
CREATE TABLE IF NOT EXISTS audit_logs (
    id BIGINT PRIMARY KEY,
    user_id BIGINT,
    source TEXT NOT NULL DEFAULT '',
    method TEXT NOT NULL DEFAULT '',
    path TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL DEFAULT '',
    status_code INTEGER NOT NULL DEFAULT 0,
    ip TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_user_id ON audit_logs(user_id);
CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at);
