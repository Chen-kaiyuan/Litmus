import type { GenerationStatus } from '@/api/types'

/** 会话状态 → el-tag 颜色（审阅视图与列表共用） */
export function generationStatusTagType(status: GenerationStatus): 'primary' | 'warning' | 'success' | 'danger' | 'info' {
  switch (status) {
    case 'plan_review':
      return 'primary'
    case 'cases_review':
      return 'warning'
    case 'adopted':
      return 'success'
    case 'failed':
      return 'danger'
    default:
      return 'info' // draft / generating 瞬时态
  }
}
