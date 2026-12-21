# Litmus V2.0 架构设计与 ADR

- 日期：2026-12-21
- 状态：Task 1 设计基线
- 范围：V2.0 / Task 1–20
- 关联文档：[V2.0 PRD](../../PRD-v2.0.md)、[V2.0 总计划](../plans/2026-12-21-litmus-v2.md)、[V2.0 升级指南](../../upgrade-v2.0.md)

## 1. 设计目标与约束

V2.0 在现有 Litmus 单进程服务内增加 Case Designer 控制面，目标是在不重写 V1 的前提下提供不可变版本、钉版 Session、可恢复 Run、持久事件、人工审批、安全文件和项目灰度。

不可变约束如下：

1. 产品版本不映射 API 版本；新增端点全部进入 `/api/v1`，禁止 `/api/v2`。
2. 所有 REST 路径和 schema 由 Task 2 的 `api/openapi.yaml` 冻结，Go 与 TypeScript 类型从该文件生成。
3. V2.0 只交付 Case Designer；不迁移或删除 V1 历史，不提前实现 Worker、Redis、Evals、Skills、Memory 或 Multi-Agent。
4. Mockups 仅是视觉 Token 基线，Prototype 仅是交互参考；业务状态、权限和字段分别以服务状态机与 OpenAPI 为准。
5. SQLite 用于兼容与聚焦测试，真实 PostgreSQL 和三种真实模型协议是发布门禁，Mock 通过不代表可发布。

## 2. 控制面概览

| 对象 | 职责 | 关键边界 |
| --- | --- | --- |
| Agent / AgentVersion | 定义 Case Designer 及其不可变配置版本 | 发布只新增版本；版本保存 prompt、模型非敏感快照、工具策略与预算 |
| AgentSession | 持久业务会话与钉版边界 | 固定 AgentVersion、环境密文快照、输入与 PRD/Figma 上下文快照 |
| AgentRun | 一次用户输入或追问的执行 | 独立 attempt、dry-run、原请求者 `principal_json`、钉版 `model_runtime_snapshot`、审计用 `credential_sha256`、租约、fencing、取消和用量 |
| AgentEvent | 已提交语义事件与有序重放日志 | `(session_id, seq)` 唯一；与投影同事务；提交后才发布 |
| PendingAction | 计划/用例写工具的待决快照 | 规范化参数、SHA-256、revision、到期时间、审批者 `decision_principal_json`；决策不接受替换参数 |
| AgentSessionFile | 上传、上下文和产物元数据 | 服务端磁盘名、鉴权下载、大小/MIME/SHA 校验；dry-run 无业务产物 |
| TestCase 来源列 | 连接正式用例与控制面 | `origin_pending_action_id` 唯一支持幂等，旧行四列保持 NULL |

事件和状态写入沿同一领域事务完成。实时 token delta 不属于持久事件；SSE 只是已提交 Event 的传输与重放视图，不是状态真源。进程内 Harness 独占模型—工具循环，审批等待期间不依赖驻留内存，重启后由数据库状态恢复。新增身份/模型运行时字段只落在上述控制面表，不新增表，也不向 V1 用户、PAT 或项目表添加 V2 专有字段。

## 3. ADR-01：AgentVersion 不可变

- **状态**：Accepted
- **对应 Task**：4、5、17、19

### 背景

如果编辑 Agent 会原地改变历史配置，旧 Session 的 prompt、模型、工具和预算将不可解释，审批快照也无法重放核对。

### 决策

- 创建 Agent 时同事务写入 v1；发布时锁 Agent，以 `latest_version + 1` 插入新行，版本冲突返回 409。
- 已发布 AgentVersion 不提供更新或删除路径。Session 创建时固定 `agent_version_id`，后续 Run 继承同一版本。
- 版本包含 system prompt、模型引用与非敏感快照、规范化 tool policies、步数/token 预算和审批超时。不可变对象是 AgentVersion，不是 V1 模型 registry；模型定义仍可按 V1 能力原地更新。
- 被 AgentVersion 引用的模型不可删除；新版本发布后，旧版本和旧 Session 保持原字节与原引用。模型停用只阻止新 Session，既有钉版 Session 可运行，但全局管理员可取消其活跃 Run。

### 后果

可重复核对历史行为，但配置修正必须发布新版本。UI 只能编辑待发布输入，已钉版面板只读；不得为“方便修改”增加原地更新后门。

## 4. ADR-02：Session 与 Run 分离

