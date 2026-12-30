// 与 api/openapi.yaml 的 schemas 一一对应（字段 snake_case，ID 为字符串）。
// 收录前端消费的模型（M1 用例域 / M2 生成域 / M3 计划执行与环境域）。

export type CasePriority = 'P0' | 'P1' | 'P2' | 'P3'

export interface ProjectInfo {
  id: string
  name: string
  code: string
  description: string
  /** 项目影响端枚举（M4-1 扩展；缺陷 impact_ends 取值必须 ∈ 本枚举） */
  impact_ends: string[]
  /** 飞书群通知目标群 chat_id（M5-3 扩展；未配置为 null，此时缺陷/计划事件不通知） */
  feishu_chat_id: string | null
  /** GitLab 项目 ID（M6 扩展；未映射为 null，此时该项目缺陷不出向、入向事件不落到本项目） */
  gitlab_project_id: number | null
  created_by: string
  created_at: string
  updated_at: string
}

export interface CreateProjectRequest {
  name: string
  description?: string
  code?: string
}

export interface UpdateProjectRequest {
  name?: string
  description?: string
  code?: string
  impact_ends?: string[]
  /** 显式传 null 清空（关闭通知），缺省保持不变 */
  feishu_chat_id?: string | null
  /** 显式传 null 解除 GitLab 映射，缺省保持不变；传值须为正整数 */
  gitlab_project_id?: number | null
}

export interface ModuleInfo {
  id: string
  project_id: string
  parent_id: string | null
  name: string
  path: string
  created_by: string
  created_at: string
  updated_at: string
}

export interface CreateModuleRequest {
  name: string
  parent_id?: string
}

export interface UpdateModuleRequest {
  name?: string
  /** 显式传 null = 移回根级；缺省 = 不移动 */
  parent_id?: string | null
}

export interface CaseStep {
  no?: number
  step: string
  expected: string
}

export interface CreateCaseRequest {
  module_id: string
  title: string
  precondition?: string
  priority: CasePriority
  tags?: string[]
  requirement?: string
  steps: CaseStep[]
}

export interface UpdateCaseRequest {
  expected_version: number
  case_no?: string
  title?: string
  precondition?: string
  priority?: CasePriority
  tags?: string[]
  requirement?: string
  steps?: CaseStep[]
}

export interface CaseInfo {
  id: string
  project_id: string
  module_id: string
  case_no: string
  title: string
  precondition: string
  priority: CasePriority
  tags: string[]
  requirement: string
  steps: CaseStep[]
  version: number
  created_by: string
  source?: string | null
  source_agent_id?: string | null
  agent_session_id?: string | null
  agent_run_id?: string | null
  created_at: string
  updated_at: string
}

export interface CaseListQuery {
  module_id?: string
  keyword?: string
  priority?: CasePriority
  limit: number
  offset: number
}

export interface CaseListResponse {
  items: CaseInfo[]
  total: number
}

export interface CaseVersionInfo {
  version: number
  created_by: string
  created_at: string
  title: string
}

export interface CaseSnapshot {
  module_id: string
  case_no: string
  title: string
  precondition: string
  priority: CasePriority
  tags: string[]
  requirement: string
  steps: CaseStep[]
}

export interface CaseVersionDetail {
  version: number
  created_by: string
  created_at: string
  snapshot: CaseSnapshot
}

export interface CaseDiffChange {
  field: string
  old: unknown
  new: unknown
}

export interface CaseVersionDiff {
  base_version: number
  target_version: number
  changes: CaseDiffChange[]
}

export interface CaseConflictItem {
  field: string
  current: unknown
  submitted: unknown
}

/** 乐观锁 409 的响应体（PATCH / restore 共用） */
export interface CaseVersionConflict {
  message: string
  current_version: number
  conflicts: CaseConflictItem[]
}

export interface RestoreCaseRequest {
  version: number
  expected_version: number
}

// ---- generations（AI 生成会话，M2）----

export type GenerationSource = 'feishu' | 'upload' | 'text' | 'none'

export type GenerationStatus = 'draft' | 'plan_review' | 'generating' | 'cases_review' | 'adopted' | 'failed'

