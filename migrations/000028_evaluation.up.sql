CREATE TABLE eval_sets (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL,
    agent_id BIGINT REFERENCES agents(id) ON DELETE SET NULL,
    current_version INTEGER NOT NULL DEFAULT 0,
    rubric_json TEXT NOT NULL DEFAULT '{}',
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, name)
);
CREATE INDEX idx_eval_sets_project_agent ON eval_sets(project_id, agent_id);

CREATE TABLE eval_set_versions (
    id BIGINT PRIMARY KEY,
    eval_set_id BIGINT NOT NULL REFERENCES eval_sets(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    item_count INTEGER NOT NULL,
    source_snapshot_json TEXT NOT NULL DEFAULT '{}',
    rubric_json TEXT NOT NULL,
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(eval_set_id, version)
);

CREATE TABLE eval_items (
    id BIGINT PRIMARY KEY,
    eval_set_id BIGINT NOT NULL REFERENCES eval_sets(id) ON DELETE CASCADE,
    version INTEGER NOT NULL DEFAULT 0,
    ordinal INTEGER NOT NULL,
    query TEXT NOT NULL,
    expected TEXT NOT NULL DEFAULT '',
    context TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    source_type TEXT NOT NULL,
    source_ref TEXT NOT NULL DEFAULT '',
    source_session_id BIGINT REFERENCES agent_sessions(id) ON DELETE SET NULL,
    source_run_id BIGINT REFERENCES agent_runs(id) ON DELETE SET NULL,
    source_artifacts_json TEXT NOT NULL DEFAULT '[]',
    fingerprint TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(eval_set_id, version, ordinal),
    UNIQUE(eval_set_id, version, fingerprint)
);
CREATE INDEX idx_eval_items_source_run ON eval_items(source_run_id);
CREATE INDEX idx_eval_items_set_version ON eval_items(eval_set_id, version);

CREATE TABLE eval_runs (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    eval_set_id BIGINT NOT NULL REFERENCES eval_sets(id) ON DELETE CASCADE,
    eval_set_version_id BIGINT NOT NULL REFERENCES eval_set_versions(id) ON DELETE RESTRICT,
    agent_id BIGINT NOT NULL REFERENCES agents(id) ON DELETE RESTRICT,
    agent_version_id BIGINT NOT NULL REFERENCES agent_versions(id) ON DELETE RESTRICT,
    judge_model_id BIGINT NOT NULL REFERENCES ai_models(id) ON DELETE RESTRICT,
    judge_model_name TEXT NOT NULL,
    status TEXT NOT NULL,
    total_count INTEGER NOT NULL DEFAULT 0,
    scored_count INTEGER NOT NULL DEFAULT 0,
    passed_count INTEGER NOT NULL DEFAULT 0,
    system_error_count INTEGER NOT NULL DEFAULT 0,
    score REAL,
    pass_rate REAL,
    next_agent_id BIGINT REFERENCES agents(id) ON DELETE SET NULL,
    next_agent_unlocked BOOLEAN NOT NULL DEFAULT FALSE,
    comparison_of_run_id BIGINT REFERENCES eval_runs(id) ON DELETE SET NULL,
    context_package_json TEXT NOT NULL DEFAULT '{}',
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    completed_at TIMESTAMP
);
CREATE INDEX idx_eval_runs_project_created ON eval_runs(project_id, created_at);
CREATE INDEX idx_eval_runs_set_version ON eval_runs(eval_set_id, eval_set_version_id);

CREATE TABLE eval_results (
    id BIGINT PRIMARY KEY,
    eval_run_id BIGINT NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
    eval_item_id BIGINT NOT NULL REFERENCES eval_items(id) ON DELETE RESTRICT,
    agent_run_id BIGINT REFERENCES agent_runs(id) ON DELETE SET NULL,
    status TEXT NOT NULL,
    score REAL,
    passed BOOLEAN,
    reason TEXT NOT NULL DEFAULT '',
    output_text TEXT NOT NULL DEFAULT '',
    trace_json TEXT NOT NULL DEFAULT '[]',
    dimensions_json TEXT NOT NULL DEFAULT '[]',
    evidence_json TEXT NOT NULL DEFAULT '[]',
    revision_feedback TEXT NOT NULL DEFAULT '',
    assertion_results_json TEXT NOT NULL DEFAULT '[]',
    judge_model_id BIGINT REFERENCES ai_models(id) ON DELETE SET NULL,
    judge_model_name TEXT NOT NULL DEFAULT '',
    evaluation_prompt TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(eval_run_id, eval_item_id)
);
CREATE INDEX idx_eval_results_run_status ON eval_results(eval_run_id, status);
