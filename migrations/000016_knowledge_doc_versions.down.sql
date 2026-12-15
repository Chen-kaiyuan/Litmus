-- 回滚知识库文档版本链：删版本表（连带 doc_id+version 唯一约束）；knowledge_docs 本身不动。
DROP TABLE IF EXISTS knowledge_doc_versions;
