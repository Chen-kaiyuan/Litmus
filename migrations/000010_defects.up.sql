-- 缺陷域四表 + 项目影响端枚举（M4-1，设计见 docs/m4-plan.md §2 与 §3）：
-- 完整缺陷系统（常规字段 + 影响端 + 缺陷↔用例双向关联 + 评论时间线）。延续既有约定：
-- 类型避开 SQLite/PG 专有特性（无自增、无 jsonb），同一份迁移在两种数据库上可执行；
-- BIGINT 主键由应用层生成（internal/store/id.go，雪花样式）。
--
-- 状态机（应用层合法迁移表 enforcement，库内仅存值）：open→confirmed/resolved/rejected；
-- confirmed→resolved/rejected；resolved→verified/open(重开)；verified→closed；rejected→closed；
-- 其余迁移 409。评论/系统操作不隐式改状态。
-- gitlab_issue_iid：GitLab 双向同步（M4-3）回填位，本 MR 仅落列不同步。
-- defect_ai_analyses：AI 分析历史表（M4-2 使用），本 MR 建表不接 API。

-- defects：缺陷主表。severity S0~S3 / priority P0~P3 / status 见文件头状态机；
-- assignee_id 可空（未指派）；tags、impact_ends 为 JSON 文本列（字符串数组）；
-- impact_ends 取值必须 ∈ 项目枚举 projects.impact_ends（应用层校验，非法 400）
CREATE TABLE IF NOT EXISTS defects (
    id BIGINT PRIMARY KEY,
    project_id BIGINT NOT NULL REFERENCES projects(id),
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    severity TEXT NOT NULL,
    priority TEXT NOT NULL,
    status TEXT NOT NULL,
    assignee_id BIGINT,
    milestone TEXT NOT NULL DEFAULT '',
    tags TEXT NOT NULL DEFAULT '[]',
    impact_ends TEXT NOT NULL DEFAULT '[]',
    gitlab_issue_iid BIGINT,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_defects_project ON defects(project_id);
CREATE INDEX IF NOT EXISTS idx_defects_assignee ON defects(assignee_id);

-- defect_case_links：缺陷↔用例双向关联。link_type：discovered=发现自该用例 /
-- regression=衍生回归用例；缺陷+用例+类型三元唯一（重复 409，库级唯一索引兜底）。
-- 用例删除时级联删除其链接（关联语义随被关联方消失）
CREATE TABLE IF NOT EXISTS defect_case_links (
    id BIGINT PRIMARY KEY,
    defect_id BIGINT NOT NULL REFERENCES defects(id) ON DELETE CASCADE,
    case_id BIGINT NOT NULL REFERENCES test_cases(id) ON DELETE CASCADE,
    link_type TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_defect_case_links_triple ON defect_case_links(defect_id, case_id, link_type);
CREATE INDEX IF NOT EXISTS idx_defect_case_links_case ON defect_case_links(case_id);

-- defect_comments：评论时间线。source：web=平台界面（author=当前用户）/ gitlab=issue 评论
-- 回流（M4-3）/ system=系统动作补记；author_id 可空（gitlab/system 源无对应用户，不设外键）；
-- gitlab_note_id 为回流评论的幂等键（M4-3 使用）
CREATE TABLE IF NOT EXISTS defect_comments (
    id BIGINT PRIMARY KEY,
    defect_id BIGINT NOT NULL REFERENCES defects(id) ON DELETE CASCADE,
    author_id BIGINT,
    source TEXT NOT NULL,
    content TEXT NOT NULL,
    gitlab_note_id BIGINT,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_defect_comments_defect ON defect_comments(defect_id);

-- defect_ai_analyses：AI 缺陷分析历史（M4-2 接入 API；详情返回最新一条）。
-- content_md 为 MD 存储源（平台内渲染 HTML，可 diff/版本化/导出）
CREATE TABLE IF NOT EXISTS defect_ai_analyses (
    id BIGINT PRIMARY KEY,
    defect_id BIGINT NOT NULL REFERENCES defects(id) ON DELETE CASCADE,
    content_md TEXT NOT NULL,
    provider_type TEXT NOT NULL,
    model TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_defect_ai_analyses_defect ON defect_ai_analyses(defect_id);

-- projects.impact_ends：项目自定义影响端枚举，存量项目回填预置五端
ALTER TABLE projects ADD COLUMN impact_ends TEXT NOT NULL DEFAULT '["Android","iOS","Web","后端","小程序"]';

-- defect_drafts 转正式配套列：status（open/converted）+ converted_defect_id 回填。
-- 存量草稿回填 open（尚未转正式）
ALTER TABLE defect_drafts ADD COLUMN status TEXT NOT NULL DEFAULT 'open';
ALTER TABLE defect_drafts ADD COLUMN converted_defect_id BIGINT;
