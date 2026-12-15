import { request, requestBlob } from './http'
import type {
  AttachmentInfo,
  CaseInfo,
  CaseListQuery,
  CaseListResponse,
  CaseVersionDetail,
  CaseVersionDiff,
  CaseVersionInfo,
  CaseDraftInfo,
  ChangePasswordRequest,
  CodeAnalysisInfo,
  CodeAnalysisListQuery,
  CodeAnalysisListResponse,
  CodeDimensionInfo,
  CreateCaseRequest,
  CreateCodeAnalysisRequest,
  CreateCodeDimensionRequest,
  CreateDefectCaseLinkRequest,
  CreateDefectCommentRequest,
  CreateDefectDraftRequest,
  CreateDefectRequest,
  CreateEnvRequest,
  CreateEnvVarRequest,
  CreateGenerationRequest,
  CreateKnowledgeDocRequest,
  CreateKnowledgeNodeRequest,
  CreateModuleRequest,
  CreateProjectRequest,
  CreateTestPlanRequest,
  ConvertDefectDraftRequest,
  DashboardResponse,
  DefectAIAnalysisInfo,
  DefectCaseLinkInfo,
  DefectCommentInfo,
  DefectDetail,
  DefectDraftInfo,
  DefectListQuery,
  DefectListResponse,
  EnvDetail,
  EnvInfo,
  EnvProjectInfo,
  EnvVarInfo,
  GenerationDetail,
  GenerationInfo,
  KnowledgeDocInfo,
  KnowledgeDocSummary,
  KnowledgeDocVersionDetail,
  KnowledgeDocVersionInfo,
  KnowledgeNodeInfo,
  KnowledgeSearchResult,
  KnowledgeSearchType,
  ModuleInfo,
  OverviewResponse,
  PatCreated,
  PatInfo,
  CreatePatRequest,
  PlanItemInfo,
  ProjectInfo,
  RegenerateRequest,
  RestoreCaseRequest,
  SubmitPlanItemResultRequest,
  TestPlanDetail,
  TestPlanInfo,
  UpdateCaseDraftRequest,
  UpdateCaseRequest,
  UpdateCodeDimensionRequest,
  UpdateDefectRequest,
  UpdateEnvRequest,
  UpdateKnowledgeDocRequest,
  UpdateKnowledgeNodeRequest,
  UpdateModuleRequest,
  UpdatePlanItemRequest,
  UpdateProjectRequest,
  UpdateTestPlanRequest,
  CreateUserRequest,
  UpdateUserRequest,
  UserBrief,
  UserInfo,
  JobRoleInfo,
  CreateJobRoleRequest,
  UpdateJobRoleRequest,
  SessionInfo,
  IntegrationInfo,
  UpdateIntegrationsRequest,
} from './types'

// ---- auth ----
export * from './http'

// ---- projects ----

export function listProjects(): Promise<ProjectInfo[]> {
  return request<ProjectInfo[]>('GET', '/projects')
}

/** 创建项目（仅全局管理员；非 admin 403） */
export function createProject(req: CreateProjectRequest): Promise<ProjectInfo> {
  return request<ProjectInfo>('POST', '/projects', { body: req })
}

export function getProject(projectId: string): Promise<ProjectInfo> {
  return request<ProjectInfo>('GET', `/projects/${projectId}`)
}

/** 修改项目（名称/描述/短码/影响端枚举/飞书群通知目标；仅全局管理员，非 admin 403） */
export function updateProject(projectId: string, req: UpdateProjectRequest): Promise<ProjectInfo> {
  return request<ProjectInfo>('PATCH', `/projects/${projectId}`, { body: req })
}

/** 删除项目（同一事务级联删除全部业务数据——用例/计划/缺陷/知识库/AI 记录等；仅全局管理员，非 admin 403） */
export function deleteProject(projectId: string): Promise<void> {
  return request<void>('DELETE', `/projects/${projectId}`)
}

