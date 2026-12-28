ALTER TABLE agents ADD COLUMN enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE agent_versions ADD COLUMN note TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_versions ADD COLUMN config_snapshot TEXT NOT NULL DEFAULT '{}';
ALTER TABLE agent_versions ADD COLUMN skill_snapshot TEXT NOT NULL DEFAULT '[]';
CREATE INDEX idx_agents_project_enabled ON agents(project_id, enabled);

CREATE TABLE test_envs (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    env_type TEXT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    port INTEGER NOT NULL DEFAULT 0,
    username TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'ready',
    executor_type TEXT NOT NULL DEFAULT 'local',
    vault_ref TEXT NOT NULL DEFAULT '',
    online_status TEXT NOT NULL DEFAULT 'unknown',
    archived BOOLEAN NOT NULL DEFAULT FALSE,
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, name)
);
CREATE INDEX idx_test_envs_project_archived ON test_envs(project_id, archived);
ALTER TABLE agent_sessions ADD COLUMN test_env_id BIGINT REFERENCES test_envs(id) ON DELETE SET NULL;
ALTER TABLE test_plans ADD COLUMN test_env_id BIGINT REFERENCES test_envs(id) ON DELETE SET NULL;
CREATE INDEX idx_agent_sessions_test_env ON agent_sessions(test_env_id);
CREATE INDEX idx_test_plans_test_env ON test_plans(test_env_id);
