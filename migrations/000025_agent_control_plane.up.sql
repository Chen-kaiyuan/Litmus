-- Agent 控制面：仅持久化无秘密身份引用、钉版快照与可审计凭据摘要。
ALTER TABLE projects ADD COLUMN case_designer_enabled BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE agents (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id),
    kind TEXT NOT NULL DEFAULT 'case_designer',
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    latest_version INTEGER NOT NULL DEFAULT 0,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (project_id, name)
);
CREATE INDEX idx_agents_project_id ON agents(project_id);
CREATE INDEX idx_agents_created_by ON agents(created_by);

CREATE TABLE agent_versions (
    id BIGINT PRIMARY KEY,
    agent_id BIGINT NOT NULL REFERENCES agents(id),
    version INTEGER NOT NULL,
    system_prompt TEXT NOT NULL,
    model_id BIGINT NOT NULL REFERENCES ai_models(id),
    model_snapshot TEXT NOT NULL,
    tool_policies TEXT NOT NULL,
    max_steps INTEGER NOT NULL,
    max_input_tokens INTEGER NOT NULL,
    max_output_tokens INTEGER NOT NULL,
    approval_timeout_seconds INTEGER NOT NULL DEFAULT 900,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (agent_id, version)
);
CREATE INDEX idx_agent_versions_agent_id ON agent_versions(agent_id);
CREATE INDEX idx_agent_versions_model_id ON agent_versions(model_id);
CREATE INDEX idx_agent_versions_created_by ON agent_versions(created_by);

CREATE TABLE agent_sessions (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id),
    agent_id BIGINT NOT NULL REFERENCES agents(id),
    agent_version_id BIGINT NOT NULL REFERENCES agent_versions(id),
    env_id BIGINT REFERENCES envs(id),
    environment_snapshot TEXT NOT NULL DEFAULT '{}',
    environment_sha256 TEXT NOT NULL DEFAULT '',
    input_json TEXT NOT NULL DEFAULT '{}',
    context_snapshot_json TEXT NOT NULL DEFAULT '{}',
    context_sha256 TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    latest_run_id BIGINT,
    last_seq BIGINT NOT NULL DEFAULT 0,
    client_request_id TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (project_id, created_by, client_request_id)
);
CREATE INDEX idx_agent_sessions_project_id ON agent_sessions(project_id);
CREATE INDEX idx_agent_sessions_agent_id ON agent_sessions(agent_id);
CREATE INDEX idx_agent_sessions_agent_version_id ON agent_sessions(agent_version_id);
CREATE INDEX idx_agent_sessions_env_id ON agent_sessions(env_id);
CREATE INDEX idx_agent_sessions_created_by ON agent_sessions(created_by);

CREATE TABLE agent_runs (
    id BIGINT PRIMARY KEY,
    session_id BIGINT NOT NULL REFERENCES agent_sessions(id),
    attempt INTEGER NOT NULL,
    status TEXT NOT NULL,
    input_json TEXT NOT NULL,
    principal_json TEXT NOT NULL,
    model_runtime_snapshot TEXT NOT NULL,
    credential_sha256 TEXT NOT NULL DEFAULT '',
    dry_run BOOLEAN NOT NULL DEFAULT FALSE,
    lease_owner TEXT NOT NULL DEFAULT '',
    lease_expires_at TIMESTAMP,
    heartbeat_at TIMESTAMP,
    fencing_token BIGINT NOT NULL DEFAULT 1,
    cancel_requested BOOLEAN NOT NULL DEFAULT FALSE,
    error_code TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    input_tokens INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    client_request_id TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    completed_at TIMESTAMP,
    UNIQUE (session_id, attempt),
    UNIQUE (session_id, client_request_id)
);
CREATE INDEX idx_agent_runs_session_id ON agent_runs(session_id);
CREATE INDEX idx_agent_runs_created_by ON agent_runs(created_by);

CREATE TABLE agent_events (
    id BIGINT PRIMARY KEY,
    session_id BIGINT NOT NULL REFERENCES agent_sessions(id),
    seq BIGINT NOT NULL,
    run_id BIGINT REFERENCES agent_runs(id),
    type TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (session_id, seq)
);
CREATE INDEX idx_agent_events_run_id ON agent_events(run_id);

CREATE TABLE pending_actions (
    id BIGINT PRIMARY KEY,
    run_id BIGINT NOT NULL REFERENCES agent_runs(id),
    tool_call_id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    tool_name TEXT NOT NULL,
    args_json TEXT NOT NULL,
    args_sha256 TEXT NOT NULL,
    status TEXT NOT NULL,
    request_snapshot_json TEXT NOT NULL,
    decision_principal_json TEXT,
    decided_by BIGINT REFERENCES users(id),
    decision_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at TIMESTAMP,
    decided_at TIMESTAMP,
    completed_at TIMESTAMP,
    UNIQUE (run_id, tool_call_id, revision)
);
CREATE INDEX idx_pending_actions_decided_by ON pending_actions(decided_by);

CREATE TABLE agent_session_files (
    id BIGINT PRIMARY KEY,
    session_id BIGINT NOT NULL REFERENCES agent_sessions(id),
    run_id BIGINT REFERENCES agent_runs(id),
    kind TEXT NOT NULL,
    file_name TEXT NOT NULL,
    size BIGINT NOT NULL,
    content_type TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    storage_path TEXT NOT NULL,
    uploaded_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_agent_session_files_session_id ON agent_session_files(session_id);
CREATE INDEX idx_agent_session_files_run_id ON agent_session_files(run_id);
CREATE INDEX idx_agent_session_files_uploaded_by ON agent_session_files(uploaded_by);

CREATE INDEX idx_agent_events_session_seq ON agent_events(session_id, seq);
CREATE INDEX idx_agent_runs_lease ON agent_runs(status, lease_expires_at);
CREATE INDEX idx_pending_actions_run_status ON pending_actions(run_id, status);
CREATE INDEX idx_pending_actions_expiry ON pending_actions(status, expires_at);
CREATE UNIQUE INDEX idx_agent_session_files_artifact ON agent_session_files(run_id, kind, sha256) WHERE kind = 'artifact' AND run_id IS NOT NULL;

ALTER TABLE test_cases ADD COLUMN source TEXT;
ALTER TABLE test_cases ADD COLUMN agent_session_id BIGINT REFERENCES agent_sessions(id);
ALTER TABLE test_cases ADD COLUMN agent_run_id BIGINT REFERENCES agent_runs(id);
ALTER TABLE test_cases ADD COLUMN origin_pending_action_id BIGINT REFERENCES pending_actions(id);
CREATE INDEX idx_test_cases_agent_session_id ON test_cases(agent_session_id);
CREATE INDEX idx_test_cases_agent_run_id ON test_cases(agent_run_id);
CREATE UNIQUE INDEX idx_test_cases_origin_pending_action ON test_cases(origin_pending_action_id) WHERE origin_pending_action_id IS NOT NULL;
