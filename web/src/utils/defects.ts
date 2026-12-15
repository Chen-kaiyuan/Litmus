import type { DefectPriority, DefectSeverity, DefectStatus } from '@/api/types'

export const DEFECT_SEVERITIES: DefectSeverity[] = ['S0', 'S1', 'S2', 'S3']

export const DEFECT_PRIORITIES: DefectPriority[] = ['P0', 'P1', 'P2', 'P3']

export const DEFECT_STATUSES: DefectStatus[] = ['open', 'confirmed', 'resolved', 'verified', 'rejected', 'closed']

/**
 * 缺陷状态合法迁移表（与后端一致）：
 * open→confirmed/resolved/rejected；confirmed→resolved/rejected；
 * resolved→verified/open（重开）；verified→closed；rejected→closed；其余迁移 409。
 */
export const DEFECT_STATUS_TRANSITIONS: Record<DefectStatus, DefectStatus[]> = {
  open: ['confirmed', 'resolved', 'rejected'],
  confirmed: ['resolved', 'rejected'],
  resolved: ['verified', 'open'],
  verified: ['closed'],
  rejected: ['closed'],
  closed: [],
}

/** 状态操作栏按钮目标（resolved→open 显示为「重新打开」） */
export function transitionTargets(status: DefectStatus): DefectStatus[] {
  return DEFECT_STATUS_TRANSITIONS[status]
}

export function defectStatusTagType(
  status: DefectStatus,
): 'danger' | 'warning' | 'primary' | 'success' | 'info' {
  if (status === 'open') return 'danger'
  if (status === 'confirmed') return 'warning'
  if (status === 'resolved') return 'primary'
  if (status === 'verified') return 'success'
  return 'info'
}

export function defectSeverityTagType(
  severity: DefectSeverity,
): 'danger' | 'warning' | 'primary' | 'info' {
  if (severity === 'S0') return 'danger'
  if (severity === 'S1') return 'warning'
  if (severity === 'S2') return 'primary'
  return 'info'
}

export function defectPriorityTagType(priority: DefectPriority): 'danger' | 'warning' | 'primary' | 'info' {
  if (priority === 'P0') return 'danger'
  if (priority === 'P1') return 'warning'
  if (priority === 'P2') return 'primary'
  return 'info'
}
