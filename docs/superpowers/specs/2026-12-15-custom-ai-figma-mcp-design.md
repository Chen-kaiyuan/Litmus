# 自定义 AI 模型与 Figma MCP 生成设计

- 日期：2026-12-15
- 状态：已批准
- 基线：Litmus V1.0.0（main 合并提交 `2d51aa2`）
- 功能分支：`feature/custom-ai-figma-mcp`

## 1. 目标

将当前单例 OpenAI Chat Completions 配置升级为多套自定义模型管理，并在现有“测试计划 → 用例”两阶段生成流程中支持可选 PRD、可选 Figma 设计稿，且二者至少提供一项。

## 2. 已确认需求

1. 支持添加、编辑、删除、启用、设为默认和测试多套模型。
2. 实际支持三种 API 格式：OpenAI Chat Completions、OpenAI Responses API、Anthropic Messages。
3. 模型字段包含模型 ID、可选展示名、API Key、Base URL、Temperature 和图片输入能力。
4. 用例生成可选择模型；缺陷分析和代码分析使用默认模型。
5. 接入通用远程 Streamable HTTP MCP，配置 URL 和可选 Access Token。
6. 设计稿以包含 `node-id` 的 Figma 画框或组件链接为输入。
7. 后端预取设计结构文本和截图并保存快照，重生成不重复访问 MCP。
8. 保留现有 PRD 来源：文本、上传文件和飞书文档；PRD 不再必填。
9. 保留现有计划审阅、计划项勾选、用例草稿审阅和采纳流程。

## 3. 非目标

- 不接入官方 Figma OAuth 授权流程。
- 不支持模型自主发现和调用任意 MCP 工具。
- 不读取未指定 `node-id` 的整个 Figma 文件。
- 不移除两阶段审阅，不新增“直接生成正式用例”路径。
- 不在本次变更中发布版本、创建 PR 或推送远程分支。

## 4. 总体方案

采用“模型 registry + 协议适配器 + MCP 预取快照”方案：

1. 管理员维护模型 registry，运行时 Holder 持有所有启用模型及默认模型。
2. 三种协议实现统一的文本／图片 Provider 接口，上层生成、缺陷和代码分析不感知协议差异。
3. 创建生成会话时解析 PRD 和设计稿来源；设计稿通过固定 Figma 兼容 MCP 工具预取。
4. PRD、设计结构文本和截图作为会话快照保存，计划与用例生成只读取快照。
5. 现有 AI 使用方默认走默认模型；新会话记录用户明确选择的模型。

不采用模型自主 MCP 工具调用，避免三套工具调用协议、不可控循环和不可预测 Token 消耗；不由浏览器连接 MCP，避免 Token 暴露和跨域限制。

## 5. 模型管理设计

### 5.1 数据模型

新增 `ai_models` 表，字段包括：

- 应用层生成的 BIGINT 主键。
- `api_format`：`openai-chat`、`openai-responses` 或 `anthropic-messages`。
- `model_id`：发送给上游的真实模型 ID。
- `display_name`：可选展示名，空值时界面显示模型 ID。
- `base_url`：上游 API 根地址。
- `api_key_ciphertext`：使用现有安全密钥进行 AES-256-GCM 加密后的密文。
- `temperature`：REAL，默认 0，有效范围 0～2。
- `vision_enabled`：BOOLEAN，表示管理员确认该模型支持图片输入。
- `enabled`、`is_default`：BOOLEAN。
- 创建和更新时间戳。

默认模型由服务层事务保证全局至多一条；删除默认模型前必须先切换默认值。已有生成会话引用的模型不可硬删除，接口返回 409，管理员可改为停用。

### 5.2 旧配置迁移

启动时若模型表为空，且 V1.0.0 settings/config 中已有完整 OpenAI 兼容配置，则迁移为一条启用的默认 `openai-chat` 模型。API Key 在迁移过程中保持加密存储，不写日志。

