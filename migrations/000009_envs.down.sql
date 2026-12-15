-- 回滚 M3-3：环境管理三表（级联约束在 envs 删除时自动清理 env_projects / env_vars 行）
DROP TABLE IF EXISTS env_vars;
DROP TABLE IF EXISTS env_projects;
DROP TABLE IF EXISTS envs;