- **状态**：Accepted
- **对应 Task**：5、7、12、15–18

### 背景

会话身份、长期钉版上下文与一次模型执行的生命周期不同。把二者合并会使追问、重试、取消和完成状态互相覆盖。

### 决策

- Session 保存项目、创建者、AgentVersion、环境快照、输入、上下文快照、当前投影和 `last_seq`。
- Run 保存单次输入、attempt、dry-run、状态、租约、fencing、取消意图、错误与 token 用量，并持久化原请求者无秘密 `principal_json`、实际钉版 `model_runtime_snapshot` 和当前凭据密文 SHA `credential_sha256`。
- 新用户消息创建新 Run；追问通过 `revision_of_action_id` 建立谱系，并把旧 Run 的 pending 与 approved 未执行 action 一并 superseded。`completed` 是 Session 最近执行投影，不是永久终态；终态 Run 不得恢复任何 action。
- Cancel 先按 Run→PendingAction 锁顺序持久化 `cancel_requested`、事件和 cancelling 投影，并将 pending 与 approved 未执行 action 一并 superseded，再通知本地 Runner；进程重启仍能发现取消意图。
- PRD/Figma 快照属于 Session，首个 Run 原子固化，后续 Run 只读；外部网络读取不进入数据库事务。

### 后果

Session 可跨多次执行保持稳定上下文，Run 可独立恢复和审计。实现不得以“最新一条消息”替代 Run，也不得让浏览器断连隐式删除 Session 或取消执行。

## 5. ADR-03：持久事件 + 同事务投影，而非纯 Event Sourcing

- **状态**：Accepted
- **对应 Task**：6、7、11、12、14–16、18

### 背景

纯 Event Sourcing 会让每次权限判断、审批竞争和当前状态读取都依赖事件重放，增加与现有关系型领域服务组合的事务复杂度；只写当前状态又会丢失审计与断线恢复能力。

### 决策

- Run、Session、PendingAction 等关系行是当前状态投影和事务判断依据；AgentEvent 是有序、持久的语义事实日志。
- `EventService.Append(tx, input)` 只接受调用方事务：锁/条件更新 Session，令 `last_seq + 1`，插入唯一 `(session_id, seq)` Event，并在同一事务更新明确指定的 Run/Session 投影。
- 任一写入失败则 Event、seq 与投影整体回滚；事务提交成功后才调用 `PublishCommitted`。Broker 有界，订阅溢出时断开并由客户端重放，不丢数据库事实。
- `assistant.delta` 可实时发送但不写 Event、不占 seq；完整 assistant 消息、工具结果、审批、计划和状态迁移必须持久化。
- SSE 的 `id` 为 seq，`after_seq` 优先于 `Last-Event-ID`；先建立有界实时订阅再重放，按 seq 合并去重，缺口通过 JSON Replay 修复。

### 后果

当前状态查询和并发控制保持简单，同时获得可恢复事件流。任何业务资产和审批写入都不能先提交投影、后补 Event；SSE 不能成为未提交状态的发布通道。

## 6. ADR-04：模型非敏感配置与环境密文钉版

- **状态**：Accepted
- **对应 Task**：4、5、9、12、15、17

### 背景

历史 Session 需要知道执行时采用的协议、模型和环境定义，但把秘密复制进版本、事件或 API 会扩大泄露面。

### 决策

- AgentVersion 的模型快照只包含协议、上游模型名、Base URL、温度和显示名等非敏感配置；API Key 继续只存在 `ai_models.api_key_ciphertext`，不得进入快照、Event、SSE 或日志。AgentVersion 不可变不禁止 V1 模型定义原地更新。
- Session 钉版该非敏感快照。每个 Run 以 Session 快照为 `model_runtime_snapshot` 构造 Gateway，同时从被引用模型读取当前解密凭据，并记录当前 `api_key_ciphertext` 的 SHA-256 为 `credential_sha256`；该 SHA 只用于审计，不进入公开 API、Event、SSE 或日志。
- 两个 Run 之间修改协议/Base URL/模型名，不改变旧 Session 使用的非敏感配置；Key 轮换允许后续 Run 使用新 Key 并记录新 SHA。Factory/Resolver 必须支持按该运行时快照构造，而不是只按 registry 当前非敏感配置解析；进行中的 Run 保留已经取得的 Gateway。
- Session 创建时逐行复制环境 `key/value_cipher/is_sensitive/remark` 到 canonical JSON 并计算 SHA-256；敏感值保持密文，API 只返回变量名、敏感标记和安全元数据。
- 被 AgentVersion 引用的模型不可删除，被 Session 引用的环境不可删除。模型停用只阻止新 Session，不阻止既有钉版 Session 的 Run；全局管理员可显式取消。
- PRD/Figma 快照只保存业务上下文及必要安全引用，Figma Token 和其他连接秘密不得进入上下文 JSON、文件元数据或模型消息。
- 上游错误、审批快照、API 视图、浏览器 trace 和结构化日志统一脱敏；不记录 Cookie、完整敏感参数或环境值。