// ---- modules ----

export function listModules(projectId: string): Promise<ModuleInfo[]> {
  return request<ModuleInfo[]>('GET', `/projects/${projectId}/modules`)
}

export function createModule(projectId: string, req: CreateModuleRequest): Promise<ModuleInfo> {
  return request<ModuleInfo>('POST', `/projects/${projectId}/modules`, { body: req })
}

export function updateModule(moduleId: string, req: UpdateModuleRequest): Promise<ModuleInfo> {
  return request<ModuleInfo>('PATCH', `/modules/${moduleId}`, { body: req })
}

export function deleteModule(moduleId: string): Promise<void> {
  return request<void>('DELETE', `/modules/${moduleId}`)
}

// ---- cases ----

export function listCases(projectId: string, query: CaseListQuery): Promise<CaseListResponse> {
  const params = new URLSearchParams()
  if (query.module_id) params.set('module_id', query.module_id)
  if (query.keyword) params.set('keyword', query.keyword)
  if (query.priority) params.set('priority', query.priority)
  params.set('limit', String(query.limit))
  params.set('offset', String(query.offset))
  return request<CaseListResponse>('GET', `/projects/${projectId}/cases?${params.toString()}`)
}

export function getCase(caseId: string): Promise<CaseInfo> {
  return request<CaseInfo>('GET', `/cases/${caseId}`)
}

export function createCase(projectId: string, req: CreateCaseRequest): Promise<CaseInfo> {
  return request<CaseInfo>('POST', `/projects/${projectId}/cases`, { body: req })
}

export function updateCase(caseId: string, req: UpdateCaseRequest): Promise<CaseInfo> {
  return request<CaseInfo>('PATCH', `/cases/${caseId}`, { body: req })
}

/** 删除用例（级联删除其全部版本与缺陷关联；计划项快照与缺陷本体保留；写=身份门 cases:write） */
export function deleteCase(caseId: string): Promise<void> {
  return request<void>('DELETE', `/cases/${caseId}`)
}

// ---- case versions ----

export function listCaseVersions(caseId: string): Promise<CaseVersionInfo[]> {
  return request<CaseVersionInfo[]>('GET', `/cases/${caseId}/versions`)
}

export function getCaseVersion(caseId: string, version: number): Promise<CaseVersionDetail> {
  return request<CaseVersionDetail>('GET', `/cases/${caseId}/versions/${version}`)
}

export function diffCaseVersions(caseId: string, target: number, base: number): Promise<CaseVersionDiff> {
  return request<CaseVersionDiff>('GET', `/cases/${caseId}/versions/${target}/diff?base=${base}`)
}

export function restoreCase(caseId: string, req: RestoreCaseRequest): Promise<CaseInfo> {
  return request<CaseInfo>('POST', `/cases/${caseId}/restore`, { body: req })
}

// ---- generations ----

/** 发起生成会话（同步生成测试计划；返回时已为 plan_review 或 failed） */
export function createGeneration(projectId: string, req: CreateGenerationRequest): Promise<GenerationDetail> {
  return request<GenerationDetail>('POST', `/projects/${projectId}/generations`, { body: req })
}

export function listGenerations(projectId: string): Promise<GenerationInfo[]> {
  return request<GenerationInfo[]>('GET', `/projects/${projectId}/generations`)
}

export function getGeneration(sessionId: string): Promise<GenerationDetail> {
  return request<GenerationDetail>('GET', `/generations/${sessionId}`)
}

export function deleteGeneration(sessionId: string): Promise<void> {
  return request<void>('DELETE', `/generations/${sessionId}`)
}

/** 勾选计划行（plan_review / cases_review 状态均可，可改主意） */
export function updatePlanItem(sessionId: string, itemId: string, req: UpdatePlanItemRequest): Promise<PlanItemInfo> {
  return request<PlanItemInfo>('PATCH', `/generations/${sessionId}/plan-items/${itemId}`, { body: req })
}

