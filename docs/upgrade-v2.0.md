# Litmus V2.0 升级、灰度与回滚指南

> **目标版本**：V2.0
> **日期**：2026-12-21
> **适用基线**：V1.1.0 / migration version 24
> **状态**：Task 1–20 已完成实现及本地/隔离验收；2026-12-25 发布门禁证据见第 9 节，实际生产发布环境验收与签署仍待完成
> **关联文档**：[V2.0 PRD](PRD-v2.0.md)、[V2.0 架构设计与 ADR](superpowers/specs/2026-12-21-litmus-v2-design.md)、[V2.0 总计划](superpowers/plans/2026-12-21-litmus-v2.md)

> **验证边界**：第 9 节已记录实际迁移、SQLite/PostgreSQL 备份恢复、真实 PostgreSQL 与三种真实模型协议的非 SKIP 验收结果；不声明生产备份恢复、生产灰度/指标观察/应用回退或实际环境非空 SessionFile 恢复已经签署。证据不得包含 DSN、API Key、Token、Cookie 或敏感响应正文。

## 1. 升级范围与不变量

V2.0 通过 `000025_agent_control_plane` **扩展现有数据库，而不是重建数据库**。升级不得清空、重导或改写 V1 业务历史，也不通过新产品版本号引入 `/api/v2`。

`000025` 的结构变化包括：

- 新增 `agents`、`agent_versions`、`agent_sessions`、`agent_runs`、`agent_events`、`pending_actions`、`agent_session_files` 七类控制面表。
- `agent_runs` 包含无秘密 `principal_json`、钉版 `model_runtime_snapshot`、内部审计 `credential_sha256`；`pending_actions` 包含可空 `decision_principal_json`。PrincipalRef 只含 UserID/Source/现有 Web SessionID/PATID，不含 Cookie、PAT 明文、API Key、旧 scopes 或权限快照；这些字段只进入控制面表，不新增身份/权限表。
- 为 `projects` 增加 `case_designer_enabled BOOLEAN NOT NULL DEFAULT FALSE`，所有存量项目默认关闭 Case Designer，只能由全局管理员修改，不新增项目 ACL。
- 为 `test_cases` 增加可空的 `source`、`agent_session_id`、`agent_run_id`、`origin_pending_action_id`，以及非空来源的幂等唯一约束。
- 增加事件重放、租约恢复、审批扫描和用例幂等所需的最小索引，不提前创建后续版本表或推测性索引。

升级后不进行以下操作：

- 不把 V1 生成会话、代码分析或用例批量改写成 Agent Session/Event，不回填伪造来源；Legacy 通过只读适配展示。
- 不删除旧生成向导、代码分析、历史详情、现有 REST 或 MCP 路径。
- 不创建 Worker、Runner 注册、Redis、Vault、Deployment、Evals、Skills、Memory 或 IM 表。
- 不自动开启任何项目的 Case Designer，不自动弃用旧向导。

## 2. 升级前检查

### 2.1 记录当前状态

- 记录原应用版本、二进制、migration version（应为 24）、数据库类型与版本、容量和运行参数。
- 保存脱敏配置结构，确认数据库连接、文件存储目录和 `security.encryption_key` 的实际来源。
- 记录 V1 项目、用例、生成会话、代码分析和集成配置的抽查基线，以便升级后比较。
- 确认维护窗口、灰度项目名单、回退负责人和监控入口；真实 PostgreSQL 与三种模型协议的发布验收未完成时不得扩大灰度。

### 2.2 数据库一致性备份

以下示例只说明权限与命令形态，执行时通过受保护环境变量提供路径/DSN，不能把它们写入文档或日志：

```bash
umask 077
backup_dir="$(mktemp -d "${TMPDIR:-/tmp}/litmus-v2-backup.XXXXXX")"
chmod 700 "$backup_dir"
sqlite3 "$LITMUS_TEST_SQLITE_PATH" "VACUUM INTO '$backup_dir/litmus-v2.sqlite';"
sqlite3 "$backup_dir/litmus-v2.sqlite" 'PRAGMA integrity_check;'
pg_dump "$LITMUS_TEST_POSTGRES_DSN" --file="$backup_dir/litmus-v2-pg-backup.sql"
```

`VACUUM INTO` 是示例中的一种一致性备份方式，也可使用 SQLite backup API。恢复验证还须运行 Litmus 测试 helper 对源库与恢复库逐表核对行数；PostgreSQL 恢复到独立隔离库，不能覆盖源库。

