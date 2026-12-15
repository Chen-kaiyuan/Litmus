-- 分支代码分析（M7 扩展）：mr_ref 输入支持分支 URL 形态（/-/tree/<branch> 与
-- /-/commits/<branch>，分支名可含 /，如 version/1.2.0；URL query 忽略），分析语义 =
-- 分支 vs 基线分支的变更（从 merge-base 起算，不受基线分支后续前进影响）。
-- code_analyses.branch：分支模式的分析目标分支名（发起时从 URL 解析记录）；MR 模式为
-- 空串。gitlab_mr_iid=0 + branch 非空 组合标记分支形态（报告/列表展示与重新分析据此
-- 分流）。
-- code_analyses.base_branch：分支模式的对比基线分支名；空串 = 用仓库默认分支（版本线
-- 仓库如 version/x.y.z 平行分支体系与 main 无共同历史时，可指定上一版本分支为基线）。
ALTER TABLE code_analyses ADD COLUMN branch TEXT NOT NULL DEFAULT '';
ALTER TABLE code_analyses ADD COLUMN base_branch TEXT NOT NULL DEFAULT '';
