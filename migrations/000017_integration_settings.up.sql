-- 系统集成配置入库：settings 运行时可变平台配置 KV + projects.gitlab_project_id 项目级映射。
--
-- settings：运行时可变平台配置（系统集成凭据等），config.yaml 降级为「首启种子 + 兜底」：
-- 首启种子由服务层 EnsureSettings 从 config.yaml 导入（幂等，DB 有值不覆盖），此后经
-- PATCH /api/v1/integrations 修改，保存即时生效（客户端热重建）。
-- value 语义：敏感项（encrypted=true）存 base64(nonce||AES-256-GCM 密文)，密钥来自 config
-- security.encryption_key（同 env_vars.value_cipher 模式，零密钥入库）；非敏感项明文。
-- TEXT 主键由应用层直接使用字符串 key（雪花 ID 不适用）。
CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    encrypted BOOLEAN NOT NULL DEFAULT FALSE,
    updated_by BIGINT REFERENCES users(id),
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- projects.gitlab_project_id 项目级 GitLab 仓库映射（多项目）：NULL=未映射（出向跳过）；
-- 出向按缺陷所属项目取本列，入向按事件 project.id 反查本列定位 litmus 项目。
-- 存量单项目映射（config gitlab 段）由服务层 EnsureSettings 启动时迁移到对应项目行（幂等）。
ALTER TABLE projects ADD COLUMN gitlab_project_id BIGINT;
