# Litmus 产品需求文档（PRD）— V1.1.0 增量

> **版本**：V1.1.0
> **日期**：2026-12-17
> **状态**：已实现，PR 审查中
> **基线**：[V1.0.0 历史 PRD](PRD.md)
> **架构与升级**：[V1.1.0 as-built 架构基线](design-decisions.md)、[V1.1.0 升级指南](upgrade-v1.1.0.md)

本文只描述 V1.1.0 相对 V1.0.0 的增量，不复制项目、用例、计划、缺陷等 V1.0.0 全量需求。V1.0.0 的既有业务规则继续有效；如旧文档中的 AI 单 Provider、输入方式、集成组数或 API 数量与本文冲突，以本文及当前 OpenAPI 契约为准。

## 1. 背景、目标、用户与范围

### 1.1 背景

V1.0.0 的 AI 能力依赖一份全局 YAML/集成配置，模型协议和连接参数不能按用途选择，生成输入也只有 PRD 文本链路。V1.1.0 增加数据库模型 registry、三种模型 API 协议和 Figma 设计快照，让管理员可以统一管理模型，让测试人员可以组合业务需求与界面设计生成测试资产，同时保留旧配置和旧会话的可用性。

### 1.2 目标

- 支持多个模型的加密登记、默认模型、启停、视觉能力标记和真实连接测试，保存后热生效。
- 支持 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 三种协议及其多模态消息。
- 支持 PRD、Figma 设计稿单独或组合输入；PRD 与设计至少提供一项。
- Figma 设计只读取一次并持久化快照，后续计划、用例草稿和重生成复用同一快照。
- 保持“两阶段人工审阅后入库”，不因模型或输入方式增加而自动发布正式用例。
- 旧 AI 配置可平滑进入 registry；历史生成会话不因新增 `model_id` 而失效。

### 1.3 用户

| 用户 | 核心诉求 |
|---|---|
| 全局管理员 | 安全维护模型与 Figma 连接，设置默认模型，验证配置是否可用 |
| 测试人员、项目管理员 | 按任务选择模型，组合 PRD 与设计稿，审阅并采纳生成结果 |
| 项目成员、API 使用者 | 读取安全的生成选项及会话信息，沿用既有权限与 ID 契约 |
| 运维与升级人员 | 备份数据库和密钥，完成自动迁移、验证及必要时回滚 |

### 1.4 范围

**本期包含**：全局模型 registry、legacy seed、三协议 Provider、多模态生成、Figma 出站 MCP、设计快照、`model_id` 持久化、迁移 `000023`/`000024`、相关 REST API 与前端设置/生成流程。

**本期不改变**：项目成员及生成业务权限、正式用例入库规则、测试计划/执行/缺陷主流程、Litmus 对外提供的入站 MCP 工具边界。

## 2. 三协议模型 registry

### 2.1 数据模型

registry 是全局单例集合，不按项目隔离。对外 ID 使用十进制字符串，数据库使用雪花 ID。

| 字段 | 需求 |
|---|---|
| `api_format` | `openai-chat`、`openai-responses`、`anthropic-messages` 三选一 |
| `model_id` | 上游模型名，必填；与 registry 记录自身的雪花 `id` 不同 |
| `display_name` | 界面显示名，可为空；生成选项中用于识别模型 |
| `base_url` | 必填，去除末尾 `/`；必须是带 Host 的绝对 HTTP/HTTPS URL |
| `api_key` | 创建必填；数据库只存 AES-256-GCM 密文，接口只返回掩码 |
| `temperature` | 0～2；构造 Provider 时使用 |
| `vision_enabled` | 管理员显式声明视觉能力，不做自动探测 |
| `enabled` | 控制是否出现在生成选项及是否允许新生成/连接测试 |
| `is_default` | 全局唯一默认标记，仅启用模型可设为默认 |

### 2.2 协议与多模态

| `api_format` | 上游路径 | 文本与截图编码 |
|---|---|---|
| `openai-chat` | `{base_url}/chat/completions` | 多模态 `content`；截图为 `image_url` data URI |
| `openai-responses` | `{base_url}/responses` | `input_text` / `input_image`；截图为 data URI |
| `anthropic-messages` | `{base_url}/v1/messages` | `text` / `image`；截图使用 base64 source 与 MIME |

