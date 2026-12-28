# Litmus V2.0 技术架构分析

> 分析对象：`/Users/chenkaiyuan/code/github/Litmus-v2` 当前工作树  
> 分析方式：静态阅读源码、配置、迁移与测试；未修改业务代码，未启动服务，未执行测试。  
> 重点：为后续新模块开发提供可直接定位的文件、行号、调用链和复用模式。

## 0. 架构速览与最关键入口

Litmus 是一个 **Go 单二进制 + Vue SPA + OpenAPI 契约先行** 的自托管应用：

- 后端：Go 1.27.4、Gin、GORM；默认纯 Go SQLite，亦可使用 PostgreSQL。
- API：`api/openapi.yaml` 是契约来源，oapi-codegen 生成 Gin 接口、路由注册表和服务端模型。
- 前端：Vue 3、TypeScript、Vite、Pinia、vue-router、Element Plus、vue-i18n。
- 数据：所有表结构由 `migrations/` 的 golang-migrate SQL 管理，不依赖 GORM AutoMigrate。
- 交付：`go:embed` 内嵌 `web/dist` 与文档站，单个后端进程同时提供 SPA、REST API、SSE 与 MCP。

| 关注点 | 首要位置 |
|---|---|
| 进程入口与依赖装配 | `cmd/server/main.go:38-140` |
| 生产 HTTP 中间件与静态资源 | `cmd/server/main.go:205-268` |
| OpenAPI 契约 | `api/openapi.yaml` |
| 自动生成的路由注册表 | `internal/api/gen.go:915-1147` |
| 手写 HTTP handler 集合 | `internal/api/server.go:15-39` |
| 认证中间件 | `internal/middleware/auth.go:41-150` |
| GORM 模型 | `internal/store/models.go`；Agent 专用模型在 `internal/store/agent_models.go` |
| 数据库连接与迁移执行 | `internal/store/store.go:15-68`、`internal/store/migrate.go:16-72` |
| SQL 迁移目录 | `migrations/` |
| 前端路由 | `web/src/router/index.ts:11-82` |
| 双层侧边栏与项目菜单 | `web/src/App.vue:100-214` |
| 导航纯函数 | `web/src/utils/nav.ts:1-62` |
| 通用 HTTP 封装 | `web/src/api/http.ts:62-117` |
| OpenAPI 生成的前端类型 | `web/src/api/schema.ts` |

---

## 1. 总体结构与请求链路

### 1.1 目录职责

```text
api/openapi.yaml             OpenAPI 单一契约来源
cmd/server/                  main、生产依赖装配、SPA/文档站静态服务
internal/api/                生成的 ServerInterface/路由 + 手写 HTTP handler
internal/middleware/         身份认证、审计、请求日志
internal/service/            业务规则、权限、事务、DTO 与错误语义
internal/store/              GORM 模型、DB 连接、迁移、检索、加密
internal/harness/            Agent 工具执行、审批与恢复循环
internal/modelgateway/       OpenAI/Anthropic 等模型协议适配
internal/mcp/                入站无状态 MCP endpoint
internal/ai/                 V1 Provider 与 prompts
migrations/                  SQLite/PostgreSQL 通用版本化 SQL
web/src/api/                 HTTP 封装、业务 API、OpenAPI TS 类型
web/src/router/              SPA 路由与登录守卫
web/src/stores/              Pinia setup stores
web/src/views/               页面级组件
web/src/components/          跨页面/领域组件
deploy/                      Linux 构建、rsync、systemd 部署脚本
```

### 1.2 一次典型 REST 请求的路径

```text
浏览器 fetch /api/v1/...
  → Vite /api 代理（仅开发环境）
  → Gin Engine
  → RequestLogger → Audit → Recovery → CORS → Auth
  → oapi-codegen 生成的 wrapper（参数绑定 + 按 operation 计算 requiredScopes）
  → internal/api.Server 的手写方法
  → internal/service 的 scope/identity/project 权限与业务事务
  → GORM → SQLite 或 PostgreSQL
  → 统一 JSON 响应 / 错误响应
```

静态页面则是另一条链路：`cmd/server/main.go:228-259` 的 `NoRoute` 先尝试嵌入的 `web/dist`，找不到时回退 `index.html`，由前端路由接管。因此新增 SPA 前端路由不需要新增 Go 静态路由，但新增 REST endpoint 必须进入 OpenAPI 和生成代码。

---

## 2. 后端架构

### 2.1 `cmd/server`：启动、装配与生命周期

入口是 `cmd/server/main.go:38-140` 的 `main()`。主要步骤如下：

1. **读取配置**：`config.Load()`（`main.go:39-42`），支持配置文件及 `LITMUS_*` 环境变量覆盖。
2. **设置 Gin 与日志**：`gin.SetMode(gin.ReleaseMode)`、初始化 `slog`（`main.go:43-44`）。
3. **打开数据库**：`store.Open(cfg.Database)`（`main.go:46-50`）。
4. **执行迁移与种子**：`store.Migrate`、`EnsureAdmin`、`EnsureJobRoles`、`EnsureAnalysisDims`（`main.go:51-67`）。
5. **初始建库**：`store.EnsureKnowledgeFTS`、`store.EnsureAuditFTS`（`main.go:68-74`）。SQLite 使用 FTS5；PostgreSQL 分支不建立 SQLite 专用 FTS。
6. **构造服务与 Holder**：项目、用例、生成、执行、缺陷、知识、设置、身份、Agent、MCP 等（`main.go:75-102`）。`internal/service/holder.go` 用可热替换的 Holder 让运行期设置变更后重建 Provider/集成客户端。
7. **启动 Agent Runtime**：`harness.NewRunner(...).Start(...)`，恢复中断 Run，并注册到 Agent Run/事件服务（`main.go:105-108`）。
8. **构造 MCP endpoint**：与 REST 共用业务 service（`main.go:109-114`）。
9. **构造 Gin Engine 并注册 API**：`api.RegisterHandlersWithOptions(..., middleware.Auth(svc))`（`main.go:116-120`）。
10. **启动 HTTP Server 与信号处理**：在 goroutine 中 `ListenAndServe`，监听 SIGINT/SIGTERM 后按顺序关闭 HTTP、Runner、DB（`main.go:123-140`）。

`NewEngine()` 位于 `cmd/server/main.go:205-268`：