/** 基于已采纳计划行生成用例草稿（plan_review → cases_review / failed） */
export function generateCases(sessionId: string): Promise<GenerationDetail> {
  return request<GenerationDetail>('POST', `/generations/${sessionId}/generate-cases`)
}

/** 处理草稿（采纳=建正式用例并回填 adopted_case_id；决策不可逆） */
export function updateCaseDraft(sessionId: string, draftId: string, req: UpdateCaseDraftRequest): Promise<CaseDraftInfo> {
  return request<CaseDraftInfo>('PATCH', `/generations/${sessionId}/case-drafts/${draftId}`, { body: req })
}

/** 整批重生成（plan=废弃计划行与草稿重新生成计划；cases=废弃草稿按已采纳计划行重新生成） */
export function regenerateGeneration(sessionId: string, req: RegenerateRequest): Promise<GenerationDetail> {
  return request<GenerationDetail>('POST', `/generations/${sessionId}/regenerate`, { body: req })
}

// ---- test plans / executions（M3）----

export function listTestPlans(projectId: string): Promise<TestPlanInfo[]> {
  return request<TestPlanInfo[]>('GET', `/projects/${projectId}/plans`)
}

export function createTestPlan(projectId: string, req: CreateTestPlanRequest): Promise<TestPlanDetail> {
  return request<TestPlanDetail>('POST', `/projects/${projectId}/plans`, { body: req })
}

export function getTestPlan(planId: string): Promise<TestPlanDetail> {
  return request<TestPlanDetail>('GET', `/plans/${planId}`)
}

export function updateTestPlan(planId: string, req: UpdateTestPlanRequest): Promise<TestPlanDetail> {
  return request<TestPlanDetail>('PATCH', `/plans/${planId}`, { body: req })
}

export function deleteTestPlan(planId: string): Promise<void> {
  return request<void>('DELETE', `/plans/${planId}`)
}

/** 提交计划项执行结果（逐步骤落库、汇总 item 结果、驱动计划状态流转；重复提交覆盖重算） */
export function submitPlanItemResult(
  planId: string,
  itemId: string,
  req: SubmitPlanItemResultRequest,
): Promise<TestPlanDetail> {
  return request<TestPlanDetail>('POST', `/plans/${planId}/items/${itemId}/result`, { body: req })
}

// ---- attachments / defect drafts（M3）----

/** multipart 上传（≤10MB；白名单 png/jpg/jpeg/webp/gif/txt/log/json）；planItemId 可选挂载计划项 */
export function uploadAttachment(file: File, planItemId?: string): Promise<AttachmentInfo> {
  const form = new FormData()
  form.append('file', file)
  if (planItemId) form.append('plan_item_id', planItemId)
  return request<AttachmentInfo>('POST', '/attachments', { body: form })
}

/** 下载附件（后端流式接口，走 blob 后以原始文件名保存） */
export async function downloadAttachment(id: string, fileName: string): Promise<void> {
  const blob = await requestBlob(`/attachments/${id}`)
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = fileName
  link.click()
  URL.revokeObjectURL(url)
}

/** 按执行项列附件（挂在该计划项上的附件，按上传序；读=所有登录用户） */
export function listPlanItemAttachments(planId: string, itemId: string): Promise<AttachmentInfo[]> {
  return request<AttachmentInfo[]>('GET', `/plans/${planId}/items/${itemId}/attachments`)
}

/** 失败计划项一键转缺陷草稿（预填标题=用例标题、复现步骤；attachmentIds 缺省自动取该项附件） */
export function createDefectDraft(
  planId: string,
  itemId: string,
  req: CreateDefectDraftRequest = {},
): Promise<DefectDraftInfo> {
  return request<DefectDraftInfo>('POST', `/plans/${planId}/items/${itemId}/defect-draft`, { body: req })
}