export interface CreateGenerationRequest {
  source: GenerationSource
  /** feishu 必填（文档链接或 token）；upload 可选（文件名）；text/none 忽略 */
  ref?: string
  /** text/upload 必填（快照上限 200KB）；feishu 由后端拉取；none 忽略 */
  content?: string
  /** 可选 Figma design URL；source=none 时必填，提供时需使用视觉模型 */
  design_ref?: string
  /** 可选 AI 模型注册表 ID（>=1 的十进制字符串）；缺省使用默认模型 */
  model_id?: string
}

export interface PlanItemInfo {
  id: string
  session_id: string
  module_name: string
  scope: string
  priority: CasePriority
  notes: string
  /** null=未处理 / true=采纳 / false=拒绝 */
  adopted: boolean | null
  created_at: string
}

export interface CaseDraftInfo {
  id: string
  session_id: string
  plan_item_id: string
  title: string
  precondition: string
  priority: CasePriority
  tags: string[]
  steps: CaseStep[]
  /** null=未处理 / true=已采纳 / false=已拒绝；决策不可逆 */
  adopted: boolean | null
  adopted_case_id: string | null
  case_no: string
  created_at: string
}

export interface GenerationInfo {
  id: string
  project_id: string
  created_by: string
  prd_source: GenerationSource
  prd_ref: string | null
  status: GenerationStatus
  provider_type: string
  model: string
  /** 新会话固化的 AI 模型注册表 ID；legacy 会话为 null */
  model_id: string | null
  error: string | null
  created_at: string
  updated_at: string
}

export interface GenerationDesignInfo {
  design_ref: string
  file_key: string
  node_id: string
  content: string
  /** 截图 MIME 元数据；响应不包含截图二进制或 base64 图片 */
  mime: string
  created_at: string
}

export interface GenerationDetail extends GenerationInfo {
  /** 仅创建时提供 design_ref 的会话包含此快照 */
  design?: GenerationDesignInfo
  plan_items: PlanItemInfo[]
  case_drafts: CaseDraftInfo[]
}

export interface UpdatePlanItemRequest {
  adopted: boolean
}

export interface UpdateCaseDraftRequest {
  adopted: boolean
  /** 采纳时必填（归属模块）；拒绝时忽略 */
  module_id?: string
}

export interface RegenerateRequest {
  target: 'plan' | 'cases'
}

// ---- plans / executions（测试计划与手工执行，M3）----

export type TestPlanStatus = 'draft' | 'in_progress' | 'completed'

export type StepResultValue = 'passed' | 'failed' | 'blocked' | 'skipped'

/** 快照步骤（同 CaseStep，但 no 为服务端固化的必有序号，供步骤结果提交对位） */
export interface PlanSnapshotStep {
  no: number
  step: string
  expected: string
}

/** 计划项快照（创建计划时刻的用例内容固化，执行全程读快照） */
export interface PlanSnapshot {
  case_no: string
  title: string
  precondition: string
  priority: CasePriority
  steps: PlanSnapshotStep[]
  tags: string[]
}

/** 步骤级执行结果（重复提交整体覆盖重写） */
export interface PlanStepResult {
  no: number
  result: StepResultValue
  /** 实际结果文本（未填写为 null） */
  actual: string | null
  created_at: string
}

/** 计划项详情（快照 + 当前汇总结果 + 各步骤执行结果） */
export interface PlanItemDetail {
  id: string
  plan_id: string
  case_id: string
  snapshot: PlanSnapshot
  /** 汇总结果（null=未执行；任一 failed→failed，否则任一 blocked→blocked，否则任一 skipped→skipped，全 passed→passed） */
  result: StepResultValue | null
  /** 备注说明（未提交为 null；重复提交未提供时清空） */
  note: string | null
  executed_by: string | null
  executed_at: string | null
  steps: PlanStepResult[]
}

export interface TestPlanInfo {
  id: string
  project_id: string
  name: string
  description: string
  status: TestPlanStatus
  created_by: string
  created_at: string
  updated_at: string
  /** 计划项总数（勾选的用例数） */
  items_total: number
  /** 已有执行结果的计划项数 */
  items_done: number
}

