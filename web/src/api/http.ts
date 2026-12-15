import { i18n } from '@/i18n'
import type { CaseVersionConflict } from './types'

const BASE = '/api/v1'

/** API 错误：携带 HTTP 状态与解析后的响应体（409 冲突渲染依赖 payload） */
export class ApiError extends Error {
  status: number
  payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.payload = payload
  }
}

/**
 * 判定错误是否为用例乐观锁版本冲突（PATCH/restore 409 且带 conflicts 结构）；
 * 是则返回冲突数据，否则返回 null（普通 409 如编号撞号仍走错误提示）。
 */
export function asVersionConflict(err: unknown): CaseVersionConflict | null {
  if (!(err instanceof ApiError) || err.status !== 409) return null
  const payload = err.payload as Partial<CaseVersionConflict> | null
  if (
    payload &&
    typeof payload.message === 'string' &&
    typeof payload.current_version === 'number' &&
    Array.isArray(payload.conflicts)
  ) {
    return payload as CaseVersionConflict
  }
  return null
}

/** 统一的错误文案（ElMessage 用）；后端 message 优先 */
export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) return err.message
  if (err instanceof Error && err.message) return err.message
  return i18n.global.t('common.error.network')
}

function readMessage(payload: unknown): string | null {
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message) return message
  }
  return null
}

// 动态引入避免循环依赖（router → stores/auth → api/http）
async function handleUnauthorized(): Promise<void> {
  const { useAuthStore } = await import('@/stores/auth')
  const { default: router } = await import('@/router')
  useAuthStore().user = null
  if (router.currentRoute.value.name === 'login') return
  const current = router.currentRoute.value.fullPath
  await router.push({ name: 'login', query: current !== '/' ? { redirect: current } : {} })
}

export interface RequestOptions {
  body?: unknown
  /** 401 时不跳登录页（登录/会话探测接口自身需要处理 401） */
  skipAuthRedirect?: boolean
}

/** 统一请求入口：自动带凭证、JSON 序列化（FormData 走 multipart 由浏览器补边界）、错误 message 提取、401 跳登录 */
export async function request<T>(method: string, path: string, options: RequestOptions = {}): Promise<T> {
  let res: Response
  try {
    const form = options.body instanceof FormData ? options.body : null
    const body: BodyInit | undefined =
      options.body === undefined ? undefined : form !== null ? form : JSON.stringify(options.body)
    res = await fetch(`${BASE}${path}`, {
      method,
      credentials: 'same-origin',
      headers: body === undefined || form !== null ? undefined : { 'Content-Type': 'application/json' },
      body,
    })
  } catch {
    throw new ApiError(0, i18n.global.t('common.error.network'))
  }

  if (res.status === 401 && !options.skipAuthRedirect) {
    await handleUnauthorized()
    throw new ApiError(401, i18n.global.t('common.error.unauthorized'))
  }

  if (res.status === 204) {
    return undefined as T
  }

  let payload: unknown = null
  try {
    payload = await res.json()
  } catch {
    payload = null
  }

  if (!res.ok) {
    const message = readMessage(payload) ?? i18n.global.t('common.error.requestFailed', { status: res.status })
    throw new ApiError(res.status, message, payload)
  }
  return payload as T
}

/** 文件下载入口：带凭证请求，错误（含 401）处理与 request 一致；成功返回 Blob */
export async function requestBlob(path: string): Promise<Blob> {
  let res: Response
  try {
    res = await fetch(`${BASE}${path}`, { method: 'GET', credentials: 'same-origin' })
  } catch {
    throw new ApiError(0, i18n.global.t('common.error.network'))
  }

  if (res.status === 401) {
    await handleUnauthorized()
    throw new ApiError(401, i18n.global.t('common.error.unauthorized'))
  }

  if (!res.ok) {
    let payload: unknown = null
    try {
      payload = await res.json()
    } catch {
      payload = null
    }
    const message = readMessage(payload) ?? i18n.global.t('common.error.requestFailed', { status: res.status })
    throw new ApiError(res.status, message, payload)
  }
  return res.blob()
}
