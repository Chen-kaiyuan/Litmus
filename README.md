# Litmus

**面向团队内部的 AI 测试平台**：用例库 → Case Designer / AI 生成 → AI 代码分析 → 测试计划执行 → 缺陷管理 → 知识沉淀全流程，单二进制自托管部署。

## 功能特性

**平台能力（后端）**

- **用例库**：项目 → 模块树 → 用例；步骤表/前置条件/优先级；编号 `{项目短码}-TC-{序号}`（可编辑、项目内唯一）；版本链 + 乐观锁（冲突 409 带差异）、版本 diff 与恢复（历史不破坏）
- **AI 生成**：PRD（飞书文档 / 上传文件 / 粘贴文本）与 Figma 设计稿可独立或组合输入，二者至少提供一种；创建会话时一次性读取并固化设计上下文与截图，计划、用例草稿及重生成均复用该快照；计划审阅 → 用例草稿审阅两阶段人审，采纳后正式入库；整批重生成；Mock Provider 可无 key 冒烟；含设计输入时必须选择启用视觉能力的模型
- **Case Designer（V2.0）**：不可变 AgentVersion 与钉版 AgentSession；可恢复 Run、持久 Event 与 SSE 断线续传；PRD/Figma 上下文快照与按当前身份授权的知识检索、八项白名单工具、计划与逐条用例人工审批、追问/取消/超时、dry-run 和 SessionFile 安全上传/下载；项目开关默认关闭且仅全局管理员可开启，关闭后阻止新 Session/Run，历史只读与 V1 功能不受影响
- **自定义 AI 模型**：管理员在模型注册表中维护多套模型，支持 OpenAI Chat、OpenAI Responses、Anthropic Messages 三种协议；模型 CRUD、启停、唯一默认模型、真实连接测试与视觉能力标记；生成会话可按模型选择，默认模型同时供缺陷分析与代码分析使用；旧单 Provider 配置仅用于 Mock 或空注册表首启种子
- **AI 代码分析**：粘贴 GitLab MR 地址、分支地址或 IID 发起代码审查（正确性/边界/安全/性能/规范/测试影响六维）；支持 MR 与分支两种输入（分支分析 = 分支 vs 基线分支自 merge-base 起的全量变更，基线可选指定——版本线仓库如与默认分支无共同历史时指定上一版本分支即可——缺省为仓库默认分支，可配合维度圈定 iOS/版本类审查）；异步执行 + 前端轮询；P0~P3 问题分级、自包含 HTML 报告（在线查看/导出）；分析维度（客户端/版本等）字典化配置并随记录快照；问题一键转缺陷草稿；大 diff 截断保护；重新分析保留历史
- **测试计划与执行**：计划为用例快照（用例后续修改不影响）；步骤级 通过/失败/阻塞/跳过 + 实际结果 + 附件；失败项一键转缺陷草稿
- **缺陷管理**：全字段（严重级 S0~S3/优先级/状态机/指派/影响端）；与用例双向关联（发现自/衍生回归）；评论时间线；AI 缺陷分析（根因/复现补全/影响面/回归建议，MD 存储）；草稿箱与转正式
- **GitLab 双向同步**：出向建 issue/状态迁移/评论（自回流过滤、失败不阻断）；入向 webhook（后写优先，事件时间与本地 updated_at 新者胜）；多项目映射
- **知识库**：项目级目录树 + Markdown 文档（渲染前 DOMPurify 消毒）；版本历史与恢复；FTS5 三源全文搜索（文档/缺陷/用例）；AI 生成时自动 RAG 注入
- **环境与变量**：多项目共享环境；敏感变量 AES-256-GCM 加密存储、界面脱敏、无明文回读
- **看板与工作台**：项目级度量（模块用例分布/计划通过率/缺陷分布三 section）；全局概览 + 我的待办（指派给我的未终态缺陷）+ 最近项目
- **飞书通知**：缺陷事件（新建/状态/指派）+ 计划完成群通知；两层降级、异步发送失败不阻断
- **权限体系**：身份权限制——读操作全员登录可用；写/删走身份门（9 资源 × read/write/delete 可配矩阵，身份未配置默认全开）；项目管理（建/删项目、设置、GitLab 映射）仅全局管理员；PAT 个人令牌（scope 可收窄）+ 会话管理（在线查看/强制下线）
- **系统集成配置**：AI 模型、旧 AI Provider、飞书、GitLab 与 Figma MCP 凭据入库管理（AES-256-GCM 加密、接口脱敏、保存后热重建，无需重启）
- **开放接口**：全功能 OpenAPI（93 个路径 / 136 个操作）+ MCP endpoint（无状态 JSON-RPC 2.0，15 个工具，PAT 鉴权）+ 开发者文档站 `/docs`（API 参考 + MCP 配置指南 + 版本更新说明，随服务内嵌）；全量审计日志

