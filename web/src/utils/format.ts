import type { CaseStep } from '@/api/types'

/** RFC3339 → 本地时间字符串（列表/版本展示） */
export function formatDateTime(value: string | null | undefined): string {
  if (!value) return ''
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString('zh-CN', { hour12: false })
}

export function isTags(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((item) => typeof item === 'string')
}

export function isSteps(value: unknown): value is CaseStep[] {
  return (
    Array.isArray(value) &&
    value.every(
      (item) =>
        item !== null &&
        typeof item === 'object' &&
        'step' in item &&
        'expected' in item,
    )
  )
}