### 后果

版本和环境定义可核对且秘密边界不扩大。运维仍须将数据库与 `security.encryption_key` 成套备份；钉版不是把密文视为可公开内容。

## 7. ADR-05：单活动 Run + 持久 fencing

- **状态**：Accepted
- **对应 Task**：7、11、12、15、20

### 背景

租约到期、进程恢复或重复调度可能让旧执行者与新执行者同时存在。仅比较 owner 或在内存中去重，无法阻止旧协程在恢复后继续写完成状态。

### 决策

- 服务层保证一个 Session 同一时刻至多一个活跃 Run；同一 Run 的 Start/ResumeDecided 使用 singleflight，不并发启动 Loop。
- Run 持久化 lease owner、expiry、heartbeat 和单调递增 fencing token。过期恢复同事务完成 fencing+1、清 owner、回到 queued 和 `run.requeued`。
- 所有状态写入、事件追加关联检查和业务执行都以 `run_id + fencing_token` 为条件；旧 token 更新影响行数为 0 时立即取消本地 Loop 并退出。
- 工具执行前、执行后及审批后的业务执行均重新检查 fencing；stale writer 不得改变 Run、Session、PendingAction 或 TestCase。
- 所有 Run/action 组合写事务采用统一锁顺序 **Run → PendingAction**。approved 未执行 action 的执行必须先锁定二者并联合验证状态、取消标记、fencing 和 lease；dispatcher 扫描命中不等于获得执行资格。
- waiting_approval 不依赖内存驻留；启动恢复先处理持久取消和终态关闭，再 requeue 过期租约，并扫描 queued、approved 未执行和已到期 pending。恢复前重新解析身份，终态 Run 的任何 pending/approved action 都不得执行。

### 后果

V2.0 即使在单进程内运行，也具备跨重启的旧写者隔离。该设计不是外部 Worker 协议；PostgreSQL 下必须实测竞争 Claim、审批与 fencing，不能只验证 SQLite。

## 8. ADR-06：两阶段原子审批与执行

- **状态**：Accepted
- **对应 Task**：10–12、15、18–20

### 背景

审批和业务副作用若在同一请求中无边界地提交，会造成参数篡改、半状态、重复用例或撤权后仍执行；只依赖 prompt 要求模型先给计划也不构成安全门禁。

### 决策

**决策与执行不是同一阶段**：Decide 只固化审批者身份引用和决策状态；ExecuteApproved* 才在后续独立事务复查双方当前身份权限、锁和 Run 条件，并执行原参数。

1. **申请准入**：写工具按 allow/ask/deny 策略处理。`propose_plan` 和 `create_case` 默认 ask；每个 ask 独立创建 PendingAction。参数 canonicalize 后保存 JSON 与 SHA-256，申请、Event、Run/Session 投影同事务提交。非 dry-run 的 `create_case` 必须在创建 PendingAction **之前**确认同 Session 存在未 superseded、已批准且已执行的 `propose_plan`；未满足时只写 `tool.failed`，保持零新增 PendingAction。正向 waiting_approval 测试必须显式播种已执行计划。
2. **独立决策事务**：以当前审批者身份调用 `IdentityResolver` 并鉴权，只接受 `revision + args_sha256 + approve/reject + reason`。按 Run→PendingAction 加锁，条件更新 pending → approved/rejected，保存审批者无秘密 `decision_principal_json`，并写决策事件与投影。错误 revision/SHA、并发失败方、已取消或终态 Run 均返回 409；此阶段不写业务资产。
3. **独立执行身份复查**：dispatcher 或 ResumeDecided 发现 approved 未执行 action 只触发调度，不构成执行授权。真正执行前分别通过 Run `principal_json` 和 action `decision_principal_json` Resolve 原请求者与审批者，重新检查双方当前 `cases:write`、项目存在性/状态和当前身份权限；PAT/Web Session/用户状态或 scopes 均不得复用旧快照。任一失败均拒绝业务写入。
4. **独立执行事务**：统一按 **Run→PendingAction** 加锁，先联合验证 action=`approved`、Run 活跃、`cancel_requested=false`、fencing 匹配且 lease 有效，再执行原参数。用例、v1 快照、来源、脱敏产物、action executed/failed、Event 与投影在同一领域事务提交；任一前置条件失败不得写业务，不能先写 TestCase 后补验证。
5. **关闭与 revision**：`test_cases.origin_pending_action_id` 唯一，崩溃重试先返回已有结果。追问 supersede 旧 Run，并把其 pending 和 approved 未执行 action 一并 superseded；新 action 使用原 tool_call 谱系的 revision+1。Cancel 同样关闭两类动作；终态 Run 不得恢复任何 action。
6. **超时**：到期扫描按同一锁顺序在一个事务内把该 Run 全部 pending 和 approved 未执行 action 关闭为 expired，逐条写 `approval.expired`，写 `run.failed(error_code=approval_timeout)` 和 Session 投影；重复扫描幂等，迟到决策、dispatcher 领取和恢复均不能写业务。
7. **dry-run**：复用模型、读工具和参数规范化，写工具只记录 `tool.simulated`，不创建真实写审批、不写 `test_cases`、不生成业务产物或外部副作用。