- `gin.New()` 后依次挂载 `RequestLogger`、`Audit`、`Recovery`、`CORS`、`Auth`（`main.go:207-215`）。
- 注册 OpenAPI 生成的 REST handlers（`main.go:216`）。
- 单独注册 `/api/v1/mcp`（`main.go:218-219`）。
- 挂载 `/docs` 文档站（`main.go:221-226`）。
- `NoRoute` 提供前端静态文件、SPA fallback、缓存策略及禁止 `/api/` 被误判为 SPA（`main.go:228-259`）。
- 前端静态缓存：带 hash 的 `assets/` 长缓存，`index.html` 使用 `no-cache`（`main_test.go:71-122` 有对应测试）。

### 2.2 路由在哪里注册，如何注册新路由

#### 当前机制：不是逐个手写 `engine.GET`

`internal/api/generate.go:3-5` 声明：

```go
//go:generate go tool oapi-codegen --config oapi-codegen.yaml ../../api/openapi.yaml
```

`internal/api/oapi-codegen.yaml:3-8` 指定生成 `models`、`gin-server` 和 `embedded-spec` 到 `internal/api/gen.go`。因此：

- `internal/api/gen.go:915-1147` 的 `RegisterHandlersWithOptions` 是**实际 REST 路由清单**。
- `internal/api/gen.go` 是生成物，**不要手改**。
- `internal/api/server.go:15-39` 的 `Server` 聚合所有业务 service，并嵌入 `Unimplemented`，手写方法分布在同包的领域文件中。
- 典型 handler 形态：
  - `internal/api/agents.go:22-48`：Agent 列表/创建。
  - `internal/api/agent_sessions.go:27-52`：Session 列表/创建。
  - `internal/api/envs.go:19-45`：环境列表/创建。
  - `internal/api/knowledge.go:20-44`：知识目录列表/创建。

生成 wrapper 还负责：

1. 从 gin path/query 中绑定参数；
2. 按 OpenAPI operation 的 security 计算 PAT required scopes；
3. 从 `middleware.IdentityKey` 取当前身份；
4. 校验 scope 后调用 `ServerInterface` 方法；
5. 让手写 handler 只处理业务请求、service 调用和响应。

审计 action 也有生成映射：`internal/api/gen.go:801-918` 的 `init` 调用 `middleware.SetRouteActions(...)`；`internal/middleware/audit.go:149-166` 优先读取它，否则回退到 `METHOD route-pattern`。

#### 新增 REST endpoint 的标准步骤

1. **先改契约**：在 `api/openapi.yaml` 添加 path、operationId、参数、请求/响应 schema、错误响应和 security。
2. **生成 Go 代码**：运行 `make generate`。该目标先执行 `docs-spec` 同步文档站副本，再运行 `go generate ./...`（`Makefile:10-17,25-27`）。
3. **生成前端 TS 类型**：另运行 `cd web && npm run generate:api`。脚本见 `web/package.json:12`，使用固定版本 `openapi-typescript@7.13.0` 生成 `web/src/api/schema.ts`。`make generate` 本身并不执行这个 npm 脚本。
4. **实现手写方法**：在合适的 `internal/api/<domain>.go` 给 `Server` 添加生成接口要求的方法。若新增领域 service，还要扩展 `internal/api/server.go:15-39` 的字段。
5. **实现业务逻辑**：在 `internal/service/<domain>.go` 处理参数校验、权限、事务、DTO 与错误。
6. **装配依赖**：在 `cmd/server/main.go:75-102` 创建 service，并在 `main.go:116-120` 构造 `api.Server` 时传入。
7. **不要手改** `internal/api/gen.go`、`web/src/api/schema.ts` 或文档站的 OpenAPI 副本。
8. **补测试**：至少覆盖成功、未认证、scope 不足、identity 不足、项目隔离、非法输入、404/409 和审计行为。

### 2.3 认证、会话、PAT scope 与 identity 权限

#### 两种身份来源

核心中间件为 `internal/middleware/auth.go:41-150`：

- **Web Session**：登录后下发随机 token 的 HttpOnly cookie `litmus_session`；`internal/service/auth.go:104-145` 在临时内存 session map 中验证并定期刷新有效期。
- **PAT**：`Authorization: Bearer <token>`；数据库中只保存 token hash，不保存明文。
- 两者最终统一成 `service.Identity`，写入 gin context 的 `IdentityKey`（`internal/middleware/auth.go:12`）。
- `cmd/server/main.go:143-203` 的 CORS 允许 `Content-Type`、`Authorization` 和 `X-CSRF-Token`，浏览器跨源必须配置 `server.cors_origins`，且 credentials 开启时不允许 `*` 反射。

登录/改密/PAT 的 handler 在 `internal/api/auth.go:24-187`，Web 登录限流和业务规则在 `internal/service/auth.go`。PAT 解析及 `Identity.Scopes` 构造位于 `internal/service/auth.go:184-208`。PAT 只能携带 **资源 + read/write 权限**，不负责决定具体身份或角色。

#### 第二层：身份权限矩阵

`internal/service/authz.go:21-66`：

- `identityAllows(actor, resource, action)` 先检查身份和岗位是否启用；
- `identity_permissions` 未配置时默认全开；配置后必须精确匹配 `resource:action` 或 `*`；
- `RequireIdentity` 不足时返回 `ErrIdentityForbidden`；
- `internal/service/scopes.go:20-99` 定义资源与 scope，项目级权限必须与当前项目匹配；
- `internal/service/identity_resolver.go:68-145` 将用户、岗位权限、项目上下文解析成最终 Identity。

Agent 的写权限是很好的双门示例：`internal/service/agents.go:43-61` 先要求有效 actor，Web 不应用 PAT scope，API 身份必须有 `cases:write`，随后再检查 identity 的 `cases:write`。

#### 错误语义

`internal/service/holder.go:22-41` 定义 `ErrNotFound`、`ErrConflict`、`ErrForbidden`、`ErrIdentityForbidden`、`ErrInvalidArgument` 等。API 使用 `respondError`（`internal/api/server.go:41-68`）把 sentinel error 转成一致 JSON。注意：部分 `ErrInvalidArgument` 路径会返回 error message，新业务仍应复用现有响应规则而不是自行创造另一套格式。

#### 其他横切中间件

- 审计：`internal/middleware/audit.go:120-147` 在 `c.Next()` 之后将所有 `/api/` 请求写入 `audit_logs`；审计写入失败只记日志，不回滚已完成业务。
- 请求日志：`internal/middleware/logger.go:11-23` 记录方法、路径、状态码、延迟与客户端 IP。
- Recovery：Gin 标准恢复中间件，在 `cmd/server/main.go:210` 注册。

