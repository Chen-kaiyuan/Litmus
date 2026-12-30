CREATE TABLE agent_session_instructions (
  id BIGINT PRIMARY KEY,
  session_id BIGINT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
  run_id BIGINT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
  client_request_id VARCHAR(128) NOT NULL,
  input TEXT NOT NULL,
  status VARCHAR(16) NOT NULL,
  created_by BIGINT NOT NULL REFERENCES users(id),
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  injected_at TIMESTAMP,
  delivered_at TIMESTAMP,
  cancelled_at TIMESTAMP,
  CONSTRAINT agent_session_instructions_request_unique UNIQUE (run_id, client_request_id),
  CONSTRAINT agent_session_instructions_status_check CHECK (status IN ('queued','injected','delivered','cancelled'))
);
CREATE INDEX idx_agent_session_instructions_queue ON agent_session_instructions(run_id, status, id);
