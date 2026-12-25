<div align="center">
  <img src="web/public/favicon.svg" alt="Litmus Logo" width="72">

  <h1>Litmus</h1>

  <p><strong>中文</strong> · <a href="README.en.md">English</a></p>

  <p><strong>面向团队内部的 AI 测试平台</strong></p>
  <p>从 PRD / Figma 到可审计测试用例，再到执行、缺陷与知识沉淀。</p>
  <p>Go 单二进制 · SQLite 默认 / PostgreSQL 可选 · 自托管 · API-first</p>

  <p>
    <a href="CHANGELOG.md"><img src="https://img.shields.io/badge/V2.0-Case%20Designer-863bff" alt="V2.0 Case Designer"></a>
    <a href="#技术栈"><img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27+"></a>
    <a href="#技术栈"><img src="https://img.shields.io/badge/Vue-3-42b883?logo=vuedotjs&logoColor=white" alt="Vue 3"></a>
    <a href="#配置"><img src="https://img.shields.io/badge/SQLite%20%2F%20PostgreSQL-supported-336791" alt="SQLite and PostgreSQL"></a>
  </p>

  <p>
    <a href="#快速开始">快速开始</a> ·
    <a href="#功能总览">功能</a> ·
    <a href="#case-designer">Case Designer</a> ·
    <a href="#配置">配置</a> ·
    <a href="#api">API</a> ·
    <a href="#文档">文档</a>
  </p>
</div>

> **V2.0：Case Designer** 新增不可变 Agent 版本、钉版 Session、可恢复 Run、持久 Event/SSE、人工审批与安全文件能力。项目开关默认关闭，可按项目灰度；V1 生成向导、代码分析和历史数据继续可用。本地与隔离门禁已通过，但不等同于生产发布完成；生产环境验收与签署仍待完成，完整生产发布状态为 **BLOCKED**。

## 快速开始

### 环境要求

- **Go ≥ 1.27**（`go.mod` 声明 1.27.4）
- **Node ≥ 22.12**（兼容当前 Vite 8 与锁定的 vue-i18n 运行时要求）
- `make`；可选 `openssl`（生成加密密钥）

### 构建并启动

```bash
git clone https://github.com/Chen-kaiyuan/Litmus.git
cd Litmus
make build
./litmus
```

打开 <http://localhost:8080>。首次启动且用户表为空时自动创建管理员：默认用户名为 `admin`，未预设密码时会在启动日志中**随机生成并只打印一次**，登录后请立即修改。

也可在首次启动前预设管理员：

```bash
LITMUS_ADMIN_USERNAME=admin LITMUS_ADMIN_PASSWORD='replace-with-a-strong-password' ./litmus
```