### 2.4 `internal/service` 的业务逻辑模式

常规 CRUD 服务通常具有以下结构：

1. **Service 是轻量 struct**，依赖 `*gorm.DB`、可选时钟、加密器或其他 Holder。例如：
   - `CaseService`：`internal/service/cases.go:33-44`
   - `EnvService`：`internal/service/envs.go:51-62`
   - `KnowledgeService`：`internal/service/knowledge.go:58-69`
   - `AgentSessionService`：`internal/service/agent_sessions.go:66-73`
2. **Service 自己定义输入/输出 DTO**，不直接把 GORM model 当 API response。例如 `AgentSessionView` 明确只暴露安全环境元数据（`internal/service/agent_sessions.go:30-64`）。
3. **先解析对象，再做项目与身份鉴权**。例如 `GetCase` 先加载再按其 `ProjectID` 鉴权（`internal/service/cases.go:203-215`），避免跨项目 IDOR。
4. **事务内处理一致性与并发**。`CreateCase` 包含权限、校验、事务、唯一冲突重试（`internal/service/cases.go:88-131`）；Agent Session 在 PostgreSQL 使用 Repeatable Read 与序列化冲突重试（`internal/service/agent_sessions.go:102-129`）。
5. **数据库方言分支必须显式处理**。例如分页列表的 LIKE 转义在 SQLite/PostgreSQL 保持一致（`internal/service/cases.go:163-200`），Agent Version 构造在 PG 使用 `KEY SHARE` 锁避免模型删除竞态（`internal/service/agents.go:122-139`）。
6. **秘密数据只在 service/store 内部使用**。模型 API Key、环境敏感变量和集成 token 使用 AES-256-GCM；响应只给掩码或安全摘要，不明文回读。
7. **V2 Agent 是状态机而不只是 CRUD**。不可变 AgentVersion、钉版 Session、持久 Run/Event、审批、租约和 fencing token 协作；SSE 服务与模型 Runtime 通过共享 broker 解耦，生产装配由 `cmd/server/main_test.go:15-64` 的 AST 测试防止误用不同实例。

新模块应优先复制“handler 很薄、service 管规则与事务、store model 管持久结构”的边界，不要把 SQL 或权限判断写进生成 wrapper/HTTP handler。

### 2.5 `internal/store`：连接、模型与双库差异

`internal/store/store.go:15-68`：

- `sqlite`：使用 `github.com/glebarez/sqlite`，默认路径 `litmus.db`，PRAGMA 设置 busy timeout、WAL、外键和同步模式（`store.go:25-31`）。
- `postgres`：使用 `gorm.io/driver/postgres`；要求进程 `TZ=UTC`，迁移使用 `TIMESTAMP` 无时区字段（`store.go:32-47`）。
- `SkipDefaultTransaction: true`（`store.go:51-53`），需要事务时在 service 中显式开启。
- `Open()` 完成后立即执行 `Migrate()`（`store.go:64-67`）。

`internal/store/models.go` 使用应用层生成 ID，不依赖数据库自增：

- `internal/store/id.go:11-62` 基于时间戳、进程内原子序列等生成 int64 ID；
- 各 model 的 `BeforeCreate` 在 ID 为 0 时调用 `NewID()`，例：`internal/store/models.go:153-159`；
- JSON 文本列使用 `StepList`、`TagList`、`IDList`、`ImpactEndList` 等自定义 scanner/valuer（`models.go:259-358`）；
- 数据库契约以 SQL migration 为准，GORM tag 主要用于查询、索引语义和 model 映射。

### 2.6 迁移目录、命名规范与新增方法

迁移执行器是 `internal/store/migrate.go:16-72`：

- `migrations/embed.go:1-11` 通过 `//go:embed *.sql` 将 SQL 嵌入二进制；
- `iofs` source + 对应 SQLite/PostgreSQL database driver；
- 启动时 `m.Up()`，`ErrNoChange` 视为正常；
- 出现 dirty version 时直接返回错误，提示人工核对 `schema_migrations`，**不会自动 force**。

当前目录为 **`migrations/`**，文件从 `000001_init_users.up.sql` / `.down.sql` 到 **`000025_agent_control_plane.up.sql` / `.down.sql`**，共 25 个版本、50 个 SQL 文件。

命名规则：

```text
NNNNNN_snake_case_description.up.sql
NNNNNN_snake_case_description.down.sql
```

`000025_agent_control_plane.up.sql:2-63` 展示了项目开关、Agents、AgentVersions、AgentSessions 的建表/索引方式，`:65-80` 展示 Runs 的 lease/fencing 字段。

新增迁移建议：

1. 选择当前最大版本 +1，例如下一版本使用 `000026_<name>.up.sql` 和 `000026_<name>.down.sql`。
2. 在 up 中写完整 DDL，在 down 中写可验证的逆向操作；不要只写空 down。
3. 使用 SQLite 与 PostgreSQL 都能执行的类型和语法；避免方言专属索引、触发器、时间类型或 `IF NOT EXISTS` 假设。特殊能力必须显式分支并补双库测试。
4. 同步更新/新增 GORM model 和 `BeforeCreate`；不要调用 AutoMigrate 代替 SQL。
5. 考虑外键、唯一约束、索引、项目隔离、级联/保留语义、历史数据回填及回滚。
6. 在 `internal/store/migrate_test.go` 增加迁移与 CRUD 测试。现有 `:17-40` 做跨库声明检查，`:42-99` 验证 SQLite 全量迁移、幂等、表/列/WAL 和版本 25，`:101` 起覆盖 Agent 控制面。
7. PostgreSQL 有专用真实库测试，例如 `internal/store/agent_postgres_test.go`；Mock 或 SKIP 不能替代真实 PG 发布验收。

---

## 3. 数据模型现状

### 3.1 核心模型字段

以下字段名均为 Go model 字段；数据库列名由 GORM 默认 snake_case 映射或 SQL migration 定义。

#### Project — `internal/store/models.go:19-28`

| 字段 | 含义 |
|---|---|
| `ID int64` | 应用生成主键 |
| `Name` / `Description` | 项目名称与描述 |
| `ShortCode` | 用例编号 `{ShortCode}-TC-{序号}` 的项目短码 |
| `FeishuChatID` | 飞书通知目标 |
| `ImpactEnds ImpactEndList` | 项目允许的影响端枚举，JSON 文本列 |
| `CaseDesignerEnabled bool` | V2 Case Designer 项目灰度开关，默认关闭 |
| `CreatedBy` / `CreatedAt` / `UpdatedAt` | 创建者及时间 |

