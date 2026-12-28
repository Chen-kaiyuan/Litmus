CREATE TABLE skills (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    origin TEXT NOT NULL DEFAULT 'manual',
    "from" TEXT NOT NULL DEFAULT '',
    source_document_id BIGINT REFERENCES knowledge_docs(id) ON DELETE SET NULL,
    current_version INTEGER NOT NULL DEFAULT 1,
    market_entry_id BIGINT,
    market_version INTEGER NOT NULL DEFAULT 0,
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, name)
);
CREATE INDEX idx_skills_project_id ON skills(project_id);
CREATE INDEX idx_skills_market_entry ON skills(project_id, market_entry_id);

CREATE TABLE skill_versions (
    id BIGINT PRIMARY KEY,
    skill_id BIGINT NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    content_md BIGTEXT NOT NULL,
    files_json BIGTEXT NOT NULL DEFAULT '[]',
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(skill_id, version)
);
CREATE INDEX idx_skill_versions_skill_id ON skill_versions(skill_id);

CREATE TABLE agent_skill_mounts (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    agent_id BIGINT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    skill_id BIGINT NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    created_by BIGINT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(agent_id, skill_id)
);
CREATE INDEX idx_agent_skill_mounts_project ON agent_skill_mounts(project_id, skill_id);

CREATE TABLE skill_market_entries (
    id BIGINT PRIMARY KEY,
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    publisher TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    permissions_json TEXT NOT NULL DEFAULT '[]',
    latest_version INTEGER NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE skill_market_versions (
    id BIGINT PRIMARY KEY,
    entry_id BIGINT NOT NULL REFERENCES skill_market_entries(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    changelog TEXT NOT NULL DEFAULT '',
    content_md BIGTEXT NOT NULL,
    files_json BIGTEXT NOT NULL DEFAULT '[]',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(entry_id, version)
);

ALTER TABLE agent_sessions ADD COLUMN skill_snapshot_json TEXT NOT NULL DEFAULT '[]';

INSERT INTO skill_market_entries (id, slug, name, publisher, description, permissions_json, latest_version)
VALUES
    (900001, 'requirement-review', 'Requirement Review', 'Litmus', 'Review requirement completeness, ambiguity, risks, and acceptance criteria.', '["knowledge:read"]', 2),
    (900002, 'release-risk-check', 'Release Risk Check', 'Litmus', 'Produce a repeatable release risk and rollback checklist.', '["cases:read"]', 1);

INSERT INTO skill_market_versions (id, entry_id, version, changelog, content_md, files_json)
VALUES
    (910001, 900001, 1, 'Initial checklist', '# Requirement Review\n\n- [ ] Check goals and scope\n- [ ] Check acceptance criteria\n- [ ] List open questions\n', '[]'),
    (910002, 900001, 2, 'Add risk and consistency checks', '# Requirement Review\n\n- [ ] Check goals and scope\n- [ ] Check acceptance criteria\n- [ ] Identify ambiguity and missing data\n- [ ] Identify dependencies and release risks\n- [ ] List open questions\n', '[]'),
    (910003, 900002, 1, 'Initial checklist', '# Release Risk Check\n\n- [ ] Confirm release scope\n- [ ] Check data migration risks\n- [ ] Check observability and alerts\n- [ ] Verify rollback steps\n', '[]');
