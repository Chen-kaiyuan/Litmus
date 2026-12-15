import { ref } from 'vue'
import { defineStore } from 'pinia'

export type HealthStatus = 'unknown' | 'ok' | 'error'

// 健康检查状态（首页消费）；后端 API 走 vite 代理或同源部署，无需拼 baseURL
export const useHealthStore = defineStore('health', () => {
  const status = ref<HealthStatus>('unknown')

  async function check(): Promise<void> {
    try {
      const res = await fetch('/api/v1/health')
      const data: { status?: string } = await res.json()
      status.value = data.status === 'ok' ? 'ok' : 'error'
    } catch {
      status.value = 'error'
    }
  }

  return { status, check }
})
