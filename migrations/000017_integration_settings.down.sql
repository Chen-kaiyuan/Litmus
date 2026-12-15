-- 回滚 000017：删除 settings 表与项目级 GitLab 映射列（集成配置回落 config.yaml）。
ALTER TABLE projects DROP COLUMN gitlab_project_id;
DROP TABLE IF EXISTS settings;
