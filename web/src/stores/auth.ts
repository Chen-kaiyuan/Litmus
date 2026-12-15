import { ref } from 'vue'
import { defineStore } from 'pinia'

import { ApiError, request } from '@/api/http'

export type LoginResult = 'ok' | 'invalid' | 'network'

export interface CurrentUser {
  id: string
  username: string
  display_name: string
  /** 用户身份（自由文本，未设置为 null） */
  job_role: string | null
  is_admin: boolean
  /** 身份权限（身份字典项的 permissions；null/空=不限制，元素形如 cases:write / *） */
  identity_permissions: string[] | null
}

// 登录态（session cookie 由后端管理，前端只缓存 /auth/me 结果）
export const useAuthStore = defineStore('auth', () => {
  const user = ref<CurrentUser | null>(null)
  const checked = ref(false)

  async function fetchMe(): Promise<boolean> {
    try {
      user.value = await request<CurrentUser>('GET', '/auth/me', { skipAuthRedirect: true })
      return true
    } catch {
      user.value = null
      return false
    } finally {
      checked.value = true
    }
  }

  async function login(username: string, password: string): Promise<LoginResult> {
    try {
      user.value = await request<CurrentUser>('POST', '/auth/login', {
        body: { username, password },
        skipAuthRedirect: true,
      })
      return 'ok'
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return 'invalid'
      return 'network'
    }
  }

  async function logout(): Promise<void> {
    try {
      await request<void>('POST', '/auth/logout', { skipAuthRedirect: true })
    } catch {
      // 网络异常时也清理本地态，cookie 由后端过期兜底
    }
    user.value = null
  }

  return { user, checked, fetchMe, login, logout }
})
