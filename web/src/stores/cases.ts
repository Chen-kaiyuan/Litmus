import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import {
  createModule,
  deleteModule,
  fetchAllUsers,
  listCases,
  listModules,
  updateModule,
} from '@/api/litmus'
import type { CaseInfo, CasePriority, ModuleInfo } from '@/api/types'

export interface ModuleTreeNode {
  id: string
  name: string
  children: ModuleTreeNode[]
}

export const PAGE_SIZE = 20

export const PRIORITIES: CasePriority[] = ['P0', 'P1', 'P2', 'P3']

// 用例库页的模块树 / 用例列表 / 用户名映射（编辑器表单态留在组件内，不入全局 store）
export const useCasesStore = defineStore('cases', () => {
  const projectId = ref('')

  // ---- 模块树 ----
  const modules = ref<ModuleInfo[]>([])
  const modulesLoading = ref(false)
  const selectedModuleId = ref<string | null>(null) // null = 全部用例

  // ---- 用户（版本列表的 created_by → 展示名；数据源=全量用户简表） ----
  const memberNames = ref<Record<string, string>>({})

  // ---- 用例列表 ----
  const cases = ref<CaseInfo[]>([])
  const casesTotal = ref(0)
  const casesLoading = ref(false)
  const keyword = ref('')
  const priority = ref<CasePriority | ''>('')
  const page = ref(1)

  const moduleTree = computed<ModuleTreeNode[]>(() => {
    const nodes = new Map<string, ModuleTreeNode>()
    const roots: ModuleTreeNode[] = []
    for (const m of modules.value) nodes.set(m.id, { id: m.id, name: m.name, children: [] })
    for (const m of modules.value) {
      const node = nodes.get(m.id)
      if (!node) continue
      const parent = m.parent_id ? nodes.get(m.parent_id) : undefined
      if (parent) parent.children.push(node)
      else roots.push(node)
    }
    return roots
  })

  const moduleMap = computed<Record<string, ModuleInfo>>(() =>
    Object.fromEntries(modules.value.map((m) => [m.id, m])),
  )

  const firstModuleId = computed(() => (modules.value.length > 0 ? modules.value[0]!.id : null))

  function moduleName(id: string | null | undefined): string {
    if (!id) return ''
    return moduleMap.value[id]?.name ?? id
  }

  function memberName(id: string | null | undefined): string {
    if (!id) return ''
    return memberNames.value[id] ?? id
  }

  async function init(pid: string): Promise<void> {
    projectId.value = pid
    selectedModuleId.value = null
    keyword.value = ''
    priority.value = ''
    page.value = 1
    cases.value = []
    casesTotal.value = 0
    await Promise.all([fetchModules(), fetchMembers(), fetchCases()])
  }

  async function fetchModules(): Promise<void> {
    if (!projectId.value) return
    modulesLoading.value = true
    try {
      modules.value = await listModules(projectId.value)
    } finally {
      modulesLoading.value = false
    }
  }

  async function fetchMembers(): Promise<void> {
    try {
      const users = await fetchAllUsers()
      const names: Record<string, string> = {}
      for (const u of users) names[u.id] = u.display_name || u.username
      memberNames.value = names
    } catch {
      // 用户名仅用于展示，失败时回退显示用户 ID
      memberNames.value = {}
    }
  }

  async function fetchCases(): Promise<void> {
    if (!projectId.value) return
    casesLoading.value = true
    try {
      const res = await listCases(projectId.value, {
        module_id: selectedModuleId.value ?? undefined,
        keyword: keyword.value.trim() || undefined,
        priority: priority.value || undefined,
        limit: PAGE_SIZE,
        offset: (page.value - 1) * PAGE_SIZE,
      })
      cases.value = res.items
      casesTotal.value = res.total
    } finally {
      casesLoading.value = false
    }
  }

  /** 筛选/搜索条件变化：回到第一页再拉取 */
  function resetAndFetch(): Promise<void> {
    page.value = 1
    return fetchCases()
  }

  function selectModule(moduleId: string | null): Promise<void> {
    if (selectedModuleId.value === moduleId) return Promise.resolve()
    selectedModuleId.value = moduleId
    return resetAndFetch()
  }

  async function addModule(name: string, parentId: string | null): Promise<void> {
    await createModule(
      projectId.value,
      parentId ? { name, parent_id: parentId } : { name },
    )
    await fetchModules()
  }

  async function renameModule(moduleId: string, name: string): Promise<void> {
    await updateModule(moduleId, { name })
    await fetchModules()
  }

  /** parentId 传 null = 显式移回根级（请求体 parent_id: null） */
  async function moveModule(moduleId: string, parentId: string | null): Promise<void> {
    await updateModule(moduleId, { parent_id: parentId })
    await fetchModules()
  }

  async function removeModule(moduleId: string): Promise<void> {
    await deleteModule(moduleId)
    await fetchModules()
    if (selectedModuleId.value === moduleId) {
      selectedModuleId.value = null
    }
    await fetchCases()
  }

  return {
    projectId,
    modules,
    modulesLoading,
    selectedModuleId,
    memberNames,
    cases,
    casesTotal,
    casesLoading,
    keyword,
    priority,
    page,
    moduleTree,
    moduleMap,
    firstModuleId,
    moduleName,
    memberName,
    init,
    fetchModules,
    fetchMembers,
    fetchCases,
    resetAndFetch,
    selectModule,
    addModule,
    renameModule,
    moveModule,
    removeModule,
  }
})