三种 Provider 均通过统一 `ai.Message` / `ai.Image` 接口接入。纯文本调用保持原行为；包含 Figma 截图时必须使用 `vision_enabled=true` 的模型。视觉开关表示部署方对模型能力的确认，不代表 Litmus 已向上游验证该能力。

### 2.3 CRUD、默认与启停

- 仅全局管理员可通过浏览器会话管理 registry；PAT 即使是管理员身份也不能访问全局管理域。
- 列表返回全部模型，但只返回密钥掩码；创建、更新及失败响应不得回显明文密钥或密文。
- 更新采用补丁语义；`api_key` 缺省或空串表示保留原密钥，提供新值才重新加密。
- 默认模型由管理员显式设置，切换默认在事务内清除旧默认。不得把“列表中的第一个启用模型”隐式当作默认。
- 停用模型不能设为默认；默认模型不能直接停用或删除，须先切换默认。
- 已被生成会话引用的模型不能删除，避免历史 `model_id` 成为悬空引用。
- 保存或默认切换成功后热重建运行时，不要求重启进程；数据库提交失败不得发布新运行时。

### 2.4 连接测试

- 支持测试未保存候选配置和已保存配置，均发起真实的最小生成请求，不是仅检查 TCP 或 URL 格式。
- 候选测试必须提供 API Key；已保存模型测试可留空并复用原密钥。
- 已保存模型须处于启用状态；候选配置测试不写入 registry。
- 上游鉴权失败、协议错误、超时或空响应返回明确错误，错误摘要不得包含密钥。

### 2.5 默认模型与既有 AI 功能

- 新建生成会话可传 `model_id` 选择启用模型；缺省使用当前默认模型。
- 缺陷 AI 分析、缺陷草稿转正式后的自动预生成，以及代码分析/重新分析使用当前默认 Provider，不提供按次选择模型的入口。
- registry 存在默认模型时，上述功能使用该默认模型；未配置可用默认且没有 legacy 运行时时，应明确提示未配置，不得随机选用其他模型。

## 3. Figma MCP

### 3.1 配置和连接测试

系统集成视图由旧 AI、飞书、GitLab、Figma MCP 四组组成；自定义模型 registry 独立管理，不混回旧 AI 组。

Figma MCP 配置包含：

- `url`：带 Host 的绝对 HTTP/HTTPS Streamable HTTP MCP 端点；为空表示未配置。
- `access_token`：可选 Bearer Token；密文存储、掩码返回。更新时缺省/空串保留，显式 `null` 清空。
- 候选或已保存配置均可连接测试；URL 留空使用已保存 URL，Token 留空复用已保存 Token。

连接测试完成 MCP 初始化、工具列表读取，并校验 `get_design_context`、`get_screenshot` 两个必需工具。客户端接受 JSON 或 SSE 形式的 Streamable HTTP 响应；Token 只进入 `Authorization: Bearer ...`，不提供任意请求头配置。

### 3.2 设计 URL 与一次读取

- 接受 `https://figma.com/design/...` 或 `https://www.figma.com/design/...` 的画框/组件链接。
- URL 必须含有效 file key 和唯一的 `node-id`；`1-2` 规范化为 `1:2`。
- 创建会话时依次读取设计文本与一张截图；设计文本上限 200KB，截图上限 5MiB，支持 PNG/JPEG/WebP。
- Figma 配置不可用、URL 非法、工具不兼容、读取失败或内容为空时，不创建生成会话。
- MCP 请求超时为 60 秒，RPC 响应上限 8MiB；上游错误只保留脱敏摘要。

### 3.3 与 Litmus 入站 MCP 的区别

Figma MCP 是 **Litmus 作为客户端访问外部 MCP 服务的出站连接**，只用于读取设计上下文和截图。`/api/v1/mcp` 是 **Litmus 对外提供的入站 MCP 服务**，供外部 MCP 客户端调用项目、用例、计划、缺陷等工具。两者不共享会话、不互相代理，也不能用 Litmus PAT 代替 Figma MCP Token。

## 4. PRD 与设计输入、快照及审阅

### 4.1 输入组合

PRD 的 `source` 仍有四种取值：`feishu`、`upload`、`text`、`none`。`design_ref` 是独立可选输入，因此 PRD 有无与设计有无形成四种组合：