**界面（前端）**

- 登录、工作台首页、项目管理、用例库（模块树导航/编辑器/版本对比/冲突提示）
- AI 生成向导（计划审阅/草稿审阅）、Case Designer（Agent/Session 管理、Run/Event 时间线、计划与用例审批、追问/取消、文件面板）、测试计划与执行页、缺陷列表与详情、缺陷草稿箱
- AI 分析：代码分析（发起 + 轮询结果表）、分析报告（HTML 报告/问题清单/一键转缺陷）、页面设置（维度字典，admin）
- 知识库（目录树/文档编辑/版本面板）、看板、环境管理
- 系统设置：用户/身份字典/会话/个人令牌/AI 模型/系统集成（含 Figma MCP）

## 技术栈

| 层 | 选型 |
|---|---|
| 后端 | Go 1.27+、Gin、GORM |
| 数据库 | modernc SQLite（纯 Go 无 CGO，WAL 模式）默认 / 可切 PostgreSQL；golang-migrate 统一迁移 |
| API | OpenAPI spec 先行 + oapi-codegen 生成路由骨架 |
| AI | 模型注册表 + Provider 适配器（mock / OpenAI Chat / OpenAI Responses / Anthropic Messages）+ Figma Streamable HTTP MCP 出站客户端 |
| 前端 | Vue 3、Element Plus、Pinia、vue-router、vue-i18n（当前提供中文） |
| 渲染安全 | marked + DOMPurify |
| 测试 | Go test（接口级全覆盖）+ Vitest + happy-dom |
| 构建 | go:embed 内嵌前端，`make build` 产出单二进制 |

## 快速开始

### 源码要求

- **Go ≥ 1.27**（go.mod 声明 1.27.4）
- **Node ≥ 20.19 或 ≥ 22.12**（Vite 8 要求；项目未锁 engines，以依赖要求为准）
- `make`、可选 `openssl`（生成加密密钥）

### 构建与启动

```bash
make build          # 构建前端并产出单二进制 litmus（内嵌 web/dist）
./litmus            # 启动（默认 :8080，SQLite litmus.db，读 config.yaml）
```

启动后浏览器打开 <http://localhost:8080>。**初始管理员**：users 表为空时首次启动自动创建（默认用户名 `admin`）；密码未配置时**随机生成并打印一次**——看启动日志，登录后请立即在个人设置改密。亦可用环境变量预设：

```bash
LITMUS_ADMIN_USERNAME=admin LITMUS_ADMIN_PASSWORD=your-secret ./litmus
```

### 开发模式

```bash
make dev            # 前后端并行（前端 /api 代理到 :8080，Ctrl-C 一并退出）
make dev-backend    # 仅后端（go run）
make dev-frontend   # 仅前端（vite dev）
```

### 配置（config.yaml）

复制 `config.example.yaml` 为 `config.yaml` 按需修改（真实配置不入库，仓库零密钥）；所有字段均可被 `LITMUS_*` 环境变量覆盖：

| 段 | 用途 | 说明 |
|---|---|---|
| `server` | 监听地址 | 默认 `:8080` |
| `database` | 数据库 | `type: sqlite`（默认，`sqlite_path`）/ `postgres`（`postgres_dsn`）；PostgreSQL 模式要求应用进程设置 `TZ=UTC` |
| `ai` | 旧单 Provider / 模型种子 | `type: mock`（本地冒烟，`mock_responses` 注入固定响应）/ `openai-compatible`（base_url/api_key/model/temperature；仅空模型注册表首启种子） |
| `feishu` | 飞书凭据 | PRD 文档读取 + 群通知共用（应用需 docx 只读 + im:message 权限） |
| `gitlab` | 双向同步 + 代码分析 SSH 通道 | base_url/api_token（出向）、webhook_secret（入向校验，**只能在此配置**）、ssh_base_url/ssh_key_path（代码分析专用，见下注）；旧单项目映射仅首启迁移用 |
| `security` | 加密密钥 | `encryption_key`（32 字节 base64，`openssl rand -base64 32` 生成；环境变量、集成凭据、模型 API Key 与 Figma Token 共用） |

> `ai` 是旧单 Provider 配置：`mock` 仍用于本地冒烟；完整 `openai-compatible` 配置只在模型注册表为空时 seed 一条启用的默认模型，之后以「系统设置 → AI 模型」为准。`feishu`/`gitlab` 连接参数同样仅作首启种子，运行期由全局管理员在「系统设置 → 系统集成」维护。模型与集成配置保存后热重建，无需重启。