#### Agent — `internal/store/agent_models.go:9-22`

| 字段 | 含义 |
|---|---|
| `ID` / `ProjectID` | 主键、所属项目 |
| `Kind` | 类型，如 `case_designer` |
| `Name` / `Description` | 名称与描述 |
| `LatestVersion` | 最新已发布版本号 |
| `CreatedBy` / `CreatedAt` / `UpdatedAt` | 创建审计信息 |

项目内名称唯一；创建 Agent 时发布不可变 v1，后续只追加版本。

#### AgentVersion — `internal/store/agent_models.go:24-41`

| 字段 | 含义 |
|---|---|
| `ID` / `AgentID` / `Version` | 版本主键、Agent、递增版本号 |
| `SystemPrompt` | 不可变系统提示词 |
| `ModelID` | 引用的 AIModel |
| `ModelSnapshot ModelSnapshot` | 非敏感模型配置快照，不含 API Key 密文 |
| `ToolPolicies ToolPolicies` | 工具 allow/deny/ask 策略 |
| `MaxSteps` / `MaxInputTokens` / `MaxOutputTokens` | 执行预算 |
| `ApprovalTimeoutSeconds` | 审批超时时间 |
| `CreatedBy` / `CreatedAt` | 发布者与发布时间 |

#### AgentSession — `internal/store/agent_models.go:43-63`

| 字段 | 含义 |
|---|---|
| `ID` / `ProjectID` / `AgentID` / `AgentVersionID` | 固定项目、Agent 和版本 |
| `EnvID *int64` | 可选关联环境 |
| `EnvironmentSnapshot string` | 环境密文/安全快照 JSON |
| `EnvironmentSHA256` | 环境快照摘要 |
| `InputJSON` | 原始输入 JSON |
| `ContextSnapshotJSON` / `ContextSHA256` | 首个 Run 固化的 PRD/Figma 上下文及摘要 |
| `Status` | Session 状态机状态 |
| `LatestRunID *int64` | 最近 Run |
| `LastSeq` | 最后持久事件序号，用于重放和 SSE 续传 |
| `ClientRequestID` | 客户端幂等键 |
| `CreatedBy` / `CreatedAt` / `UpdatedAt` | 创建审计信息 |

唯一约束为 `(project_id, created_by, client_request_id)`，见 `migrations/000025_agent_control_plane.up.sql:39-58`。

#### KnowledgeNode — `internal/store/models.go:747-755`

`ID`、`ProjectID`、`ParentID *int64`、`Name`、`CreatedBy`、`CreatedAt`。目录树结构与 Cases 的 Module 类似，项目内树形组织文档。

#### KnowledgeDoc — `internal/store/models.go:769-780`

| 字段 | 含义 |
|---|---|
| `ID` / `ProjectID` / `NodeID` | 主键、项目、目录节点 |
| `Title` / `Content` | Markdown 标题与全文 |
| `Version` | 当前版本号 |
| `LastEditedBy` / `CreatedBy` | 最近编辑者与创建者 |
| `CreatedAt` / `UpdatedAt` | 时间 |

历史版本由 `KnowledgeDocVersion`（`models.go:794-806`）保存，支持查看和恢复。检索不仅查文档，也可联合查询用例与缺陷。

#### Env — `internal/store/models.go:668-676`

`ID`、`Name`、`Description`、`Status`（enabled/disabled）、`CreatedBy`、`CreatedAt`、`UpdatedAt`。环境不是某一个项目私有，而是通过 `EnvProject` 与多个项目关联。

#### EnvVar — `internal/store/models.go:688-698`

| 字段 | 含义 |
|---|---|
| `ID` / `EnvID` | 主键与环境 |
| `Key` | 变量名 |
| `ValueCipher` | 加密后的值 |
| `IsSensitive` | 是否敏感 |
| `Remark` | 备注 |
| `CreatedAt` / `UpdatedAt` | 时间 |

敏感值读取只显示 `****`，不提供明文回读；加密工具位于 `internal/store/crypto.go`。

#### EnvProject — `internal/store/models.go:710-716`

`EnvID`、`ProjectID`、`CreatedAt`，表示环境到项目的多对多关联。

#### AIModel — `internal/store/models.go:851-871`

| 字段 | 含义 |
|---|---|
| `ID` | 主键 |
| `APIFormat` | `openai-chat` / `openai-responses` / `anthropic-messages` |
| `ModelID` | Provider 侧模型标识 |
| `DisplayName` | 展示名称 |
| `BaseURL` | Provider 根地址或版本根地址 |
| `APIKeyCipher` | API Key 密文，API 不返回明文 |
| `Temperature` | 默认采样温度 |
| `VisionEnabled` | 是否支持视觉/Figma 输入 |
| `Enabled` | 是否启用 |
| `IsDefault` | 是否唯一默认模型 |
| `CreatedAt` / `UpdatedAt` | 时间 |

模型 CRUD、启停和默认切换会热重建运行时；AgentVersion 只保存非敏感 `ModelSnapshot`。

#### TestCase — `internal/store/models.go:201-217`

`ID`、`ProjectID`、`ModuleID`、`Seq`、`Title`、`Precondition`、`Priority`、`Tags`、`Steps`、`Version`、`CreatedBy`、`CreatedAt`、`UpdatedAt`。`Version` 是乐观锁和版本链基础，Steps/Tags 是 JSON 文本列。

#### Agent 控制面其他模型 — `internal/store/agent_models.go`

- `AgentRun`（`:69-95`）：Session、Attempt、状态、输入、Principal、运行时模型快照、凭据摘要、dry-run、lease owner/expiry、heartbeat、fencing token、取消标记、错误、时间。
- `AgentEvent`（`:99-110`）：Session、Seq、类型、JSON payload、创建时间，支持 `after_seq` 重放。
- `AgentStreamEvent`（`:114-123`）：带流 ID/offset 的瞬时事件。
- `PendingAction`（`:127-149`）：Run、工具调用、类型、状态、payload、审批人/审批时间、过期与 fencing。
- `SessionFile`（`:153-170`）：项目/Session/Run、展示名、安全磁盘名、大小、MIME、SHA256、上传者。
- `User`（`models.go:13-38`）：用户名、显示名、密码 hash、管理员标记、启用状态、飞书 open id、岗位等。

### 3.2 其余模型索引