export interface TestPlanDetail extends TestPlanInfo {
  /** 计划项列表（按创建顺序，含快照与步骤结果） */
  items: PlanItemDetail[]
}

export interface CreateTestPlanRequest {
  name: string
  description?: string
  /** 勾选的用例 ID 列表（至少 1 条且均属本项目） */
  case_ids: string[]
}

export interface UpdateTestPlanRequest {
  name?: string
  description?: string
}

export interface StepResultInput {
  /** 步骤序号（必须命中快照步骤序号，未知序号 400） */
  no: number
  result: StepResultValue
  /** 实际结果文本（可选） */
  actual?: string
}

export interface SubmitPlanItemResultRequest {
  /** 步骤结果（至少 1 条；no 需与快照步骤对应且不重复） */
  steps: StepResultInput[]
  note?: string
}

export interface AttachmentInfo {
  id: string
  /** 挂载的计划项 ID（未挂载为 null） */
  plan_item_id: string | null
  file_name: string
  size: number
  content_type: string
  uploaded_by: string
  created_at: string
}

export interface CreateDefectDraftRequest {
  /** 关联的附件 ID 列表（缺省自动取挂在该计划项上的全部附件） */
  attachment_ids?: string[]
}

/** 缺陷草稿（repro_steps 为拼装 MD 全文；转正式后 status=converted 并回填 converted_defect_id） */
export interface DefectDraftInfo {
  id: string
  project_id: string
  source_item_id: string
  title: string
  repro_steps: string
  attachment_ids: string[]
  status: DefectDraftStatus
  /** 转正式后回填的缺陷 ID（status=converted 时非空） */
  converted_defect_id: string | null
  created_by: string
  created_at: string
}

// ---- defects（缺陷域，M4）----

export type DefectDraftStatus = 'open' | 'converted'

export type DefectSeverity = 'S0' | 'S1' | 'S2' | 'S3'

export type DefectPriority = 'P0' | 'P1' | 'P2' | 'P3'

export type DefectStatus = 'open' | 'confirmed' | 'resolved' | 'verified' | 'rejected' | 'closed'

export type DefectCaseLinkType = 'discovered' | 'regression'

export type DefectCommentSource = 'web' | 'gitlab' | 'system'

export interface CreateDefectRequest {
  title: string
  description?: string
  severity: DefectSeverity
  priority: DefectPriority
  assignee_id?: string
  milestone?: string
  tags?: string[]
  /** 取值必须 ∈ 项目枚举 projects.impact_ends */
  impact_ends?: string[]
  discovered_case_id?: string
}

export interface UpdateDefectRequest {
  title?: string
  /** 描述 MD 全文（整体替换） */
  description?: string
  severity?: DefectSeverity
  priority?: DefectPriority
  /** 状态走合法迁移表，非法 409 */
  status?: DefectStatus
  /** 显式传 null 清空指派，缺省保持不变 */
  assignee_id?: string | null
  milestone?: string
  tags?: string[]
  /** 整体替换；取值必须 ∈ 项目枚举 */
  impact_ends?: string[]
}

export interface DefectInfo {
  id: string
  project_id: string
  title: string
  /** 描述 MD 全文（含复现步骤与附件引用） */
  description: string
  severity: DefectSeverity
  priority: DefectPriority
  status: DefectStatus
  /** 未指派为 null */
  assignee_id: string | null
  milestone: string
  tags: string[]
  impact_ends: string[]
  /** GitLab issue IID（M4-3 双向同步回填，未同步为 null） */
  gitlab_issue_iid: number | null
  created_by: string
  created_at: string
  updated_at: string
}

export interface DefectCaseLinkInfo {
  id: string
  defect_id: string
  case_id: string
  case_no: string
  case_title: string
  link_type: DefectCaseLinkType
  created_by: string
  created_at: string
}

export interface DefectCommentInfo {
  id: string
  defect_id: string
  /** gitlab/system 源为 null */
  author_id: string | null
  /** 无作者为空串 */
  author_name: string
  source: DefectCommentSource
  content: string
  created_at: string
}

export interface DefectAIAnalysisInfo {
  id: string
  defect_id: string
  /** 分析 MD 全文（固定四段二级标题） */
  content_md: string
  provider_type: string
  model: string
  created_by: string
  created_at: string
}