### 后果

“同意”只针对原参数快照，且批准不等于已完成业务写入。决策与执行之间可安全恢复，权限撤销会阻止后续副作用；实现需保留明确事务边界和重复执行测试。

## 9. ADR-07：只保留约束与查询所需索引

- **状态**：Accepted
- **对应 Task**：3、6、7、11、13、15、20

### 背景

控制面会增加事件、租约和审批扫描，但无差别为每列或每个外键建索引会扩大 SQLite/PostgreSQL 写放大与迁移风险。

### 决策

`000025` 只建立以下类别的索引与约束：

- 唯一性：Agent `(project_id, name)`、Version `(agent_id, version)`、Session 幂等键、Run `(session_id, attempt)` 与 Run 幂等键、Event `(session_id, seq)`、PendingAction `(run_id, tool_call_id, revision)`。
- 业务幂等：`test_cases(origin_pending_action_id)` 的非空部分唯一索引；artifact 按 `(run_id, kind, sha256)` 的部分唯一索引。
- 已知扫描/重放：Event `(session_id, seq)`、Run `(status, lease_expires_at)`、PendingAction `(run_id, status)` 和 `(status, expires_at)`，以及实际外键查询所需索引。
- TestCase 的 `source/agent_session_id/agent_run_id/origin_pending_action_id` 全部可空；旧行保持 NULL，不为推测中的报表或后续版本增加索引。

新增或删除索引必须由实际查询、唯一约束或验收数据证明，不以“以后可能用到”为理由。迁移需验证重复 seq/attempt 被拒绝、幂等重试不重复建用例，以及 PostgreSQL 并发下约束仍有效。

### 后果

迁移和写入成本保持可控，核心恢复路径仍有明确支撑。后续版本若出现新查询，应在独立变更中依据执行计划增加索引，而非在本基线预留。

## 10. ADR-08：V2.0 不引入 Worker 或 Redis

- **状态**：Accepted
- **对应 Task**：6、7、12、14、15、20

### 背景

V2.0 的目标是稳定控制面与 Case Designer 垂直切片，而非同时交付分布式执行平台。过早引入外部 Worker 和 Redis 会扩大部署、密钥和一致性验证范围。

### 决策

- `harness.Runner` 是进程内受生命周期管理的执行协调器，使用 `WaitGroup`/受管 dispatcher、持久租约和数据库 fencing，不对应 Worker 注册表。
- 实时 Broker 只保存进程内有界订阅；持久 AgentEvent 才是恢复来源。Redis 不参与事件存储、锁、队列、缓存或 Session 状态。
- queued Run、approved 未执行 action、到期 pending 和 cancel 请求均持久化；启动恢复与定时扫描不依赖内存通知必然送达。
- V2.0 不创建 Worker/Runner 注册 Token、Vault、Deployment 或外部执行 API。V2.1 若引入这些能力，必须另立 ADR、迁移和跨进程隔离门禁。

### 后果

部署拓扑与 V1 兼容，灰度和回退边界较小。单进程设计不代表可以省略持久取消、fencing、关闭等待或 PostgreSQL 并发验收。