| 领域 | 模型与位置 | 关键职责 |
|---|---|---|
| 认证 | `UserSession` / `PersonalAccessToken`：`models.go:42-68` | Web 会话与 PAT hash/scopes |
| 用例 | `TestCase` / `TestCaseVersion`：`models.go:201-241` | 当前用例与不可变版本快照 |
| V1 AI 生成 | `AIGenerationSession`、`AIGenerationDesign`、`AIPlanItem`、`AICaseDraft`：`models.go:290-433` | PRD/Figma 输入、设计快照、计划行和草稿两阶段审阅 |
| 计划执行 | `TestPlan`、`TestPlanItem`、`TestStepResult`：`models.go:439-489` | 用例快照、逐项执行与逐步骤结果 |
| 附件/草稿 | `Attachment`、`DefectDraft`：`models.go:535-572` | 磁盘附件元数据与失败项转缺陷草稿 |
| 缺陷 | `Defect`、`DefectCaseLink`、`DefectComment`、`DefectAIAnalysis`：`models.go:588-648` | 状态机、双向用例关联、评论与 AI 历史 |
| 知识 | `KnowledgeNode`、`KnowledgeDoc`、`KnowledgeDocVersion`：`models.go:747-806` | 目录、文档与版本 |
| 集成 | `IntegrationSetting`、`CodeAnalysis`、`CodeFinding`、`CodeDimension`：`models.go:817-833,898-1004` | 集成配置、代码分析结果与维度配置 |

---

## 4. 前端架构

### 4.1 启动、依赖与目录

`web/src/main.ts:7-25` 创建 Vue 应用，并依次安装 Pinia、i18n、router、Element Plus 和图标，最后挂载 `#app`。`web/src/style.css` 提供全局样式；`web/src/theme/useTheme.ts` 管理主题。

主要目录：

```text
web/src/api/                 request/requestBlob、业务 API、类型
web/src/views/               页面组件，通常被路由懒加载
web/src/components/          编辑器、抽屉、树、对话框等领域组件
web/src/stores/              Pinia setup stores
web/src/router/index.ts       路由与认证守卫
web/src/utils/nav.ts          导航归属/项目切换纯函数
web/src/App.vue              双层导航壳、项目上下文与全局布局
web/src/locales/zh-CN.json   菜单等中文文案
```

### 4.2 路由注册与 `/projects/:projectId/...` 模式

`web/src/router/index.ts:11-82` 是唯一路由表，页面全部使用动态 import 懒加载：

- 全局：`/`、登录、项目列表、环境、用户、岗位、会话、系统设置、集成、AI 模型（`:11-23`）。
- 项目业务：`/projects/:projectId/cases|plans|defects|knowledge|dashboard`（`:24-30`）。
- V2 Agent：`/projects/:projectId/agents|agent-sessions`（`:31-34`）。
- 深层页面：`case-drafts/:sessionId`、`defect-drafts`、`defects/:defectId`、代码分析、报告与页面设置（`:35-48`）。
- 项目设置：`/projects/:projectId/settings`，`meta: { adminOnly: true }`（`:49-52`）。

全局守卫位于 `web/src/router/index.ts:84-101`：

1. 未认证且访问非 login 页面时，先 `auth.fetchMe()`；
2. 未登录去 `/login`；
3. 已登录访问 login 则回 `/`；
4. `adminOnly` 页面要求 `auth.user.is_admin`。

新增项目内页面的标准模式：

```text
1. 新建 web/src/views/<Domain>View.vue。
2. 在 web/src/router/index.ts 添加：
   { path: '/projects/:projectId/<section>', component: () => import('@/views/<Domain>View.vue') }
3. 页面从 route.params.projectId 初始化 store/请求，并在项目 ID 变化时重新加载。
4. 若仅管理员可见，配置 meta.adminOnly，并同时实现后端权限；前端隐藏不是安全边界。
5. 在 App.vue 的 projectMenu/SECTION_MAP 与 utils/nav.ts 中接入导航和高亮。
```

Case Designer 列表页还使用“加载 epoch”防止旧项目请求回写到新项目：`web/src/views/case-designer/AgentListView.vue:27-81`，这是处理快速项目切换的可复用模式。

### 4.3 HTTP 请求如何封装

`web/src/api/http.ts:62-117`：

- `RequestOptions` 支持 body、signal 和 redirect-on-401 控制；
- 所有业务路径自动加 `/api/v1` 前缀；
- 默认 `credentials: 'include'`，Web Session cookie 自动随请求发送；
- 支持同一 origin 的 `X-CSRF-Token`；
- `FormData` 不手工设置 Content-Type，其余 body JSON 序列化；
- 204 返回 `undefined`，其他成功响应解析 JSON；
- 401 时清理 auth store，可按配置跳转登录；
- 非 2xx 抛 `ApiError`，保留 status/code 等信息；
- `requestBlob` 用于附件和 SessionFile 下载；
- `errorMessage` 统一提取错误消息（`:38-46`）。

业务 API 是薄 wrapper：

- 通用业务在 `web/src/api/litmus.ts`，例如 Projects（`:93-114`）、Cases（`:136-160`）、Envs（`:362-399`）、Knowledge（`:406` 起）。
- 管理 API 在 `web/src/api/admin.ts:13-47`。
- Case Designer 在 `web/src/api/caseDesigner.ts:39-127`，还包含 SSE URL、事件重放、审批和文件上传下载。
- 复杂查询使用 `URLSearchParams`，例如 `listCases`（`litmus.ts:136-144`）和 `queryString`（`caseDesigner.ts:30-37`）。

### 4.4 `schema.ts` 是否生成，以及如何加新 API

**是。** `web/src/api/schema.ts:1-4` 明确由 openapi-typescript 自动生成，不能手改。当前前端存在两种类型风格：

1. **新 Case Designer 使用生成类型**：`web/src/api/caseDesigner.ts:4-21` 直接 alias `components['schemas']['AgentInfo']` 等。
2. **旧业务仍使用手写类型**：`web/src/api/types.ts` 包含 Project、Case、Env、Knowledge、AIModel 等 interface，`litmus.ts` 和 `admin.ts` 从这里 import。

新增 API 推荐流程：