先停止或限制业务写入，再制作可恢复的一致性备份：

- **SQLite**：使用 SQLite backup API 或 `VACUUM INTO` 生成一致性备份；只有完全关闭应用和全部数据库连接后，才可一致处理数据库及 WAL/SHM。不得仅复制主数据库文件。恢复副本后执行 `PRAGMA integrity_check`，结果必须全部为 `ok`，并对备份时存在的全部表逐表核对源库/恢复库行数；V1 表必须核对，已有控制面表同样核对。
- **PostgreSQL**：使用 `pg_dump` 或既有灾备流程生成一致性备份，覆盖全部 Litmus 表和 migration 版本状态。备份目录必须先 `umask 077`，再使用 `mktemp -d` 创建并保持 0700；备份文件继承受限权限，禁止使用公开 `/tmp` 固定文件或目录。恢复到隔离数据库后逐表核对行数。
- 在独立环境至少验证一次备份可读取、可恢复，并记录备份时间、原应用版本、数据库版本、恢复点、integrity_check 和行数核对结果。
- 为 V2 的 `agent_events`、上下文快照和文件元数据预留数据库、WAL/日志与备份容量。

### 2.3 密钥与文件备份

- 备份升级时实际生效的 `security.encryption_key`，与数据库备份成套、离线、受限保存。V2 的环境快照仍含密文，丢失或错配密钥会导致无法解密。
- 升级期间不要顺手轮换 `security.encryption_key`；V2.0 不包含密文重加密迁移。
- 已启用并产生 SessionFile 后，备份还须覆盖 `data/agent-session-files`。磁盘文件名与数据库元数据相互关联，只备份其中一侧不足以完整恢复。
- 密钥、DSN 和 Token 不得写入工单、聊天、普通日志、浏览器 trace 或公开仓库。

## 3. 执行 000025 升级

1. 确认第 2 节备份和恢复验证完成，保持原 `security.encryption_key` 不变；PostgreSQL 部署同时确认应用与验收进程设置 `TZ=UTC`，否则连接前会明确失败。
2. 部署兼容 V2.0 的应用并启动，由现有 `store.Migrate` 按顺序应用尚未执行的 `000025_agent_control_plane.up.sql`；不要手工跳号或重建 schema。
3. 检查启动日志和 migration 状态，确认版本到达 **25** 且没有失败或 dirty。
4. 核对七类控制面表、项目开关、TestCase 四个可空来源列和唯一约束均存在。
5. 核对所有存量项目 `case_designer_enabled=false`，历史 TestCase 来源列保持 NULL，V1 表行数与抽查内容无异常变化。
6. 在默认关闭状态完成登录、项目/用例、旧生成向导、代码分析、REST 与 MCP 冒烟后，才进入项目灰度。

`000025` 只负责结构与约束，不负责把历史生成数据转换为事件。迁移失败时停止启动/灰度，依据备份和迁移日志定位，不要盲目重复 down/up 或删除 dirty 标记。

## 4. 项目灰度与旧入口并行

### 4.1 灰度步骤

1. 选择权限、模型和备份均已核验的项目，先由全局管理员单独开启 `case_designer_enabled`；项目成员制 ACL 不在本期引入。
2. 由具备 `cases:write` 与当前身份权限的用户建设受控 AgentVersion，确认模型 API Key、Figma Token、环境值、PrincipalRef 内部字段和 credential SHA 未出现在公开 API、事件或界面中。
3. 用无业务副作用的 dry-run 验证模型循环和只读工具，再验证计划审批、逐条用例审批、追问、超时、取消、SSE 重连和上传/下载。特别验证 approved 未执行动作不会被 dispatcher 直接执行，取消/追问将其 superseded、超时将其 expired，终态 Run 不恢复动作。
4. 观察第 7 节指标和 V1 回归结果，确认稳定后再逐项目扩大范围；不得直接全局默认开启。
5. 每次扩大范围前保留当前应用、数据库和文件备份恢复点，并明确该批项目的回退方式。

### 4.2 新旧入口行为