export function listDefectDrafts(projectId: string): Promise<DefectDraftInfo[]> {
  return request<DefectDraftInfo[]>('GET', `/projects/${projectId}/defect-drafts`)
}

// ---- defects（缺陷域，M4）----

/** 创建缺陷（初始 open；写=身份门 defects:write，管理员直过） */
export function createDefect(projectId: string, req: CreateDefectRequest): Promise<DefectDetail> {
  return request<DefectDetail>('POST', `/projects/${projectId}/defects`, { body: req })
}

/** 项目内缺陷分页列表（status/severity/keyword/assignee_id 过滤 + limit/offset + total，创建倒序） */
export function listDefects(projectId: string, query: DefectListQuery): Promise<DefectListResponse> {
  const params = new URLSearchParams()
  if (query.status) params.set('status', query.status)
  if (query.severity) params.set('severity', query.severity)
  if (query.keyword) params.set('keyword', query.keyword)
  if (query.assignee_id) params.set('assignee_id', query.assignee_id)
  params.set('limit', String(query.limit))
  params.set('offset', String(query.offset))
  return request<DefectListResponse>('GET', `/projects/${projectId}/defects?${params.toString()}`)
}

/** 缺陷详情（基本信息 + 关联用例链接 + 评论时间线 + 最新 AI 分析） */
export function getDefect(defectId: string): Promise<DefectDetail> {
  return request<DefectDetail>('GET', `/defects/${defectId}`)
}

/** 修改缺陷（全字段可改；状态走合法迁移表非法 409） */
export function updateDefect(defectId: string, req: UpdateDefectRequest): Promise<DefectDetail> {
  return request<DefectDetail>('PATCH', `/defects/${defectId}`, { body: req })
}

/** 删除缺陷（级联删链接/评论/分析；身份门 defects:delete，管理员直过） */
export function deleteDefect(defectId: string): Promise<void> {
  return request<void>('DELETE', `/defects/${defectId}`)
}

/** 发表缺陷评论（source=web；创建与评论放开 developer） */
export function createDefectComment(
  defectId: string,
  req: CreateDefectCommentRequest,
): Promise<DefectCommentInfo> {
  return request<DefectCommentInfo>('POST', `/defects/${defectId}/comments`, { body: req })
}

/** 建立缺陷↔用例关联（同一缺陷+用例+类型唯一，重复 409） */
export function createDefectCaseLink(
  defectId: string,
  req: CreateDefectCaseLinkRequest,
): Promise<DefectCaseLinkInfo> {
  return request<DefectCaseLinkInfo>('POST', `/defects/${defectId}/case-links`, { body: req })
}

/** 删除缺陷与用例的关联 */
export function deleteDefectCaseLink(defectId: string, linkId: string): Promise<void> {
  return request<void>('DELETE', `/defects/${defectId}/case-links/${linkId}`)
}

/** 手动触发 AI 缺陷分析（同步生成并落历史表；provider 未配置 400；写=身份门 defects:write） */
export function analyzeDefect(defectId: string): Promise<DefectAIAnalysisInfo> {
  return request<DefectAIAnalysisInfo>('POST', `/defects/${defectId}/ai-analysis`)
}

/** 缺陷 AI 分析历史列表（创建倒序，含全文） */
export function listDefectAnalyses(defectId: string): Promise<DefectAIAnalysisInfo[]> {
  return request<DefectAIAnalysisInfo[]>('GET', `/defects/${defectId}/ai-analyses`)
}

/** 草稿转正式缺陷（title/description/discovered 链接从草稿带入；重复转 409；返回新缺陷详情） */
export function convertDefectDraft(draftId: string, req: ConvertDefectDraftRequest = {}): Promise<DefectDetail> {
  return request<DefectDetail>('POST', `/defect-drafts/${draftId}/convert`, { body: req })
}

// ---- envs（M3）----

