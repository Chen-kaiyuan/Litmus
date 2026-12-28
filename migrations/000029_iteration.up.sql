ALTER TABLE agent_versions ADD COLUMN iteration_task_id BIGINT;
ALTER TABLE agent_versions ADD COLUMN iteration_round_id BIGINT;
ALTER TABLE agent_versions ADD COLUMN iteration_score REAL;

CREATE TABLE iteration_tasks (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    agent_id BIGINT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    baseline_version_id BIGINT NOT NULL REFERENCES agent_versions(id),
    eval_set_id BIGINT NOT NULL REFERENCES eval_sets(id),
    eval_set_version_id BIGINT NOT NULL REFERENCES eval_set_versions(id),
    baseline_eval_run_id BIGINT NOT NULL REFERENCES eval_runs(id),
    judge_model_id BIGINT NOT NULL REFERENCES ai_models(id),
    name TEXT NOT NULL,
    optimization_target TEXT NOT NULL,
    input_artifacts TEXT NOT NULL DEFAULT '',
    input_artifact_sha256 TEXT NOT NULL,
    rubric_snapshot_json TEXT NOT NULL,
    strategy TEXT NOT NULL DEFAULT 'prompt',
    low_score_threshold REAL NOT NULL DEFAULT 70,
    max_rounds INTEGER NOT NULL DEFAULT 3,
    token_budget INTEGER NOT NULL DEFAULT 100000,
    tokens_used INTEGER NOT NULL DEFAULT 0,
    schedule_start TIMESTAMP,
    schedule_end TIMESTAMP,
    status TEXT NOT NULL DEFAULT 'ready',
    drift_detected BOOLEAN NOT NULL DEFAULT FALSE,
    drift_message TEXT NOT NULL DEFAULT '',
    best_round_id BIGINT,
    applied_agent_version_id BIGINT REFERENCES agent_versions(id),
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, name)
);
CREATE INDEX idx_iteration_tasks_project_agent ON iteration_tasks(project_id, agent_id);

CREATE TABLE iteration_rounds (
    id BIGINT PRIMARY KEY,
    iteration_task_id BIGINT NOT NULL REFERENCES iteration_tasks(id) ON DELETE CASCADE,
    round_no INTEGER NOT NULL,
    status TEXT NOT NULL,
    candidate_prompt TEXT NOT NULL,
    candidate_config_json TEXT NOT NULL DEFAULT '{}',
    baseline_score REAL,
    candidate_score REAL,
    dimension_comparison_json TEXT NOT NULL DEFAULT '[]',
    diagnosis_json TEXT NOT NULL DEFAULT '[]',
    report_json TEXT NOT NULL DEFAULT '{}',
    tokens_used INTEGER NOT NULL DEFAULT 0,
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    completed_at TIMESTAMP,
    UNIQUE(iteration_task_id, round_no)
);

CREATE TABLE iteration_results (
    id BIGINT PRIMARY KEY,
    iteration_round_id BIGINT NOT NULL REFERENCES iteration_rounds(id) ON DELETE CASCADE,
    eval_item_id BIGINT NOT NULL REFERENCES eval_items(id),
    status TEXT NOT NULL,
    score REAL,
    passed BOOLEAN,
    reason TEXT NOT NULL DEFAULT '',
    output_text TEXT NOT NULL DEFAULT '',
    dimensions_json TEXT NOT NULL DEFAULT '[]',
    evidence_json TEXT NOT NULL DEFAULT '[]',
    revision_feedback TEXT NOT NULL DEFAULT '',
    assertion_results_json TEXT NOT NULL DEFAULT '[]',
    evaluation_prompt TEXT NOT NULL DEFAULT '',
    judge_model_name TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_iteration_results_round ON iteration_results(iteration_round_id);
