-- 回滚分支代码分析：撤销 branch/base_branch 两列（仅加列，无索引无种子）。
ALTER TABLE code_analyses DROP COLUMN branch;
ALTER TABLE code_analyses DROP COLUMN base_branch;