export interface DefectDetail extends DefectInfo {
  /** 关联用例链接（按创建顺序） */
  case_links: DefectCaseLinkInfo[]
  /** 评论时间线（按创建顺序） */
  comments: DefectCommentInfo[]
  /** 最新一条 AI 分析（从未生成过为 null；历史走 ai-analyses 接口） */
  latest_analysis: DefectAIAnalysisInfo | null
}

export interface DefectListQuery {
  status?: DefectStatus
  severity?: DefectSeverity
  keyword?: string
  assignee_id?: string
  limit: number
  offset: number
}

export interface DefectListResponse {
  items: DefectInfo[]
  total: number
}

export interface CreateDefectCommentRequest {
  content: string
}

export interface CreateDefectCaseLinkRequest {
  case_id: string
  link_type: DefectCaseLinkType
}

export interface ConvertDefectDraftRequest {
  severity?: DefectSeverity
  priority?: DefectPriority
  assignee_id?: string
  /** 取值必须 ∈ 项目枚举；缺省为空=未勾选 */
  impact_ends?: string[]
}

// ---- envs（测试环境管理，M3）----

export type EnvStatus = 'enabled' | 'disabled'

export interface CreateEnvRequest {
  name: string
  description?: string
}

export interface UpdateEnvRequest {
  name?: string
  description?: string
  status?: EnvStatus
}

export interface EnvInfo {
  id: string
  name: string
  description: string
  status: EnvStatus
  created_by: string
  created_at: string
  updated_at: string
  project_count: number
  var_count: number
}

/** 环境变量（value 恒脱敏：敏感=****、非敏感=明文；无明文回读，修改变量删旧建新） */
export interface EnvVarInfo {
  id: string
  env_id: string
  key: string
  value: string
  is_sensitive: boolean
  remark: string
  created_at: string
  updated_at: string
}

export interface CreateEnvVarRequest {
  key: string
  value: string
  is_sensitive?: boolean
  remark?: string
}

export interface EnvProjectInfo {
  project_id: string
  project_name: string
  created_at: string
}

export interface EnvDetail extends EnvInfo {
  /** 变量列表（按创建顺序；敏感值恒 ****，无明文回读） */
  vars: EnvVarInfo[]
  /** 关联项目列表（按关联顺序） */
  projects: EnvProjectInfo[]
}

// ---- knowledge（知识库，M5）----

export interface KnowledgeNodeInfo {
  id: string
  project_id: string
  /** 根目录为 null */
  parent_id: string | null
  name: string
  /** 物化路径（根到本节点名称以 "." 连接；仅展示，组树走 parent_id） */
  path: string
  created_by: string
  created_at: string
  updated_at: string
}

export interface CreateKnowledgeNodeRequest {
  name: string
  parent_id?: string
}

/** parent_id 显式传 null = 移回根级，缺省 = 不移动（与模块 PATCH 同款三态） */
export interface UpdateKnowledgeNodeRequest {
  name?: string
  parent_id?: string | null
}

export interface KnowledgeDocSummary {
  id: string
  project_id: string
  /** 归属目录 ID（未归类为 null） */
  node_id: string | null
  title: string
  created_by: string
  created_at: string
  updated_at: string
}

export interface KnowledgeDocInfo extends KnowledgeDocSummary {
  /** MD 全文 */
  content_md: string
}

export interface CreateKnowledgeDocRequest {
  title: string
  /** 缺省空串 */
  content_md?: string
  /** 归属目录 ID（可空=未归类） */
  node_id?: string | null
}

/** 覆盖式更新（保存即生成版本快照）；node_id 显式传 null = 移到未归类，缺省保持不变 */
export interface UpdateKnowledgeDocRequest {
  title?: string
  content_md?: string
  node_id?: string | null
}

/** 文档版本概要（版本列表元素；每次保存一个版本） */
export interface KnowledgeDocVersionInfo {
  version: number
  created_by: string
  created_at: string
}

/** 文档版本详情（含保存时刻的 MD 全文快照） */
export interface KnowledgeDocVersionDetail extends KnowledgeDocVersionInfo {
  content_md: string
}

