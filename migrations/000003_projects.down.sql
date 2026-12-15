-- 回滚项目与权限：先删引用 projects 的子表
DROP TABLE IF EXISTS project_members;
DROP TABLE IF EXISTS projects;
