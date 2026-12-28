CREATE TABLE watch_plans (
  id BIGINT PRIMARY KEY,
  project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id BIGINT NOT NULL REFERENCES agents(id),
  test_env_id BIGINT NOT NULL REFERENCES test_envs(id),
  name TEXT NOT NULL,
  trigger_type TEXT NOT NULL,
  schedule_type TEXT NOT NULL DEFAULT 'cron',
  cron_expression TEXT NOT NULL DEFAULT '',
  timezone TEXT NOT NULL DEFAULT 'UTC',
  window_start TEXT NOT NULL DEFAULT '',
  window_end TEXT NOT NULL DEFAULT '',
  worker_labels_json TEXT NOT NULL DEFAULT '[]',
  quality_gate BOOLEAN NOT NULL DEFAULT FALSE,
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  next_run_at TIMESTAMP,
  last_run_at TIMESTAMP,
  created_by BIGINT NOT NULL REFERENCES users(id),
  creator_principal_json TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX ux_watch_plans_project_name ON watch_plans(project_id, name);
CREATE INDEX ix_watch_plans_due ON watch_plans(enabled, next_run_at);

CREATE TABLE watch_runs (
  id BIGINT PRIMARY KEY,
  watch_plan_id BIGINT NOT NULL REFERENCES watch_plans(id) ON DELETE CASCADE,
  project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id BIGINT NOT NULL REFERENCES agents(id),
  agent_session_id BIGINT REFERENCES agent_sessions(id),
  agent_run_id BIGINT REFERENCES agent_runs(id),
  worker_id BIGINT REFERENCES workers(id),
  trigger_type TEXT NOT NULL,
  event_key TEXT NOT NULL,
  status TEXT NOT NULL,
  input_json TEXT NOT NULL DEFAULT '{}',
  evidence_json TEXT NOT NULL DEFAULT '[]',
  error_message TEXT NOT NULL DEFAULT '',
  stable_version INTEGER NOT NULL,
  candidate_version INTEGER NOT NULL DEFAULT 0,
  started_at TIMESTAMP,
  completed_at TIMESTAMP,
  created_by BIGINT NOT NULL REFERENCES users(id),
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX ux_watch_runs_plan_event ON watch_runs(watch_plan_id, event_key);
CREATE INDEX ix_watch_runs_plan_created ON watch_runs(watch_plan_id, created_at);
CREATE INDEX ix_watch_runs_status ON watch_runs(watch_plan_id, status);