默认监听 `:8080`，使用 SQLite `litmus.db` 并读取可选的 `config.yaml`。PostgreSQL、模型、飞书、GitLab 与 Figma 配置见[配置](#配置)。

### 本地开发

```bash
make dev            # 前后端并行；前端 /api 代理到 :8080
make dev-backend    # 仅后端
make dev-frontend   # 仅前端
```

## 典型使用场景

| 你要做什么 | Litmus 提供的入口 |
|---|---|
| 从 PRD / Figma 设计测试用例 | Case Designer 或原 AI 生成向导；上下文快照、计划审阅、逐条用例审批后入库 |
| 管理回归资产与执行 | 模块树、用例版本链、计划快照、步骤级执行结果、失败项转缺陷 |
| 审查 GitLab 变更 | MR / 分支代码分析、六维问题分级、HTML 报告、问题转缺陷草稿 |
| 管理模型与项目灰度 | 三协议模型 registry、真实连接测试、项目级 Case Designer 开关 |
| 沉淀项目知识 | Markdown 知识库、版本恢复、文档/缺陷/用例联合检索与 RAG |
| 集成内部系统 | OpenAPI、PAT、无状态 MCP endpoint、GitLab 与飞书集成 |

## 功能总览

| 能力 | 已实现范围 |
|---|---|
| **用例库** | 项目 → 模块树 → 用例；可编辑编号 `{项目短码}-TC-{序号}`；版本链、乐观锁冲突差异、diff 与恢复 |
| **Case Designer** | AgentVersion、钉版 Session、可恢复 Run、Event/SSE、两阶段人工审批、dry-run、SessionFile 与项目灰度 |
| **AI 生成** | 飞书文档 / 上传 / 文本 PRD 与 Figma 可独立或组合输入；设计上下文快照、计划与用例草稿两阶段审阅、整批重生成 |
| **模型 registry** | OpenAI Chat、OpenAI Responses、Anthropic Messages；CRUD、启停、唯一默认模型、视觉标记与真实连接测试 |
| **AI 代码分析** | GitLab MR / 分支 / IID；正确性、边界、安全、性能、规范、测试影响六维分析；P0–P3、HTML 报告与重新分析历史 |
| **计划、执行与缺陷** | 计划用例快照、步骤级结果与附件、缺陷状态机/指派/评论、用例双向关联、AI 缺陷分析与草稿箱 |
| **知识与协作** | Markdown 知识库、版本恢复、FTS5 三源检索；GitLab issue 双向同步、飞书通知与多项目映射 |
| **环境与变量** | 多项目共享环境；敏感变量 AES-256-GCM 加密、读取脱敏且无明文回读 |
| **权限与安全** | 身份权限矩阵（未配置身份或权限时默认全开）、项目管理仅全局管理员；PAT scope、会话管理、审计日志；敏感配置 AES-256-GCM 加密与接口脱敏 |
| **开放接口** | 93 个路径 / 136 个操作的 OpenAPI；15 个工具的无状态 MCP endpoint；随服务内嵌 `/docs` 文档站 |
| **前端界面** | 工作台、用例库、AI 生成、Case Designer、代码分析、计划执行、缺陷、知识库、看板、环境与系统设置 |

## Case Designer

Case Designer 与原 AI 生成向导并行，提供可恢复、可审计的 Agent 控制面：

1. **版本钉版**：创建 Agent 时发布不可变 v1，后续只追加 AgentVersion；新 Session 固定版本、模型非敏感快照、环境密文快照与工具预算。
2. **可恢复执行**：Run 持久化 Event，支持 `after_seq` 重放与 SSE 断线续传；追问、取消、审批超时和进程重启均走服务端状态机、租约与 fencing。
3. **受控工具与审批**：首个 Run 固化 PRD/Figma 上下文；知识检索不做钉版快照，每次调用均按当前项目、当前身份权限及 PAT 当前 scope（含 `knowledge:read`）校验。八项白名单工具中，读工具支持 `allow/deny`，计划与正式用例写工具必须经过人工审批。
4. **安全产物**：SessionFile 校验大小、扩展名、MIME、SHA、磁盘名与项目权限；dry-run 调用真实模型但不写正式业务产物。
5. **灰度与兼容**：项目 `case_designer_enabled` 默认关闭，仅全局管理员可修改；关闭不影响历史只读、V1 生成向导或代码分析，Legacy 数据不回填伪造 Agent Event。

升级、备份恢复、PostgreSQL UTC 要求、灰度和回退步骤见 [V2.0 升级指南](docs/upgrade-v2.0.md)。

## 技术栈

| 层 | 选型 |
|---|---|
| 后端 | Go 1.27+、Gin、GORM |
| 数据库 | modernc SQLite（纯 Go、无 CGO、WAL）默认 / PostgreSQL 可选；golang-migrate 统一迁移 |
| API | OpenAPI spec 先行 + oapi-codegen 生成服务端骨架与前端类型 |
| AI | 模型 registry、三种流式协议适配、进程内 Agent harness、Figma Streamable HTTP MCP 出站客户端 |
| 前端 | Vue 3、Element Plus、Pinia、vue-router、vue-i18n（当前提供中文） |
| 渲染安全 | marked + DOMPurify |
| 测试 | Go test、Vitest + happy-dom、Playwright；真实 PostgreSQL 与三协议 live 发布门禁 |
| 构建 | `go:embed` 内嵌前端与文档站，`make build` 产出单二进制 |

## 配置

复制 `config.example.yaml` 为 `config.yaml` 按需修改；真实配置不入库，所有字段均可被 `LITMUS_*` 环境变量覆盖。

| 段 | 用途 | 说明 |
|---|---|---|
| `server` | 监听地址 | 默认 `:8080` |
| `database` | 数据库 | `sqlite`（默认，`sqlite_path`）/ `postgres`（`postgres_dsn`）；PostgreSQL 要求 `TZ=UTC` |
| `ai` | 旧单 Provider / 模型种子 | `mock` 或 `openai-compatible`；完整兼容配置仅在模型 registry 为空时 seed 默认模型 |
| `feishu` | 飞书凭据 | PRD 文档读取与群通知共用；应用需 docx 只读及 im:message 权限 |
| `gitlab` | 双向同步与代码分析 | REST / webhook / 可选 SSH 通道；webhook secret 只能静态配置 |
| `security` | 加密密钥 | 32 字节 Base64；`openssl rand -base64 32` 生成，模型与集成凭据共用 |

### PostgreSQL

```yaml
database:
  type: postgres
  postgres_dsn: "host=127.0.0.1 user=litmus password=CHANGE_ME dbname=litmus port=5432"
```

启动时自动执行迁移。现有迁移使用无时区 `TIMESTAMP`，PostgreSQL 模式要求应用进程使用 UTC；设置 `TZ=UTC`，非 UTC 会在建立连接前明确失败，SQLite 不受此限制。知识库检索在 PG 下使用 ILIKE，FTS5 为 SQLite 专属。

<details>
<summary><strong>自定义 AI 模型与三种协议</strong></summary>

全局管理员优先使用「系统设置 → AI 模型」维护模型 registry。创建、更新、启停和默认模型切换都会热重建运行时；默认模型同时用于 AI 生成、缺陷分析和代码分析。

| `api_format` | 常用默认 Base URL | 适配器固定请求 endpoint |
|---|---|---|
| `openai-chat` | `https://api.openai.com/v1` | `POST {base_url}/chat/completions` |
| `openai-responses` | `https://api.openai.com/v1` | `POST {base_url}/responses` |
| `anthropic-messages` | `https://api.anthropic.com` | `POST {base_url}/v1/messages` |

Base URL 填服务根或版本根，不要重复追加固定 endpoint。OpenAI 兼容服务按其实际版本根选择 `openai-chat`。创建模型示例：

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

- `GET/POST /api/v1/ai-models`：管理列表 / 创建模型。
- `PATCH/DELETE /api/v1/ai-models/{modelId}`：更新 / 删除；默认模型或被生成会话引用的模型不能删除。
- `POST /api/v1/ai-models/{modelId}/default`：将启用模型设为唯一默认模型。
- `POST /api/v1/ai-models/test`、`POST /api/v1/ai-models/{modelId}/test`：测试未保存候选或已保存模型。
- `GET /api/v1/generation-options`：读取启用模型及 Figma 可用状态，不返回 Base URL 或密钥。
- `POST /api/v1/projects/{projectId}/generations`：按 `model_id` 选择模型，支持 PRD 与 `design_ref`。

模型 API Key 使用 AES-256-GCM 加密落库，读取接口只返回掩码；编辑时密钥留空表示保留原值。Figma Token 使用相同机制。

</details>

<details>
<summary><strong>Figma MCP 与原 AI 生成流程</strong></summary>

Figma 集成是管理员配置的**出站静态 Streamable HTTP MCP URL + 可选 Bearer Token**，不是平台自身的入站 MCP endpoint。管理员可在「系统设置 → 系统集成」保存并热重建，也可通过 API 配置：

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

`POST /api/v1/integrations/figma_mcp/test` 执行真实握手与工具检查，不自动保存候选配置。客户端固定使用 `get_design_context` 与 `get_screenshot`；缺少任一工具即视为不兼容。

- PRD 可选 `feishu`、`text`、`upload`；设计输入可选，但 PRD 与设计至少提供一种。仅提供设计时使用 `source: "none"` 并提供 `design_ref`。
- 设计链接必须是完整 HTTPS Figma design 画框或组件 URL，并包含有效 `node-id`。
- 含设计输入时必须选择启用且标记视觉能力的模型。
- 设计上下文和截图在创建会话时读取一次并固化；后续计划、草稿和重生成复用快照，不重复访问 MCP。
- 审阅分两个阶段：先勾选计划行，再生成并逐条采纳或拒绝用例草稿；采纳后才创建正式用例。

</details>

<details>
<summary><strong>旧 Provider、GitLab SSH、本地 Mock 与环境变量</strong></summary>

`ai` 是旧单 Provider 配置：`mock` 用于本地冒烟；完整 `openai-compatible` 只在模型 registry 为空时 seed 一条启用的默认模型，之后以「系统设置 → AI 模型」为准。飞书与 GitLab 运行期配置同样由全局管理员在「系统设置 → 系统集成」维护，保存后热重建。

`gitlab.ssh_base_url` + `gitlab.ssh_key_path` 是仅代码分析使用的静态 SSH 数据源通道，不参与同步启停。完整 MR / 分支 URL 在 HTTPS 不通时可改走 git 协议；纯 IID 输入仍走 REST。deploy key 应只读，并按目标 GitLab 项目授权。

本地 Mock 与加密密钥示例：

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

常用环境变量：`LITMUS_SERVER_ADDR`、`LITMUS_DB_TYPE`、`LITMUS_DB_SQLITE_PATH`、`LITMUS_DB_POSTGRES_DSN`、`LITMUS_AI_TYPE`、`LITMUS_AI_BASE_URL`、`LITMUS_AI_API_KEY`、`LITMUS_AI_MODEL`、`LITMUS_FEISHU_APP_ID`、`LITMUS_FEISHU_APP_KEY`、`LITMUS_GITLAB_BASE_URL`、`LITMUS_GITLAB_API_TOKEN`、`LITMUS_GITLAB_WEBHOOK_SECRET`、`LITMUS_GITLAB_SSH_BASE_URL`、`LITMUS_GITLAB_SSH_KEY_PATH`、`LITMUS_ENCRYPTION_KEY`、`LITMUS_ADMIN_USERNAME`、`LITMUS_ADMIN_PASSWORD`。

</details>

## 目录结构

<details>
<summary><strong>查看仓库目录</strong></summary>

```text
litmus/
├── api/                 # OpenAPI 契约（spec 先行）
├── cmd/server/          # 入口、装配、路由与静态资源
├── config.example.yaml  # 配置示例（真实 config.yaml 不入库）
├── docs/                # PRD、ADR、升级指南与设计决策
├── internal/
│   ├── ai/              # V1 Provider 适配器与 prompts
│   ├── api/             # 生成骨架与 HTTP handler
│   ├── config/          # 文件与环境变量配置
│   ├── harness/         # Agent 工具执行、审批与恢复循环
│   ├── mcp/             # 入站无状态 MCP endpoint
│   ├── modelgateway/    # 三种模型流式协议适配
│   ├── service/         # 业务逻辑与身份权限校验
│   └── store/           # GORM、迁移、FTS 检索与加密
├── migrations/          # SQLite / PostgreSQL 通用迁移
├── web/                 # Vue 3 + Vite 前端
└── Makefile             # build / test / dev / generate
```

</details>

## 测试

```bash
make generate
make docs-spec-check
go test ./... -count=1
go vet ./...
go test -race ./internal/modelgateway ./internal/harness ./internal/service ./internal/api -count=1 -timeout=20m
go test -race ./internal/store -count=1 -timeout=10m
cd web
npm run test -- --run    # 21 个测试文件、189 项 Vitest 测试
npm run build
```

也可运行 `make test` 执行 Go 全量与前端测试。普通自动化中的外部依赖使用 Mock 或 httptest；PostgreSQL 专用库、三协议 live、备份恢复与灰度发布门禁见 [V2.0 升级指南](docs/upgrade-v2.0.md)，Mock 或 SKIP 不计为发布验收通过。

## API

- **REST 契约**：[api/openapi.yaml](api/openapi.yaml)（93 个路径 / 136 个操作；`make generate` 同步服务端与前端类型）。
- **开发者文档站**：`/docs`，包含中文 REST API 参考、请求/响应示例、cURL 窗体、MCP 配置指南与版本更新说明。
- **鉴权**：Web 使用 session cookie；API 调用使用 PAT（`Authorization: Bearer <token>`）；全局管理与新 PAT 签发仅允许 Web 会话。
- **MCP endpoint**：`POST /api/v1/mcp`，无状态 JSON-RPC 2.0、PAT 鉴权，提供 15 个工具。

## 文档

| 文档 | 用途 |
|---|---|
| [V2.0 PRD](docs/PRD-v2.0.md) | Case Designer 产品需求与验收基线 |
| [V2.0 升级指南](docs/upgrade-v2.0.md) | 升级、备份恢复、灰度、回滚与实际发布门禁证据 |
| [V2.0 架构设计与 ADR](docs/superpowers/specs/2026-12-21-litmus-v2-design.md) | 控制面、安全、事件与恢复设计 |
| [V2.0 总计划](docs/superpowers/plans/2026-12-21-litmus-v2.md) | Task 1–20 实施计划与完成状态 |
| [V1.1.0 PRD](docs/PRD-v1.1.0.md) / [升级指南](docs/upgrade-v1.1.0.md) / [专项设计](docs/superpowers/specs/2026-12-15-custom-ai-figma-mcp-design.md) | 自定义模型、Figma MCP 与生成流程历史基线 |
| [V1.0.0 PRD](docs/PRD.md) / [设计决策](docs/design-decisions.md) | 历史 as-built 基线 |
| [CHANGELOG](CHANGELOG.md) | 全版本更新日志 |

## 后续规划

以下为候选方向，不构成版本承诺：

- 自动化执行：Docker 隔离执行器 + Jenkins 集成。
- AI 代码分析增强：MR 合并 webhook、token 用量统计、多模型对比。
- 向量检索增强：PostgreSQL + pgvector。
- GitLab OAuth 登录与 PRD 来源 adapter 扩展。
- 多语言：在现有 i18n 框架上补充英文文案。
