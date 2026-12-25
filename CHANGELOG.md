# 更新日志

## V2.0 - 2026-12-25

Litmus V2.0 引入 Case Designer 与可恢复、可审计的 Agent 控制面，同时保留 V1 生成向导、代码分析和历史数据。本条目记录已合并的功能基线；生产备份、灰度与回退签署状态以升级指南为准，本地门禁通过不等同于生产发布完成。

### Case Designer 与 Agent 控制面

- 新增 Agent、不可变 AgentVersion 与钉版 AgentSession；新 Session 固定创建时的版本、模型非敏感快照、环境密文快照和工具预算，发布新版本不改变旧 Session。
- 新增 AgentRun、持久 AgentEvent、PendingAction 与 AgentSessionFile，支持追问、取消、审批超时、dry-run、文件上传/下载和进程重启恢复。
- 首个 Run 固化 PRD/Figma 上下文快照，后续 Run 复用快照，避免重复外部读取和上下文漂移；知识检索按每次调用的当前项目、当前身份及 `knowledge:read` 权限执行，不是一次性钉版快照。
- 八项白名单工具受服务端策略约束；读工具支持 `allow/deny`，计划与用例写工具必须经过人工审批，决策与业务执行分离，正式用例写入保持幂等并记录来源。
- Case Designer 页面提供 Agent/Session 管理、Run/Event 时间线、计划与逐条用例审批、追问/取消和文件面板；旧生成会话与代码分析通过 Legacy 只读适配展示。

### 事件、恢复与安全

- Event 使用 Session 内连续 seq，支持快照、`after_seq` 重放和 SSE 断线续传；`assistant.delta` 只作实时转发，不占持久 seq。
- Run 租约、heartbeat、fencing token 与恢复扫描避免旧写者越过取消、审批或重启边界；PAT 撤销、会话吊销或身份权限变化会阻止后续恢复与业务副作用。
- PrincipalRef 只保存身份定位信息，模型与环境凭据不回写控制面事件；密钥沿用 AES-256-GCM，公开接口继续脱敏。
- SessionFile 强制大小、扩展名、MIME、SHA、磁盘名和项目权限校验，dry-run 不创建正式业务产物。

### 灰度与兼容性

- `projects.case_designer_enabled` 默认关闭，仅全局管理员可逐项目开启；关闭只阻止新建 Session/Run，历史 V2 数据保持只读，V1 功能不受影响。
- V1 业务表与历史行不迁移为 Agent Event，不回填伪造来源；所有新增 REST 端点继续进入 `/api/v1`，产品版本号不引入 `/api/v2`。
- 新增迁移 `000025_agent_control_plane`，扩展既有 schema；空 V2 数据可演练 25→24→25，已有任何 V2 数据时禁止 destructive down。
- PostgreSQL 模式新增连接前 UTC fail-fast，部署要求 `TZ=UTC`，避免无时区 `TIMESTAMP` 在非 UTC 进程中的时间比较偏移；SQLite 行为不变。

### API 与验证

- OpenAPI 更新为 **93 个路径 / 136 个操作**，覆盖 Agent/Version、Session/Run、Event/SSE、PendingAction、Case Draft 和 SessionFile；服务端与前端类型生成保持同步。
- Go 全量测试、`go vet`、四包 race、前端 21 个测试文件 / 188 项 Vitest、Playwright 7/7、构建、OpenAPI 一致性和依赖审计通过。
- PostgreSQL 16.16 专用库发布门禁 10/10 子测试非 SKIP 通过；非空 `pg_dump` 独立恢复 40 表逐表行数一致，恢复库应用冒烟通过。
- OpenAI Chat、OpenAI Responses、Anthropic Messages 三组真实两轮流式 `text → tool_call → tool_result → usage` 门禁均非 SKIP 通过。
- 隔离真实服务灰度、事件/SSE 重放、项目开关回退和 V1 冒烟通过；生产环境验收仍需单独签署。

### 文档

- [V2.0 产品需求文档](docs/PRD-v2.0.md)
- [V2.0 架构设计与 ADR](docs/superpowers/specs/2026-12-21-litmus-v2-design.md)
- [V2.0 升级、灰度与回滚指南](docs/upgrade-v2.0.md)

## V1.1.0 - 2026-12-17

Litmus V1.1.0 引入自定义 AI 模型 registry 与 Figma MCP 设计输入，扩展可选 PRD／设计稿生成流程，同时保持旧配置、旧会话和两阶段人工审阅流程兼容。

### 自定义 AI 模型

- 新增模型 registry，支持 OpenAI Chat Completions、OpenAI Responses API 与 Anthropic Messages 三种协议，统一文本与图片输入能力。
- 提供管理员模型 CRUD、启用／停用、唯一默认模型、视觉能力标记，以及未保存候选配置和已保存模型的真实连接测试。
- 模型 API Key 使用 AES-256-GCM 加密落库，管理接口仅返回掩码；编辑时留空可保留原密钥，模型变更后热重建运行时，无需重启。
- 生成会话可显式选择启用模型，缺省使用默认模型；默认模型同时供缺陷分析和代码分析使用。

