-- 回滚 AI 代码分析：撤销两表（分析记录随项目级联删除，无其他引用）。
DROP TABLE IF EXISTS analysis_dimensions;
DROP TABLE IF EXISTS code_analyses;
