-- AI 代码分析：code_analyses 分析记录 + analysis_dimensions 维度字典。
--
-- code_analyses：一次 MR 分析一行（同一 MR 重复分析/重新分析 = 新记录，历史保留可回溯）。
--   - gitlab_project_id/gitlab_mr_iid 为分析时解析出的 GitLab 仓库与 MR 编号（URL 可指向
--     任意仓库，不依赖 litmus 项目绑定的映射；纯 IID 输入时才用绑定值）
--   - mr_title/mr_author/source_branch/target_branch 为拉取 MR 详情后的回填（发起时为空）
--   - dimensions 为维度快照（JSON：[{key,label,value}]），字典改动不破坏历史（删维度不断历史，
--     不建外键）
--   - status：pending（发起）→ running（异步执行中）→ done / failed（error 落列，截断 2048）
--   - findings 为结构化问题清单（JSON：[{severity,file,line,category,title,description,suggestion}]）
--   - diff_files/diff_lines/truncated 为 diff 拉取统计与截断标记（超 500KB 或 3000 行截断）
-- analysis_dimensions：页面设置的维度字典（admin 维护），key 全局唯一；options 为枚举值
--   JSON（[{value,sort}]），种子由服务层 EnsureAnalysisDims 幂等写入（客户端/版本）。
CREATE TABLE IF NOT EXISTS code_analyses (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    gitlab_project_id BIGINT,
    gitlab_mr_iid BIGINT,
    mr_title TEXT NOT NULL DEFAULT '',
    mr_author TEXT NOT NULL DEFAULT '',
    source_branch TEXT NOT NULL DEFAULT '',
    target_branch TEXT NOT NULL DEFAULT '',
    dimensions TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'pending',
    error TEXT,
    summary_md TEXT NOT NULL DEFAULT '',
    findings TEXT NOT NULL DEFAULT '[]',
    provider_type TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    diff_files INTEGER NOT NULL DEFAULT 0,
    diff_lines INTEGER NOT NULL DEFAULT 0,
    truncated BOOLEAN NOT NULL DEFAULT FALSE,
    created_by BIGINT REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_code_analyses_project ON code_analyses(project_id);
CREATE INDEX IF NOT EXISTS idx_code_analyses_status ON code_analyses(status);
CREATE INDEX IF NOT EXISTS idx_code_analyses_gitlab_mr ON code_analyses(gitlab_project_id, gitlab_mr_iid);

CREATE TABLE IF NOT EXISTS analysis_dimensions (
    id BIGINT PRIMARY KEY,
    key TEXT NOT NULL UNIQUE,
    label TEXT NOT NULL,
    sort INTEGER NOT NULL DEFAULT 0,
    options TEXT NOT NULL DEFAULT '[]',
    created_by BIGINT REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