### Figma MCP 与生成体验

- 系统集成 UI 与 API 新增出站 Figma Streamable HTTP MCP 配置和真实连接测试，支持可选 Bearer Token，并复用敏感值加密与接口脱敏机制。
- PRD 与 Figma 设计稿可独立或组合输入，但至少提供一种；PRD 继续支持飞书文档、上传文件和粘贴文本，设计输入使用包含有效 `node-id` 的画框或组件链接。
- 生成向导新增模型选择、PRD／设计输入开关和 MCP 状态提示；含设计输入时仅允许选择启用视觉能力的模型。
- 创建会话时一次性读取并固化设计上下文与截图，后续计划生成、用例草稿生成以及计划／用例重生成均复用快照，不重复访问 MCP；保留计划审阅和用例草稿审阅两阶段流程。

### API 与数据库迁移

- OpenAPI 更新为 78 个路径 / 117 个操作，覆盖模型管理、连接测试、生成选项、Figma 集成，以及生成请求的 `model_id`、`source: none` 和 `design_ref` 参数。
- 新增迁移 `000023_custom_ai_models`，创建模型 registry 并为生成会话增加可空模型引用。
- 新增迁移 `000024_generation_designs`，创建与生成会话一对一的设计文本和截图快照表。

### 兼容性

- 旧 `ai/openai-compatible` 完整配置仅在模型 registry 为空时作为首启种子，迁移为一条启用的默认 `openai-chat` 模型；后续运行期以「系统设置 → AI 模型」为准，Mock Provider 继续用于开发和测试。
- V1.0.0 旧会话的可空模型引用保持为空，重生成时使用当前默认模型并更新实际 Provider／模型记录；已有新会话仍记录其明确选择的模型，不静默切换已停用模型。
- 旧 PRD 来源、飞书读取、知识库 RAG、计划项勾选、草稿采纳与正式入库行为保持兼容。

### 验证结果

- 全量 Go 测试、`go vet ./...`、服务层 race 检测，以及前端 14 个测试文件、132 项 Vitest 测试均通过。
- 前端与单二进制构建通过；OpenAPI 生成同步及 78 个路径 / 117 个操作复核通过，`npm audit` 通过。

### 文档

- [V1.1.0 产品需求文档](docs/PRD-v1.1.0.md)
- [V1.1.0 升级指南](docs/upgrade-v1.1.0.md)

## V1.0.0 - 2026-12-15

Litmus V1.0.0 是首个正式发布版本，提供从测试资产管理、AI 辅助生成到执行、缺陷跟踪与知识沉淀的一体化自托管平台。

### 测试管理

- 支持项目、模块树与测试用例管理，提供可编辑用例编号、版本对比、历史恢复和乐观锁冲突处理。
- 支持测试计划快照与步骤级执行结果、附件、通过率和项目度量看板。
- 支持多项目共享测试环境，敏感变量使用 AES-256-GCM 加密存储并在界面和接口中脱敏。

### AI 辅助

- 支持从飞书文档、上传文件或粘贴文本生成测试计划与用例草稿，人工审阅后入库。
- 支持 Mock 与 OpenAI 兼容 Provider，便于本地验证和接入不同模型服务。
- 支持缺陷 AI 分析，以及基于 GitLab MR 或分支变更的异步代码分析、问题分级和 HTML 报告。
- AI 生成用例时可检索项目知识库并注入相关上下文。

### 缺陷与协作

- 提供完整缺陷字段、状态流转、评论时间线、附件、用例双向关联和缺陷草稿转换。
- 支持 GitLab issue 与缺陷双向同步、多项目映射和 webhook 事件处理。
- 支持飞书 OAuth 登录，以及缺陷和测试计划事件的飞书群通知。

### 知识与权限

- 提供项目知识库目录、Markdown 文档、版本历史和文档/缺陷/用例联合检索。
- 提供全局管理员、身份权限矩阵、个人访问令牌（PAT）、会话管理和审计日志。

### 部署与开放接口

- 提供 Go 单二进制部署，内嵌 Vue 前端；默认使用 SQLite，也可切换 PostgreSQL。
- 提供 OpenAPI 契约、REST API、PAT 鉴权的 MCP endpoint，以及随服务内嵌的开发者文档站。

### 首发修复

- 限制 PAT 访问全局管理接口，并禁止通过 PAT 签发新令牌，避免越权提升权限。
- 未挂载附件上传与下载也强制执行 executions scope 校验。
- 飞书 OAuth state 绑定一次性 HttpOnly 浏览器 cookie，防止登录 CSRF。
- 修正集成设置与代码分析迁移中的布尔字段类型，确保 SQLite 与 PostgreSQL 均可写入。
