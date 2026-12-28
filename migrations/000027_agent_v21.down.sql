DROP INDEX IF EXISTS idx_agent_sessions_test_env;
DROP INDEX IF EXISTS idx_test_plans_test_env;
ALTER TABLE agent_sessions DROP COLUMN test_env_id;
ALTER TABLE test_plans DROP COLUMN test_env_id;
DROP TABLE IF EXISTS test_envs;

DROP INDEX IF EXISTS idx_agents_project_enabled;
ALTER TABLE agents DROP COLUMN enabled;
ALTER TABLE agent_versions DROP COLUMN skill_snapshot;
ALTER TABLE agent_versions DROP COLUMN config_snapshot;
ALTER TABLE agent_versions DROP COLUMN note;
