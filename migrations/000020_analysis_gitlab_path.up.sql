-- 分支/SSH 分析可用性修补：code_analyses.gitlab_path 存档发起时从 URL 解析出的
-- GitLab 项目路径（group/proj，纯 IID 输入为空串）。用途：重新分析时无数字项目 ID
--（SSH 通道不回填 gitlab_project_id，或 HTTPS 按路径解析即失败）的记录，可凭路径
-- 复用——SSH 通道直接拉取、HTTPS 通道按路径重新定位；此前这类记录一律 400 提示
-- 用完整 URL 重新发起。
ALTER TABLE code_analyses ADD COLUMN gitlab_path TEXT NOT NULL DEFAULT '';