export type KnowledgeSearchType = 'doc' | 'defect' | 'case'

export interface KnowledgeSearchResult {
  type: KnowledgeSearchType
  id: string
  title: string
  /** 关键词上下文片段（约 80 字符） */
  snippet: string
}

// ---- dashboard（度量看板，M5）----

export interface DashboardModuleCaseCount {
  module_id: string
  name: string
  path: string
  /** 直挂本模块的用例数（不含子模块） */
  case_count: number
}

export interface DashboardPlanTrend {
  plan_id: string
  name: string
  status: TestPlanStatus
  total: number
  passed: number
  failed: number
  blocked: number
  skipped: number
  /** 通过率 passed/total（两位小数）；total=0 时为 null */
  pass_rate: number | null
}

export interface DashboardDefectDistribution {
  /** 六态全量返回，未出现的状态为 0 */
  by_status: Record<DefectStatus, number>
  /** S0~S3 全量返回，未出现的严重级为 0 */
  by_severity: Record<DefectSeverity, number>
  /** 仅出现计数 > 0 的端 */
  by_impact_end: Record<string, number>
}

export interface DashboardResponse {
  module_case_counts: DashboardModuleCaseCount[]
  plan_trends: DashboardPlanTrend[]
  defect_distribution: DashboardDefectDistribution
}

// ---- overview（工作台全局概览，首页）----

export interface OverviewTodoItem {
  id: string
  project_id: string
  project_name: string
  project_code: string
  title: string
  severity: DefectSeverity
  status: DefectStatus
  updated_at: string
}

export interface OverviewResponse {
  /** 可见项目数（无 projects:read 身份权限时为 0） */
  projects_count: number
  /** 可见项目用例总数（无 cases:read 身份权限时为 0） */
  cases_count: number
  /** 可见项目缺陷总数（无 defects:read 身份权限时为 0） */
  defects_count: number
  /** 可见项目未终态（open/confirmed/resolved）缺陷数 */
  defects_open_count: number
  /** 可见项目测试计划总数（无 plans:read 身份权限时为 0） */
  plans_count: number
  /** 我的待办（指派给我的未终态缺陷，按更新倒序，≤10 条；无 defects:read 时为空） */
  my_todo: OverviewTodoItem[]
}

// ---- users（用户管理，仅全局管理员）----

export interface UserInfo {
  id: string
  username: string
  display_name: string
  /** 用户身份（严格模式：取值须命中身份字典；未设置为 null） */
  job_role: string | null
  is_admin: boolean
  /** 身份权限（身份字典项的 permissions；null/空=不限制） */
  identity_permissions: string[] | null
}

/** 用户精简视图（GET /users 无 query 时非管理员返回；展示名解析/指派人选择用） */
export interface UserBrief {
  id: string
  username: string
  display_name: string
  /** 用户身份（未设置为 null） */
  job_role: string | null
}

export interface CreateUserRequest {
  username: string
  password: string
  /** 缺省时后端取用户名 */
  display_name?: string
  /** 身份字典取值（严格模式：字典外值 400；不选不传） */
  job_role?: string
}

/** 修改显示名 / 用户身份 / 重置密码（至少提供其一；job_role 显式传 null 清空） */
export interface UpdateUserRequest {
  display_name?: string
  job_role?: string | null
  password?: string
}

// ---- job-roles（身份字典，仅全局管理员）----

export interface JobRoleInfo {
  id: string
  name: string
  /** 身份权限（交集收窄；null/空数组=不限制） */
  permissions: string[] | null
  /** 引用该身份的用户数 */
  user_count: number
  /** 种子写入为 null */
  created_by: string | null
  created_at: string
  updated_at: string
}

export interface CreateJobRoleRequest {
  name: string
}

/** 改名 / 配置权限（至少提供其一；permissions 传数组替换、传 null 清空回未配置） */
export interface UpdateJobRoleRequest {
  name?: string
  permissions?: string[] | null
}

// ---- AI models / generation options（模型管理与安全生成选项）----

export type AIModelAPIFormat = 'openai-chat' | 'openai-responses' | 'anthropic-messages'

