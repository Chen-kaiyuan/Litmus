DROP INDEX IF EXISTS idx_iteration_results_round;
DROP TABLE IF EXISTS iteration_results;
DROP TABLE IF EXISTS iteration_rounds;
DROP INDEX IF EXISTS idx_iteration_tasks_project_agent;
DROP TABLE IF EXISTS iteration_tasks;
ALTER TABLE agent_versions DROP COLUMN iteration_score;
ALTER TABLE agent_versions DROP COLUMN iteration_round_id;
ALTER TABLE agent_versions DROP COLUMN iteration_task_id;