Mock Provider 继续用于开发和测试；没有业务模型时保留现有 mock 配置行为。存在业务模型后，默认业务模型用于真实 AI 功能。

### 5.3 管理接口

新增全局管理员 Web 会话接口：

- `GET /api/v1/ai-models`：模型列表，API Key 仅返回掩码。
- `POST /api/v1/ai-models`：新增模型。
- `PATCH /api/v1/ai-models/{modelId}`：更新模型；API Key 留空表示不修改。
- `DELETE /api/v1/ai-models/{modelId}`：删除未被历史会话引用且非默认的模型。
- `POST /api/v1/ai-models/{modelId}/default`：设为默认模型。
- `POST /api/v1/ai-models/test`：测试未保存的候选配置。
- `POST /api/v1/ai-models/{modelId}/test`：测试已保存模型，可复用已存 API Key。
- `GET /api/v1/generation-options`：供已认证项目用户读取启用模型的 ID、展示名、默认标记、图片能力和 Figma MCP 可用状态，不包含 Base URL、密钥或 Token。

设为默认的模型必须同时启用。所有模型变更后整体重建运行时 registry，无需重启。连通性测试发送最小真实请求，界面提示可能消耗少量 Token。

### 5.4 协议适配

保留统一 Provider 抽象，并为图片增加与协议无关的消息表达：

- OpenAI Chat Completions：`POST {base_url}/chat/completions`，Bearer 认证；图片使用 data URL 内容块。
- OpenAI Responses API：`POST {base_url}/responses`，Bearer 认证；文本使用 input_text，图片使用 input_image，并兼容解析顶层 output_text 或 output 内容块。
- Anthropic Messages：`POST {base_url}/v1/messages`，使用 `x-api-key` 和 `anthropic-version`；图片使用 base64 image source，响应读取 content 文本块。

文本调用保持现有行为。包含图片但模型未声明视觉能力时在服务层返回 400，不向上游发送请求。协议错误对 API Key 和 Access Token 脱敏。

## 6. Figma MCP 设计

### 6.1 配置与权限

在现有系统集成中新增 `figma_mcp` 配置段：

- `url`：远程 Streamable HTTP MCP endpoint。
- `access_token`：可选 Bearer Token，加密保存、脱敏读取。
- `enabled`：URL 完整且运行时客户端可创建。

系统集成 GET/PATCH 复用现有全局管理员限制和热更新机制。连接测试执行 MCP initialize、initialized notification 和 tools/list，并验证设计上下文与截图工具存在。

### 6.2 出站客户端

新增独立 MCP 客户端，不复用 Litmus 自身的 MCP 服务端实现。客户端负责：

- JSON-RPC 2.0 请求 ID、协议版本和响应错误处理。
- Streamable HTTP POST 与 `Mcp-Session-Id` 会话头传播。
- 可选 Bearer Token、超时、响应体上限和敏感信息脱敏。
- `tools/list` 与 `tools/call`。

首版固定使用 Figma 兼容工具 `get_design_context` 和 `get_screenshot`，输入由 Figma URL 解析出的 `fileKey`、标准化 `nodeId`。不执行由模型返回的任意工具名或参数。

### 6.3 设计快照

新增 `ai_generation_designs` 表，与生成会话一对一：

- `session_id`：主键并引用生成会话，删除会话时级联删除。
- 原始 `design_ref`、解析后的 `file_key`、`node_id`。
- `content`：MCP 返回的结构化设计文本快照。
- `screenshot`：跨 SQLite/PostgreSQL 可存储的二进制快照。
- `screenshot_mime`：仅允许服务端可安全转发的图片 MIME。
- 创建时间戳。

设计文本上限 200KB，截图上限 5MB；超限返回 413。会话列表不联表读取截图，避免列表查询加载大二进制字段。

## 7. 生成 API 与界面

### 7.1 请求兼容与校验