export function listEnvs(): Promise<EnvInfo[]> {
  return request<EnvInfo[]>('GET', '/envs')
}

export function createEnv(req: CreateEnvRequest): Promise<EnvDetail> {
  return request<EnvDetail>('POST', '/envs', { body: req })
}

export function getEnv(envId: string): Promise<EnvDetail> {
  return request<EnvDetail>('GET', `/envs/${envId}`)
}

export function updateEnv(envId: string, req: UpdateEnvRequest): Promise<EnvDetail> {
  return request<EnvDetail>('PATCH', `/envs/${envId}`, { body: req })
}

export function deleteEnv(envId: string): Promise<void> {
  return request<void>('DELETE', `/envs/${envId}`)
}

export function listEnvVars(envId: string): Promise<EnvVarInfo[]> {
  return request<EnvVarInfo[]>('GET', `/envs/${envId}/vars`)
}

/** 创建变量（敏感值加密落库，返回脱敏值；需已配置加密密钥否则 400） */
export function createEnvVar(envId: string, req: CreateEnvVarRequest): Promise<EnvVarInfo> {
  return request<EnvVarInfo>('POST', `/envs/${envId}/vars`, { body: req })
}

export function deleteEnvVar(envId: string, varId: string): Promise<void> {
  return request<void>('DELETE', `/envs/${envId}/vars/${varId}`)
}

export function linkEnvProject(envId: string, projectId: string): Promise<EnvProjectInfo> {
  return request<EnvProjectInfo>('POST', `/envs/${envId}/projects/${projectId}`)
}

export function unlinkEnvProject(envId: string, projectId: string): Promise<void> {
  return request<void>('DELETE', `/envs/${envId}/projects/${projectId}`)
}

// ---- knowledge（知识库，M5）----

/** 目录平铺列表（含 parent_id 与物化路径 path，前端组树；所有登录用户可读） */
export function listKnowledgeNodes(projectId: string): Promise<KnowledgeNodeInfo[]> {
  return request<KnowledgeNodeInfo[]>('GET', `/projects/${projectId}/knowledge/nodes`)
}

/** 创建目录（目录树语义同模块树：同父下重名 409；写=身份门 knowledge:write） */
export function createKnowledgeNode(
  projectId: string,
  req: CreateKnowledgeNodeRequest,
): Promise<KnowledgeNodeInfo> {
  return request<KnowledgeNodeInfo>('POST', `/projects/${projectId}/knowledge/nodes`, { body: req })
}

/** 改名或移动（整棵子树 path 重算；parent_id 显式传 null 移回根级） */
export function updateKnowledgeNode(
  nodeId: string,
  req: UpdateKnowledgeNodeRequest,
): Promise<KnowledgeNodeInfo> {
  return request<KnowledgeNodeInfo>('PATCH', `/knowledge/nodes/${nodeId}`, { body: req })
}

/** 删除目录（非空目录——有子目录或直挂文档——409 拒绝） */
export function deleteKnowledgeNode(nodeId: string): Promise<void> {
  return request<void>('DELETE', `/knowledge/nodes/${nodeId}`)
}

/** 文档元数据列表（正文走详情接口；可按 node_id 与标题 keyword 过滤） */
export function listKnowledgeDocs(
  projectId: string,
  query: { node_id?: string; keyword?: string } = {},
): Promise<KnowledgeDocSummary[]> {
  const params = new URLSearchParams()
  if (query.node_id) params.set('node_id', query.node_id)
  if (query.keyword) params.set('keyword', query.keyword)
  const qs = params.toString()
  return request<KnowledgeDocSummary[]>(
    'GET',
    `/projects/${projectId}/knowledge/docs${qs ? `?${qs}` : ''}`,
  )
}

