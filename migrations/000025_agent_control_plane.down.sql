DROP INDEX IF EXISTS idx_test_cases_origin_pending_action;
DROP INDEX IF EXISTS idx_test_cases_agent_run_id;
DROP INDEX IF EXISTS idx_test_cases_agent_session_id;
ALTER TABLE test_cases DROP COLUMN origin_pending_action_id;
ALTER TABLE test_cases DROP COLUMN agent_run_id;
ALTER TABLE test_cases DROP COLUMN agent_session_id;
ALTER TABLE test_cases DROP COLUMN source;

DROP TABLE IF EXISTS agent_session_files;
DROP TABLE IF EXISTS pending_actions;
DROP TABLE IF EXISTS agent_events;
DROP TABLE IF EXISTS agent_runs;
DROP TABLE IF EXISTS agent_sessions;
DROP TABLE IF EXISTS agent_versions;
DROP TABLE IF EXISTS agents;

ALTER TABLE projects DROP COLUMN case_designer_enabled;
