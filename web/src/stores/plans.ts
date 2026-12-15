import { ref } from 'vue'
import { defineStore } from 'pinia'

import { fetchAllUsers, listTestPlans } from '@/api/litmus'
import type { TestPlanInfo } from '@/api/types'

// 计划列表页的列表态与用户名映射（执行页的计划详情留在组件内，同生成审阅页模式）
export const usePlansStore = defineStore('plans', () => {
  const projectId = ref('')

  const plans = ref<TestPlanInfo[]>([])
  const plansLoading = ref(false)

  // ---- 用户（创建人/执行人 → 展示名；数据源=全量用户简表） ----
  const memberNames = ref<Record<string, string>>({})

  async function init(pid: string): Promise<void> {
    projectId.value = pid
    plans.value = []
    await Promise.all([fetchPlans(), fetchMembers()])
  }

  async function fetchPlans(): Promise<void> {
    if (!projectId.value) return
    plansLoading.value = true
    try {
      plans.value = await listTestPlans(projectId.value)
    } finally {
      plansLoading.value = false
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

  function memberName(id: string | null | undefined): string {
    if (!id) return ''
    return memberNames.value[id] ?? id
  }

  return { projectId, plans, plansLoading, memberNames, init, fetchPlans, fetchMembers, memberName }
})