| PRD | Figma 设计 | 是否允许 | 规则 |
|---|---|---|---|
| 无（`source=none`） | 无 | 否 | 返回参数错误，不调用上游、不建会话 |
| 有（`feishu`/`upload`/`text`） | 无 | 是 | 沿用 V1.0.0 的 PRD 快照与生成链路 |
| 无（`source=none`） | 有 | 是 | `design_ref` 必填，忽略 PRD `ref`/`content` |
| 有（`feishu`/`upload`/`text`） | 有 | 是 | 同一 prompt 同时使用 PRD 与设计快照 |

`feishu` 仍需文档链接或 token；`upload`/`text` 仍需非空 `content`，PRD 快照上限仍为 200KB。提供设计时必须选择视觉模型，否则在访问 Figma 和创建会话前拒绝。

### 4.2 设计快照复用

- 外部 PRD/Figma 内容在创建会话前读取；会话与设计快照在同一数据库事务中落库。
- `ai_generation_designs` 与生成会话一对一，保存原始 design URL、file key、node ID、文本、截图和 MIME。
- 首次计划生成、用例草稿生成、计划重生成和用例重生成均复用该数据库快照，不再次访问 Figma。
- 会话详情可返回设计引用、标准化节点、文本、MIME 和创建时间，但不返回截图二进制或 base64。
- 删除生成会话时同步删除设计快照；截图容量须纳入数据库备份和容量管理。

### 4.3 两阶段人工审阅

1. **计划审阅**：AI 输出仍为建议计划行；用户逐条勾选后，才生成用例草稿。
2. **用例草稿审阅**：用户逐条采纳或拒绝；采纳时指定模块，并复用正式用例创建、编号和首版本快照逻辑。

Figma 与多模态只增加输入上下文，不跳过人工审阅、不直接批量发布正式用例。重生成沿用既有废弃旧产物和 `failed/retry` 语义。

## 5. 兼容性、权限与安全

### 5.1 旧配置兼容

- `ai_generation_sessions.model_id` 为可空列；历史行自动为 `NULL`，不需要回填。
- 仅当 registry 为空且旧 `openai-compatible` 配置完整时，初始化过程 seed 一条启用、默认的 registry 记录；协议映射为 `openai-chat`，使用当前 `security.encryption_key` 加密原密钥。
- registry 非空时不 seed、不覆盖管理员配置。legacy seed 默认不声明视觉能力，需要 Figma 时由管理员核实后开启。
- registry 无可用模型时仍保留既有 legacy Provider 解析路径；Mock 等不完整的 registry 迁移场景继续走 legacy 运行时。

### 5.2 旧会话与 `model_id`

- 新 registry 会话持久化 `model_id`，同时记录实际 `provider_type` 和 `model`。
- 重生成时，非空 `model_id` 必须解析同一 registry 模型；模型已停用时明确失败，不静默改投当前默认模型。
- 历史会话及 legacy 新会话的 `model_id` 保持 `NULL`，重生成时跟随当前默认模型，并更新实际 Provider/模型记录。
- 历史会话没有设计快照时继续按 PRD-only 处理；既有计划行、草稿和审阅状态不迁移重写。

### 5.3 权限与密钥安全

- registry 和系统集成管理：仅全局管理员的浏览器会话；PAT 返回 403。
- 生成选项：登录用户可读，只包含启用模型的安全字段与 `figma_mcp_enabled`，不含 Base URL、API Key、Figma URL/Token。
- 生成读写、删除及用例采纳：沿用 V1.0.0 项目权限和 PAT scope 校验。
- 模型 API Key 与 Figma Token 均使用 `security.encryption_key` 配置的 32 字节密钥进行 AES-256-GCM 加密；密钥只存配置/环境，不写入数据库。
- 日志、审计、连接测试错误、生成错误及 API 响应不得输出完整密钥。截图不得进入普通生成选项或会话详情响应。
- 数据库备份与 `encryption_key` 必须成套、离线、受限保存；丢失或更换密钥会导致已存密文无法解密。

## 6. 主要 API

当前 OpenAPI 为 **78 个路径、117 个操作**。本版本的主要新增/变更如下：

