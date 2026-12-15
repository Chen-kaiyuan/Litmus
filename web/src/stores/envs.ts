import { ref } from 'vue'
import { defineStore } from 'pinia'

import { listEnvs } from '@/api/litmus'
import type { EnvInfo } from '@/api/types'

// 环境列表（全局维度，不挂项目下；环境详情留在详情抽屉组件内）
export const useEnvsStore = defineStore('envs', () => {
  const envs = ref<EnvInfo[]>([])
  const loading = ref(false)
  const loaded = ref(false)

  async function fetchEnvs(force = false): Promise<void> {
    if (loading.value || (loaded.value && !force)) return
    loading.value = true
    try {
      envs.value = await listEnvs()
      loaded.value = true
    } finally {
      loading.value = false
    }
  }

  return { envs, loading, loaded, fetchEnvs }
})
