CREATE TABLE vault_secrets (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    secret_type TEXT NOT NULL DEFAULT 'bearer',
    header_name TEXT NOT NULL DEFAULT 'Authorization',
    scope TEXT NOT NULL DEFAULT 'private',
    description TEXT NOT NULL DEFAULT '',
    allowed_patterns_json TEXT NOT NULL,
    ciphertext TEXT NOT NULL,
    version INTEGER NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'pending',
    rotation_interval_days INTEGER NOT NULL DEFAULT 90,
    created_by BIGINT NOT NULL,
    last_rotated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, name)
);
CREATE INDEX idx_vault_secrets_project ON vault_secrets(project_id);

CREATE TABLE vault_secret_grants (
    id BIGINT PRIMARY KEY,
    secret_id BIGINT NOT NULL REFERENCES vault_secrets(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(secret_id, user_id)
);

CREATE TABLE workers (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    hostname TEXT NOT NULL DEFAULT '',
    version TEXT NOT NULL DEFAULT '',
    environment_info_json TEXT NOT NULL DEFAULT '{}',
    capabilities_json TEXT NOT NULL DEFAULT '[]',
    callback_url TEXT NOT NULL DEFAULT '',
    labels_json TEXT NOT NULL DEFAULT '[]',
    agent_ids_json TEXT NOT NULL DEFAULT '[]',
    registration_token_hash TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    status TEXT NOT NULL DEFAULT 'pending',
    running_tasks INTEGER NOT NULL DEFAULT 0,
    waiting_tasks INTEGER NOT NULL DEFAULT 0,
    last_heartbeat_at TIMESTAMP,
    upgrade_status TEXT NOT NULL DEFAULT 'idle',
    upgrade_target_version TEXT NOT NULL DEFAULT '',
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, name),
    UNIQUE(registration_token_hash)
);
CREATE INDEX idx_workers_project ON workers(project_id);

CREATE TABLE security_audit_logs (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    actor_user_id BIGINT,
    action TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    resource_id BIGINT,
  target_host TEXT NOT NULL DEFAULT '',
  request_id TEXT NOT NULL DEFAULT '',
  details_json TEXT NOT NULL DEFAULT '{}',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_security_audit_project_created ON security_audit_logs(project_id, created_at);
CREATE INDEX idx_security_audit_resource ON security_audit_logs(resource_type, resource_id);
