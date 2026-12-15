-- 回滚身份绑权限：撤销 job_roles.permissions 列（身份字典表本身由 000014 建立，本迁移不动）。
ALTER TABLE job_roles DROP COLUMN permissions;