/** 创建文档（node_id 可空=未归类；title 非空、content_md ≤200KB） */
export function createKnowledgeDoc(
  projectId: string,
  req: CreateKnowledgeDocRequest,
): Promise<KnowledgeDocInfo> {
  return request<KnowledgeDocInfo>('POST', `/projects/${projectId}/knowledge/docs`, { body: req })
}

/** 文档详情（含 MD 全文） */
export function getKnowledgeDoc(docId: string): Promise<KnowledgeDocInfo> {
  return request<KnowledgeDocInfo>('GET', `/knowledge/docs/${docId}`)
}

/** 更新文档（覆盖语义，保存即生成版本快照） */
export function updateKnowledgeDoc(
  docId: string,
  req: UpdateKnowledgeDocRequest,
): Promise<KnowledgeDocInfo> {
  return request<KnowledgeDocInfo>('PATCH', `/knowledge/docs/${docId}`, { body: req })
}

/** 删除文档 */
export function deleteKnowledgeDoc(docId: string): Promise<void> {
  return request<void>('DELETE', `/knowledge/docs/${docId}`)
}

/** 文档版本列表（每次保存一个版本，按版本号降序；读=所有登录用户） */
export function listKnowledgeDocVersions(docId: string): Promise<KnowledgeDocVersionInfo[]> {
  return request<KnowledgeDocVersionInfo[]>('GET', `/knowledge/docs/${docId}/versions`)
}

/** 文档版本快照（含保存时刻的 MD 全文） */
export function getKnowledgeDocVersion(
  docId: string,
  version: number,
): Promise<KnowledgeDocVersionDetail> {
  return request<KnowledgeDocVersionDetail>('GET', `/knowledge/docs/${docId}/versions/${version}`)
}

/** 恢复指定版本（把该版本内容保存为最新并生成新版本，历史不破坏；写=身份门 knowledge:write） */
export function restoreKnowledgeDocVersion(docId: string, version: number): Promise<KnowledgeDocInfo> {
  return request<KnowledgeDocInfo>('POST', `/knowledge/docs/${docId}/versions/${version}/restore`)
}

/** 三源检索（文档/缺陷/用例，按类型分组各 top 5，doc → defect → case 顺序） */
export function searchKnowledge(
  projectId: string,
  q: string,
  type?: KnowledgeSearchType,
): Promise<KnowledgeSearchResult[]> {
  const params = new URLSearchParams({ q })
  if (type) params.set('type', type)
  return request<KnowledgeSearchResult[]>(
    'GET',
    `/projects/${projectId}/knowledge/search?${params.toString()}`,
  )
}

// ---- dashboard（度量看板，M5）----

/** 项目度量看板（三 section 纯读聚合：模块×用例数 / 计划通过率 / 缺陷分布） */
export function getProjectDashboard(projectId: string): Promise<DashboardResponse> {
  return request<DashboardResponse>('GET', `/projects/${projectId}/dashboard`)
}

/** 工作台全局概览（登录即可；按用户可见项目聚合计数 + 我的待办，受限身份对应计数置零） */
export function getOverview(): Promise<OverviewResponse> {
  return request<OverviewResponse>('GET', '/dashboard/overview')
}

// ---- users（用户管理，试用反馈）----

/** 用户列表（仅全局管理员；返回全量 UserInfo） */
export function listUsers(): Promise<UserInfo[]> {
  return request<UserInfo[]>('GET', '/users')
}

/** 全量用户简表（GET /users 无 query，任何登录用户可调用；管理员返回 UserInfo、
 *  非管理员返回 UserBrief，此处统一映射为精简结构——展示名解析/指派人候选共用） */
export async function fetchAllUsers(): Promise<UserBrief[]> {
  const rows = await request<Array<UserInfo | UserBrief>>('GET', '/users')
  return rows.map((u) => ({ id: u.id, username: u.username, display_name: u.display_name, job_role: u.job_role }))
}