## 11. ADR-09：PrincipalRef 与每次执行的身份恢复

- **状态**：Accepted
- **对应 Task**：4、7、10–12、15、20

### 背景

异步 Run、审批后执行和进程重启都不能持有原始 Cookie/PAT，也不能把创建 Run 时的 scopes 当作永久授权。仅保存 UserID 会丢失 Web Session/PAT 的撤销与过期语义；保存完整 Identity 又会冻结 scopes 和身份权限。

### 决策

- 后续 auth 基础工作（Task 4）给 `Identity` 增加 `PATID`，`ResolvePAT` 命中后填充该 ID；Web 身份继续使用现有 `SessionID`。
- 定义无秘密 `PrincipalRef{UserID, Source, SessionID, PATID}`。`Source=web` 使用现有 Web SessionID，`Source=api` 使用 PATID；不保存 Cookie、PAT 明文、API Key、scopes、身份权限或用户资料快照。
- `agent_runs.principal_json` 固定原请求者引用，`pending_actions.decision_principal_json` 固定实际决策者引用；两个字段均为 canonical JSON，仅进入控制面表，不作为公开秘密或新身份表。
- 新增 `IdentityResolver.Resolve(ctx, ref)`：每次工具执行、审批决策、Run 启动/恢复和 approved action 执行时，按引用重新加载用户启用状态；Web 校验 Session 存在、未撤销且未过期，PAT 校验该 PATID 属于同一用户且未撤销，再构造包含**当前** scopes 和当前身份权限的 Identity。引用不完整、来源不匹配或凭证失效均拒绝。
- Run 工具只用原请求者 Identity；Decide 只用当前审批者 Identity；ExecuteApproved* 必须分别 Resolve 原请求者和审批者，并复查双方当前权限。approved 状态不豁免任何一方。
- 补充“PAT 撤销后重启，再恢复 approved action 被拒绝且零业务写入”测试；另覆盖 Web Session 撤销/过期、用户停用、PAT scopes 收窄、身份权限收窄及审批者撤权。

### 后果

恢复不再依赖进程内身份或旧权限，但凭据撤销能可靠阻止后续工具和业务副作用。控制面只保存可定位凭证的无秘密引用，不扩大令牌存储面。

## 12. 横向安全与兼容设计

- 工具执行必须携带 Resolve 后的真实 Identity，`nil Actor` 拒绝；不新增项目 ACL。每次调用重新校验项目存在性、当前身份权限、PAT 当前 scope 与资源归属，审批通过不冻结授权结果。
- 项目开关仅全局管理员可修改；Agent 管理要求 `cases:write` 和当前身份权限；知识检索要求 `knowledge:read`、当前身份权限与项目存在性，只查当前项目。
- Case Designer 只注册八项白名单工具，复用 MCP 定义和现有知识 FTS；未知工具、非对象 JSON、尾随数据和摘要不一致均失败。
- 文件根目录固定 `data/agent-session-files`，磁盘名由服务端 ID 和白名单扩展名组成；使用排他创建、0600 权限、实际大小/SHA/MIME 校验和失败清理。文件名含 `/`、`\\`、`..`、绝对路径或 `filepath.Base` 不一致统一 400 且磁盘零文件，不接受后清洗。
- Legacy 适配只读映射 V1 生成会话与代码分析，不回填 Event，不提供 Agent 控制动作；旧向导、代码分析、REST 与 MCP 保持并行。
- `projects.case_designer_enabled` 默认 false，由全局管理员按项目开放新入口和新 Session/Run；关闭后历史只读，旧入口不受影响。
- 结构化日志可包含 session/run/attempt/fencing/seq/tool/revision/dry-run/latency/usage/error_class，但不得包含秘密或完整敏感参数。

## 13. 验证与文档演进

- Task 2–18 按总计划逐层实现，并先用失败测试证明行为缺口；Task 17/18 不添加 `data-testid`，Task 19 先取得 Playwright 定位缺失 RED，再添加稳定定位并提供确定性浏览器证据。
- Task 20 必须实际通过 PostgreSQL 专用库、三种真实模型、V1 回归、race、生成物一致性和备份/回滚演练；任何 SKIP 都不能充当发布通过。
- 本文是 V2.0 ADR 基线。后续若改变事件、审批、fencing、秘密或索引边界，必须同步更新本文、PRD 场景映射和升级指南。
- Task 20 在已建立的升级指南中补充真实验收证据，不记录 DSN、API Key、Token、Cookie 或敏感响应正文。
