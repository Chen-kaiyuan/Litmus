-- 自定义 AI 模型注册表；API Key 由应用层加密后写入 api_key_ciphertext。
CREATE TABLE IF NOT EXISTS ai_models (
    id BIGINT PRIMARY KEY,
    api_format TEXT NOT NULL,
    model_id TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    base_url TEXT NOT NULL,
    api_key_ciphertext TEXT NOT NULL,
    temperature REAL NOT NULL DEFAULT 0,
    vision_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_models_default ON ai_models(is_default) WHERE is_default = TRUE;
ALTER TABLE ai_generation_sessions ADD COLUMN model_id BIGINT REFERENCES ai_models(id);
