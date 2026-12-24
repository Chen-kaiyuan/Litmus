# Litmus 产品需求文档（PRD）

> **历史基线提示：本文仅描述 V1.0.0（2026-12-15），不是最新版 PRD。**
> V1.1.0（2026-12-17）请阅读 **[PRD-v1.1.0.md](PRD-v1.1.0.md)**；当前实现架构见 [design-decisions.md](design-decisions.md)，升级见 [upgrade-v1.1.0.md](upgrade-v1.1.0.md)。
> 以下 V1.0.0 原文为历史追溯而保留，未伪装成已更新到 V1.1.0。
> **V2.0 版本范围入口**：[V2.0 PRD](PRD-v2.0.md)、[V2.0 ADR](superpowers/specs/2026-12-21-litmus-v2-design.md)、[V2.0 升级指南](upgrade-v2.0.md)。这些增量链接不改变以下 V1.0.0 承诺。

## 1. 文档信息

| 项 | 值 |
|---|---|
| 文档版本 | V1.0.0 |
| 日期 | 2026-12-15 |
| 状态 | 首个正式版本 |
| 撰写依据 | docs/design-decisions.md（设计基线）、api/openapi.yaml 与源码（已实现行为逐一核对） |
| 适用范围 | Litmus V1.0.0 已交付功能的完整描述 |

> 本文以 **V1.0.0 已实现行为**为准：功能细节与 OpenAPI 契约（api/openapi.yaml）和源码核对；范围外能力见第 6 章。

## 2. 产品概述

### 2.1 产品定位

Litmus 是**面向团队内部的 AI 测试平台**（可自托管，非商业 SaaS），覆盖测试工作全流程：

**用例库管理 → AI 生成测试计划与用例 → 测试计划执行 → 缺陷管理 → 知识沉淀**

部署形态为**单二进制**（Go 嵌入前端静态资源，默认 SQLite），Gitea 式开箱即用，可自托管、零外部依赖启动。

**非目标**（明确不做，避免范围蔓延）：多租户、计费、公网 SaaS 级安全加固——V1.0.0 面向可信团队内部署。

### 2.2 目标用户

| 用户 | 主要使用场景 |
|---|---|
| 测试工程师 | 维护用例库、执行测试计划、提交与跟进缺陷、维护知识库 |
| 开发工程师 | 查看指派缺陷、报缺陷、评论跟进、查看用例 |
| 项目经理 | 看板度量、AI 生成计划、全局协调（建项目由全局管理员执行） |
| 全局管理员（admin） | 项目管理（建/改/删项目、项目设置）、用户与身份管理、系统集成配置（AI/飞书/GitLab）、会话管理 |
| AI 工具 / 本地 Agent | 通过 REST（PAT）与 MCP endpoint 接入平台全部能力 |

### 2.3 核心价值

- **AI 辅助生成**：从 PRD（飞书文档/上传文件/粘贴文本）生成测试计划与用例草稿，人审采纳后入库；缺陷可触发 AI 分析（根因/复现/影响面/回归建议）
- **结构化管理**：项目 → 模块树 → 用例的完整组织；用例版本链 + 乐观锁防多人冲突；测试计划为用例快照，历史执行互不污染
- **可自托管单二进制**：go:embed 前端 + SQLite（WAL）默认，一个可执行文件即可运行；亦可切换 PostgreSQL
- **开放接口**：全功能 OpenAPI（71 个路径）+ PAT 令牌 + MCP endpoint，供本地 Agent / CI 接入；开发者文档站随服务端内嵌：`/docs`（REST API 参考——中文分组、嵌套字段说明、请求/响应示例、cURL 请求窗体——+ MCP 配置指南 + 变更历史；规范内嵌渲染，不提供规范文件下载），个人设置页有入口

## 3. 权限模型（身份权限制）

### 3.1 总原则

**不设项目成员与项目角色**——项目内权限完全由用户身份（job_role 对应字典项的 permissions）决定：

- **read**：所有登录用户可见全部项目业务数据（不再按成员过滤）
- **write / delete**：身份门 `<资源>:<动作>` 判定放行
- **身份未配置权限（null/空数组）或用户未设身份 = 全开**（六默认身份不设限即全量权限）
- **全局管理员（admin）**：平台级管理（项目管理、用户管理、身份字典、系统集成配置、会话管理），不受身份权限限制
- **项目管理专属**：建/改/删项目、项目设置（影响端枚举、feishu_chat_id、GitLab 映射）= **仅全局管理员**（`authorizeProject` 单独门：PAT scope → 非 admin 403「权限不足」→ 项目存在性）
- **「访客」种子身份**：预置九资源只读（唯一有权限配置的内置身份），Lark OAuth 自动建号用户默认挂「访客」
- 受限身份（如访客）在工作台/看板中对应计数**置零**（不报错），目录树操作菜单同步隐藏

