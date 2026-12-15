-- 权限模型收敛（身份权限制）：项目成员制退役，权限全部收归身份（job_roles.permissions）。
-- project_members 表连同项目角色矩阵（project_manager/tester/developer/viewer）一并删除；
-- 既有成员关系不迁移——所有登录用户默认可见全部项目业务数据，写/删由身份权限控制，
-- 项目管理（建/改/删/设置）收归全局管理员。
DROP TABLE IF EXISTS project_members;