1. 修改 `api/openapi.yaml`，完善 schema 与 operation。
2. 后端运行 `make generate`，前端运行 `cd web && npm run generate:api`。
3. 在 `web/src/api/<domain>.ts` 添加函数，复用 `request<T>(method, path, { body, signal })`。
4. 优先从 `schema.ts` 派生请求/响应类型；若改动旧模块，为控制改动范围可沿用其 `types.ts` 风格，但不要让手写类型与 OpenAPI 长期漂移。
5. 列表查询明确 limit/offset/filter 的序列化；文件上传使用 FormData；下载使用 `requestBlob`。
6. 在 store 中管理 loading、loaded、筛选、分页和项目上下文，在 view 中只编排交互。
7. 添加 mock API 的 Vitest，至少覆盖成功、401/403、校验错误和项目切换。

### 4.5 Pinia stores 的模式

全部主要 store 使用 **setup store**（`defineStore('name', () => { ... })`）：

- `web/src/stores/auth.ts:20-58`：当前用户、是否已检查、fetchMe/login/logout。
- `web/src/stores/projects.ts:12-150`：项目列表、当前项目、activeProjectId 持久化、权限 computed；`localStorage` key 为 `litmus.activeProjectId`。
- `web/src/stores/cases.ts:25-177`：项目 ID、模块树、成员名、筛选、分页、加载状态；`init(pid)` 是页面入口。
- `web/src/stores/knowledge.ts:21-132`：与 Cases 同构的目录树和文档列表。
- `web/src/stores/envs.ts:8-24`：简单列表缓存与强制刷新。
- `web/src/stores/plans.ts:8-50`：项目计划列表与成员名称。
- `web/src/stores/caseDesigner.ts:25-44`：Session/Run/Action/File/Event 状态和派生显示状态。
- `web/src/stores/caseDesignerEvents.ts:37-132`：EventSource 生命周期、指数重连、事件队列、序号缺口检测和 `after_seq` 重放。

新 store 应避免把一次性表单状态全部全局化；参考 Models 管理页，局部表单可留在 view。跨页面共享、项目上下文、缓存或实时状态才更适合 Pinia。

### 4.6 侧边栏导航在哪里，如何加菜单项

导航不是独立 Sidebar 组件，而主要在 **`web/src/App.vue`**：

- `railModules`（`App.vue:101-107`）：56px 一级图标栏，工作台、测试管理、项目管理、知识库、AI 分析。
- `projectMenu`（`:161-189`）：项目内二级菜单。测试模块默认 Cases/Plans/Defects/Dashboard；Case Designer 开关开启时增加 Agents 和 Agent Sessions（`:182-186`）。
- `subnavItems`（`:192-214`）：非项目模块二级菜单；项目管理含 Envs，系统设置含 Users/JobRoles/Sessions/Models/Integrations。
- `SECTION_MAP`（`:221-233`）：把深层 URL 段映射回所属菜单，保证详情页高亮正确。
- `onRailClick`（`:111-157`）：一级模块点击后的落地路由和项目记忆逻辑。

纯函数位于 `web/src/utils/nav.ts`：

- `Module` 联合类型（`:2`）；
- `caseDesignerSections`（`:5-7`）；
- `resolveRouteModule`（`:23-49`）决定当前路由属于哪个一级模块；
- `switchTargetSection`（`:54-62`）决定切换项目后落在哪个 section。

新增项目菜单项步骤：

1. 在 `App.vue:176-188` 的 `projectMenu` items 中添加 `{ section, label, icon }`。
2. 在 `App.vue:221-233` 的 `SECTION_MAP` 增加 section；详情页也映射到同一菜单。
3. 在 `web/src/router/index.ts` 添加对应项目路由。
4. 文案优先加入 `web/src/locales/zh-CN.json` 的 `nav` 段，并用 `t('nav.<key>')`；当前 Agent 两项是硬编码中文，可作为局部现状而非最佳范式。
5. 如果它属于新的一级模块，还需扩展 `Module`、`railModules`、`onRailClick`、`subnavItems`、`resolveRouteModule` 与 `switchTargetSection`，并更新 `web/src/utils/nav.spec.ts`、`web/src/App.test.ts`。
6. 若受功能开关控制，参考 `caseDesignerEnabledForProject` 和 `caseDesignerSections`，同时保证后端在关闭时仍拒绝写操作。

---

## 5. 现有模块的端到端参考位置

### 5.1 模块地图

| 模块 | API handler | Service | Model / migration | 前端页面 / store / API |
|---|---|---|---|---|
| **Agents** | `internal/api/agents.go` | `internal/service/agents.go` | `internal/store/agent_models.go:9-41`；`migrations/000025_*` | `web/src/views/case-designer/AgentListView.vue`；`components/case-designer/AgentEditor.vue`、`VersionPinPanel.vue`；`api/caseDesigner.ts` |
| **AgentSessions / Runs / Events** | `internal/api/agent_sessions.go`、`agent_events.go` | `internal/service/agent_sessions.go`、`agent_runs.go`、`agent_events.go`、`pending_actions.go`、`session_files.go` | `agent_models.go:43-170` | `views/case-designer/SessionListView.vue`、`CaseDesignerView.vue`；`stores/caseDesigner.ts`、`caseDesignerEvents.ts`；`components/case-designer/*` |
| **Knowledge** | `internal/api/knowledge.go` | `internal/service/knowledge.go`；FTS 在 `internal/store/search.go` | `models.go:747-806`；`migrations/000011_*`、`000016_*` | `views/KnowledgeView.vue`；`stores/knowledge.ts`；`api/litmus.ts:406` 起；`components/KnowledgeNodeTreePanel.vue`、`KnowledgeDocEditDrawer.vue`、`KnowledgeDocVersionPanel.vue` |
| **Envs** | `internal/api/envs.go` | `internal/service/envs.go`；加密在 `internal/store/crypto.go` | `models.go:668-716`；`migrations/000009_*` | `views/EnvsView.vue`；`stores/envs.ts`；`api/litmus.ts:362-399`；`components/EnvDetailDrawer.vue` |
| **Models** | `internal/api/aimodels.go` | `internal/service/aimodels.go`；运行时协议在 `internal/modelgateway/` | `models.go:851-871`；`migrations/000023_*` | `views/admin/Models.vue`；`api/admin.ts`；类型 `api/types.ts:797-862` |
| **Cases** | `internal/api/cases.go`、`versions.go`、`modules.go` | `internal/service/cases.go`、`versions.go`、`modules.go` | `models.go:175-241`；`migrations/000004_*`、`000005_*` | `views/CasesView.vue`；`stores/cases.ts`；`api/litmus.ts:116-179`；`components/ModuleTreePanel.vue`、`CaseEditorDrawer.vue`、`VersionPanel.vue`、`ConflictDialog.vue` |
| **V1 Generations** | `internal/api/generations.go` | `internal/service/generation.go` | `models.go:290-433`；`migrations/000006_*`、`000024_*` | `components/GenerationWizardDialog.vue`、`GenerationListDrawer.vue`；`views/GenerationReviewView.vue`；`api/litmus.ts:181-218` |