### 3.2 身份字典（job_role）

用户可挂一个**身份**（研发/测试/产品等自由语义，严格模式取值必须命中身份字典）；字典启动种子默认七项：**产品、研发、测试、设计、运维、其他、访客**，并自动收编历史存量自由文本值。

- 身份字典项可配置**权限列表** `permissions`，取值为 `<资源>:<动作>` 或 `*`
- 资源共 **9 个**：`projects` / `cases` / `defects` / `plans` / `executions` / `envs` / `knowledge` / `generations` / `codes`
- 动作共 **3 个**：`read` / `write` / `delete`（delete 单独一档，不与 write 混同）

**生效语义（身份是唯一业务门）：**

```
业务请求放行 = PAT scope 允许 ∧ 资源存在 ∧ 身份允许
```

- 身份未配置权限（null/空数组）或用户未设身份 → **不限制**（即全量权限）
- 配置后仅命中 `<资源>:<动作>` 或 `*` 才放行；未命中返回 403「身份权限不足」
- **全局管理员豁免**（不受身份权限限制）

### 3.3 PAT（个人访问令牌）

- `Authorization: Bearer <token>` 双通道鉴权之一（Web UI 走 session cookie）
- PAT 可设 scope 收紧授权：同样为 9 资源 × read/write/delete（或 `*`）；**scope 为空默认全开**
- PAT scope 与身份权限为**双重 enforcement**（PAT scope 门 + 身份门全过才放行）
- 全局管理与凭据配置仅允许 Web 会话；PAT 即使属于管理员也不可用，且不能签发新 PAT（403）
- MCP endpoint 仅接受 PAT（拒绝 session 来源）

### 3.4 权限判定顺序（业务数据域统一骨架）

对项目下业务资源的每个请求（`authorizeProjectResource`），按以下顺序判定（任一步不过即终止）：

1. **PAT scope 门**：Bearer 令牌缺 `<资源>:<动作>` → 403（session 身份不受 PAT scope 约束）
2. **存在性门**：项目不存在 → **404**（不泄露存在性）
3. **身份门**：admin 直过；否则按身份 `identityAllows` 判定，未命中 → 403「身份权限不足」

项目管理操作（建/改/删项目、设置类字段）走 `authorizeProject`：PAT scope → 非 admin 403「权限不足」→ 项目存在性 404 → admin 直过（身份门不适用于项目管理）。

### 3.5 审计

所有 API 操作（含 MCP 工具调用、飞书通知、GitLab 同步）落审计日志：谁、何时、来源（session/PAT/webhook）、动作。panic 恢复后的 500 也能留审计痕（Audit 中间件位于 Recovery 之外层）。

## 4. 功能需求（按已实现行为）

> 本章各模块末附**关键接口**（与 api/openapi.yaml 一致）；完整契约以 spec 为准。权限除特别注明外遵循第 3 章身份权限制（读=全员登录用户，写/删=身份门 `<资源>:<动作>`，项目管理=全局管理员）。

### 4.1 用户与身份

**目标用户**：全局管理员。

- **用户管理**：admin 创建/编辑用户（用户名/显示名/身份/密码/是否管理员）、列表与编辑；**删除**前做引用检查——仍被业务数据引用（创建的项目/用例/缺陷等）返回 **409 并带明细**；不能删除当前登录账号与最后一个管理员；无引用时删除其全部会话并注销，审计日志保留
- **身份字典**：新增（全局唯一）、改名（**同步 UPDATE 引用用户的 job_role**，保证引用一致性）、**删除**（仍被用户引用时 409 拒绝，错误体带使用人数）、权限配置（数组整体替换，显式传 null 清空回未配置）
- **严格校验**：用户创建/更新的 job_role 必须命中字典（与写入同事务，防 TOCTOU）
- **用户搜索**：登录用户可按用户名前缀搜索（供指派/创建人选人）
- **个人设置**：自助修改密码（PATCH /auth/password）
- **Lark OAuth 登录**：飞书授权码登录（`GET /api/v1/auth/lark/start` → 回调换 token）；随机 state 同时写入服务端与一次性 HttpOnly cookie，回调必须双向匹配；已有账号按邮箱匹配自动关联；无匹配则**自动建号**（用户名取邮箱前缀，默认挂「访客」身份）并直接登录

