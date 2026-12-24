# Litmus 产品与架构设计决策

> 本文记录 Litmus **V1.1.0 as-built** 产品与架构基线（2026-12-17），用于说明当前实现行为及关键取舍。
>
> **V2.0 版本范围入口**：[V2.0 PRD](PRD-v2.0.md)、[V2.0 ADR](superpowers/specs/2026-12-21-litmus-v2-design.md)、[V2.0 升级指南](upgrade-v2.0.md)。V2.0 是独立增量范围；上述入口不改写本文的 V1.1.0 as-built 基线。
>
> 需求增量见 [PRD-v1.1.0.md](PRD-v1.1.0.md)，升级与回滚见 [upgrade-v1.1.0.md](upgrade-v1.1.0.md)；[PRD.md](PRD.md) 仅为 V1.0.0 历史基线。

## 1. 产品定位

| 决策 | 结论 |
|---|---|
| 面向团队 | 可信团队内部署的自托管平台，V1.0.0 提供中文界面 |
| 部署形态 | 单二进制 + 内嵌前端，默认 SQLite（可选 PostgreSQL） |
| 核心使用人 | 测试、开发、技术负责人 |
| 核心闭环 | 用例/计划 → AI 生成 → 审阅入库 → 执行 → 缺陷 → 知识沉淀 |

## 2. 技术栈

| 层 | 选择 | 理由 |
|---|---|---|
| 后端语言 | Go 1.27+ | 单二进制部署、并发友好 |
| HTTP 框架 | Gin | 轻量、中间件生态成熟 |
| ORM | GORM | SQLite/PostgreSQL 双驱动 |
| API 契约 | OpenAPI 3.0.3 + oapi-codegen | REST 契约先行，生成服务端路由骨架与前端类型 |
| 数据库 | SQLite 默认，PostgreSQL 可选 | 开发零依赖；部署时可切换 |
| 前端 | Vue 3 + Vite + TypeScript + Pinia + Vue Router | 组件化中后台界面 |
| UI 组件 | Element Plus | 表单、表格与导航组件齐全 |
| Markdown | marked + DOMPurify | 渲染前消毒，降低 XSS 风险 |
| 测试 | Go test + Vitest + happy-dom | 后端接口与服务测试、前端单元测试 |

## 3. 用例设计

- **固定核心字段**：标题、前置条件、步骤表、优先级、标签和关联需求；步骤与标签以 JSON 文本保存，保持跨数据库一致。
- **可编辑编号**：业务编号取 `{项目短码}-TC-{序号}`，项目内唯一；所有关联使用内部 ID，调整编号不破坏引用。
- **用例版本链**：内容变更生成全量快照，可对比并恢复历史版本；恢复会生成新版本，不改写历史。
- **乐观锁**：保存携带期望版本号，冲突返回 409 与字段差异。
- **模块树**：项目内维护层级模块，用例归属模块，模块移动与删除同步维护子树关系。

## 4. 测试计划与执行

- 测试计划绑定项目用例全量快照，避免后续用例编辑或删除影响已创建的执行内容。
- 创建计划时按用例勾选生成计划项，执行粒度到步骤，记录通过、失败、阻塞、跳过及实际结果。
- 计划按执行进度从 draft 进入 in_progress、completed。
- 执行附件采用类型白名单和大小限制，文件保存在本地磁盘，数据库仅保存元数据。
- 失败或阻塞项可生成缺陷草稿，复现内容与附件引用随草稿固化。
- 提供计划进度、通过率与项目度量看板。

## 5. 缺陷管理

- 缺陷包含标题、Markdown 描述、严重等级、优先级、状态、指派人、里程碑、标签和影响端。
- 状态迁移由服务层状态机约束，非法迁移返回 409。
- 支持与用例建立 `discovered` / `regression` 双向关联，并提供评论时间线。
- 缺陷 AI 分析输出根因假设、复现步骤补全、影响面与建议回归范围；使用 registry/legacy 解析后的当前默认 Provider，失败不阻断正常缺陷流程。
- 支持与 GitLab issue 双向同步：使用全局 GitLab 连接凭据和项目级 `gitlab_project_id` 映射路由。

## 6. AI 生成

### 6.1 模型 registry、三协议与默认运行时

- V1.0.0 的 `mock` / `openai-compatible` Provider 保留为 legacy 兼容层；V1.1.0 新增全局 `ai_models` registry，按记录保存上游模型名、Base URL、密钥密文、温度、视觉能力和启停状态。registry 不按项目隔离。
- registry 的 `api_format` 三选一，统一实现 `ai.Provider`，文本与图片使用统一消息抽象：

