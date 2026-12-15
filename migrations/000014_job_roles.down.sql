-- 回滚身份字典：撤销 job_roles 表（users.job_role 列由 000013 建立，本迁移不动）。
DROP TABLE IF EXISTS job_roles;
