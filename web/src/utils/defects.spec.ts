import { describe, expect, it } from 'vitest'

import {
  DEFECT_STATUSES,
  DEFECT_STATUS_TRANSITIONS,
  defectPriorityTagType,
  defectSeverityTagType,
  defectStatusTagType,
  transitionTargets,
} from './defects'

// 迁移表须与后端 internal/api 缺陷状态机一致（open→…→closed）
describe('缺陷状态迁移表', () => {
  it('每个声明状态都有迁移表条目', () => {
    for (const status of DEFECT_STATUSES) {
      expect(DEFECT_STATUS_TRANSITIONS[status]).toBeDefined()
    }
  })

  it('closed 为终态，无出边', () => {
    expect(transitionTargets('closed')).toEqual([])
  })

  it('open → confirmed/resolved/rejected', () => {
    expect(transitionTargets('open')).toEqual(['confirmed', 'resolved', 'rejected'])
  })

  it('resolved 可重开回 open（按钮显示为「重新打开」）', () => {
    expect(DEFECT_STATUS_TRANSITIONS.resolved).toContain('open')
  })

  it('迁移目标均为合法状态（防拼写错误导致死链）', () => {
    for (const targets of Object.values(DEFECT_STATUS_TRANSITIONS)) {
      for (const target of targets) {
        expect(DEFECT_STATUSES).toContain(target)
      }
    }
  })
})

describe('缺陷标签颜色映射', () => {
  it('状态：open=danger / confirmed=warning / resolved=primary / verified=success / 其余=info', () => {
    expect(defectStatusTagType('open')).toBe('danger')
    expect(defectStatusTagType('confirmed')).toBe('warning')
    expect(defectStatusTagType('resolved')).toBe('primary')
    expect(defectStatusTagType('verified')).toBe('success')
    expect(defectStatusTagType('rejected')).toBe('info')
    expect(defectStatusTagType('closed')).toBe('info')
  })

  it('严重级：S0=danger / S1=warning / S2=primary / S3=info', () => {
    expect(defectSeverityTagType('S0')).toBe('danger')
    expect(defectSeverityTagType('S1')).toBe('warning')
    expect(defectSeverityTagType('S2')).toBe('primary')
    expect(defectSeverityTagType('S3')).toBe('info')
  })

  it('优先级：P0=danger / P1=warning / P2=primary / P3=info', () => {
    expect(defectPriorityTagType('P0')).toBe('danger')
    expect(defectPriorityTagType('P1')).toBe('warning')
    expect(defectPriorityTagType('P2')).toBe('primary')
    expect(defectPriorityTagType('P3')).toBe('info')
  })
})