/** 用户前缀搜索（任何登录用户；username/display_name 前缀命中，按 username 排序，≤20 条；返回精简字段——id/username/display_name/job_role，类型上复用 UserInfo） */
export function searchUsers(query: string): Promise<UserInfo[]> {
  return request<UserInfo[]>('GET', `/users?query=${encodeURIComponent(query)}`)
}

/** 创建用户（仅全局管理员；用户名唯一，撞名 409） */
export function createUser(req: CreateUserRequest): Promise<UserInfo> {
  return request<UserInfo>('POST', '/users', { body: req })
}

/** 修改显示名 / 用户身份 / 重置密码（仅全局管理员；至少提供其一；job_role 传 null 清空） */
export function updateUser(userId: string, req: UpdateUserRequest): Promise<UserInfo> {
  return request<UserInfo>('PATCH', `/users/${userId}`, { body: req })
}

/** 删除用户（仅全局管理员；被数据引用 409 带明细；其会话一并注销，审计日志保留） */
export function deleteUser(userId: string): Promise<void> {
  return request<void>('DELETE', `/users/${userId}`)
}

// ---- job-roles（身份字典，严格模式）----

/** 身份字典列表（仅全局管理员；按 id 升序，含引用用户数） */
export function listJobRoles(): Promise<JobRoleInfo[]> {
  return request<JobRoleInfo[]>('GET', '/job-roles')
}

/** 新增身份（仅全局管理员；name 全局唯一，撞名 409） */
export function createJobRole(req: CreateJobRoleRequest): Promise<JobRoleInfo> {
  return request<JobRoleInfo>('POST', '/job-roles', { body: req })
}

/** 身份改名（仅全局管理员；引用用户的 job_role 同步更新；新名撞名 409） */
export function updateJobRole(roleId: string, req: UpdateJobRoleRequest): Promise<JobRoleInfo> {
  return request<JobRoleInfo>('PATCH', `/job-roles/${roleId}`, { body: req })
}

/** 删除身份（仅全局管理员；仍被用户引用 409 带使用人数） */
export function deleteJobRole(roleId: string): Promise<void> {
  return request<void>('DELETE', `/job-roles/${roleId}`)
}

// ---- integrations（系统集成配置，仅全局管理员）----

/** 查看系统集成配置（敏感字段脱敏掩码，未配置为 null） */
export function getIntegrations(): Promise<IntegrationInfo> {
  return request<IntegrationInfo>('GET', '/integrations')
}

/** 修改系统集成配置（保存即时生效——AI/飞书/GitLab 客户端热重建；返回脱敏视图） */
export function updateIntegrations(req: UpdateIntegrationsRequest): Promise<IntegrationInfo> {
  return request<IntegrationInfo>('PATCH', '/integrations', { body: req })
}

// ---- pat（个人访问令牌，试用反馈）----

/** 创建 PAT（明文 token 仅本次响应返回，库内只存哈希） */
export function createPat(req: CreatePatRequest): Promise<PatCreated> {
  return request<PatCreated>('POST', '/pat', { body: req })
}

/** 当前用户 PAT 列表（不含明文 token） */
export function listPats(): Promise<PatInfo[]> {
  return request<PatInfo[]>('GET', '/pat')
}

/** 吊销 PAT（幂等；吊销后不可再用于鉴权） */
export function revokePat(id: string): Promise<void> {
  return request<void>('DELETE', `/pat/${id}`)
}

// ---- sessions（会话管理）----

/** 会话列表（仅全局管理员；按登录时间倒序；含当前会话标记，不含 token 明文） */
export function listSessions(): Promise<SessionInfo[]> {
  return request<SessionInfo[]>('GET', '/sessions')
}

/** 踢下线（仅全局管理员；不能踢当前会话，409 提示用退出登录） */
export function deleteSession(sessionId: string): Promise<void> {
  return request<void>('DELETE', `/sessions/${sessionId}`)
}

// ---- auth（账号自助）----