- 开关开启时，新 Case Designer 入口与原 generations/代码分析入口并存，Legacy 条目跳回旧详情且只读。
- 开关关闭时，只阻止新建 Agent Session/Run，并隐藏或禁用新入口和新建动作；既有 V2 Session、事件和用例来源继续只读可查。
- 关闭项目开关不影响 V1 生成向导、代码分析、历史详情、项目权限、REST 或 MCP。
- 关闭开关本身不表示删除 V2 数据，也不应被当作破坏性 down migration。已有活跃 Run 应由全局管理员按运行手册显式取消或等待终态，取消会同时关闭 pending 和 approved 未执行动作；确认无继续业务写入后再回退应用。
- 旧向导弃用不由本次升级自动触发。只有连续两个发布周期满足经评审的采用阈值，并结合留存与人工评审后，才可另起弃用公告和迁移计划。

## 5. 上线后验证清单

### 5.1 数据与 V1 兼容

- [ ] migration version 为 25，非 dirty；七类控制面表和必要约束完整。
- [ ] 存量项目开关均为 false，除非已被明确列入灰度；历史 TestCase 来源列仍为 NULL。
- [ ] 旧项目、模块、用例、计划、缺陷、知识库、生成会话和代码分析可读取。
- [ ] 旧生成、代码分析、REST 与 MCP 聚焦回归通过；Legacy 详情不创建 Agent Event 或修改 V1 行。
- [ ] 数据库与 `security.encryption_key` 备份可恢复，产生文件后磁盘备份也可恢复；SQLite 副本 integrity_check 全为 ok，源库/恢复库行数一致，PostgreSQL 备份目录为 0700。

### 5.2 V2 控制面

- [ ] 发布 Agent v2 后，旧 Session 的 v1、环境快照与 SHA 不变，敏感值不回显；V1 模型定义仍可原地更新。
- [ ] 两个 Run 之间更新 registry 协议/Base URL/模型名后，旧 Session 的 model_runtime_snapshot 不变；轮换 Key 后新 Run 使用当前 Key 且 credential_sha256 更新，秘密和 SHA 不进入公开响应。模型停用只阻止新 Session，既有 Session 可运行且全局管理员可取消。
- [ ] PRD/Figma 在首个成功快照后跨 Run 只读取一次；知识检索每次按当前项目、knowledge:read 和当前身份权限校验，不依赖项目 ACL 或旧 scopes。
- [ ] Run 只保存无秘密 PrincipalRef；每次工具/决策/恢复均通过 IdentityResolver 重新检查用户、Web Session/PAT 和当前权限。Run 工具使用原请求者，决策使用审批者，业务执行同时复查双方。
- [ ] PAT 撤销后重启再恢复 approved action 被拒绝且零业务写入；Web Session 撤销/过期、用户停用、scope/身份权限收窄同样生效。
- [ ] 无计划直接 create_case 只有 tool.failed 且零 PendingAction；逐条审批决策不写业务，独立执行事务只执行原 revision/SHA，并同时复查原请求者与审批者。
- [ ] 执行事务按 Run→PendingAction 加锁并联合验证 approved、Run 活跃、未取消、fencing/lease 有效；dispatcher 扫描不等于可执行，条件失败零业务写入。
- [ ] 取消和追问把 pending 与 approved 未执行动作都 superseded，超时把二者都 expired；迟到审批不能执行，终态 Run 不恢复动作，重复扫描不重复发事件。
- [ ] SSE 从最后 seq 重放，重复/缺口可对账，浏览器断开不取消 Run。
- [ ] dry-run 前后 `test_cases`、写类 PendingAction、业务产物和外部副作用计数不变。
- [ ] 合法上传可鉴权下载，跨项目、伪造 MIME 和超限文件被拒绝；文件名含 `/`、`\\`、`..`、绝对路径或 filepath.Base 不一致均 400，元数据不变且磁盘零文件。

### 5.3 强制发布门禁

- [x] PostgreSQL 专用空库完成 `000025` up、并发事件、竞争审批、approved 未执行动作行锁、取消/超时/追问关闭、租约/fencing、PAT 撤销重启恢复、V1 数据保留与空 V2 数据 down 演练；2026-12-25 在 PostgreSQL 16.16、`TZ=UTC` 下实际 **PASS 且非 SKIP**。
- [x] OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 分别完成真实 text → tool_call → tool_result → usage 测试；2026-12-25 三组均实际 **PASS 且非 SKIP**。
- [x] `go test ./...`、目标包 race、`go vet`、前端测试/构建、Playwright、OpenAPI/类型生成一致性与依赖安全门禁全部通过；2026-12-24 完整基线与 2026-12-25 Go/Store race 回归记录见第 9 节。
- [x] 真实模型、PostgreSQL 或 V1 回归失败时已停止发布并修复后重验；Mock/httptest/page.route 结果未被用来替代真实门禁。
- [x] 实际证据已追加到第 9 节，且不含 DSN、密钥、Cookie 或敏感响应。

