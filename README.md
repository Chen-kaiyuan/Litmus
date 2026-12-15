# Litmus

**面向团队内部的 AI 测试平台**：用例库 → AI 生成 → AI 代码分析 → 测试计划执行 → 缺陷管理 → 知识沉淀全流程，单二进制自托管部署。

## 功能特性

**平台能力（后端）**

- **用例库**：项目 → 模块树 → 用例；步骤表/前置条件/优先级；编号 `{项目短码}-TC-{序号}`（可编辑、项目内唯一）；版本链 + 乐观锁（冲突 409 带差异）、版本 diff 与恢复（历史不破坏）
- **AI 生成**：从 PRD（飞书文档 / 上传文件 / 粘贴文本）生成测试计划与用例草稿，人审逐条采纳后正式入库；整批重生成；Mock Provider 可无 key 全流程跑通；OpenAI 兼容协议（DeepSeek/Qwen/GLM/Kimi 均可）
- **AI 代码分析**：粘贴 GitLab MR 地址、分支地址或 IID 发起代码审查（正确性/边界/安全/性能/规范/测试影响六维）；支持 MR 与分支两种输入（分支分析 = 分支 vs 基线分支自 merge-base 起的全量变更，基线可选指定——版本线仓库如与默认分支无共同历史时指定上一版本分支即可——缺省为仓库默认分支，可配合维度圈定 iOS/版本类审查）；异步执行 + 前端轮询；P0~P3 问题分级、自包含 HTML 报告（在线查看/导出）；分析维度（客户端/版本等）字典化配置并随记录快照；问题一键转缺陷草稿；大 diff 截断保护；重新分析保留历史
- **测试计划与执行**：计划为用例快照（用例后续修改不影响）；步骤级 通过/失败/阻塞/跳过 + 实际结果 + 附件；失败项一键转缺陷草稿
- **缺陷管理**：全字段（严重级 S0~S3/优先级/状态机/指派/影响端）；与用例双向关联（发现自/衍生回归）；评论时间线；AI 缺陷分析（根因/复现补全/影响面/回归建议，MD 存储）；草稿箱与转正式
- **GitLab 双向同步**：出向建 issue/状态迁移/评论（自回流过滤、失败不阻断）；入向 webhook（后写优先，事件时间与本地 updated_at 新者胜）；多项目映射
- **知识库**：项目级目录树 + Markdown 文档（渲染前 DOMPurify 消毒）；版本历史与恢复；FTS5 三源全文搜索（文档/缺陷/用例）；AI 生成时自动 RAG 注入
- **环境与变量**：多项目共享环境；敏感变量 AES-256-GCM 加密存储、界面脱敏、无明文回读
- **看板与工作台**：项目级度量（模块用例分布/计划通过率/缺陷分布三 section）；全局概览 + 我的待办（指派给我的未终态缺陷）+ 最近项目
- **飞书通知**：缺陷事件（新建/状态/指派）+ 计划完成群通知；两层降级、异步发送失败不阻断
- **权限体系**：身份权限制——读操作全员登录可用；写/删走身份门（9 资源 × read/write/delete 可配矩阵，身份未配置默认全开）；项目管理（建/删项目、设置、GitLab 映射）仅全局管理员；PAT 个人令牌（scope 可收窄）+ 会话管理（在线查看/强制下线）
- **系统集成配置**：AI/飞书/GitLab 凭据入库管理（加密存储、接口脱敏、保存即热生效，无需重启）
- **开放接口**：全功能 OpenAPI（71 个路径 / 108 个操作）+ MCP endpoint（无状态 JSON-RPC 2.0，15 个工具，PAT 鉴权）+ 开发者文档站 `/docs`（API 参考 + MCP 配置指南 + 版本更新说明，随服务内嵌）；全量审计日志

**界面（前端）**

- 登录、工作台首页、项目管理、用例库（模块树导航/编辑器/版本对比/冲突提示）
- AI 生成向导（计划审阅/草稿审阅）、测试计划与执行页、缺陷列表与详情、缺陷草稿箱
- AI 分析：代码分析（发起 + 轮询结果表）、分析报告（HTML 报告/问题清单/一键转缺陷）、页面设置（维度字典，admin）
- 知识库（目录树/文档编辑/版本面板）、看板、环境管理
- 系统设置：用户/身份字典/会话/个人令牌/系统集成

## 技术栈

| 层 | 选型 |
|---|---|
| 后端 | Go 1.27+、Gin、GORM |
| 数据库 | modernc SQLite（纯 Go 无 CGO，WAL 模式）默认 / 可切 PostgreSQL；golang-migrate 统一迁移 |
| API | OpenAPI spec 先行 + oapi-codegen 生成路由骨架 |
| AI | Provider 抽象（mock / OpenAI 兼容 HTTP 客户端） |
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
| `database` | 数据库 | `type: sqlite`（默认，`sqlite_path`）/ `postgres`（`postgres_dsn`） |
| `ai` | AI Provider | `type: mock`（冒烟用，`mock_responses` 注入固定响应）/ `openai-compatible`（base_url/api_key/model/temperature） |
| `feishu` | 飞书凭据 | PRD 文档读取 + 群通知共用（应用需 docx 只读 + im:message 权限） |
| `gitlab` | 双向同步 + 代码分析 SSH 通道 | base_url/api_token（出向）、webhook_secret（入向校验，**只能在此配置**）、ssh_base_url/ssh_key_path（代码分析专用，见下注）；旧单项目映射仅首启迁移用 |
| `security` | 加密密钥 | `encryption_key`（32 字节 base64，`openssl rand -base64 32` 生成；敏感变量功能用） |

