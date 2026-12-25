# Litmus 产品需求文档（PRD）— V2.0

> **版本**：V2.0
> **日期**：2026-12-21；最近更新：2026-12-25
> **状态**：Task 1–20 及最终集成修复已实现并合并；本地与隔离发布门禁已完成
> **关联文档**：[V2.0 架构设计与 ADR](superpowers/specs/2026-12-21-litmus-v2-design.md)、[V2.0 总计划](superpowers/plans/2026-12-21-litmus-v2.md)、[V2.0 升级指南](upgrade-v2.0.md)
> **历史基线**：[V1.1.0 增量 PRD](PRD-v1.1.0.md)
> **实施与验收状态（2026-12-25）**：Go 全量测试、四包 race、前端 188 项测试、Playwright 7/7、OpenAPI 一致性和构建均通过；PostgreSQL 专用库门禁 10/10 子测试、三种真实模型协议、非空备份恢复及隔离真实服务灰度/回退均实际 **PASS 且非 SKIP**，详见[升级指南第 9 节](upgrade-v2.0.md#9-task-20-实际验收证据)。生产备份恢复、生产灰度/指标观察/应用回退及实际环境 SessionFile 证据仍待签署，因此生产发布保持 **BLOCKED**。旧向导仍仅按[第 4.5 节](#45-legacy-与项目开关)采用率门禁弃用，本次状态更新不改变该规则。

本文是 Litmus V2.0 的产品与验收基线。第 8 节的 12 个场景是强制验收集合，每个场景均给出 Given/When/Then 和后续实现 Task。静态 Mockups 只提供视觉 Token，Prototype 只提供交互参考；其中的固定假数据、固定状态或明文秘密展示均不是产品契约。API 字段与路径以 Task 2 冻结的 `api/openapi.yaml` 为准。

## 1. 背景与目标

V1 已提供测试资产管理和两阶段 AI 用例生成，但生成会话、模型调用和人工审阅尚未形成可恢复、可审计的 Agent 控制面。V2.0 在不破坏 V1 的前提下引入 Case Designer，使测试人员能够在明确的权限、版本和审批边界内完成需求理解、计划审阅和逐条用例采纳。

本期目标：

1. 用不可变 `AgentVersion` 和钉版 `AgentSession` 保证历史执行可解释，发布新版本不改变旧 Session。
2. 将 PRD/Figma 外部上下文在首个 Run 固化为快照，后续 Run 只读快照，避免重复读取与上下文漂移。
3. 用独立 `AgentRun`、持久事件和状态投影支持取消、审批等待、崩溃恢复与断线续传；通过无秘密 `PrincipalRef` 在每次执行/恢复时重建当前身份，而不是复用旧 scopes。
4. 保留并强化“计划审批 → 逐条用例审批”两阶段人工关口，将审批决策与业务执行明确分离；任何模型输出、dispatcher 扫描结果或旧 approved 状态都不能绕过服务端门禁直接写正式用例。
5. 支持受权限约束的知识检索、安全的 Session 文件上传/下载和不产生业务副作用的 dry-run。
6. 通过项目级开关灰度；V1 向导、代码分析、历史数据、REST 与 MCP 契约继续可用。

## 2. 用户与核心工作流

| 用户 | 核心诉求 |
| --- | --- |
| 全局管理员 | 修改项目 Case Designer 开关、控制灰度范围；必要时取消既有钉版 Session 的活跃 Run |
| 具备 `cases:write` 与当前身份权限的用户 | 管理 Agent 与版本，创建钉版 Session，提供 PRD/Figma 上下文，审阅计划与单条用例，追问或打断执行 |
| 真实 Web 登录用户或 PAT 调用者 | 以当前身份权限访问资源；PAT 还须具备所需 scope，Web Session/PAT 撤销或用户停用后不得恢复执行 |
| 运维与发布人员 | 备份、迁移、监控、按项目回退，并完成 PostgreSQL 与真实模型发布门禁 |

核心工作流为：创建 Agent/v1 → 创建钉版 Session → 创建 Run → 固化 PRD/Figma 快照 → 检索受权知识并生成计划 → 批准计划 → 逐条审阅用例草稿 → 幂等写入正式用例及来源 → 持久化事件与产物。追问、拒绝、超时、取消和 dry-run 都是该状态机的一等路径，不通过隐藏提示词或前端按钮约定替代服务端校验。

## 3. 范围与兼容承诺

### 3.1 本期包含

- 仅交付 Case Designer，以及支撑它的 Agent、不可变版本、Session、Run、Event、PendingAction 和 SessionFile。
- 所有新增 REST 端点增量进入 `/api/v1`；产品名 V2.0 不意味着创建 `/api/v2`。
- 复用现有模型 registry、三种模型协议、Figma 出站 MCP、知识库 FTS、项目存在性/身份权限/PAT scope、正式用例创建与附件安全能力，不新增项目 ACL。
- 通过 migration `000025` 扩展现有 schema；V1 历史行不迁移为 Agent Event，不回填伪造来源。
- `agent_runs` 仅新增无秘密 `principal_json`、钉版 `model_runtime_snapshot` 和仅用于审计的 `credential_sha256`；`pending_actions` 仅新增无秘密 `decision_principal_json`。这些字段只进入既有控制面表，不新增身份或权限表。
- 默认浅色、可选暗色的新界面，以及与旧向导并行的新入口。

### 3.2 明确不包含

- 不迁移或删除 V1 历史，不改变旧生成、代码分析、项目/用例、REST 或 MCP 的既有承诺。
- 不在 V2.0 交付外部 Worker/Runner 注册、Redis、Vault、Deployment、Evals、Skills、Memory、Multi-Agent 或 IM 审批。
- 不提前为后续版本建表；Code Reviewer 迁移属于 V2.1，旧代码分析在 V2.0 保持可用。
- 不允许模型自主调用任意 MCP 工具，不开放环境写入等敏感工具，不取消人工审批。
- 不把静态原型中的假数据、固定执行结果或明文凭据行为实现为产品能力。

## 4. 产品规则

### 4.1 版本、Session 与上下文

- 发布 Agent 版本只插入新 `AgentVersion`；已发布版本不可更新或删除。该约束不禁止 V1 模型 registry 的模型定义原地更新或 Key 轮换。
- Session 永久固定创建时的版本、模型非敏感配置快照、环境密文快照和输入摘要；新 Run 不重新钉版。
- 每个 Run 使用 Session 钉版的模型非敏感快照构造 Gateway，同时从被引用模型读取当前解密凭据；`model_runtime_snapshot` 记录该 Run 实际采用的非敏感配置，`credential_sha256` 记录当前密文的 SHA，仅用于审计且不公开秘密。
- 两个 Run 之间修改 registry 的协议、Base URL 或模型名，不改变既有 Session 的钉版非敏感配置；Key 轮换允许后续 Run 使用新 Key 并记录新 SHA。被 AgentVersion 引用的模型禁止删除；模型停用只阻止新 Session，既有钉版 Session 可继续运行，但全局管理员仍可取消其活跃 Run。
- PRD/Figma 网络读取只发生在上下文快照为空时；快照、上下文文件与 `context.snapshotted` 原子提交。后续 Run、重试及 `read_prd`/`figma_context` 只读该快照。
- API 和事件只暴露安全的引用、非敏感快照与敏感标记，不暴露模型 API Key、Figma Token、环境值、环境密文或 `credential_sha256`。

### 4.2 Run、事件与恢复

- 一个 Session 同一时刻至多一个活跃 Run；追问通过 revision 谱系 supersede 旧等待执行，新消息创建新 Run。
- Run 创建时把原请求者的 `PrincipalRef` 持久化到 `agent_runs.principal_json`。`PrincipalRef` 只含 `UserID`、`Source`、现有 Web `SessionID` 或为 PAT 新增的 `PATID`，不含 Cookie、PAT 明文、scopes 或权限快照；后续 auth 任务同步给 `Identity` 增加 `PATID`。
- `IdentityResolver.Resolve(ctx, ref)` 在每次工具执行、审批决策和恢复时按引用重新加载用户启用状态、Web Session 是否撤销/过期、PAT 是否撤销，以及当前 scopes 和身份权限。禁止复用旧 scopes 或旧权限快照。
- Run 工具始终以原请求者身份执行；审批决策以审批者身份鉴权；业务执行同时复查原请求者与审批者的当前权限。
- 租约、心跳和 fencing token 防止过期执行者继续写入；浏览器或 SSE 断开不等于取消 Run。终态 Run 不得恢复任何动作。
- 语义事件在数据库中按 `(session_id, seq)` 持久化，并与 Run/Session 投影同事务提交；提交后才发布 SSE。
- `assistant.delta` 仅用于实时展示，不占持久 seq；完整消息、工具调用、审批和状态变化必须持久化。
- 重连以 `after_seq` 或 `Last-Event-ID` 续传，发现缺口先重放补齐，再应用较新的实时事件。

### 4.3 权限、审批与业务写入

- Agent 工具必须携带由 `IdentityResolver` 恢复的当前真实身份；`nil Actor` 一律拒绝。不新增项目 ACL，不沿用“PAT scope 未配置即全开”作为 Agent 工具授权。
- 项目开关仅全局管理员可修改；Agent 管理使用明确的 `cases:write`、项目存在性和当前身份权限；知识检索使用 `knowledge:read`、当前身份权限和项目存在性，只检索当前项目数据。Web Session 不受 PAT scope 约束，PAT 则必须使用当前 scopes。
- 工具白名单仅含 `read_prd`、`figma_context`、`search_knowledge`、`list_modules`、`list_cases`、`get_case`、`propose_plan`、`create_case`；写计划与写用例默认 ask。
- 当前 Session 不存在已批准且已执行的有效计划时，`create_case` 必须写 `tool.failed` 且保持零 PendingAction；不得先创建用例审批来绕过计划门禁。测试 waiting_approval 的 `create_case` 路径必须显式播种已执行的 `propose_plan`。
- PendingAction 保存规范化参数、SHA-256、revision 和审批快照。决策请求只能携带 revision、摘要、approve/reject 与原因，不能替换参数。
- **决策与执行不是同一阶段**：审批决策以审批者当前身份鉴权，只改变审批状态、决策事件和投影，并把无秘密 `decision_principal_json` 固化为审批者 `PrincipalRef`；该阶段不写业务资产。真正业务执行是后续独立事务，同时复查原请求者与审批者当前权限。
- 执行事务采用统一锁顺序 **Run → PendingAction**。先锁定并联合验证 action=`approved`、Run 活跃、`cancel_requested=false`、fencing/lease 有效，再写业务并置 `executed`；任何条件失败都不得写业务。dispatcher 扫描到 approved 未执行 action 只表示可调度，不代表可执行。
- 取消、超时、追问必须把该 Run 的 pending 和 approved 未执行动作一并关闭：取消/追问为 `superseded`，超时为 `expired`。审批到期后旧执行失败关闭，迟到决策和旧 revision 执行均返回冲突，终态 Run 不得恢复任何动作。

### 4.4 dry-run 与文件

- dry-run 可执行模型循环、快照读取、只读工具和参数规范化；写工具只产生 `tool.simulated`。
- dry-run 不创建用例、不创建真实写审批、不写业务产物、不触发外部副作用；控制面 Run/Event 记录不属于业务写入。
- 上传最大 10MiB，扩展名和 MIME 由后端校验；磁盘名由服务端生成，客户端不能提交存储路径。
- 文件名含 `/`、`\\`、`..`、为绝对路径或 `filepath.Base` 结果不一致时统一返回 400 且磁盘零文件；不得先接收 `../../escape.txt` 再清洗为合法名称。
- 下载必须重新鉴权并返回原始字节；跨项目访问、路径穿越、伪造 MIME 和超限文件均被拒绝。

### 4.5 Legacy 与项目开关

- Legacy 列表项直接适配 V1 `ai_generation_sessions` 和历史 `code_analyses`，保留原记录 ID 与旧详情链接。
- Legacy 项只读，不出现 Agent Run、审批、追问或上传动作，不创建新的 Agent Session/Event，也不修改 V1 行。
- `projects.case_designer_enabled` 默认 false，只能由全局管理员修改。关闭时阻止新建 Agent Session/Run，新入口和新建动作不可用；历史 V2 Session 与来源仍可只读查看。
- 项目开关不影响 V1 生成向导、代码分析和旧详情入口。旧向导只有经过采用率、留存和人工评审后才可进入独立弃用流程，不在 V2.0 固定下线。

## 5. 安全、错误与可观测要求

- 模型密钥和环境秘密只按既有密文机制保存；日志、事件、SSE、API、浏览器 trace 与错误摘要不得包含秘密或完整敏感参数。
- 参数/摘要非法返回 400，未认证 401，授权失败 403，资源或跨项目引用不存在 404，状态/revision/fencing/幂等冲突 409，预算耗尽 422；上游与内部错误必须脱敏。
- 监控至少覆盖活跃 Run、租约恢复、stale fencing 拒绝、事件追加失败、SSE 重连与缺口、待审批数量、幂等命中、模型 token 和 SQLite busy。
- 所有真实外部调用设置超时、取消和大小限制；数据库事务内不执行 PRD/Figma/模型网络 IO。

## 6. 非功能与发布门禁

- SQLite 与 PostgreSQL 均须验证迁移、唯一约束、并发事件、审批竞争和 fencing；发布时 PostgreSQL 专用库测试不得 SKIP。
- OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 三种真实协议均须完成 text → tool_call → tool_result → usage 验收；Mock 和浏览器路由拦截不能替代真实模型门禁。
- Task 19 负责确定性浏览器交互验收，Task 20 负责真实 PostgreSQL、真实模型、V1 回归、备份/回滚演练与完整质量门禁。
- 任一真实验收失败、秘密泄露、V1 回归或备份不可恢复均阻止发布。

## 7. 验收证据规则

1. 第 8 节每个场景必须有对应 Task 的自动化行为断言；涉及界面的场景还需 Vitest 或 Playwright 证据。
2. 测试须同时断言允许结果和禁止副作用，例如“创建一条用例”还需证明其他草稿未被批准、重试未重复写入。
3. 事件类验收须检查持久 seq、投影和重放结果，不能只检查瞬时 UI 文案。
4. dry-run、审批前和超时后的验收须直接比较 `test_cases` 等业务表计数，不以“没有成功提示”代替。
5. Task 20 已将实际命令、非 SKIP 结果、备份位置和回滚结论补充到[升级指南第 9 节](upgrade-v2.0.md#9-task-20-实际验收证据)；2026-12-25 PostgreSQL 专用库及三种真实协议均实际 PASS 且非 SKIP。证据不得记录 DSN、密钥或完整敏感响应，剩余生产环境验收边界以升级指南为准。
6. AC-01 补充“两个 Run 之间更新 registry 模型配置/轮换 Key”测试，证明钉版非敏感配置不变、后续 Run 使用新 Key 且 `credential_sha256` 更新（Task 5、7、9、15）。
7. AC-03/05 补充“PAT 撤销后重启，再恢复 approved action 被拒绝且零业务写入”测试，以及审批者/原请求者任一当前权限不足均拒绝（Task 7、11、12、15、20）。
8. AC-05/06/07 覆盖 approved-but-unexecuted 在执行、取消、追问、超时和崩溃恢复下的联合校验与关闭；每个失败分支均断言零业务写入（Task 7、11、12、15、20）。
9. AC-10 对每个非法文件名分别断言 HTTP/服务错误为 400、元数据不变且磁盘零文件（Task 13、15、18、19）。
10. Task 17/18 的组件实现不新增 `data-testid`；Task 19 先运行 Playwright 得到定位缺失的 RED，再只为浏览器验收添加稳定定位属性。

## 8. 十二个强制验收场景

### AC-01：钉版后发布 v2 不改变旧 Session

- **Given**：项目已启用 Case Designer，Agent 已发布 v1，Session S 已固定 v1，并保存模型非敏感配置、环境密文快照及对应 SHA；其首个 Run 已记录 `model_runtime_snapshot` 和当前 `credential_sha256`。
- **When**：具备 `cases:write` 与当前身份权限的用户发布同 Agent 的 v2，修改新版本 prompt/预算/工具策略并变更环境定义；随后在两个 Run 之间原地更新 registry 的协议/Base URL/模型名并轮换 Key，再为 S 创建新 Run。
- **Then**：S 和两个 Run 仍引用 v1，原版本字节、Session 环境快照、环境 SHA 与钉版非敏感模型配置均不变；第二个 Run 仍按钉版非敏感配置构造 Gateway，但使用当前新 Key 并记录新的密文 SHA。被引用模型不可删除；模型停用只阻止新 Session，既有 S 可运行且可由全局管理员取消。任何响应均不含环境值/密文、Key 或 credential SHA。
- **对应 Task**：Task 4、5、7、9、15、17、19；发布门禁见 Task 20。

### AC-02：PRD/Figma 上下文跨 Run 只读取一次

- **Given**：Session S 配置了 PRD 和 Figma 来源，首个 Run 已成功持久化文本、截图引用、上下文 SHA 和 `context.snapshotted`，外部来源读取计数均为 1。
- **When**：为 S 创建第二个及后续 Run，并在这些 Run 中调用 `read_prd`、`figma_context` 或发生可重试执行。
- **Then**：所有 Run 使用相同快照和 SHA，PRD/Figma 外部读取计数保持 1，不生成重复上下文文件或重复快照语义；模型请求不包含 Token。
- **对应 Task**：Task 5、12、13、15、17、19；发布门禁见 Task 20。

### AC-03：知识检索受当前项目、scope 与身份权限约束

- **Given**：知识库同时存在当前项目与跨项目数据，并准备无身份、PAT 缺少 `knowledge:read`、PAT 已撤销和身份权限已收窄的调用场景；不假设同一用户在不同项目具有成员 ACL。
- **When**：Agent 调用 `search_knowledge`，或凭证撤销/身份权限收窄后在同一 Run 后续工具调用、进程重启恢复中再次检索。
- **Then**：每次都通过 `IdentityResolver` 加载当前身份，校验当前项目存在性、`knowledge:read`（PAT 当前 scope）和当前身份权限，只返回当前项目命中；无身份、scope 缺失、凭证撤销、身份权限收窄或跨项目读取均被拒绝，响应、事件与日志不泄露越权内容。Web Session 撤销/过期和用户停用同样拒绝恢复。
- **对应 Task**：Task 4、7、10、12、15；PostgreSQL/权限回归见 Task 20。

### AC-04：计划批准前不能创建用例

- **Given**：Session S 尚无未 superseded 且已批准、已执行的 `propose_plan`，`test_cases` 和用例类 PendingAction 的初始数量已记录。
- **When**：模型直接调用 `create_case`，或客户端试图绕过计划审批触发同一写路径。
- **Then**：服务端状态门禁拒绝该调用并记录安全的 `tool.failed`，`test_cases` 和全部 PendingAction 计数均不变，且不写业务产物；只有已执行的计划审批成功后才开放逐条用例审阅。用于验证 waiting_approval 的 `create_case` 正向路径必须显式播种已执行的 `propose_plan`，不能复用本场景前置。
- **对应 Task**：Task 10、11、12、15、18、19；V1 用例回归见 Task 20。

### AC-05：逐条用例审批只执行原摘要

- **Given**：计划已批准并执行，模型提出至少两条独立 `create_case` PendingAction，每条都有规范化参数、revision、`args_sha256` 和原请求者 `PrincipalRef`。
- **When**：审批人只批准其中一条，并尝试在决策中改参数、使用错误摘要或重复执行已批准 action；随后分别撤销原请求者或审批者权限，以及在 PAT 撤销后重启并恢复 approved 未执行 action。
- **Then**：决策只保存审批者当前 `PrincipalRef` 和状态，不写业务；执行事务按 Run→PendingAction 加锁并联合验证 approved、活跃 Run、未取消、fencing/lease 有效及双方当前权限。只有目标条目可执行，其他条目保持原状态；错误 revision/摘要或条件失败返回 409/403 且零业务写入。PAT 撤销后重启恢复被拒绝且零业务写入；合法执行与原参数及 SHA 一致，重试返回同一用例且 `test_cases.origin_pending_action_id` 不重复。
- **对应 Task**：Task 7、11、12、15、18、19；并发与 PostgreSQL 门禁见 Task 20。

### AC-06：追问产生新 revision

- **Given**：Run R1 正等待 tool_call 的 revision 1 审批，旧参数、SHA 和 Run 状态已持久化；同 Run 另有 approved 但未执行动作，用以覆盖追问竞争。
- **When**：用户以该 action 为 `revision_of_action_id` 发起追问，模型基于追问形成参数变化的新调用，同时 dispatcher/崩溃恢复尝试领取旧 approved 动作。
- **Then**：R1 与全部 pending、approved 未执行审批同事务 superseded，新 Run 接管同一 tool_call 谱系并产生 revision 2 及新 SHA；旧审批不能决策或执行，dispatcher 扫描和终态恢复均不能写入业务，新审批必须重新批准，追问本身不直接写正式用例。
- **对应 Task**：Task 7、11、12、15、18、19；并发门禁见 Task 20。

### AC-07：审批超时关闭旧执行

- **Given**：Run R1 处于 `waiting_approval`，一个 PendingAction 为 pending 且 `expires_at` 已到，同 Run 另有 approved 但未执行动作，关联用例均尚未写入。
- **When**：超时扫描处理 R1，随后用户提交迟到审批、dispatcher/崩溃恢复尝试执行 approved 动作，并再次运行超时扫描。
- **Then**：同一事务将 R1 的全部 pending 和 approved 未执行 action 置为 expired，逐条追加 `approval.expired`，写 `run.failed(error_code=approval_timeout)` 和 Session 失败投影；迟到审批返回 409，扫描或终态恢复不能执行或创建用例，重复扫描不重复关闭或追加事件，所有失败路径均为零业务写入。
- **对应 Task**：Task 11、12、15、18、19；PostgreSQL 并发门禁见 Task 20。

### AC-08：断线从最后 seq 继续

- **Given**：Session S 已提交连续语义事件 1…N，客户端只连续应用到 seq=k（k<N），Run 仍在执行。
- **When**：SSE 断开后以 `after_seq=k` 或 `Last-Event-ID: k` 重连，且实时流出现跳号或重复事件。
- **Then**：服务端先重放 k+1…N，客户端按 seq 去重并在渲染较新事件前补齐缺口；断线本身不取消 Run，重连后事件和投影一致，同一 seq 不重复应用。
- **对应 Task**：Task 6、7、14、16、18、19；发布回归见 Task 20。

### AC-09：dry-run 后 test_cases 数不变

- **Given**：Session S 可正常运行，已记录 `test_cases`、写类 PendingAction、业务产物和外部副作用的初始计数。
- **When**：用户创建 `dry_run=true` 的 Run，模型读取上下文/知识并请求 `propose_plan`、`create_case` 等写工具。
- **Then**：Run 可完成并记录 `tool.simulated`，写工具不进入真实审批或执行；`test_cases` 数量与初始值完全相等，写类 PendingAction、业务产物和外部副作用均为零，仅保留允许的控制面 Run/Event 记录。
- **对应 Task**：Task 10、12、15、18、19；完整回归见 Task 20。

### AC-10：上传可下载

- **Given**：调用者对 Session S 有上传/读取权限，并准备扩展名、MIME 和大小均合法且不超过 10MiB 的文件。
- **When**：调用者上传到 S，再从返回的 file ID 下载；同时以跨项目身份和伪造路径尝试读取，并分别上传文件名含 `/`、`\\`、`..`、绝对路径或 `filepath.Base` 不一致的文件。
- **Then**：合法上传以服务端生成的安全磁盘名保存，元数据、大小、SHA 和 `session.file_added` 一致；授权下载返回相同字节与安全响应头，跨项目访问返回 403。每类非法文件名都统一返回 400、元数据不变且磁盘零文件，不接受后清洗；客户端路径不能逃离存储根目录。
- **对应 Task**：Task 13、15、18、19；权限回归见 Task 20。

### AC-11：Legacy 只读

- **Given**：项目存在 V1 `ai_generation_sessions` 和历史 `code_analyses`，其原始 ID、状态和详情路由可用。
- **When**：用户在 Session 列表包含 Legacy，打开 Legacy 详情并检查可用动作与底层数据。
- **Then**：条目以 `source=legacy` 展示并跳转原 V1 生成详情或代码报告；不出现 Run、审批、追问或 Agent 文件写动作，不创建 Agent Session/Event，不修改或回填 V1 行。
- **对应 Task**：Task 5、15、17；V1 全量回归见 Task 20。

### AC-12：项目开关关闭时旧向导可用

- **Given**：项目 `case_designer_enabled=false`（包括默认关闭或灰度后关闭），项目已有 V1 生成能力及可选的 V2 历史 Session。
- **When**：用户打开旧生成向导并执行既有生成/代码分析路径，同时尝试新建 Agent Session/Run 和读取 V2 历史。
- **Then**：旧向导、旧路由与代码分析继续可用且权限不扩大；新建 Agent Session/Run 被拒绝，新入口/新建动作不可用；已有 V2 历史与用例来源仍可只读查看，旧数据不被删除或迁移。
- **对应 Task**：Task 3、4、5、7、15、17；灰度与 V1 发布回归见 Task 20。

## 9. 场景—任务覆盖索引

| 场景 | 主要实现 Task | 浏览器/发布验收 |
| --- | --- | --- |
| AC-01 | 4、5、7、9、15、17 | 19、20 |
| AC-02 | 5、12、13、15、17 | 19、20 |
| AC-03 | 4、7、10、12、15 | 20 |
| AC-04 | 10、11、12、15、18 | 19、20 |
| AC-05 | 7、11、12、15、18 | 19、20 |
| AC-06 | 7、11、12、15、18 | 19、20 |
| AC-07 | 11、12、15、18 | 19、20 |
| AC-08 | 6、7、14、16、18 | 19、20 |
| AC-09 | 10、12、15、18 | 19、20 |
| AC-10 | 13、15、18 | 19、20 |
| AC-11 | 5、15、17 | 20 |
| AC-12 | 3、4、5、7、15、17 | 20 |

该索引只用于追踪，不替代各场景中的 Given/When/Then。Task 2 的 OpenAPI 契约、Task 6 的事件原子性、Task 8/9 的 Gateway 与协议适配、Task 16 的前端状态基础设施是上述场景的共同支撑，即使未在每行重复列出，也必须通过各自任务门禁。