| 方法与路径 | 说明 |
|---|---|
| `GET /api/v1/ai-models` | 管理员读取全部 registry 模型（密钥掩码） |
| `POST /api/v1/ai-models` | 创建模型并热发布 |
| `PATCH /api/v1/ai-models/{modelId}` | 更新模型；空 API Key 保留原密钥 |
| `DELETE /api/v1/ai-models/{modelId}` | 删除未引用且非默认模型 |
| `POST /api/v1/ai-models/{modelId}/default` | 设置唯一默认启用模型 |
| `POST /api/v1/ai-models/test` | 测试未保存候选配置 |
| `POST /api/v1/ai-models/{modelId}/test` | 测试已保存模型，可复用原密钥 |
| `GET /api/v1/generation-options` | 登录用户读取安全模型选项和 Figma 可用状态 |
| `GET/PATCH /api/v1/integrations` | 读取/更新四组集成；Figma 字段为 `figma_mcp.url`、`access_token` |
| `POST /api/v1/integrations/figma_mcp/test` | 测试候选或已保存 Figma MCP 配置 |
| `POST /api/v1/projects/{projectId}/generations` | 新增 `design_ref`、`model_id`；`source` 增加 `none` 组合语义 |
| `GET /api/v1/generations/{sessionId}` | 返回可空 `model_id` 与可选设计快照元数据/文本 |

请求与响应字段的权威定义以 `api/openapi.yaml` 为准。

## 7. 数据迁移

### `000023_custom_ai_models`

- 新建 `ai_models`，保存协议、上游模型名、显示名、Base URL、密钥密文、温度、视觉、启停和默认标记。
- 仅创建唯一部分索引 `idx_ai_models_default`，条件为 `WHERE is_default = TRUE`，条件不包含 `enabled`；不另建启用状态索引。
- 给 `ai_generation_sessions` 增加可空 `model_id`，不新增 `model_id` 索引。
- down migration 删除 `model_id` 和 `ai_models`，会丢失 registry 及会话模型引用。

### `000024_generation_designs`

- 新建 `ai_generation_designs`，`session_id` 唯一并与生成会话一对一。
- 保存设计 URL、file key、node ID、文本、截图和 MIME。
- down migration 删除整张快照表，截图与设计文本不可从该表恢复。

迁移只负责结构；legacy seed 在设置/运行时初始化阶段执行，不是 `000023` 的 SQL 数据搬迁。

## 8. 验收标准

以下是实现验收口径；真实外部服务联调仍需在上线前完成，不能仅以 Mock 测试代替。

1. 管理员能创建、查看、更新、停用/启用和删除模型；非管理员与 PAT 不能管理；任何响应均不泄露密钥。
2. 三种协议分别构造正确上游路径、鉴权头和文本/图像消息；候选与已保存连接测试符合密钥复用规则。
3. 默认切换全局唯一；默认模型不可停用/删除；被会话引用模型不可删除；缺陷和代码分析使用当前默认 Provider。
4. 生成选项只返回启用模型及安全字段，正确标识默认与视觉能力，不暴露连接秘密。
5. PRD/设计四种组合按第 4.1 节处理；无 PRD 且无设计、非视觉模型带设计、非法 Figma URL 均在调用上游前拒绝。
6. Figma 连接测试校验两个必需工具；设计读取失败不建会话；合法设计只读取一次。
7. 计划、用例草稿及两类重生成复用同一文本和截图；会话详情不返回截图内容。
8. 两阶段人工审阅、正式用例创建与既有权限不回归。
9. registry 新会话保存非空 `model_id`；旧会话保持 `NULL` 并跟随当前默认；已选模型停用后重生成不静默切换模型。
10. 空 registry 的完整旧 OpenAI 兼容配置只 seed 一次；非空 registry 不被旧配置覆盖。
11. 从 V1.0.0 数据库启动后自动到版本 24，历史业务数据和会话可读；SQLite/PostgreSQL 均验证迁移。
12. OpenAPI 可解析、与处理器一致，路径/操作数为 78/117；无关模块无非预期 API 或权限变化。

## 9. 非目标

- 重写或替换 V1.0.0 全量 PRD，或把历史 PRD 伪装成已经更新。
- 项目级模型隔离、按项目配额、计费、用量统计、模型自动发现和自动视觉能力鉴定。
- 任意自定义鉴权请求头、模型代理市场或第三方模型效果/可用性保证。
- Figma 在线编辑、反向写入、Webhook、全站 Figma 文件同步或设计版本管理系统。
- 将 Figma 出站 MCP 与 Litmus 入站 MCP 合并，或借本版本扩展 Litmus MCP 工具集合。
- 取消人工审阅、自动把 AI 计划或草稿直接发布为正式用例。
- 自动完成生产备份、密钥托管或无数据损失回滚；这些属于部署与运维过程。
- 宣称真实 OpenAI、Anthropic、Figma 服务已在 PR 中完成端到端验证。