| `api_format` | 上游路径 | 多模态编码 |
|---|---|---|
| `openai-chat` | `{base_url}/chat/completions` | `image_url` data URI |
| `openai-responses` | `{base_url}/responses` | `input_text` / `input_image`，图片为 data URI |
| `anthropic-messages` | `{base_url}/v1/messages` | base64 图片 source 与 MIME |

- `vision_enabled` 是管理员对模型能力的显式声明，不做自动探测。带 Figma 截图的生成必须选择视觉模型；纯文本调用保持原协议行为。
- 模型 CRUD、候选/已保存连接测试、启停和默认切换仅允许 Web 全局管理员，PAT 不可调用。默认由管理员显式设置；默认模型不能直接停用或删除，被会话引用的模型不能删除。
- legacy seed **仅在 registry 为空且旧 `openai-compatible` 配置完整时**创建一条启用、默认的 `openai-chat` 记录；registry 非空不覆盖。Mock 等未 seed 场景继续使用 legacy 运行时。
- registry 存在启用默认模型时，运行时默认 Provider 来自 registry；无 registry 默认配置时可保留 legacy Provider，异常停用的默认模型不得静默回退 legacy。
- **缺陷 AI 分析、草稿转正式后的自动预生成、代码分析和重新分析都使用当前默认 Provider**；只有新生成会话支持按次选择启用模型。

### 6.2 PRD + Figma 设计输入与快照

- PRD `source` 为 `feishu` / `upload` / `text` / `none` 四选一，`design_ref` 独立可选。PRD 有无与设计有无形成四种组合：PRD-only、设计-only、PRD+设计允许；两者皆空拒绝。`none` 仅表示没有 PRD，此时设计必填。
- `feishu` 仍需文档引用，`upload`/`text` 仍需正文；PRD 快照上限 200KB。设计-only 和组合输入均沿用同一生成会话与审阅状态机。
- Figma URL 必须是 `figma.com` / `www.figma.com` 的 HTTPS `/design/` 链接，包含有效 file key 和唯一 `node-id`，节点规范化为冒号形式。
- 创建会话时通过 Figma 出站 MCP 各调用一次 `get_design_context`、`get_screenshot`，文本上限 200KB、单张截图上限 5MiB，支持 PNG/JPEG/WebP。外部读取失败时不创建会话。
- 设计文本、截图、MIME 和节点元数据在 `ai_generation_designs` 与会话一对一持久化。首次计划、用例草稿及后续两类重生成只读数据库快照，**整个会话只访问 Figma 一次**；详情 API 不返回截图二进制或 base64。

### 6.3 `model_id`、历史会话与两阶段审阅

- 新 registry 会话在 `ai_generation_sessions.model_id` 固化模型雪花 ID，并记录实际 `provider_type` / `model`。重生成固定解析该 ID；模型停用后明确失败，不改投当前默认。
- V1.0.0 历史会话及 legacy 新会话的 `model_id` 保持 `NULL`，重生成跟随当前默认模型并更新实际 Provider/模型记录；无设计快照的历史会话继续按 PRD-only 处理。
- 先生成测试计划建议行，再基于已采纳计划行生成用例草稿；两阶段均需人工决策。采纳正式用例仍复用 `CreateCase` 的权限、编号和首版本快照，不旁路用例库。
- 生成用例时检索项目知识库相关内容并注入提示词上下文；提示词要求 JSON 输出，解析层去除代码围栏并容忍少量杂散文本。
- 生成会话保留状态与失败原因，可整批重新生成；输入方式增加不跳过审阅或直接发布正式用例。

### 6.4 V1.1.0 数据迁移

- `000023_custom_ai_models`：新建 `ai_models`，并给生成会话增加可空 `model_id`；仅默认标记建立唯一部分索引 `idx_ai_models_default`，SQL 条件为 `WHERE is_default = TRUE`，不包含 `enabled`，也不新增启用状态或 `model_id` 索引。down 会删除 registry 和会话模型引用。
- `000024_generation_designs`：新建一对一设计快照表及 `session_id` 索引。down 会删除全部设计文本和截图。
- 版本化迁移负责结构，legacy seed 在设置/运行时初始化阶段执行。历史 `model_id` 无需回填，既有业务产物不重写。

## 7. 知识库与检索

- 每个项目独立知识空间，文档以目录树组织。
- 正文使用 Markdown，维护内容版本链，支持历史对比与恢复。
- SQLite 使用 FTS5/BM25 与 LIKE 组合检索；PostgreSQL 使用 ILIKE 兜底。
- 提供文档、缺陷和用例联合检索，供页面搜索与 AI 生成使用。

