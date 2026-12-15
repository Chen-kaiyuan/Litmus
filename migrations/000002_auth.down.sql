-- 回滚账号基座：先删引用 users 的子表，再移除 users 上补充的字段
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS personal_access_tokens;
DROP TABLE IF EXISTS sessions;
ALTER TABLE users DROP COLUMN password_hash;