### 5.2 各模块最值得复用的模式

- **普通项目 CRUD + 版本/树**：优先看 Cases。它有项目隔离、唯一编号、乐观锁、模块树、版本 diff/恢复和抽屉编辑器。
- **全局实体 + 多项目关联 + 秘密字段**：优先看 Envs。前端是全局列表 + 详情抽屉，后端是环境/变量/项目关联三类操作。
- **目录树 + 文档版本 + 搜索**：优先看 Knowledge。其 store 与 Cases 同构，可降低树形 UI 与状态管理成本。
- **全局管理表单 + 热重建 + 密钥掩码**：优先看 Models。`web/src/views/admin/Models.vue` 使用页面本地状态、抽屉表单和离开脏检查，不必为了单页强行增加 store。
- **复杂状态机 + 实时事件 + 人工审批**：优先看 AgentSessions，而不是把它简化成 CRUD。`CaseDesignerView.vue:104-160` 展示恢复详情、并行拉取事件/审批/草稿/文件、按 seq 去重排序、再启动 SSE 的完整过程。
- **同列表兼容新旧实体**：`SessionListView.vue:107-163` 将真实 Agent Session 与 legacy generation/code_analysis 项合并展示，适合参考兼容迁移 UI。

---

## 6. 联调、构建与部署

### 6.1 本地前后端联调

`web/vite.config.ts:8-15`：

- 前端开发端口：`5173`；
- `/api` 代理到 `http://localhost:8080`；
- 插件：`@vitejs/plugin-vue` 与 `vite-plugin-vue-devtools`；
- 构建输出 `dist`，`emptyOutDir: true`。

命令：

```bash
# 同时启动前后端，Ctrl-C 一并退出
make dev

# 或分别启动
make dev-backend     # go run ./cmd/server，:8080
make dev-frontend    # cd web && npm run dev，:5173
```

`Makefile:29-40` 是上述命令的实现。生产模式下不需要 Vite 代理，SPA 与 API 同源，由 Go 服务统一提供。

### 6.2 构建

前端脚本见 `web/package.json:7-13`：

```bash
cd web
npm ci                         # 部署/干净环境
npm run build                  # vite build
npm run test -- --run          # Vitest
npm run generate:api           # OpenAPI → schema.ts
npm run type-check             # vue-tsc --noEmit
```

根目录构建见 `Makefile:6-8,42-44`：

```bash
make build
# 等价于：
# 1. web-build：缺 node_modules 时 npm install，再 npm run build
# 2. docs-spec：复制 api/openapi.yaml 到文档站 assets
# 3. go build -o litmus ./cmd/server
```

`web/embed.go:1-11` 内嵌 `web/dist`；未构建前端时可用 placeholder 编译，但页面不可用。因此单独 `go build` 不会自动生成最新前端，需要更新 SPA 时应先执行 web build 或直接使用 `make build`。

### 6.3 `deploy/deploy.sh` 步骤

`deploy/deploy.sh:1-72` 是本地构建 + rsync + 远程 systemd 重启脚本：

1. `set -euo pipefail`，加载同目录 `deploy.env`，要求 `DEPLOY_HOST`、`DEPLOY_USER`、`DEPLOY_DIR`（`:6-13`）。
2. 设置远程备份目录、服务名 `litmus` 和 Go 构建缓存（`:15-18`）。
3. 前端：`npm ci --prefix web`，再 `npm run build --prefix web`（`:20-25`）。
4. 后端交叉编译：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$ROOT/litmus" ./cmd/server`（`:27-28`）。注意它没有调用 `make build`，因此文档站 OpenAPI 副本需要事先保持同步。
5. 远程准备：通过 SSH 创建部署、备份和 config 目录（`:30-35`）。
6. 上传：`rsync -az --delete` 同步二进制、`web/dist/`、`config.production.yaml`、`migrations/` 和 deploy 脚本（`:37-45`）。`--delete` 意味着目标对应目录应与源保持一致，不应把远程独有文件放进这些同步路径。
7. 远程发布：停止 `litmus`，备份旧二进制，替换并 chmod，按 production config 路径启动迁移，最后 `systemctl start litmus`（`:47-58`）。
8. 健康检查：请求 `/api/v1/health`（`:60-72`）。

相关文件：`deploy/litmus.service`、`deploy/config.production.yaml`、`deploy/Caddyfile`、`deploy/server-init.sh`、`deploy/backup.sh`、`deploy/README.md`。

---

## 7. 测试模式

### 7.1 后端 API 集成测试

最完整的通用 helper 在 `internal/api/auth_test.go`：

- `newTestServer(t)`（`:31-35`）返回 `(*gin.Engine, *gorm.DB)`。
- `openTestDB`（`:68-95`）使用 `filepath.Join(t.TempDir(), "test.db")` 创建每测试独立 SQLite，执行迁移、FTS、管理员、岗位和分析维度种子。
- `assembleTestServer`（`:104-136`）使用 `gin.New()`，挂载 Audit/Recovery，构造真实 service 和 `Server`，调用 `RegisterHandlersWithOptions(..., middleware.Auth(svc))`。
- `doJSON`（`:138-150`）用 `httptest.NewRequest`、`httptest.NewRecorder`、`engine.ServeHTTP` 发请求，不占用真实端口。
- `login` / `loginAdmin`（`:153-176`）通过真实 `POST /api/v1/auth/login` 获取 `litmus_session` cookie，而不是绕过认证直接塞 context。

`internal/api/projects_test.go` 提供可复用的矩阵测试思路：

- `cookieHeader`、`createUserAs`、`createProjectAs`、`createPatAs`（`:17-80`）；
- `TestProjectAccessMatrix`（`:100-209`）覆盖 admin、普通用户和 PAT scope。

复杂 V2 垂直 fixture 在 `internal/api/agents_test.go:81-228`：

- `caseDesignerAPIFixture` 创建独立 Agent engine；
- 注入 `modelgateway.Mock`、Figma stub、真实 Runner；
- 提供 `createAgent`、`createSession`、`createRun`、`dispatch` 等 helper；
- 适合测试从 HTTP → service → harness → event/SSE 的完整链路。

