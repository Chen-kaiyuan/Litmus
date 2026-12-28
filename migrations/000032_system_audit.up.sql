ALTER TABLE audit_logs ADD COLUMN project_id BIGINT REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE audit_logs ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_audit_logs_project_created ON audit_logs(project_id, created_at);
CREATE INDEX idx_audit_logs_request_id ON audit_logs(request_id);