## 6. 回滚策略

### 6.1 首选：按项目关闭开关

发现 Case Designer 异常时，优先停止扩大灰度并关闭受影响项目的 `case_designer_enabled`：

1. 记录受影响项目、活跃 Run、最近 Event seq 和异常指标。
2. 显式取消或等待活跃 Run 到达终态，确认审批和业务写入已停止。
3. 关闭项目开关，阻止新 Agent Session/Run，保留历史只读和来源审计。
4. 验证旧生成向导、代码分析和既有 API 恢复为唯一新生成入口，旧功能无需数据迁移。
5. 保留 V2 表、事件、文件和 TestCase 来源用于定位；不要为了“回滚界面”删除数据。

### 6.2 应用回退：保留扩展 schema

若需回退应用版本，应先在隔离环境验证旧应用能兼容 version 25 的新增表和可空列，再于维护窗口回退二进制：

- 回退前再次备份当前数据库、`security.encryption_key` 和 `data/agent-session-files`，不能只依赖升级前备份。
- 所有项目保持 Case Designer 关闭，并确认无活跃 Run 或写审批继续执行。
- 默认保留 `000025` 的扩展 schema、事件与来源列，让旧应用只服务 V1；不得因为有 V2 数据而执行 destructive down。
- 回退后验证 V1 登录、生成、代码分析、项目/用例和 MCP；若旧应用无法兼容扩展 schema，停止启动并按灾难恢复流程处理，不要临场重建数据库。

### 6.3 仅限空 V2 演练库：down 到 24

`000025_agent_control_plane.down.sql` 会删除七类控制面表、项目开关以及 TestCase 来源列，因此只允许在**没有任何需保留 V2 数据的专用演练库**验证：

1. 确认演练库不含需保留的 Agent、Session、Run、Event、PendingAction、SessionFile 或 Agent 来源用例。
2. 使用与 Litmus 版本化迁移兼容的工具执行 down，并确保 migration 状态一致登记为 **24、非 dirty**；手工执行 SQL 不会自动维护版本表。
3. 验证 V1 表和抽查数据仍在，再重新执行 up 到 25，验证恢复路径。
4. 将演练命令和结果写入第 9 节，不把演练成功描述为生产可无损失 down。

**已有 V2 业务数据时禁止 destructive down。** 如必须恢复到升级前状态，只能评估“恢复升级前一致性备份 + 配套旧应用 + 原密钥”的灾难恢复方案。该方案会丢失恢复点之后的业务变更，必须明确恢复点、获得业务确认，并另行导出或制定补录方案；不得承诺无数据损失。

## 7. 监控、告警与排障

### 7.1 必备指标

| 维度 | 指标 | 主要用途 |
| --- | --- | --- |
| Run | 活跃 Run、状态分布、执行时延、租约过期恢复数 | 识别堆积、恢复风暴和灰度异常 |
| fencing | stale fencing 拒绝数、竞争 Claim 结果 | 识别旧执行者或重复调度 |
| Event | 事件追加失败数、`last_seq`/Event 一致性、seq 缺口 | 识别事务或重放异常 |
| SSE | 当前连接、重连、订阅溢出、缺口重放次数 | 识别代理缓冲、连接资源和客户端恢复问题 |
| Approval | pending/approved/expired/superseded 数量、等待时长、冲突数、approved 未执行调度/拒绝数 | 识别审批积压、超时、revision 竞争和非法恢复 |
| Identity | Resolve 失败、Web Session/PAT 撤销拦截、原请求者/审批者权限复查失败 | 识别异步身份失效和撤权后的执行尝试 |
| 工具与幂等 | 工具失败/重试、幂等命中、重复副作用拦截 | 识别崩溃重试与业务写入异常 |
| Model | 三协议错误率/时延、输入输出 token、预算耗尽 | 识别上游协议、配额和上下文膨胀问题 |
| SQLite | busy/locked、WAL 与数据库容量 | 识别单写者阻塞和容量风险 |
| 文件与备份 | 上传/下载失败、存储容量、孤儿临时文件、备份结果 | 识别磁盘、安全和可恢复性问题 |
| V1 | 旧生成/代码分析成功率、时延和错误分类 | 确认灰度未影响旧入口 |