最小 handler 测试可参考 `internal/api/health_test.go:12-26`：`gin.TestMode` + `gin.New` + `RegisterHandlers` + `httptest`。

#### 新后端测试建议

```text
1. 优先复用 newTestServer/doJSON/loginAdmin，不新建另一套不一致的 engine。
2. 每个测试使用 t.TempDir()，避免共享 SQLite 文件。
3. 请求覆盖 cookie、PAT、identity、项目 ID 与 body/query 的真实绑定。
4. 至少包含：成功、401、403、identity 403、404、跨项目 404/403、非法参数、唯一冲突 409。
5. service 层可用 internal/service/auth_test.go:13-23 的 newTestDB 模式，直接测事务与错误，无需 HTTP。
6. SQLite 通过不代表 PostgreSQL 通过；锁、隔离、LIKE、时间和唯一冲突需真实 PG 用例。
```

### 7.2 前端 Vitest

配置：`web/vitest.config.ts:5-15`，环境为 `happy-dom`，include 为 `src/**/*.{test,spec}.ts`。因此 `.test.ts` 与 `.spec.ts` 都会被发现。

常见模式：

- **Store 单测**：`web/src/stores/auth.spec.ts:8-92`
  - `vi.mock('@/api/http')` mock API；
  - 每个测试 `setActivePinia(createPinia())`；
  - `mockResolvedValue` / `mockRejectedValue` 覆盖成功、401 和网络错误。
- **复杂视图测试**：`web/src/views/case-designer/AgentListView.spec.ts`
  - mock API 和 vue-router（`:16-38`）；
  - 手写 Element Plus stubs（`:46-144`）；
  - `createApp` + Pinia + 全局 stubs + `app.mount`（`:218-230`）；
  - 连续 Promise flush 与 `nextTick` 等异步稳定化（`:203-208`）。
- **实时事件测试**：`web/src/stores/caseDesignerEvents.spec.ts` 使用 FakeEventSource，验证事件去重、缺口重放、旧 Session 不回写、重连和组件卸载关闭。
- **导航测试**：`web/src/utils/nav.spec.ts` 测纯函数；`web/src/App.test.ts:11-91` mock router/i18n/icons/http 后挂载壳，验证 Logo 与导航失败等状态。
- **普通工具函数**：`web/src/utils/*.spec.ts` 直接以纯输入输出做表驱动测试。

运行：

```bash
cd web
npm run test -- --run
npm run type-check
npm run build
```

全量后端与前端测试可运行 `make test`（`Makefile:19-23`）；README 还列出 `go test ./... -count=1`、`go vet ./...` 和针对 modelgateway/harness/service/api/store 的 race 测试。

---

## 8. 新模块开发清单

### 8.1 后端

- [ ] 在 `api/openapi.yaml` 定义契约、权限和错误响应。
- [ ] 如需新表：新增成对 migration，并确保 SQLite/PostgreSQL 都可执行。
- [ ] 在 `internal/store/models.go` 或独立领域 model 文件添加模型、JSON 类型与 `BeforeCreate`。
- [ ] 在 `internal/service` 实现 DTO、项目/身份/scope 权限、输入校验、事务和 sentinel error。
- [ ] 在 `internal/api` 实现生成接口对应的手写 handler；保持 handler 薄。
- [ ] 在 `internal/api/server.go` 和 `cmd/server/main.go` 装配新依赖。
- [ ] 运行 `make generate`，不手改 `internal/api/gen.go`。
- [ ] 增加 API/service/store 测试，特别覆盖认证、越权、跨项目、并发与双库差异。

### 8.2 前端

- [ ] 运行 `cd web && npm run generate:api` 更新 `schema.ts`。
- [ ] 在 `web/src/api` 添加薄 API wrapper，统一走 `request/requestBlob`。
- [ ] 按共享程度添加 Pinia setup store，管理项目 ID、loading、分页与缓存。
- [ ] 新增 view 和必要的领域 component，优先复用现有抽屉/树/确认对话框模式。
- [ ] 在 `web/src/router/index.ts` 注册全局或 `/projects/:projectId/...` 路由。
- [ ] 在 `App.vue` 与 `utils/nav.ts` 接入菜单、一级模块归属、深链高亮和项目切换。
- [ ] 在 `web/src/locales/zh-CN.json` 添加文案；管理员/功能开关只控制显示，安全仍由后端保证。
- [ ] 添加 store/view/nav 测试，并执行 Vitest、type-check 和 build。

### 8.3 容易踩坑的现状约束

1. **生成物不可手改**：`internal/api/gen.go`、`web/src/api/schema.ts`、文档站 OpenAPI 副本。
2. **前后端生成是两个命令**：`make generate` 不等于 `npm run generate:api`。
3. **不要只加 vue-router 而漏导航**：还需 `App.vue` 菜单和 `SECTION_MAP`，一级模块还涉及 `utils/nav.ts`。
4. **不要只在前端做权限**：PAT scope、identity 权限和 project scope 都在后端 service 强制。
5. **不要依赖 AutoMigrate**：部署和生产启动只执行版本化 SQL migration。
6. **PostgreSQL 不是 SQLite 的透明替代**：UTC、锁、隔离级别、LIKE/ILIKE、FTS 和冲突错误均有差异。
7. **秘密字段不能原样进入 DTO/快照**：使用密文、掩码或 SHA 摘要，AgentVersion 的模型快照明确排除 API Key。
8. **Agent 事件不能只靠推送**：必须持久化 seq、处理缺口重放、断线 `after_seq` 和旧 Session 回写防护。
9. **生产构建要先构建前端**：直接 `go build` 只会嵌入当时已有的 `web/dist`。
10. **部署 rsync 带 `--delete`**：不要把远程运行数据放进被同步清空的目录。

---

## 9. 结论

Litmus V2.0 的主干是清晰的契约驱动三层架构：**OpenAPI/Gin handler → service 业务与权限 → GORM/SQL migration**。前端则围绕 **项目上下文 + 懒加载路由 + Pinia + 双层导航** 组织。普通业务模块可以高效复制 Cases、Knowledge、Envs、Models 的既有模式；V2 Agent 控制面在此基础上增加不可变版本、钉版快照、可恢复 Run/Event、审批和安全文件，是实时与状态机模块的参考实现。

后续开发最重要的约束是：契约先行、生成物不手改、权限落在 service、迁移兼容双库、秘密不进入公开 DTO，以及前端路由/导航/测试同步更新。
