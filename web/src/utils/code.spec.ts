import { describe, expect, it } from 'vitest'

import {
  analysisStatusTagType,
  buildDefectDraftFromFinding,
  dimensionLabel,
  findingSeverityTag,
  severityCountTags,
  severityCounts,
  severityToDefect,
} from './code'
import type { CodeFinding } from '@/api/types'

describe('analysisStatusTagType 状态 → tag 类型', () => {
  it('pending 灰 / running 蓝 / done 绿 / failed 红', () => {
    expect(analysisStatusTagType('pending')).toBe('info')
    expect(analysisStatusTagType('running')).toBe('primary')
    expect(analysisStatusTagType('done')).toBe('success')
    expect(analysisStatusTagType('failed')).toBe('danger')
  })
})

describe('findingSeverityTag 严重级 → tag 样式', () => {
  it('P0 红 danger / P1 橙 warning / P2 黄 warning 浅底 / P3 灰 info', () => {
    expect(findingSeverityTag('P0')).toEqual({ type: 'danger', effect: 'dark' })
    expect(findingSeverityTag('P1')).toEqual({ type: 'warning', effect: 'dark' })
    expect(findingSeverityTag('P2')).toEqual({ type: 'warning', effect: 'plain' })
    expect(findingSeverityTag('P3')).toEqual({ type: 'info', effect: 'plain' })
  })
})

describe('severityToDefect 严重级 → 缺陷 severity 映射', () => {
  it('P0~P3 逐级映射 S0~S3', () => {
    expect(severityToDefect('P0')).toBe('S0')
    expect(severityToDefect('P1')).toBe('S1')
    expect(severityToDefect('P2')).toBe('S2')
    expect(severityToDefect('P3')).toBe('S3')
  })
})

describe('severityCounts / severityCountTags 问题计数', () => {
  it('空清单全 0；顺序固定 P0~P3', () => {
    expect(severityCounts([])).toEqual({ P0: 0, P1: 0, P2: 0, P3: 0 })
    const tags = severityCountTags([])
    expect(tags.map((x) => x.severity)).toEqual(['P0', 'P1', 'P2', 'P3'])
    expect(tags.every((x) => x.count === 0)).toBe(true)
  })

  it('按严重级累计计数', () => {
    const findings = [
      { severity: 'P1', file: 'a.go', line: 1, category: 'c', title: 't', description: 'd', suggestion: 's' },
      { severity: 'P1', file: 'a.go', line: 2, category: 'c', title: 't', description: 'd', suggestion: 's' },
      { severity: 'P0', file: 'a.go', line: 3, category: 'c', title: 't', description: 'd', suggestion: 's' },
    ] as CodeFinding[]
    expect(severityCounts(findings)).toEqual({ P0: 1, P1: 2, P2: 0, P3: 0 })
    expect(severityCountTags(findings)[0]).toEqual({ severity: 'P0', count: 1 })
  })
})

describe('dimensionLabel 维度快照展示文案', () => {
  it('有值「label: value」，无值「label」', () => {
    expect(dimensionLabel({ key: 'client', label: '客户端', value: 'android' })).toBe('客户端: android')
    expect(dimensionLabel({ key: 'client', label: '客户端', value: '' })).toBe('客户端')
  })
})

describe('buildDefectDraftFromFinding 一键转缺陷预填', () => {
  const finding: CodeFinding = {
    severity: 'P2',
    file: 'internal/service/login.go',
    line: 42,
    category: '正确性',
    title: '并发下计数器自增丢失',
    description: '多 goroutine 并发自增未加锁，计数可能丢失。',
    suggestion: '改用 atomic 或加互斥锁。',
  }
  const draft = buildDefectDraftFromFinding({
    finding,
    projectId: 'p1',
    analysisId: 'a1',
    mrIid: 51,
    mrTitle: '修复登录计数',
  })

  it('标题按「[代码分析] file:line title」拼装；severity 映射 S0~S3、priority 沿用 P0~P3', () => {
    expect(draft.title).toBe('[代码分析] internal/service/login.go:42 并发下计数器自增丢失')
    expect(draft.severity).toBe('S2')
    expect(draft.priority).toBe('P2')
  })

  it('描述为 markdown：含类别/位置/描述/建议/报告链接', () => {
    expect(draft.description).toContain('**类别**：正确性')
    expect(draft.description).toContain('**位置**：internal/service/login.go:42')
    expect(draft.description).toContain('## 问题描述')
    expect(draft.description).toContain('多 goroutine 并发自增未加锁')
    expect(draft.description).toContain('## 修复建议')
    expect(draft.description).toContain('改用 atomic 或加互斥锁')
    expect(draft.description).toContain('/projects/p1/code/reports/a1')
  })

  it('line=0 时位置只显示文件路径；MR 标题为空不拼书名号', () => {
    const d = buildDefectDraftFromFinding({
      finding: { ...finding, line: 0 },
      projectId: 'p1',
      analysisId: 'a1',
      mrIid: 51,
      mrTitle: '',
    })
    expect(d.description).toContain('**位置**：internal/service/login.go')
    expect(d.description).toContain('MR !51')
    expect(d.description).not.toContain('「」')
  })

  it('超长标题截断到 256 字符以内（后端校验上限）', () => {
    const long = buildDefectDraftFromFinding({
      finding: { ...finding, title: 'x'.repeat(300) },
      projectId: 'p1',
      analysisId: 'a1',
      mrIid: 51,
      mrTitle: '',
    })
    expect(long.title.length).toBeLessThanOrEqual(256)
    expect(long.title.startsWith('[代码分析] internal/service/login.go:42 ')).toBe(true)
    expect(long.title.endsWith('…')).toBe(true)
  })
})