### 7.2 日志与处置边界

- 结构化日志字段使用 `session_id`、`run_id`、`attempt`、`fencing_token`、`event_seq`、`tool`、`revision`、`dry_run`、`latency_ms`、`usage`、`error_class`。
- 不记录 API Key、环境值/密文、credential_sha256、Figma Token、DSN、Cookie、完整敏感参数或完整敏感模型响应；PrincipalRef 仅在受控存储和必要排障中使用，不进入公开响应。
- 灰度期间按项目比较上述指标和 V1 基线；出现事件/投影不一致、stale writer 成功写入、重复用例、秘密泄露或旧入口回归时立即停止扩大灰度并回退。
- PostgreSQL 是高并发发布验收对象；SQLite busy 持续增长时不得通过隐藏错误或无限重试掩盖问题。
- 任何排障导出都应最小化字段并脱敏，不能把完整 Event payload 或审批参数默认复制到公共问题单。

## 8. 发布与回退检查顺序

1. 完整本地质量门禁、生成物一致性、race、前端与浏览器测试通过。
2. 真实 PostgreSQL 和三种真实模型实际 PASS 且非 SKIP。
3. 数据库、密钥与文件备份完成，恢复和空 V2 演练库 down/up 已验证。
4. 默认关闭升级，完成 V1 冒烟，再逐项目开启并观察指标。
5. 异常时先关闭项目开关，再按需要回退应用；已有 V2 数据不执行 destructive down。
6. 发布证据、灰度范围、回退结论和遗留风险全部记录后，方可宣布完成。

## 9. Task 20 实际验收证据

本节由 Task 20 填写实际结果，不得预先标记通过。至少记录：

- 本地质量门禁、race、前端、Playwright 与依赖安全检查的命令和结果。
- PostgreSQL 专用库的 migration/up/down、并发事件、审批、approved 未执行动作、身份撤销恢复和 fencing 结果，明确非 SKIP。
- 三种真实模型协议的命令、时间和非 SKIP 结果，以及两个 Run 间模型更新/Key 轮换的钉版测试，不记录连接配置或秘密。
- 数据库/文件/密钥备份位置、备份目录权限、SQLite integrity_check、源库/恢复库行数核对、空 V2 演练库 down 到 24 并重新 up 到 25 的结论。
- 灰度项目范围、监控观察、V1 回归和项目开关/应用回退演练结论。

### 9.1 2026-12-24 本地实测

执行目录为 V2.0 工作树，基线为 Task 20 指定的 `7153434`。以下均为实际命令结果，不使用历史计划作为证据。

| 命令/检查 | 实际结果 |
| --- | --- |
| `make generate && make docs-spec-check && go test ./... -count=1 && go vet ./...` | **PASS**；Go 全包测试与 vet 成功。其中新增 PostgreSQL 和三项 live 测试因未配置专用环境而 **SKIP**，不代表外部验收通过。 |
| `go test -race ./internal/modelgateway ./internal/harness ./internal/service ./internal/api -count=1 -timeout=20m` | **PASS**；四包均成功，退出码 0。`modelgateway=4.080s`、`harness=106.096s`、`service=216.454s`、`api=754.177s`，整项墙钟时间 `756.71s`。`-timeout=20m` 是慢套件的明确硬上限；原命令不带该参数时 Go 默认单包 10 分钟上限不足以完成本次 API 套件，故不标记无参数原命令为 PASS。 |
| `cd web && npm run generate:api && npm run test -- --run && npm run build && npm audit --audit-level=high` | **PASS**；21 个测试文件、188 个测试通过，生产构建成功，审计报告 `found 0 vulnerabilities`。 |
| `cd e2e && npm ci && npx playwright install --with-deps chromium && npm test && npm audit --audit-level=high` | **PASS**；Chromium 7 个 Playwright 测试通过，安装与审计成功，审计报告 `found 0 vulnerabilities`。 |
| `git diff --exit-code -- internal/api/gen.go internal/docssite/assets/openapi.yaml web/src/api/schema.ts` | **PASS**；指定生成物无漂移。 |

