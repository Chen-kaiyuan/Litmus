ALTER TABLE test_cases ADD COLUMN source_agent_id BIGINT REFERENCES agents(id);
CREATE INDEX idx_test_cases_source_agent ON test_cases(source_agent_id);