在现有创建生成请求上增加 `model_id` 和可选 `design_ref`，并将 PRD `source` 扩展为 `none/text/upload/feishu`：

- `source=none` 时不读取 `ref/content`，必须存在 `design_ref`。
- `source=text/upload` 时保持现有 content 必填和 200KB 上限。
- `source=feishu` 时保持现有飞书拉取与快照行为。
- `design_ref` 存在时必须是包含有效 `node-id` 的 Figma 画框／组件链接。
- `model_id` 必须指向启用模型；无 PRD 与设计稿时返回 400。
- 有设计稿时模型必须启用 `vision_enabled`。

生成会话新增可空 `model_id` 外键；V1.0.0 旧会话为空，重生成时使用当前默认模型。新会话同时保留现有 `provider_type/model` 文本，确保历史记录能说明实际使用的模型。新会话所选模型后续被停用时，重生成明确报错而不静默切换；旧会话使用默认模型重生成时更新实际 Provider 和模型记录。

### 7.2 生成向导

向导按以下顺序展示：

1. 模型选择：默认选中默认模型；设计稿开启后只保留启用且支持图片的模型。
2. “读取 PRD”开关：开启后展示现有三种来源和对应字段。
3. “读取设计稿”开关：开启后展示 Figma 画框／组件链接输入和 MCP 状态提示。
4. 提交前校验至少开启并提供一种有效输入；后端重复执行全部校验。

生成审阅页展示模型展示名及输入来源摘要，不改变现有计划项和用例草稿操作。

## 8. 提示词与数据流

计划和用例模板改为接收可选 PRD、可选设计结构文本：

- 有 PRD 时渲染 PRD 段。
- 有设计稿时渲染设计上下文段，并将截图作为同一 user 消息的图片内容。
- 两者都有时同时提供，明确 PRD 描述业务规则、设计稿描述界面和交互，不互相覆盖。
- 仅设计稿时不生成空 PRD 占位段落。
- 知识库 RAG 的检索文本组合非空 PRD 和设计文本；无命中时保持现有跳过行为。

创建会话阶段完成所有外部内容读取；计划生成、用例生成和重新生成只使用数据库快照。MCP 或飞书读取失败时不创建会话，AI 生成失败沿用现有 failed 状态和重试机制。

## 9. 错误与安全

- 400：字段不完整、无输入、模型不可用、非视觉模型、Figma URL 非法、MCP 工具不兼容。
- 401/403：未认证或非全局管理员管理模型／MCP。
- 404：模型或生成会话不存在。
- 409：删除默认模型或仍被会话引用的模型。
- 413：设计文本或截图超限。
- 502：MCP、飞书或模型上游连接／响应失败。

所有外部请求设置超时和响应大小限制。日志、审计和错误摘要不得包含 API Key、MCP Access Token、完整截图或加密密文。仅管理员可发起连接测试，普通项目用户只能选择启用模型并发起生成。

## 10. 测试策略

全部行为变更按 TDD 先写失败测试：

1. Provider：三种协议的文本、图片、认证头、错误、响应变体和密钥脱敏。
2. 模型服务：CRUD、默认值唯一、启用状态、旧配置迁移、引用删除约束和热更新。
3. MCP：initialize、session header、tools/list、tools/call、Token、超时、协议错误和超限。
4. 生成服务：PRD-only、design-only、both、neither；视觉校验；设计快照复用；旧会话兼容。
5. API：管理员权限、掩码、请求校验和错误状态码。
6. 前端：模型过滤、两个来源开关、至少一项、密钥留空和提交载荷。
7. 回归：缺陷分析、代码分析、飞书 PRD、现有两阶段生成、SQLite 迁移和前端既有测试。

完成标准：`go test ./...`、`go vet ./...`、前端测试、前端构建、OpenAPI 生成、`make build` 全部通过，并检查生成产物和工作区差异。