race 超时诊断使用工作区外日志和独立硬超时：90 秒、9 分钟、12 分钟三次堆栈都显示测试持续推进，超时点当前测试分别只运行约 1 秒、1 秒、4 秒，工作 goroutine 均为 **runnable**，位于共用测试初始化的默认成本 bcrypt，而非锁等待；三个超时点对应的 `TestAIModelAPICRDAndMaskedSecrets`、`TestGitlabLastWriteWins` 及当前知识库路径没有证据表明发生死锁，其中前两个单测以 race 独立运行分别 **PASS**。随后按完整清单的 137 个顶层 API 测试精确分片为 37/39/27/34，四片均 `go test -race ./internal/api -count=1 -timeout=10m` **PASS**，包内耗时分别为 `141.215s`、`267.825s`、`178.165s`、`211.021s`，合计 `798.226s`。最终上述完整四包组合也 **PASS**，所以根因是 race 下 137 个顺序顶层测试的累计初始化/矩阵测试耗时超过默认 10 分钟，不是 Task 20 新增的竞态或死锁；没有修改既有 API 代码或测试。

### 9.2 SQLite 备份恢复与空 V2 演练库实测

本次使用 `umask 077` 和 `mktemp` 语义的隔离临时目录，实测目录权限为 `0700`；只创建合成测试数据，不触碰开发或生产数据库，不记录绝对数据路径。测试库通过真实迁移 SQL 到达版本 `25`（`dirty=0`），写入 V1 项目、模块、正式用例及版本，以及 Agent、AgentVersion、Session、Run、PendingAction、Event 控制面行。没有启动应用进程；备份前明确关闭全部数据库连接，停机检查 `PRAGMA wal_checkpoint(TRUNCATE)` 返回 `0|0|0`。

通过 SQLite CLI 的 `VACUUM INTO` 生成独立备份，再复制该完整备份为独立恢复库；没有分别复制主库、WAL、SHM。实测结果：

- 备份库和恢复库的 `PRAGMA integrity_check` 均为 `ok`。
- 源库和恢复库逐表核对共 **40 张表**；按表名排序的 `table|row_count` 清单逐字一致，SHA-256 均为 `251ce5cd9613b8cad029c7ae799145a3b45306f0f2c770dbbc1af2c904fe26fb`。
- 恢复库中 `projects=1`、`modules=1`、`test_cases=1`、`test_case_versions=1`；`agents/agent_versions/agent_sessions/agent_runs/pending_actions/agent_events` 各为 `1`，`agent_session_files=0`，均与源库一致。
- 在另一专用 **V2 数据为空**、仅含 V1 样本的 SQLite 演练库中，实际执行 `000025_agent_control_plane.down.sql` 并将版本状态登记为 **24、非 dirty**；七类控制面表均删除，V1 表存在且逐表行数不变。随后仅重放 `000025` up 到 **25、非 dirty**，V1 行数仍不变，历史用例来源列均为 NULL，存量项目开关仍为 false。
- `go test ./internal/store -run '^(TestMigrateSQLite|TestAgentControlPlaneMigration)$' -count=1 -v` **PASS**，覆盖真实 Store 迁移、V1 来源保持 NULL 和空 V2 down。

**回滚结论**：该隔离 SQLite 样本的一致性备份、独立恢复完整性、逐表保留及空 V2 down/up **PASS**。临时数据已在核验后删除；这不是任何生产实例已备份或已恢复的证明，应用停机/重启、实际备份替换和生产恢复仍须按发布环境单独验收。

2026-12-24 的 PostgreSQL 工具缺失状态仅适用于当时。2026-12-25 已安装隔离 PostgreSQL 16.16 并完成真实门禁、备份恢复，实际结果见 §9.3 和 §9.4；SQLite PASS 未被用作 PostgreSQL 证据。

### 9.3 专用 PostgreSQL 与真实协议发布门禁

新增测试均走生产 Store/Service/Runner/Gateway 路径，不输出 DSN、Base URL、模型名或密钥。无配置时可编译并 SKIP；显式 require 开关缺少任一组配置会非零失败。本地已实测四个 require 开关在**缺少对应配置时**均会失败关闭，因此不会出现“SKIP 被当作发布 PASS”。

