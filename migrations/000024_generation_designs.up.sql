-- Figma 设计快照与生成会话一对一；创建会话时固化文本与截图，后续生成不再访问 MCP。
CREATE TABLE IF NOT EXISTS ai_generation_designs (
    session_id BIGINT PRIMARY KEY REFERENCES ai_generation_sessions(id) ON DELETE CASCADE,
    design_ref TEXT NOT NULL,
    file_key TEXT NOT NULL,
    node_id TEXT NOT NULL,
    content TEXT NOT NULL,
    screenshot BYTEA NOT NULL,
    screenshot_mime TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
