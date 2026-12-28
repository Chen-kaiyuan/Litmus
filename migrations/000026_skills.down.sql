DROP TABLE IF EXISTS agent_skill_mounts;
DROP TABLE IF EXISTS skill_versions;
DROP TABLE IF EXISTS skills;
DROP TABLE IF EXISTS skill_market_versions;
DROP TABLE IF EXISTS skill_market_entries;
ALTER TABLE agent_sessions DROP COLUMN skill_snapshot_json;
