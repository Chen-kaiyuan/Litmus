-- 回滚模块树与用例：先删引用表，再删项目短码（SQLite 要求先删列上的索引才能 DROP COLUMN）
DROP TABLE IF EXISTS test_cases;
DROP TABLE IF EXISTS modules;
DROP INDEX IF EXISTS idx_projects_code;
ALTER TABLE projects DROP COLUMN code;