## 8. OpenAPI / MCP / 文档站

- **REST 单一契约**：`api/openapi.yaml` 描述 **78 个路径、117 个操作**，并生成服务端骨架与前端类型；V1.1.0 增加模型 registry、生成安全选项和 Figma 连接测试等契约。
- **Litmus 入站 MCP**：独立实现 `POST /api/v1/mcp`，采用无状态 JSON-RPC 2.0（initialize / tools/list / tools/call），不使用 SSE 或持久会话。
- Litmus 入站 MCP 仅接受 PAT 鉴权，工具调用直接复用服务层权限检查。它与 Litmus 主动访问外部 Figma MCP 的**出站客户端**不是同一连接，二者不共享会话或凭据。
- 开发者文档站公开 `/docs`，在单个页面内提供 API 参考、MCP 配置指南与版本更新日志，不提供 `/openapi.yaml` 下载端点。更新日志同时保留 V1.0.0 历史与 V1.1.0 当前条目；V1.1.0 架构以本文、增量 PRD 和升级指南为准。

## 9. 认证与权限模型

- Web 使用 HttpOnly session cookie；API 与 MCP 使用 PAT，PAT 仅保存哈希并支持过期、吊销和 scope。
- 业务数据采用 9 资源 × read/write/delete 的身份权限矩阵；身份未配置权限时默认不限制，配置后仅允许显式授权项。
- PAT scope 与身份权限共同生效；全局管理员豁免业务身份门，但项目管理仍需管理员角色。
- 用户、身份、会话、系统集成和代码分析维度等全局管理仅允许 Web 管理员会话；PAT 不可调用，也不能签发新 PAT。
- 附件无论是否挂载都检查 executions scope；挂载时还需通过项目身份权限。
- API、MCP 和关键集成动作写审计日志。

## 10. 周边集成与配置

- **飞书 OAuth**：作为账号密码外的登录方式；随机 state 同时保存在服务端和一次性 HttpOnly cookie，回调双向匹配防登录 CSRF；未匹配已有账号时按规则创建用户。
- **飞书群通知**：通过企业自建应用向配置的 chat_id 发送缺陷与测试计划事件，异步失败不阻断业务。
- **GitLab 集成**：支持 issue 双向同步、多项目映射、webhook 与代码分析数据源。
- **四组系统集成**：`GET/PATCH /api/v1/integrations` 管理旧 AI、飞书、GitLab、Figma MCP 四组连接参数；自定义模型通过独立 registry API 管理，不回写旧 AI 组。
- **Figma 出站 MCP**：配置 `figma_mcp.url` 与可选 `access_token`，使用独立 Streamable HTTP 客户端；可测试候选或已保存配置，握手后校验 `get_design_context`、`get_screenshot`。Token 仅作为 Bearer 认证，不支持任意请求头。
- **系统设置运行时生效**：旧 AI、飞书、GitLab、Figma MCP 保存后重建对应客户端；registry CRUD/默认切换也热发布。配置文件与环境变量用于首启种子和兜底。
- **敏感配置保护**：模型 API Key、Figma Token 及既有集成敏感值使用 `security.encryption_key` 配置的 32 字节密钥进行 AES-256-GCM 加密，接口只返回掩码，日志与错误不得包含明文。密钥只由配置文件或环境变量提供，必须与数据库成套备份。
- **安全生成选项**：`GET /api/v1/generation-options` 面向登录用户，只返回启用模型的 ID、显示名、上游模型名、默认/视觉标记和 Figma 可用状态，不返回 Base URL 或任何 Token。

## 11. AI 代码分析

- 代码分析为异步任务：提交 GitLab MR 或分支变更，后端获取 diff，按文件分块调用当前默认 AI Provider 并汇总问题。
- 支持正确性、边界、安全、性能、规范和测试影响等维度；维度字典可配置，并随分析记录保存快照。
- 输出带分级统计的问题列表与修复建议，提供自包含 HTML 报告；问题可一键转缺陷草稿。
- 支持大 diff 截断保护、失败重试与重新分析历史保留。

## 12. 后续规划

以下为未纳入 V1.1.0 范围的候选方向，不构成版本承诺：

- 自动化执行：执行机、任务分发与报告回收
- 向量检索：pgvector 与语义检索
- GitLab OAuth 第三方登录源
- 项目空间级权限隔离
- 多语言界面、移动端适配与报表 PDF 导出
