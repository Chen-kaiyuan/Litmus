-- 回滚版本链与乐观锁：先删版本表（连带 case_id+version 唯一约束），再删当前版本号列
DROP TABLE IF EXISTS test_case_versions;
ALTER TABLE test_cases DROP COLUMN version;