> `gitlab.ssh_base_url` + `gitlab.ssh_key_path`：代码分析 SSH 数据源通道（**仅代码分析使用**，不参与同步启停、不进 settings 种子——静态配置，改动需重启）。适用场景：部署服务器到 GitLab 的 HTTPS 不通但 SSH 可达；通道配置完整时，以完整 MR/分支 URL 发起的分析自动改走 git 协议拉取（deploy key 需在目标 GitLab 项目授权，只读即可），纯 IID 输入仍走 REST API。

环境变量覆盖示例：`LITMUS_SERVER_ADDR`、`LITMUS_DB_TYPE`、`LITMUS_DB_SQLITE_PATH`、`LITMUS_DB_POSTGRES_DSN`、`LITMUS_AI_TYPE`、`LITMUS_AI_BASE_URL`、`LITMUS_AI_API_KEY`、`LITMUS_AI_MODEL`、`LITMUS_FEISHU_APP_ID`、`LITMUS_FEISHU_APP_KEY`、`LITMUS_GITLAB_BASE_URL`、`LITMUS_GITLAB_API_TOKEN`、`LITMUS_GITLAB_WEBHOOK_SECRET`、`LITMUS_GITLAB_SSH_BASE_URL`、`LITMUS_GITLAB_SSH_KEY_PATH`、`LITMUS_ENCRYPTION_KEY`、`LITMUS_ADMIN_USERNAME`、`LITMUS_ADMIN_PASSWORD`。

#### 本地 Mock 与加密密钥

```yaml
ai:
  type: mock
  mock_responses:
    - '{"items": []}'
security:
  # 以 openssl rand -base64 32 的真实输出替换，勿提交真实密钥
  encryption_key: "CHANGE_ME"
```

未配置加密密钥不阻塞启动，但保存模型 API Key、Figma Token 等敏感值时会返回明确错误。

### 切换 PostgreSQL

```yaml
database:
  type: postgres
  postgres_dsn: "host=127.0.0.1 user=litmus password=xxx dbname=litmus port=5432"
```

迁移在启动时自动执行（golang-migrate，SQLite/PG 同一套 SQL）；知识库检索在 PG 下走 ILIKE（FTS5 为 SQLite 专属，向量增强见路线图）。现有迁移使用无时区 `TIMESTAMP`，PostgreSQL 模式要求应用进程全年使用 UTC；启动前设置 `TZ=UTC`，非 UTC 会在建立数据库连接前明确失败，SQLite 不受此限制。

### 自定义 AI 模型

全局管理员优先使用「系统设置 → AI 模型」维护模型注册表，而非旧 `ai` 单 Provider 配置。创建、更新、启停、默认模型切换都会热重建运行时；默认模型同时用于 AI 生成、缺陷分析和代码分析，生成会话也可显式选择已启用模型。

| `api_format` | 常用默认 Base URL | 适配器固定请求 endpoint |
|---|---|---|
| `openai-chat` | `https://api.openai.com/v1` | `POST {base_url}/chat/completions`，即默认 `/v1/chat/completions` |
| `openai-responses` | `https://api.openai.com/v1` | `POST {base_url}/responses`，即默认 `/v1/responses` |
| `anthropic-messages` | `https://api.anthropic.com` | `POST {base_url}/v1/messages`，即默认 `/v1/messages` |

Base URL 填服务根或版本根，不要重复追加上表固定 endpoint。OpenAI 兼容服务（如 DeepSeek/Qwen/GLM/Kimi）按其实际版本根配置 `openai-chat`。新建模型的请求示例：

```http
POST /api/v1/ai-models
Content-Type: application/json

{
  "api_format": "openai-chat",
  "model_id": "gpt-4.1-mini",
  "display_name": "OpenAI Chat",
  "base_url": "https://api.openai.com/v1",
  "api_key": "CHANGE_ME",
  "temperature": 0.2,
  "vision_enabled": true,
  "enabled": true
}
```

模型 registry 与生成相关接口：

- `GET/POST /api/v1/ai-models`：管理列表 / 创建模型。
- `PATCH/DELETE /api/v1/ai-models/{modelId}`：更新 / 删除模型；默认模型或被生成会话引用的模型不能删除。
- `POST /api/v1/ai-models/{modelId}/default`：将一个已启用模型设为唯一默认模型。
- `POST /api/v1/ai-models/test`、`POST /api/v1/ai-models/{modelId}/test`：分别对未保存候选配置、已保存模型发起真实最小上游请求；候选测试不持久化，已保存模型可留空 API Key 复用原密钥。
- `GET /api/v1/generation-options`：登录用户读取已启用模型及 Figma MCP 可用状态，不返回 Base URL 或任何密钥。
- `POST /api/v1/projects/{projectId}/generations`：通过 `model_id` 选择模型，缺省使用默认模型；请求同时支持 PRD 与 `design_ref`。

