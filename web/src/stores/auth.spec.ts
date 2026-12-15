import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError, request } from '@/api/http'

import { useAuthStore } from './auth'

// mock HTTP 层：store 逻辑不依赖真实网络；ApiError 形态与 api/http.ts 保持一致
vi.mock('@/api/http', () => ({
  ApiError: class ApiError extends Error {
    status: number
    payload: unknown
    constructor(status: number, message: string, payload: unknown = null) {
      super(message)
      this.name = 'ApiError'
      this.status = status
      this.payload = payload
    }
  },
  request: vi.fn(),
}))

const mockedRequest = vi.mocked(request)

const fakeUser = {
  id: '900000000000000001',
  username: 'admin',
  display_name: '管理员',
  job_role: '平台管理员',
  is_admin: true,
  identity_permissions: null as string[] | null,
}

describe('auth store 登录态', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('login 成功：缓存用户并返回 ok', async () => {
    mockedRequest.mockResolvedValue(fakeUser)
    const store = useAuthStore()
    const result = await store.login('admin', 'Litmus-2026!')
    expect(result).toBe('ok')
    expect(store.user).toEqual(fakeUser)
    expect(mockedRequest).toHaveBeenCalledWith('POST', '/auth/login', {
      body: { username: 'admin', password: 'Litmus-2026!' },
      skipAuthRedirect: true,
    })
  })

  it('login 密码错误（401）：返回 invalid 且不缓存用户', async () => {
    mockedRequest.mockRejectedValue(new ApiError(401, '用户名或密码错误'))
    const store = useAuthStore()
    const result = await store.login('admin', 'wrong-password')
    expect(result).toBe('invalid')
    expect(store.user).toBeNull()
  })

  it('login 网络异常：返回 network', async () => {
    mockedRequest.mockRejectedValue(new TypeError('fetch failed'))
    const store = useAuthStore()
    const result = await store.login('admin', 'whatever')
    expect(result).toBe('network')
    expect(store.user).toBeNull()
  })

  it('fetchMe 成功：置用户与 checked 标记', async () => {
    mockedRequest.mockResolvedValue(fakeUser)
    const store = useAuthStore()
    expect(await store.fetchMe()).toBe(true)
    expect(store.user).toEqual(fakeUser)
    expect(store.checked).toBe(true)
    expect(mockedRequest).toHaveBeenCalledWith('GET', '/auth/me', { skipAuthRedirect: true })
  })

  it('fetchMe 失败（未登录 401）：清空用户但 checked 置位（不再重复探测）', async () => {
    mockedRequest.mockRejectedValue(new ApiError(401, 'unauthorized'))
    const store = useAuthStore()
    expect(await store.fetchMe()).toBe(false)
    expect(store.user).toBeNull()
    expect(store.checked).toBe(true)
  })

  it('logout：即使后端请求失败也清空本地用户态', async () => {
    mockedRequest.mockRejectedValue(new ApiError(500, 'server boom'))
    const store = useAuthStore()
    store.user = fakeUser
    await store.logout()
    expect(store.user).toBeNull()
    expect(mockedRequest).toHaveBeenCalledWith('POST', '/auth/logout', { skipAuthRedirect: true })
  })
})
