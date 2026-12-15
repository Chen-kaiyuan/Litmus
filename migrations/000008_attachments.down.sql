-- 回滚 M3-2：附件与缺陷草稿两表（磁盘上的附件文件不随迁移回滚，由部署方自行清理 data/attachments/）
DROP TABLE IF EXISTS defect_drafts;
DROP TABLE IF EXISTS attachments;