export interface AIModelInfo {
  id: string
  api_format: AIModelAPIFormat
  model_id: string
  display_name: string
  base_url: string
  /** 脱敏掩码；未配置为 null，不含明文或密文 */
  api_key: string | null
  temperature: number
  vision_enabled: boolean
  enabled: boolean
  is_default: boolean
  created_at: string
  updated_at: string
}

export interface CreateAIModelRequest {
  api_format: AIModelAPIFormat
  model_id: string
  display_name?: string
  base_url: string
  api_key: string
  temperature: number
  vision_enabled: boolean
  enabled: boolean
}

export interface UpdateAIModelRequest {
  api_format?: AIModelAPIFormat
  model_id?: string
  display_name?: string
  base_url?: string
  /** 缺省或空串保留原密钥 */
  api_key?: string
  temperature?: number
  vision_enabled?: boolean
  enabled?: boolean
}

export interface TestAIModelRequest {
  api_format: AIModelAPIFormat
  model_id: string
  display_name?: string
  base_url: string
  /** 已保存模型测试可留空复用原密钥 */
  api_key?: string
  temperature?: number
}

export interface AIModelOption {
  id: string
  display_name: string
  model_id: string
  is_default: boolean
  vision_enabled: boolean
}

export interface GenerationOptions {
  models: AIModelOption[]
  figma_mcp_enabled: boolean
}

export interface TestFigmaMCPRequest {
  url?: string
  access_token?: string
}

// ---- integrations（系统集成配置，仅全局管理员）----

/** AI Provider 连接参数视图（敏感字段为掩码或 null，无明文回读） */
export interface IntegrationAI {
  base_url: string
  model: string
  /** 已配置为掩码（前 4 后 4）；未配置为 null */
  api_key: string | null
  enabled: boolean
}

/** 飞书应用凭据视图 */
export interface IntegrationFeishu {
  app_id: string
  app_secret: string | null
  enabled: boolean
}

/** GitLab 连接参数视图（入向 webhook secret 走 config.yaml，不在此） */
export interface IntegrationGitlab {
  base_url: string
  api_token: string | null
  enabled: boolean
}

export interface IntegrationFigmaMCP {
  url: string
  /** 可选 Bearer Token；已配置为掩码，未配置为 null */
  access_token: string | null
  enabled: boolean
}

export interface IntegrationInfo {
  ai: IntegrationAI
  feishu: IntegrationFeishu
  gitlab: IntegrationGitlab
  figma_mcp: IntegrationFigmaMCP
}

/** PATCH /integrations 入参（各组可选；敏感字段缺省/空串=不修改、null=清空禁用、传值=更新） */
export interface UpdateIntegrationsRequest {
  ai?: {
    base_url?: string
    model?: string
    api_key?: string | null
  }
  feishu?: {
    app_id?: string
    app_secret?: string | null
  }
  gitlab?: {
    base_url?: string
    api_token?: string | null
  }
  figma_mcp?: {
    url?: string
    access_token?: string | null
  }
}

// ---- pat（个人访问令牌）----

export interface CreatePatRequest {
  name: string
  /** 为空默认全开 */
  scopes?: string[]
}

export interface PatInfo {
  id: string
  name: string
  /** 空数组表示默认全开 */
  scopes: string[]
  /** 从未使用为 null */
  last_used_at: string | null
  /** 非空即已吊销 */
  revoked_at: string | null
  created_at: string
}

/** 创建结果（含一次性明文 token） */
export interface PatCreated {
  id: string
  name: string
  scopes: string[]
  /** 明文令牌（形如 litmus_<32位随机>，仅本次返回） */
  token: string
  created_at: string
}

// ---- auth（账号自助）----

export interface ChangePasswordRequest {
  old_password: string
  new_password: string
}

// ---- sessions（会话管理）----

export interface SessionInfo {
  /** 会话 ID（token 的 SHA-256 十六进制，不泄露 token 本身） */
  id: string
  username: string
  display_name: string
  /** 用户身份（未设置为 null） */
  job_role: string | null
  /** 登录时间 */
  created_at: string
  /** 过期时间 */
  expires_at: string
  /** 是否当前请求者的会话（PAT 来源请求时恒 false） */
  is_current: boolean
}