| 门禁 | 本地实际状态 | 专用环境执行入口 |
| --- | --- | --- |
| PostgreSQL | **PASS（2026-12-25，非 SKIP）**；PostgreSQL 16.16 专用空库，`TZ=UTC`，整项及 10 个子测试全部通过 | 配置 `LITMUS_TEST_POSTGRES_DSN` 和专用空库确认 `LITMUS_TEST_POSTGRES_DEDICATED=1` 后，以 `TZ=UTC LITMUS_REQUIRE_POSTGRES=1 go test ./internal/store -run '^TestAgentPostgresReleaseGate$' -count=1 -v` 执行 |
| OpenAI Chat | **PASS（2026-12-25，非 SKIP）**；两轮真实请求完成，测试体 `9.42s` | 配置 `LITMUS_LIVE_OPENAI_CHAT_{BASE_URL,API_KEY,MODEL}`，以 `LITMUS_REQUIRE_LIVE_OPENAI_CHAT=1 go test ./internal/modelgateway -run '^TestLiveOpenAIChat$' -count=1 -v` 执行 |
| OpenAI Responses | **PASS（2026-12-25，非 SKIP）**；两轮真实请求完成，测试体 `5.60s` | 配置 `LITMUS_LIVE_OPENAI_RESPONSES_{BASE_URL,API_KEY,MODEL}`，以 `LITMUS_REQUIRE_LIVE_OPENAI_RESPONSES=1 go test ./internal/modelgateway -run '^TestLiveOpenAIResponses$' -count=1 -v` 执行 |
| Anthropic Messages | **PASS（2026-12-25，非 SKIP）**；两轮真实请求完成，测试体 `5.63s` | 配置 `LITMUS_LIVE_ANTHROPIC_{BASE_URL,API_KEY,MODEL}`，以 `LITMUS_REQUIRE_LIVE_ANTHROPIC=1 go test ./internal/modelgateway -run '^TestLiveAnthropic$' -count=1 -v` 执行 |

PostgreSQL 测试在非空 `public` schema 上拒绝运行，结束后清理专用库对象。其覆盖生产 up 到 25、内嵌 `000025 down.sql` 与版本表同事务回到 24、V1 行数保留、16 并发 Event、竞争审批、租约接管/fencing、取消/超时/追问关闭 pending+approved、Run 先于 PendingAction 的真实行锁等待、条件变化零业务写入、PAT 撤销后的新 Runner 恢复拒绝，以及终态 Run 不恢复动作。上述覆盖已于 2026-12-25 在 PostgreSQL 16.16 专用空库以 `TZ=UTC` 实际执行，整项及全部子测试 **PASS 且非 SKIP**。首次在本机 `Asia/Shanghai` 时区执行时，超时关闭和过期租约恢复两个子测试实际 **FAIL**；仅用 `TZ=UTC` 的对照执行全部通过，定位为无时区 `TIMESTAMP` 的往返比较偏移。随后按已批准设计在 `store.Open` 增加连接前 UTC fail-fast，新增非 UTC 回归测试并验证 RED→GREEN，再重跑完整门禁通过；初始失败未被记为 PASS。

三组 live 测试分别要求真实 `text → tool_call → tool_result → usage`：首轮 `ToolChoice=required`，第二轮回送相同 `ToolCallID`，检查非空 ToolCallID、ToolResult 回执、最终文本以及两轮非零 `TotalTokens`。只有对应命令退出码为 0 且输出无 `SKIP`/`FAIL`，才能把该组改记为 PASS。

2026-12-25 已使用同一大模型服务账号及三端共同可用的统一模型逐组实际执行，三组均为 **PASS、非 SKIP、非 Mock**：OpenAI Chat `9.42s`、OpenAI Responses `5.60s`、Anthropic Messages `5.63s`。每组均完成文本先行、一次真实工具调用、相同 ToolCallID 的 ToolResult 回送、最终回执文本及两轮非零 input/output/total usage。提供方、Base URL、模型名和 Key 不写入本文；临时 Key 文件权限为 0600，测试后已删除，仓库与证据中不保存凭据。

本地 SQLite migration/API 自动化与 2026-12-25 隔离真实服务演练共同覆盖默认关闭、全局管理员逐项目开启、禁用后拒绝写路径及空 V2 down/up；隔离实测见 §9.4。生产灰度项目范围、生产指标观察、应用回退和生产数据检查仍须在实际发布环境签署，已有任何 V2 数据时仍禁止 destructive down。

### 9.4 2026-12-25 PostgreSQL 备份恢复与隔离真实服务灰度实测

本次使用 PostgreSQL 16.16 的独立临时实例，仅监听受限 Unix socket，不开放 TCP；应用和测试进程均为 `TZ=UTC`。真实 `server` 进程连接独立应用数据库，启动自动迁移到 **25、非 dirty**，七类控制面表齐全。全部数据均为合成验收数据，不触碰开发或生产实例，证据不记录 DSN、Cookie、API Key、模型响应正文或临时绝对路径。

