-- 回滚 M5-3：撤销 projects.feishu_chat_id（通知配置列，无其他表引用）。
ALTER TABLE projects DROP COLUMN feishu_chat_id;
