-- 知识库回滚（M5-1）：先删文档再删目录树（docs.node_id 无级联，删除顺序保证约束满足）。
-- FTS5 虚表与触发器为运行时惰性对象（store 层创建），不在迁移回滚范围内——
-- 重建即 IF NOT EXISTS 幂等，残留虚表在源表删除后仅为空壳。
DROP TABLE IF EXISTS knowledge_docs;
DROP TABLE IF EXISTS knowledge_nodes;