**关键接口**：`POST/GET/PATCH/DELETE /api/v1/users/{userId}`、`GET/POST /api/v1/job-roles`、`PATCH/DELETE /api/v1/job-roles/{roleId}`、`PATCH /api/v1/auth/password`、`GET /api/v1/auth/lark/start`、`GET /api/v1/auth/lark/callback`

### 4.2 项目与设置

**目标用户**：全局管理员（项目 CRUD 与设置）；全部登录用户（项目内数据读写见第 3 章）。

- **项目 CRUD**（仅全局管理员）：名称/描述/影响端枚举/飞书群通知目标/**短码**
  - 短码规则：**字母开头 + 字母/数字，≤16 字符，区分大小写，全局唯一**（正则 `^[A-Za-z][A-Za-z0-9]{0,15}$`）；缺省时自动生成 P01/P02…；改短码撞码 409
  - **级联删除**：删除项目连带删除其模块/用例/计划/缺陷/知识库等全部数据
- **项目设置**（仅全局管理员）：影响端枚举管理（预置 Android/iOS/Web/后端/小程序，可增删：至少留一端、≤32 端，缺陷取值随之校验）、飞书群 chat_id 配置
- **多项目 GitLab 映射**（仅全局管理员）：项目级 `gitlab_project_id`（各项目映射到各自 GitLab 仓库，出向/入向按映射路由；存量单项目旧映射首启自动迁移）

**关键接口**：`POST/GET /api/v1/projects`、`PATCH/DELETE /api/v1/projects/{projectId}`（PATCH 的设置类字段仅 admin 生效，普通改名为 admin 操作）

### 4.3 模块与用例库

**目标用户**：测试工程师、项目经理。

- **模块树**：parent_id + 物化路径存储，建/改/移/删子树
- **用例字段**：标题、前置条件、**步骤表**（步骤/预期）、优先级（P0~P3）、标签、关联需求
- **编号规则**：`{项目短码}-TC-{3位序号}`（如 `P01-TC-001`）；编号为**可编辑业务字段**，项目内唯一、撞号 409；所有关联走内部 ID，编号调整不破坏引用
- **版本链**：每次保存生成新版本快照；版本列表/详情/相邻版本 diff
- **乐观锁**：保存携带期望版本号，冲突返回 **409 + 差异数据**（前端提示 diff 合并）
- **恢复**：回滚到指定版本 = 以目标版本内容生成 version+1 新快照，**历史永不破坏**（同样带乐观锁）

**关键接口**：`POST/GET /api/v1/projects/{projectId}/modules`、`PATCH/DELETE /api/v1/modules/{moduleId}`、`POST/GET /api/v1/projects/{projectId}/cases`（列表支持筛选/分页）、`PATCH/DELETE /api/v1/cases/{caseId}`（保存带 expected_version 乐观锁）、`GET /api/v1/cases/{caseId}/versions`、`GET .../versions/{version}`、`GET .../versions/{version}/diff`、`POST /api/v1/cases/{caseId}/restore`

### 4.4 AI 生成

**目标用户**：测试工程师、项目经理。

- **生成流程（会话状态机）**：`draft → plan_review → generating → cases_review → adopted / failed`（failed 会话记录原因，可重试）
- **PRD 来源三选一**：
  - `feishu`：飞书文档链接（后端直调开放 API 读 docx；应用需 docx 只读权限；未配置凭据返回明确错误）
  - `upload`：本地文件上传（MD/TXT）
  - `text`：纯文本粘贴（快照上限 200KB）
- **AI 生成测试计划**：基于 PRD 全文生成计划矩阵（模块/范围/优先级/备注）
- **生成用例**：基于已采纳计划行 + 目标模块已有用例样本（风格对齐）生成用例草稿；生成前自动检索知识库 top 3 相关内容注入 prompt（RAG）
- **整批重生成**：不满意时废弃旧产物整批重新生成（不做局部编辑式迭代）
- **三态审阅**：计划行与用例草稿逐条"接受/编辑/拒绝"；采纳草稿 = 走正式建用例逻辑（编号生成 + v1 快照），**不旁路**用例库规则；采纳后回填正式用例 ID
- **Provider**：`mock`（本地冒烟用，可注入固定响应）/ `openai-compatible`（OpenAI 兼容协议，DeepSeek/Qwen/GLM/Kimi 均可）；base_url/model/api_key 运行期入 settings 表可热改，type/温度走 config.yaml
- **缺陷 AI 分析**：见 4.7
- **结构化输出容错**：Prompt 要求纯 JSON 数组输出 + 宽松解析（剥 ``` / ```json 围栏、容忍前后杂散文本）；解析失败会话转 failed 并记录原因，可 regenerate 重试；人工审阅兜底质量
- **权限**：写操作 = 身份门 `generations:write`（默认全开）；读 = 全员；PAT scope 资源为 `generations`；生成动作同步执行（内部工具量级），带超时上限防挂死

- **Prompt 管理**：模板集中放 `internal/ai/prompts/`（参数化注入，不散落字符串拼接）；计划 prompt 含角色设定 + PRD 全文 + 知识库参考段（RAG）；用例 prompt 含 PRD 相关片段 + 已采纳计划行 + 目标模块已有用例样本（风格对齐）

**关键接口**：`POST/GET /api/v1/projects/{projectId}/generations`、`GET /api/v1/generations/{sessionId}`、`PATCH .../plan-items/{itemId}`（审阅勾选）、`POST .../generate-cases`、`PATCH .../case-drafts/{draftId}`（采纳即建正式用例，可指定目标模块）、`POST .../regenerate`（整批重生成）

### 4.5 测试计划与执行

**目标用户**：测试工程师。

- **创建计划**：从用例库勾选用例（≥1 条），或从 AI 生成会话接受产物建计划
- **计划快照**：创建时固化用例全量快照进计划项（编号/标题/前置/优先级/步骤/标签）；**用例后续修改或删除不影响已建计划**
- **执行记录**：步骤级标记 **通过/失败/阻塞/跳过** + 每步实际结果文本 + 失败描述（note）；item 级结果由步骤汇总（任一 failed → failed，全 passed → passed）；首条结果使计划 in_progress，全部项有结果 → completed
- **附件**：执行时可挂截图/日志（≤10MB，白名单 png/jpg/jpeg/webp/gif/txt/log/json），本地磁盘存储（data/attachments/，目录不入库）；未挂载附件同样要求 executions 读／写 scope
- **一键转缺陷草稿**：失败项生成预填草稿（标题=用例标题，复现步骤=前置+失败步骤+实际结果，MD 拼装），可带附件，转正式见 4.7
- **计划状态流转**：draft → in_progress（首条结果）→ completed（全部项有结果）；删除计划级联删计划项

**关键接口**：`POST/GET /api/v1/projects/{projectId}/plans`（创建传 case_ids ≥1）、`GET/PATCH/DELETE /api/v1/plans/{planId}`、`POST /api/v1/plans/{planId}/items/{itemId}/result`、`POST .../items/{itemId}/defect-draft`、`POST .../items/{itemId}/attachments`、`GET /api/v1/projects/{projectId}/defect-drafts`、`POST/GET /api/v1/attachments`、`GET /api/v1/attachments/{id}`（流式下载）

### 4.6 环境与变量

**目标用户**：测试工程师、开发工程师（环境配置与执行取数均可用；权限见第 3 章）。

- **环境 CRUD**：名称/描述/启停状态（enabled/disabled，**仅作标识**，供执行时引用检查参考，本期不做强约束）
- **多项目共享**：环境可关联多个项目（env_projects 唯一约束）
- **变量加密存储**：变量键值表，敏感值以 **AES-256-GCM** 加密落库（密钥为 32 字节 base64，config 配置或环境变量注入）；界面/接口一律脱敏 `****`；**无明文回读接口**（明文仅平台内部使用）；可整体删除重设
- **权限**：读 = 全员登录用户；写/删/关联项目 = 身份门 `envs:write`/`envs:delete`（含敏感变量，默认全开）
- **密钥未配置**：不阻塞启动，敏感值写入时返回明确 400
- **变量更新语义**：修改变量 = 删旧建新（无 PATCH）；变量仅增删，不可改密文

**关键接口**：`POST/GET/PATCH/DELETE /api/v1/envs`、`POST/GET/DELETE /api/v1/envs/{envId}/vars`、`POST/DELETE /api/v1/envs/{envId}/projects/{projectId}`（关联/解除项目）

### 4.7 缺陷管理（全字段）

**目标用户**：测试工程师（主）、开发工程师（跟进修复）。

- **全字段**：标题/描述（MD，含复现步骤）/严重级（S0~S3）/优先级（P0~P3）/状态/指派人/里程碑（文本）/标签/影响端（取项目枚举）
- **状态机（合法迁移，其余 409）**：
  - `open → confirmed / resolved / rejected`
  - `confirmed → resolved / rejected`
  - `resolved → verified / open`（重开）
  - `verified → closed`；`rejected → closed`
- **关联用例（双向）**：`discovered`（发现自该用例）/ `regression`（衍生回归用例），唯一约束（缺陷+用例+类型）
- **草稿箱**：执行失败一键转缺陷草稿（未提交不入缺陷列表）；转正式时补全影响端/严重级/指派等，**discovered 链接自动建立**，附件与关联用例带过去
- **评论时间线**：来源标记 web/gitlab/system（系统动作补记）；评论操作不隐式改状态
- **附件**：可挂截图/日志（同 4.5 白名单）
- **AI 分析**：手动触发（详情页按钮）+ 转正式时**自动预生成**（Provider 已配置时；失败不阻断转正式；未配置手动触发返回 400）；输出 MD 四段——根因假设/复现步骤补全/影响面/建议回归范围；分析历史落库（详情返回最新）
- **列表筛选**：状态/严重级/关键字/指派人 + 分页（limit/offset + total）
- **权限**：读 = 全员；写/删/评论/关联/转正式 = 身份门 `defects:write`（默认全开）；影响端枚举管理 = 全局管理员（项目设置）；GitLab 入向自动建缺陷以项目创建者名义落库（created_by）

**关键接口**：`POST/GET /api/v1/projects/{projectId}/defects`（列表筛选 status/severity/keyword/assignee_id + 分页）、`GET/PATCH/DELETE /api/v1/defects/{defectId}`、`POST/GET .../comments`、`POST/DELETE .../case-links/{linkId}`、`POST .../ai-analysis`（手动触发）、`GET .../ai-analyses`（历史）、`POST /api/v1/defect-drafts/{draftId}/convert`（草稿转正式）、`PATCH /api/v1/projects/{projectId}`（影响端枚举管理）

### 4.8 GitLab 双向同步

**目标用户**：测试与开发协同团队（平台缺陷 ↔ GitLab issue）。

- **多项目映射**：各项目配置 `gitlab_project_id` 映射到各自 GitLab 仓库，出向/入向按映射路由；未映射项目不触发
- **出向**（base_url + api_token 配置即启用）：
  - 平台建缺陷 → 自动建 GitLab issue（labels = 严重级 + 优先级 + 影响端），回填 iid 防重复
  - 状态迁移 → issue close/reopen（closed/verified → close，其余 → open；中间态以评论补记）
  - 平台评论 → issue note（带 `[litmus-sync]` 标记）
  - **自回流过滤**：带标记的入向事件幂等忽略；**失败不阻断**本地业务（异步，WARN + 失败审计）
- **入向**（webhook，`POST /api/v1/webhooks/gitlab`，`X-Gitlab-Token` 头与 config secret 一致才放行；secret 未配置一律 401）：
  - issue created（外部）→ 平台自动建缺陷，回填 iid
  - issue note → 回流平台评论（source=gitlab；[litmus-sync] 前缀的 note 排除）
  - issue closed/reopened → 平台状态迁移（closed → closed；reopened → confirmed）
  - **后写优先**：状态不一致时比较本地 `updated_at` 与 GitLab 事件时间，**新者胜**（事件时间缺失视为事件侧新）；两种结果均落审计
- **出向/入向独立启停**；未配置出向时本地缺陷功能不受影响
- 全部同步动作留审计（gitlab.sync.* 系列）；幂等键：issue iid / note_id，防 webhook 重放重复入库

**关键接口**：出向无独立端点（业务事务提交后挂钩异步触发）；入向 `POST /api/v1/webhooks/gitlab`（不走 session/PAT，独立 secret 校验）；映射配置 `PATCH /api/v1/projects/{projectId}` 的 gitlab_project_id 字段

### 4.9 知识库

**目标用户**：测试工程师（主维护者）、项目经理。

- **项目级**归属（语料与项目内缺陷/用例同域，检索天然隔离）
- **树形目录**：物化路径；同父目录重名 409；非空目录拒绝删除（沿用模块树语义）
- **MD 文档**：标题 + Markdown 正文；**渲染前 XSS 消毒**（DOMPurify）；文档可删除
- **版本历史**：每次保存生成版本快照；版本列表/详情/恢复（恢复 = 该版本内容存为最新并生成新版本，历史不破坏）
- **三源全文搜索**：统一搜索接口查文档（SQLite FTS5 虚表 + BM25）+ 缺陷（标题+描述）+ 用例（标题+步骤）实时 UNION LIKE；PG 分支走 ILIKE 兜底（检索层抽象，向量增强为后续路径）
- **RAG 注入**：AI 生成用例前自动检索知识库 top 3（关键词命中）注入 prompt 上下文

**关键接口**：`POST/GET /api/v1/projects/{projectId}/knowledge/nodes`、`PATCH/DELETE /api/v1/knowledge/nodes/{nodeId}`、`POST/GET /api/v1/projects/{projectId}/knowledge/docs`、`GET/PATCH/DELETE /api/v1/knowledge/docs/{docId}`、`GET .../docs/{docId}/versions`、`GET .../versions/{version}`、`POST .../versions/{version}/restore`、`GET /api/v1/projects/{projectId}/knowledge/search?q=&type=`

### 4.10 看板（项目级度量）

**目标用户**：项目经理、测试工程师。

- 端点 `GET /projects/{id}/dashboard`，返回三 section（纯读聚合无新表）：
  - **模块用例分布**：模块 × 用例数（覆盖分布）
  - **计划通过率**：各计划通过率列表 + 趋势
  - **缺陷分布**：按影响端 × 严重级 × 状态
- 受限身份对应计数置零（如访客身份，与列表 403 行为对齐的展示语义）

**关键接口**：`GET /api/v1/projects/{projectId}/dashboard`（登录即可，读=全员）

### 4.11 工作台首页

**目标用户**：所有登录用户。

- **全局概览**：全部项目聚合计数——项目数/用例总数/缺陷总数/未终态缺陷数（open/confirmed/resolved）/计划总数（read=全员，不再按项目过滤）；受限身份对应计数置零
- **我的待办**：指派给我的未终态缺陷（≤10 条，按更新时间倒序，带项目名/短码，行点击直达详情）
- **快捷入口**：常用功能直达
- **最近项目**：快速回到近期工作的项目

**关键接口**：`GET /api/v1/dashboard/overview`（登录即可）

### 4.12 飞书通知

**目标用户**：项目群（已绑定 `feishu_chat_id` 的项目）。

- **通知事件**（4 类）：缺陷新建 / 缺陷状态变更 / 缺陷指派变更 / 测试计划完成
- 消息为中文简文（msg_type=text）；**两层降级**——全局凭据未配置（通知整体关闭，启动时 WARN 一次）或项目未配 chat_id（该项目事件跳过）
- **异步发送**（独立 goroutine，失败 WARN + 失败审计），**绝不阻断业务**
- 凭据与 PRD 文档读取共用同一飞书应用（需申请 docx 只读 + im:message 权限）
- **说明**：当前**无 AI 生成完成类通知**——通知事件仅上述 4 类；审计动作 `feishu.notify.success` / `feishu.notify.failed`（Path 记事件类型）

**关键接口**：项目群配置 `PATCH /api/v1/projects/{projectId}` 的 feishu_chat_id 字段（仅全局管理员可改）；凭据配置见 4.13

### 4.13 系统集成配置

**目标用户**：全局管理员（系统设置 → 系统集成页面）。

- **三客户端配置入库**（settings 表）：AI（base_url/model/api_key）、飞书（app_id/app_secret）、GitLab（base_url/api_token）
- config.yaml 的 ai/feishu/gitlab 段仅作**首启种子**（幂等导入，DB 有值不覆盖）与兜底
- **敏感值处理**：加密存储；接口返回**脱敏掩码**（前 4 后 4，长度 <8 全 *）；无明文回读；更新三态语义——缺省不改 / null 清空（禁用该集成）/ 传值更新；组内字段须全配或全空（否则 400）
- **保存即热生效**：客户端热重建，无需重启；接口同时返回各集成 `enabled` 状态（AI：type 已配置且连接参数完整；飞书：app_id 与 app_secret 均已配置；GitLab 出向：base_url 与 api_token 均已配置）
- 出向 GitLab 启停由此配置决定；**入向 webhook secret 只走 config**（不入库，留空 = 入向一律 401）
- **PAT 会话管理**：个人令牌创建/吊销（scope 可收紧，见 3.3）
- **会话管理**（仅 admin）：在线会话列表（登录时间倒序，PAT 会话不在其列）、**强制下线**（吊销指定会话）
- **个人设置**：自助改密、管理个人 PAT

**关键接口**：`GET/PATCH /api/v1/integrations`、`GET/POST/DELETE /api/v1/pat/{id}`、`GET /api/v1/sessions`、`DELETE /api/v1/sessions/{sessionId}`（强制下线）、`GET /api/v1/auth/me`

### 4.14 MCP endpoint

**目标用户**：AI 工具 / 本地 Agent。

- `POST /api/v1/mcp`，**无状态 JSON-RPC 2.0**（initialize / tools/list / tools/call；每次 POST 独立响应，无 SSE）
- **仅 PAT 鉴权**（拒绝 session 来源）；工具调用按资源校验既有 scope（如 `create_case` 需 `cases:write`）
- **15 个工具**（按资源分组）：`list_projects` / `get_project` / `list_modules` / `list_cases` / `get_case` / `create_case` / `list_plans` / `get_plan` / `list_defects` / `get_defect` / `create_defect` / `convert_defect_draft` / `search_knowledge` / `list_envs` / `get_dashboard`——读为主 + 建用例/建缺陷/转草稿三个写工具
- tools/call 内部直调 service 层（不绕 HTTP）；审计 `mcp.tools.call` / `mcp.request`
- JSON-RPC 方法仅三个：`initialize`（握手）/ `tools/list`（工具清单）/ `tools/call`（调用，响应含调用摘要）；复杂客户端（会话/SSE）后续按需补

### 4.15 AI 代码分析

**目标用户**：研发/测试工程师（代码评审辅助）；全局管理员（维度字典维护）。

- **发起（异步）**：`mr_ref` 三种形态——
  - **完整 MR URL**（`https://host/group/proj/-/merge_requests/123`，可指向任意 GitLab 仓库）
  - **完整分支 URL**（`/-/tree/<branch>` 或 `/-/commits/<branch>`，分支名可含 `/`；分析语义 = 分支 vs 基线分支自 merge-base 起的变更；`base_branch` 可选指定基线，缺省 = 仓库默认分支——版本线仓库如 `version/x.y.z` 建议显式指定）
  - **纯 MR IID**（使用项目绑定的 `gitlab_project_id`，未映射 400）
- **数据源通道**：默认走 GitLab REST API；config 的 `gitlab.ssh_base_url + ssh_key_path` 配置完整且以完整 URL 发起时改走 **SSH 通道**拉取；REST 与 SSH 均未配置 → 发起即 400（不建记录）；异步执行中 REST 配置被清空 → 记录置 failed
- **状态机**：`pending → running → done / failed`（错误落列截断 2048），前端轮询；同一 MR/分支重复分析 = 新记录
- **维度快照**：发起时传 `{key,value}`（key 须命中维度字典、value 须命中枚举），分析记录存快照，字典改动不破坏历史
- **维度字典**：key 全局唯一 + label + 排序 + 枚举选项（如 客户端[android/iOS/RD]、版本[1.1.6/1.1.8]）；由全局管理员经 `/api/v1/code/dimensions` 维护，删维度不断历史
- **diff 全量分块审查**：按文件分块送审，无总行数封顶；记录 diff 文件数/行数统计；存在被安全上限截断/丢弃未送审内容时置 `truncated` 标记
- **分析结果**：结构化 findings 清单 + MD 总结落库；**自包含 HTML 报告**（`GET .../report` 单文件可离线分享）
- **MR 元信息回填**：标题/作者/源分支/目标分支在异步执行拉取 MR 详情后回填
- **权限**：发起/重析 = 身份门 `codes:write`（默认全开）；读/报告 = 全员；PAT scope 资源为 `codes`；AI Provider 或 GitLab 数据源未配置时发起 400

**关键接口**：`POST/GET /api/v1/projects/{projectId}/code/analyses`、`GET/DELETE /api/v1/projects/{projectId}/code/analyses/{analysisId}`、`POST .../reanalyze`、`GET .../report`、`GET/POST /api/v1/code/dimensions`、`PATCH/DELETE /api/v1/code/dimensions/{dimensionId}`

## 5. 非功能需求

### 5.0 接口行为约定（全平台统一）

| HTTP 状态 | 语义 |
|---|---|
| 401 | 未登录或凭证无效 |
| 403 | PAT scope 不含授权 / 身份权限不足（两者文案可区分）/ 项目管理操作非全局管理员（「权限不足」） |
| 404 | 资源不存在（存在性不泄露；项目下业务资源以项目存在性为准，不再按成员过滤） |
| 409 | 业务冲突：编号撞号、短码撞码、版本乐观锁冲突、非法缺陷状态迁移、身份/用户被引用仍删除、目录重名等（多数带明细/差异数据） |
| 400 | 请求体格式/取值校验失败（如身份不在字典、影响端非法值、集成配置组内不全配） |

### 5.1 部署与运行

- **单二进制**：go:embed 内嵌 web/dist，`make build` 产出单可执行文件 `litmus`；未构建前端时 API 不受影响（页面 404）
- 启动：`./litmus`（默认 `config.yaml`，可用 `-config` 指定）；SPA 路由回退 index.html
- **数据库**：SQLite 默认（litmus.db，WAL 模式，modernc.org/sqlite 纯 Go 无 CGO，可交叉编译）；可配置切 PostgreSQL；迁移统一走 golang-migrate（22 组 SQL，核心 schema 不用 PG 专有特性）
- 知识库 FTS5 索引运行时惰性创建（不进迁移；PG 分支检索走 ILIKE）
- **配置优先级**：默认值 < config.yaml < 环境变量（LITMUS_* 前缀，完整清单见 config.example.yaml 注释：server/database/ai/feishu/gitlab/security 各段均可覆盖）；初始管理员仅环境变量注入（LITMUS_ADMIN_USERNAME/LITMUS_ADMIN_PASSWORD，密码禁止进配置文件）
- **初始管理员**：users 表为空时首启创建（默认用户名 admin）；密码未配置则随机生成 16 字符并**打印一次**

### 5.2 安全

- 密码哈希 **bcrypt**；session cookie（Web）+ PAT Bearer（API）双通道鉴权
- 敏感值（环境变量/AI 密钥/飞书 secret/GitLab token）**AES-256-GCM** 加密存储；接口恒脱敏、无明文回读；仓库零密钥（真实凭据不入库，走 config 或环境变量）
- 会话可吊销（强制下线/用户删除连带清会话）
- 知识库/缺陷 MD 渲染前 **DOMPurify** 消毒（XSS 防护）
- 附件白名单扩展名 + 大小上限（10MB）+ 生成文件名防路径穿越
- 存在性不泄露：资源不存在统一 404（不泄露存在性；权限不足时业务写/管理操作返回 403，读资源全员可见后此项仅约束"资源本身不存在"的场景）

### 5.3 质量与契约

- **测试**：Go 全量单测/接口测试（42 个 `_test.go`）+ 前端 Vitest（9 个 spec）；`make test` 一键跑前后端
- **测试策略**：外部依赖全桩化——AI 走 Mock Provider（可注入固定响应/错误，全流程无 key 可跑）、GitLab/飞书走 httptest 假服务；身份权限矩阵、状态机、加密、同步冲突（后写优先）均有接口级断言
- **OpenAPI 契约驱动**：spec 先行（api/openapi.yaml，71 个路径），oapi-codegen 生成路由骨架；文档与实现不漂移（`make generate` 重新生成）
- **全量审计**：所有操作（含 MCP/通知/同步）留痕
- i18n 框架第一天就立（vue-i18n 文案外置），一期仅中文

## 6. 范围外（二期候选）

以下为 design-decisions 待办清单中明确排后的项，**不在本期 PRD 范围**：

- **自动化执行**：Docker 隔离执行器 + Jenkins 触发链路（一期架构已预留执行结果来源字段区分手工/自动化）
- **向量检索增强**：切 PostgreSQL + pgvector 后可选启用（一期 FTS5/ILIKE 兜底）
- **GitLab OAuth 登录**（预留位已留，二期实现）
- **从 GitLab 拉取需求文档**（PRD 来源 adapter 的二期扩展）
- **多语言**（英文文案，i18n 框架已就位）
- **每日摘要 / 飞书机器人对话**（通知明确不做）
- **知识库 RAG 检索历史缺陷**（一期 AI 缺陷分析输入为缺陷全文 + 关联用例快照，不做检索）
- **License 选定与合规审查**

## 附录 A. 术语表

| 术语 | 含义 |
|---|---|
| 项目短码（code） | 项目全局唯一标识，字母开头+字母数字 ≤16 字符，用例编号前缀 |
| 用例编号（case_no） | `{短码}-TC-{3位序号}`，可编辑业务字段，项目内唯一 |
| 版本链 | 用例/知识文档每次保存生成的版本快照序列，可 diff/恢复，历史不破坏 |
| 乐观锁 | 保存携带期望版本号，冲突 409 + 差异数据 |
| 计划快照 | 测试计划项固化创建时的用例全量内容，用例后续变更不影响计划 |
| 身份（job_role） | 用户挂的职能标签（严格命中身份字典），其权限配置是业务操作的唯一权限门 |
| 身份权限（permissions） | 身份字典项配置的 `<资源>:<动作>` 列表；未配置 = 全开（六默认身份不设限即全量权限）；「访客」种子身份预置九资源只读 |
| PAT | 个人访问令牌（Bearer），scope 按 9 资源 × read/write/delete 收紧 |
| 集成配置（settings） | AI/飞书/GitLab 三组连接参数入库，敏感值加密、接口脱敏、保存热生效 |
| 缺陷草稿 | 执行失败项预填的未提交缺陷（草稿箱），转正式后入缺陷列表 |
| 影响端（impact_ends） | 项目自定义枚举（预置 Android/iOS/Web/后端/小程序），缺陷取值域 |
| 自回流 | 平台出向写入在入向 webhook 中被过滤（[litmus-sync] 标记），防循环 |
| 后写优先 | GitLab 入向状态冲突时，本地 updated_at 与事件时间比较，新者胜 |
| 未终态缺陷 | status ∈ {open, confirmed, resolved} 的缺陷（工作台待办口径） |
