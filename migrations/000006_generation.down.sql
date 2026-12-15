-- 回滚 AI 生成会话三表（顺序先子后父，幂等）
DROP INDEX IF EXISTS idx_ai_case_drafts_session;
DROP TABLE IF EXISTS ai_case_drafts;
DROP INDEX IF EXISTS idx_ai_plan_items_session;
DROP TABLE IF EXISTS ai_plan_items;
DROP INDEX IF EXISTS idx_ai_generation_sessions_project;
DROP TABLE IF EXISTS ai_generation_sessions;
