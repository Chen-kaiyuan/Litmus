import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import { createProject, getProject, listProjects, updateProject } from '@/api/litmus'
import type { CreateProjectRequest, ProjectInfo, UpdateProjectRequest } from '@/api/types'
import { useAuthStore } from './auth'

// localStorage 键：双层导航「测试管理」模块记忆的当前项目
const ACTIVE_PROJECT_KEY = 'litmus.activeProjectId'

// 项目列表 + 当前项目（用例库页消费）；写权限判定：身份权限（管理员全放行，身份未配置不限制）
export const useProjectsStore = defineStore('projects', () => {
  const auth = useAuthStore()

  const list = ref<ProjectInfo[]>([])
  const listLoading = ref(false)
  const listLoaded = ref(false)

  const current = ref<ProjectInfo | null>(null)
  const currentLoading = ref(false)

  // 选中项目（「测试管理」模块记忆的项目；路由内以 projectId 参数为准，两者由 App.vue 同步）
  const activeProjectId = ref<string | null>(localStorage.getItem(ACTIVE_PROJECT_KEY))

  /** 身份权限判定（身份绑权限，交集收窄）：管理员全放行；身份未配置（null/空）不限制；
   *  配置后仅命中 `${resource}:${action}` 或 `*` 才放行（身份只收窄，与后端 identityAllows 一致） */
  function identityAllows(resource: string, action: string): boolean {
    if (auth.user?.is_admin === true) return true
    const perms = auth.user?.identity_permissions
    if (!perms || perms.length === 0) return true
    return perms.includes(`${resource}:${action}`) || perms.includes('*')
  }

  /** 用例库写权限（模块树 + 用例的建改删；资源域 cases） */
  const canWriteCases = computed(() => identityAllows('cases', 'write'))

  /** 缺陷创建/评论权限（后端把创建与评论放开 developer；资源域 defects） */
  const canCommentDefects = computed(() => identityAllows('defects', 'write'))

  /** 缺陷业务写权限（改字段/状态/关联/草稿转正式；资源域 defects） */
  const canWriteDefects = computed(() => identityAllows('defects', 'write'))

  /** 测试计划写权限（新建/删除计划；资源域 plans） */
  const canWritePlans = computed(() => identityAllows('plans', 'write'))

  /** 执行写权限（执行结果提交/附件上传/失败转草稿；资源域 executions） */
  const canWriteExecutions = computed(() => identityAllows('executions', 'write'))

  /** AI 生成写权限（发起生成/采纳驳回/重新生成；资源域 generations） */
  const canWriteGenerations = computed(() => identityAllows('generations', 'write'))

  /** AI 会话删除权限（删除会话比写更细一档；资源域 generations，动作 delete） */
  const canDeleteGenerations = computed(() => identityAllows('generations', 'delete'))

  /** 知识库写权限（目录增删改/文档建改；资源域 knowledge） */
  const canWriteKnowledge = computed(() => identityAllows('knowledge', 'write'))

  /** AI 代码分析写权限（发起/重新分析；资源域 codes） */
  const canWriteCodes = computed(() => identityAllows('codes', 'write'))

  /** AI 代码分析删除权限（删历史记录；资源域 codes，动作 delete） */
  const canDeleteCodes = computed(() => identityAllows('codes', 'delete'))

  /** 环境写权限（创建/启停/关联/变量；资源域 envs） */
  const canWriteEnvs = computed(() => identityAllows('envs', 'write'))

  /** 环境删除权限（资源域 envs，动作 delete） */
  const canDeleteEnvs = computed(() => identityAllows('envs', 'delete'))

  /** 是否可管理项目（项目设置；后端 PATCH/DELETE projects 已收归全局管理员；资源域 projects） */
  const canManageProject = computed(() => auth.user?.is_admin === true)

  async function fetchList(force = false): Promise<void> {
    if (listLoading.value || (listLoaded.value && !force)) return
    listLoading.value = true
    try {
      list.value = await listProjects()
      listLoaded.value = true
      // 后端项目列表全员可见：选中项目不在列表中即已被删，自动清除
      if (activeProjectId.value && !list.value.some((p) => p.id === activeProjectId.value)) {
        clearActiveProject()
      }
    } finally {
      listLoading.value = false
    }
  }

  async function fetchCurrent(projectId: string): Promise<ProjectInfo> {
    currentLoading.value = true
    try {
      current.value = await getProject(projectId)
      return current.value
    } finally {
      currentLoading.value = false
    }
  }

  async function create(req: CreateProjectRequest): Promise<ProjectInfo> {
    const created = await createProject(req)
    await fetchList(true)
    return created
  }

  /** 修改项目（PATCH；本地同步列表与 current 缓存，不整体重拉） */
  async function update(projectId: string, req: UpdateProjectRequest): Promise<ProjectInfo> {
    const updated = await updateProject(projectId, req)
    const idx = list.value.findIndex((p) => p.id === updated.id)
    if (idx >= 0) list.value.splice(idx, 1, updated)
    if (current.value?.id === updated.id) current.value = updated
    return updated
  }

  function clearCurrent(): void {
    current.value = null
  }

  /** 设置选中项目并持久化到 localStorage */
  function setActiveProject(id: string): void {
    activeProjectId.value = id
    localStorage.setItem(ACTIVE_PROJECT_KEY, id)
  }

  /** 清除选中项目（含 localStorage） */
  function clearActiveProject(): void {
    activeProjectId.value = null
    localStorage.removeItem(ACTIVE_PROJECT_KEY)
  }

  /** 登出清空会话缓存（选中项目 + 当前项目 + 列表缓存） */
  function resetSession(): void {
    clearActiveProject()
    clearCurrent()
    list.value = []
    listLoaded.value = false
  }

  return {
    list,
    listLoading,
    listLoaded,
    current,
    currentLoading,
    activeProjectId,
    canWriteCases,
    canCommentDefects,
    canWriteDefects,
    canWritePlans,
    canWriteExecutions,
    canWriteGenerations,
    canDeleteGenerations,
    canWriteKnowledge,
    canWriteCodes,
    canDeleteCodes,
    canWriteEnvs,
    canDeleteEnvs,
    canManageProject,
    fetchList,
    fetchCurrent,
    create,
    update,
    clearCurrent,
    setActiveProject,
    clearActiveProject,
    resetSession,
  }
})
