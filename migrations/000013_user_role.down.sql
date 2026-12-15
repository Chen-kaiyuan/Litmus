-- 回滚试用反馈第二轮：撤销 users.job_role（身份列，无其他表引用）。
ALTER TABLE users DROP COLUMN job_role;