> ai/feishu/gitlab 的连接参数仅作**首启种子**：启动后由全局管理员在「系统设置 → 系统集成」页面维护，保存即时生效，无需重启。

> `gitlab.ssh_base_url` + `gitlab.ssh_key_path`：代码分析 SSH 数据源通道（**仅代码分析使用**，不参与同步启停、不进 settings 种子——静态配置，改动需重启）。适用场景：部署服务器到 GitLab 的 HTTPS 不通但 SSH 可达；通道配置完整时，以完整 MR/分支 URL 发起的分析自动改走 git 协议拉取（deploy key 需在目标 GitLab 项目授权，只读即可），纯 IID 输入仍走 REST API。

环境变量覆盖示例：`LITMUS_SERVER_ADDR`、`LITMUS_DB_TYPE`、`LITMUS_DB_SQLITE_PATH`、`LITMUS_DB_POSTGRES_DSN`、`LITMUS_AI_TYPE`、`LITMUS_AI_BASE_URL`、`LITMUS_AI_API_KEY`、`LITMUS_AI_MODEL`、`LITMUS_FEISHU_APP_ID`、`LITMUS_FEISHU_APP_KEY`、`LITMUS_GITLAB_BASE_URL`、`LITMUS_GITLAB_API_TOKEN`、`LITMUS_GITLAB_WEBHOOK_SECRET`、`LITMUS_GITLAB_SSH_BASE_URL`、`LITMUS_GITLAB_SSH_KEY_PATH`、`LITMUS_ENCRYPTION_KEY`、`LITMUS_ADMIN_USERNAME`、`LITMUS_ADMIN_PASSWORD`。

### 切换 PostgreSQL

```yaml
database:
  type: postgres
  postgres_dsn: "host=127.0.0.1 user=litmus password=xxx dbname=litmus port=5432"
```

迁移在启动时自动执行（golang-migrate，SQLite/PG 同一套 SQL）；知识库检索在 PG 下走 ILIKE（FTS5 为 SQLite 专属，向量增强见路线图）。

## 目录结构

```text
litmus/
├── api/                 # OpenAPI 契约（openapi.yaml，spec 先行）
├── cmd/server/          # main 入口（装配/路由/静态资源挂载）
├── config.example.yaml  # 配置示例（真实 config.yaml 不入库）
├── docs/                # 设计决策与 PRD
├── internal/
│   ├── ai/              # AI Provider 抽象 + OpenAI 兼容客户端 + prompts
│   ├── api/             # oapi-codegen 生成骨架 + handler
│   ├── config/          # 配置加载（文件 + 环境变量）
│   ├── feishu/          # 飞书开放 API 客户端
│   ├── gitlab/          # GitLab API 客户端
│   ├── mcp/             # MCP endpoint（无状态 JSON-RPC）
│   ├── middleware/      # 鉴权 / 审计 / 请求日志
│   ├── service/         # 业务逻辑（权限矩阵在各服务内）
│   └── store/           # GORM 模型 / 迁移执行 / FTS 检索 / 加密
├── migrations/          # golang-migrate SQL（SQLite/PG 通用）
├── web/                 # Vue3 + Vite 前端（构建产物嵌入二进制）
└── Makefile             # build / test / dev / generate
```

## 测试

```bash
make test    # Go 全量（go test ./...）+ 前端（vitest run；首次自动 npm install）
```

外部依赖全桩化：AI 走 Mock Provider、GitLab/飞书走 httptest 假服务，无需真实凭据即可全量跑通。

## API

- **REST 契约**：[api/openapi.yaml](api/openapi.yaml)（71 个路径 / 108 个操作；服务端代码由 oapi-codegen 生成，`make generate` 同步）
- **开发者文档站**：`/docs`——REST API 参考（中文分组、嵌套字段说明、请求/响应示例、cURL 请求窗体，深浅主题）+ MCP 配置指南 + 版本更新说明；随服务端内嵌提供，个人设置页有入口
- **鉴权**：Web 走 session cookie；API/Agent 走 PAT（`Authorization: Bearer <token>`，个人设置页创建，scope 可收紧）；全局管理与新 PAT 签发仅允许 Web 会话
- **MCP endpoint**：`POST /api/v1/mcp`（无状态 JSON-RPC 2.0，仅 PAT），AI 工具/本地 Agent 可经 MCP 调用平台 15 个工具（查用例/建缺陷/搜知识库等）

## 文档

- [docs/PRD.md](docs/PRD.md) — 产品需求文档（功能/权限/非功能，按已实现行为撰写）
- [docs/design-decisions.md](docs/design-decisions.md) — 设计决策记录（选型与语义基线）
- [CHANGELOG.md](CHANGELOG.md) — V1.0.0 首个正式发布版更新内容

## 后续规划

以下为非 V1.0.0 范围的候选方向，不构成版本承诺。

- 自动化执行：Docker 隔离执行器 + Jenkins 集成（执行结果来源字段已预留）
- AI 代码分析增强：MR 合并 webhook 自动触发分析、token 用量统计、多模型对比
- 向量检索增强：PostgreSQL + pgvector（FTS5/ILIKE 兜底已就位）
- GitLab OAuth 登录（扩展位已留）
- 从 GitLab 拉取需求文档（PRD 来源 adapter 扩展）
- 多语言（i18n 框架已就位，补英文文案）