模型 API Key 使用 `security.encryption_key` 对应的 32 字节密钥以 AES-256-GCM 加密落库，读取接口只返回掩码；编辑时密钥留空表示保留原值。Figma Token 使用相同加密与脱敏机制。

### Figma MCP 与 AI 生成

Figma 集成是管理员配置的**出站静态 Streamable HTTP MCP URL + 可选 Bearer Token**，不是平台自身的入站 MCP endpoint，也不会自动扫描 Figma 项目。管理员在「系统设置 → 系统集成」保存 `figma_mcp` 后即时热重建；也可通过接口配置并测试：

```http
PATCH /api/v1/integrations
Content-Type: application/json

{
  "figma_mcp": {
    "url": "https://figma.example.com/mcp",
    "access_token": "CHANGE_ME"
  }
}
```

`POST /api/v1/integrations/figma_mcp/test` 执行真实握手与工具检查，不自动保存候选配置。客户端固定使用 `get_design_context` 与 `get_screenshot` 两个工具读取指定设计，缺少任一工具即视为不兼容。

生成向导支持以下来源与约束：

- PRD 可选 `feishu`、`text`、`upload`；设计输入可选，但 PRD 与设计至少提供一种。仅提供设计时 API 使用 `source: "none"` 并提供 `design_ref`。
- 设计链接必须是完整 HTTPS Figma design 画框或组件 URL，且包含一个有效 `node-id`，例如 `https://www.figma.com/design/abc123/Login?node-id=1-2`。
- 含设计输入时必须选择已启用且标记视觉能力的模型，因为计划与用例生成都会使用设计截图。
- 设计上下文和截图仅在创建会话时读取一次并随会话固化；后续计划生成、用例草稿生成及计划/用例重生成均复用快照，不再次访问 MCP。
- 审阅分两个阶段：先勾选测试计划行，再生成并逐条采纳或拒绝用例草稿；采纳后才创建正式用例。

### Case Designer（V2.0）

Case Designer 与原 AI 生成向导并行，提供可恢复、可审计的 Agent 控制面：

- 管理员创建 Agent 时同时发布不可变 v1，后续发布只追加 AgentVersion；新 Session 固定创建时的版本、模型非敏感快照、环境密文快照与工具预算，发布新版本不改写旧 Session。
- Run 通过持久 Event 记录执行，支持事件列表、`after_seq` 重放与 SSE 断线续传；首个 Run 固化 PRD/Figma 上下文，追问、取消、审批超时和进程重启均走服务端状态机与 fencing 防护。
- 八项白名单工具受策略约束，读工具可配置 `allow/deny`，计划与正式用例写工具必须经过人工审批；dry-run 调用真实模型但不写正式业务产物。
- SessionFile 对上传、下载和产物执行大小、扩展名、MIME、SHA 与项目权限校验。项目 `case_designer_enabled` 默认关闭，仅全局管理员可修改；关闭不影响历史只读、V1 生成向导或代码分析。
- V1 生成会话与代码分析报告通过 Legacy 只读适配显示，不回填伪造 Agent Event。升级、灰度、PostgreSQL UTC 要求和回退步骤见 [V2.0 升级指南](docs/upgrade-v2.0.md)。

## 目录结构

```text
litmus/
├── api/                 # OpenAPI 契约（openapi.yaml，spec 先行）
├── cmd/server/          # main 入口（装配/路由/静态资源挂载）
├── config.example.yaml  # 配置示例（真实 config.yaml 不入库）
├── docs/                # 设计决策与 PRD
├── internal/
│   ├── ai/              # 模型 Provider 适配器 + OpenAI/Anthropic 客户端 + prompts
│   ├── api/             # oapi-codegen 生成骨架 + handler
│   ├── config/          # 配置加载（文件 + 环境变量）
│   ├── feishu/          # 飞书开放 API 客户端
│   ├── figma/           # Figma design URL 解析 + Streamable HTTP MCP 出站客户端
│   ├── gitlab/          # GitLab API 客户端
│   ├── harness/         # V2 Agent 工具执行、审批与恢复循环
│   ├── mcp/             # MCP endpoint（无状态 JSON-RPC）
│   ├── middleware/      # 鉴权 / 审计 / 请求日志
│   ├── modelgateway/    # OpenAI Chat / Responses 与 Anthropic 流式协议适配
│   ├── service/         # 业务逻辑（权限矩阵在各服务内）
│   └── store/           # GORM 模型 / 迁移执行 / FTS 检索 / 加密
├── migrations/          # golang-migrate SQL（SQLite/PG 通用）
├── web/                 # Vue3 + Vite 前端（构建产物嵌入二进制）
└── Makefile             # build / test / dev / generate
```