**真实服务灰度与回退**：

- 两个项目创建时 `case_designer_enabled=false`；开启灰度项目后，对照项目仍保持 false。灰度项目关闭时，使用已创建的合法 Agent 新建 Session 返回 **409**；重新开启后 Session 创建为 **201**、dry-run Run 创建为 **202**。
- Run 通过真实 server、模型注册表、Gateway 和本地受控 OpenAI Chat SSE fixture 到达 `succeeded`，Session 为 `completed`，输入/输出 token 为 **16/2**。该 fixture 只证明灰度流程与真实 HTTP/Runner/Event 链路，**不计为三协议真实模型门禁**。
- 持久事件共 **6** 个，依次为 `run.created`、`message.user`、`run.started`、`session.context_ready`、`assistant.message`、`run.succeeded`，seq 为 **1–6**；`after_seq=6` 重放无重复，真实 SSE 连接也按 id 1–6 收到终态事件。dry-run 后 Agent 来源用例为 **0**。
- 终态后关闭项目开关，新 Session 和新 Run 均返回 **409**；历史 Session、事件列表和 SSE 仍可只读，V1 用例读取为 **200**，新 V1 模块和用例仍创建为 **201**。备份前活跃 Run 为 **0**、两个项目开关均为 false。
- 此结果是**单项目灰度 + 对照项目的隔离演练**，不是生产灰度、生产指标观察或生产应用回退已完成的证明。

**非空备份、独立恢复与配套密钥**：

- 停止应用和 fixture 后，确认源库没有其他客户端连接；使用 `umask 077`、专用 `mktemp` 目录和 `pg_dump` 生成一致性 plain SQL 备份。实测备份目录为 **0700**，最终 SQL 备份与配套合成加密密钥文件均为 **0600**；脱敏相对位置为 `backup/pg.bySgBw`，SQL SHA-256 为 `b58b82cc455ffcd5d5bb89777a3433168f6b10175538e1a10fd2d736e3a46ea1`。
- 备份恢复到独立 PostgreSQL 数据库，恢复库 migration 为 **25、非 dirty**。源库/恢复库按表名排序逐表核对共 **40 张表**，`table|row_count` 清单逐字一致，SHA-256 均为 `3a41a1889e384de291f8d253ad2925a585cfb789a7ca1b777a3f520833230227`。其中 `projects=2`、`modules=2`、`test_cases=2`、`test_case_versions=2`，`agents/agent_versions/agent_sessions/agent_runs` 各为 **1**，`agent_events=6`，`pending_actions=0`、`agent_session_files=0`，源库与恢复库一致。
- 使用恢复库和配套密钥重新启动真实应用后，健康检查、登录、模型列表解密与脱敏、V1 用例、历史 Session/Event 和项目关闭状态读取均 **PASS**；公开模型响应不含 fixture Key。
- 本次没有产生 SessionFile，故 `data/agent-session-files` 为 **0 个文件**；磁盘文件备份/恢复为 **N/A（未产生文件）**，不宣称已验证非空文件恢复。

**本节结论**：隔离 PostgreSQL 非空备份、独立恢复、逐表保留、配套密钥及应用只读冒烟 **PASS**；真实服务默认关闭、逐项目开关、Run/Event/SSE 观测、项目开关回退和 V1 冒烟 **PASS**。生产备份恢复、生产灰度与非空 SessionFile 恢复仍须按实际环境验收。

本次代码与证据变更后，`make generate && make docs-spec-check && go test ./... -count=1 && go vet ./...` **PASS**，`go test -race ./internal/store -count=1 -timeout=10m` **PASS**（包内 `9.486s`），指定 OpenAPI/类型生成物 diff 为零。UTC 修复的独立规格审查为 **PASS**，独立代码质量审查为 **APPROVED**。

**发布结论：BLOCKED（仅剩实际发布环境验收与签署）。** PostgreSQL 专用库门禁、三组真实协议门禁、本地隔离备份恢复及真实服务灰度/回退均已 **PASS 且非 SKIP**；外部模型协议不再是阻塞项。生产备份恢复、生产灰度/指标观察/应用回退，以及实际环境非空 SessionFile 恢复或明确的零文件 N/A 尚未签署，因此仍不得宣布完整 V2.0 生产发布验收完成。
