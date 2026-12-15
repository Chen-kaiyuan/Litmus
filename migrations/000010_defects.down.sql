-- 回滚 M4-1：缺陷域四表 + 项目影响端枚举 + 草稿转正式配套列
ALTER TABLE defect_drafts DROP COLUMN converted_defect_id;
ALTER TABLE defect_drafts DROP COLUMN status;
ALTER TABLE projects DROP COLUMN impact_ends;
DROP TABLE IF EXISTS defect_ai_analyses;
DROP TABLE IF EXISTS defect_comments;
DROP TABLE IF EXISTS defect_case_links;
DROP TABLE IF EXISTS defects;