## 测试

```bash
make generate
make docs-spec-check
go test ./... -count=1
go vet ./...
go test -race ./internal/modelgateway ./internal/harness ./internal/service ./internal/api -count=1 -timeout=20m
go test -race ./internal/store -count=1 -timeout=10m
cd web
npm run test -- --run    # 当前 21 个测试文件、188 项 Vitest 测试
npm run build
```

也可运行 `make test` 执行 Go 全量与前端测试（首次自动 npm install）。外部依赖全桩化：AI 走 Mock Provider 或 httptest 假服务，GitLab/飞书/Figma MCP 同样无需真实凭据即可全量跑通。上述结果只覆盖本地自动化；PostgreSQL 专用库、三协议 live、备份恢复与灰度发布门禁见 [V2.0 升级指南](docs/upgrade-v2.0.md)，Mock 或 SKIP 不计为发布验收通过。

## API

- **REST 契约**：[api/openapi.yaml](api/openapi.yaml)（93 个路径 / 136 个操作；服务端代码由 oapi-codegen 生成，`make generate` 同步）
- **开发者文档站**：`/docs`——REST API 参考（中文分组、嵌套字段说明、请求/响应示例、cURL 请求窗体，深浅主题）+ MCP 配置指南 + 版本更新说明；随服务端内嵌提供，个人设置页有入口
- **鉴权**：Web 走 session cookie；API/Agent 走 PAT（`Authorization: Bearer <token>`，个人设置页创建，scope 可收紧）；全局管理与新 PAT 签发仅允许 Web 会话
- **MCP endpoint**：`POST /api/v1/mcp`（无状态 JSON-RPC 2.0，仅 PAT），AI 工具/本地 Agent 可经 MCP 调用平台 15 个工具（查用例/建缺陷/搜知识库等）

## 文档

- [docs/PRD-v2.0.md](docs/PRD-v2.0.md) — V2.0 产品需求与验收基线（Case Designer、Agent 控制面、灰度与兼容性）
- [docs/upgrade-v2.0.md](docs/upgrade-v2.0.md) — V2.0 升级、备份恢复、灰度、回滚与实际发布门禁证据
- [docs/superpowers/specs/2026-12-21-litmus-v2-design.md](docs/superpowers/specs/2026-12-21-litmus-v2-design.md) — V2.0 架构设计与 ADR
- [docs/superpowers/plans/2026-12-21-litmus-v2.md](docs/superpowers/plans/2026-12-21-litmus-v2.md) — V2.0 Task1–20 实施计划与完成状态
- [docs/PRD-v1.1.0.md](docs/PRD-v1.1.0.md) — V1.1.0 产品需求文档（自定义 AI 模型、Figma MCP 与生成流程）
- [docs/upgrade-v1.1.0.md](docs/upgrade-v1.1.0.md) — V1.1.0 升级指南（配置、迁移与兼容性）
- [docs/superpowers/specs/2026-12-15-custom-ai-figma-mcp-design.md](docs/superpowers/specs/2026-12-15-custom-ai-figma-mcp-design.md) — V1.1.0 专项设计文档（模型 registry、协议适配、Figma MCP 与设计快照）
- [docs/PRD.md](docs/PRD.md) — V1.0.0 历史基线产品需求文档（功能/权限/非功能，按已实现行为撰写）
- [docs/design-decisions.md](docs/design-decisions.md) — 设计决策记录（选型与语义基线）
- [CHANGELOG.md](CHANGELOG.md) — 全版本更新日志

## 后续规划

以下为当前版本之后的候选方向，不构成版本承诺。

- 自动化执行：Docker 隔离执行器 + Jenkins 集成（执行结果来源字段已预留）
- AI 代码分析增强：MR 合并 webhook 自动触发分析、token 用量统计、多模型对比
- 向量检索增强：PostgreSQL + pgvector（FTS5/ILIKE 兜底已就位）
- GitLab OAuth 登录（扩展位已留）
- 从 GitLab 拉取需求文档（PRD 来源 adapter 扩展）
- 多语言（i18n 框架已就位，补英文文案）
