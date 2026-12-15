-- 回滚测试计划三表（顺序先子后父，幂等）
DROP INDEX IF EXISTS idx_test_plan_step_results_item;
DROP TABLE IF EXISTS test_plan_step_results;
DROP INDEX IF EXISTS idx_test_plan_items_plan;
DROP TABLE IF EXISTS test_plan_items;
DROP INDEX IF EXISTS idx_test_plans_project;
DROP TABLE IF EXISTS test_plans;