/** 自助修改密码（验证旧密码；成功后吊销其他登录会话，当前会话保留） */
export function changePassword(req: ChangePasswordRequest): Promise<void> {
  return request<void>('POST', '/auth/password', { body: req })
}

// ---- code analysis（AI 代码分析，M7）----

/** 发起 AI 代码分析（mr_ref=完整 MR URL 或纯 IID；建 pending 记录异步执行，前端轮询状态；
 *  写=身份门 codes:write，管理员直过） */
export function createCodeAnalysis(
  projectId: string,
  req: CreateCodeAnalysisRequest,
): Promise<CodeAnalysisInfo> {
  return request<CodeAnalysisInfo>('POST', `/projects/${projectId}/code/analyses`, { body: req })
}

/** 项目内分析分页列表（status/keyword/dimension 过滤 + limit/offset + total，创建倒序） */
export function listCodeAnalyses(
  projectId: string,
  query: CodeAnalysisListQuery,
): Promise<CodeAnalysisListResponse> {
  const params = new URLSearchParams()
  if (query.status) params.set('status', query.status)
  if (query.keyword) params.set('keyword', query.keyword)
  if (query.dimension) params.set('dimension', query.dimension)
  params.set('limit', String(query.limit))
  params.set('offset', String(query.offset))
  return request<CodeAnalysisListResponse>('GET', `/projects/${projectId}/code/analyses?${params.toString()}`)
}

/** 分析详情（MR 元信息/维度快照/findings/汇总/错误信息） */
export function getCodeAnalysis(projectId: string, analysisId: string): Promise<CodeAnalysisInfo> {
  return request<CodeAnalysisInfo>('GET', `/projects/${projectId}/code/analyses/${analysisId}`)
}

/** 删除分析记录（身份门 codes:delete；历史报告随之消失） */
export function deleteCodeAnalysis(projectId: string, analysisId: string): Promise<void> {
  return request<void>('DELETE', `/projects/${projectId}/code/analyses/${analysisId}`)
}

/** 重新分析（复制原 MR 编号与维度快照建新 pending 记录，历史保留） */
export function reanalyzeCodeAnalysis(
  projectId: string,
  analysisId: string,
): Promise<CodeAnalysisInfo> {
  return request<CodeAnalysisInfo>('POST', `/projects/${projectId}/code/analyses/${analysisId}/reanalyze`)
}

/** 下载 HTML 报告（?download=1 附件下载，文件名 code-analysis-{id}.html；走 blob 保存） */
export async function downloadCodeReport(projectId: string, analysisId: string): Promise<void> {
  const blob = await requestBlob(`/projects/${projectId}/code/analyses/${analysisId}/report?download=1`)
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `code-analysis-${analysisId}.html`
  link.click()
  URL.revokeObjectURL(url)
}

/** 维度字典列表（按 sort 升序；仅全局管理员——发起页下拉数据源，非管理员 403 前端容错） */
export function listCodeDimensions(): Promise<CodeDimensionInfo[]> {
  return request<CodeDimensionInfo[]>('GET', '/code/dimensions')
}

/** 新增维度（仅全局管理员；key 全局唯一撞名 409） */
export function createCodeDimension(req: CreateCodeDimensionRequest): Promise<CodeDimensionInfo> {
  return request<CodeDimensionInfo>('POST', '/code/dimensions', { body: req })
}

/** 修改维度（key/label/sort/options 至少其一；options 整体替换） */
export function updateCodeDimension(
  dimensionId: string,
  req: UpdateCodeDimensionRequest,
): Promise<CodeDimensionInfo> {
  return request<CodeDimensionInfo>('PUT', `/code/dimensions/${dimensionId}`, { body: req })
}

/** 删除维度（仅全局管理员；分析记录存快照不受影响） */
export function deleteCodeDimension(dimensionId: string): Promise<void> {
  return request<void>('DELETE', `/code/dimensions/${dimensionId}`)
}