// ---- code analysis（AI 代码分析，M7）----

/** 分析状态机（异步执行：pending → running → done / failed） */
export type CodeAnalysisStatus = 'pending' | 'running' | 'done' | 'failed'

/** 问题严重级（P0 阻塞 / P1 重要 / P2 一般 / P3 建议） */
export type CodeFindingSeverity = 'P0' | 'P1' | 'P2' | 'P3'

/** AI 代码审查的问题清单条目（findings 数组元素） */
export interface CodeFinding {
  severity: CodeFindingSeverity
  /** 问题所在文件路径（diff 新路径） */
  file: string
  /** 行号（新行号；无法定位为 0） */
  line: number
  /** 问题类别短语（正确性/边界/安全/性能/规范/测试影响等） */
  category: string
  /** 一句话问题标题 */
  title: string
  /** 问题描述与影响面 */
  description: string
  /** 修复建议 */
  suggestion: string
}

/** 分析记录的维度快照（发起时刻固化，字典改动不影响历史报告） */
export interface DimensionSnapshot {
  key: string
  label: string
  /** 发起人选择的枚举值（未选为空串） */
  value: string
}

/** 维度字典的枚举值 */
export interface DimensionOption {
  value: string
  /** 选项内排序（小者在前，缺省 0） */
  sort: number
}

export interface CodeAnalysisInfo {
  id: string
  project_id: string
  /** 分析时解析出的 GitLab 项目 ID（异步解析，成功前为 null） */
  gitlab_project_id: number | null
  gitlab_mr_iid: number
  /** 分支模式的目标分支名（分支 URL 发起时记录；MR 模式为空串——与 gitlab_mr_iid=0 组合标记分支形态） */
  branch: string
  /** 分支模式的对比基线分支（空串=仓库默认分支；版本线仓库可指定如 version/1.1.8） */
  base_branch: string
  /** MR 标题（异步回填；发起时为空串） */
  mr_title: string
  mr_author: string
  source_branch: string
  target_branch: string
  /** 维度快照（空数组=未指定维度，按默认六维审查） */
  dimensions: DimensionSnapshot[]
  status: CodeAnalysisStatus
  /** 失败原因（仅 failed 非空，截断 2048） */
  error: string | null
  /** AI 输出的总体评估（仅 done 非空） */
  summary_md: string
  /** 问题清单（按严重级从高到低；仅 done 非空） */
  findings: CodeFinding[]
  provider_type: string
  model: string
  diff_files: number
  diff_lines: number
  /** 是否存在未完整送审的变更（单文件 500KB / 总量 64MB / 分页上限触发） */
  truncated: boolean
  created_by: string
  created_at: string
  updated_at: string
}

export interface CodeAnalysisListQuery {
  status?: CodeAnalysisStatus
  /** MR 标题模糊匹配 */
  keyword?: string
  /** 维度 key（命中维度快照） */
  dimension?: string
  limit: number
  offset: number
}

export interface CodeAnalysisListResponse {
  items: CodeAnalysisInfo[]
  total: number
}

/** 发起分析入参（mr_ref 为完整 MR URL 或纯 IID；dimensions 的 value 可空=只圈维度） */
export interface CreateCodeAnalysisRequest {
  mr_ref: string
  /** 分支模式的对比基线分支（可选，仅 mr_ref 为分支 URL 时生效；缺省=仓库默认分支） */
  base_branch?: string
  dimensions?: Array<{ key: string; value?: string }>
}

/** 维度字典项（页面设置维护，admin only） */
export interface CodeDimensionInfo {
  id: string
  /** 全局唯一；小写字母开头+小写字母/数字/下划线，≤32 字符 */
  key: string
  label: string
  sort: number
  options: DimensionOption[]
  /** 种子写入为 null */
  created_by: string | null
  created_at: string
  updated_at: string
}

export interface CreateCodeDimensionRequest {
  key: string
  label: string
  sort?: number
  /** 至少 1 个 */
  options: DimensionOption[]
}

/** 修改维度（key/label/sort/options 至少其一；options 传数组整体替换） */
export interface UpdateCodeDimensionRequest {
  key?: string
  label?: string
  sort?: number
  options?: DimensionOption[]
}
