import { describe, expect, it } from 'vitest'

import { formatDateTime, isSteps, isTags } from './format'

describe('formatDateTime', () => {
  it('空值返回空字符串（列表空单元格兜底）', () => {
    expect(formatDateTime(null)).toBe('')
    expect(formatDateTime(undefined)).toBe('')
    expect(formatDateTime('')).toBe('')
  })

  it('非法时间字符串原样返回（不吞数据，便于排查）', () => {
    expect(formatDateTime('not-a-date')).toBe('not-a-date')
  })

  it('RFC3339 渲染为 zh-CN 本地时间（24 小时制）', () => {
    const text = formatDateTime('2026-11-27T10:30:00Z')
    expect(text).toMatch(/^\d{4}\/\d{1,2}\/\d{1,2} \d{1,2}:\d{2}:\d{2}$/)
    expect(text).not.toContain('AM')
    expect(text).not.toContain('PM')
  })
})

describe('isTags（diff 值类型守卫）', () => {
  it('字符串数组判定为 tags（空数组也算）', () => {
    expect(isTags(['冒烟', '回归'])).toBe(true)
    expect(isTags([])).toBe(true)
  })

  it('混入非字符串、非数组判定为 false', () => {
    expect(isTags(['a', 1])).toBe(false)
    expect(isTags('a')).toBe(false)
    expect(isTags(null)).toBe(false)
    expect(isTags([{}])).toBe(false)
  })
})

describe('isSteps（diff 值类型守卫）', () => {
  it('含 step/expected 字段的对象数组判定为 steps（空数组也算）', () => {
    expect(isSteps([{ step: '打开登录页', expected: '显示登录表单' }])).toBe(true)
    expect(isSteps([])).toBe(true)
  })

  it('缺字段、null 元素、非数组判定为 false', () => {
    expect(isSteps([{ step: '只有步骤' }])).toBe(false)
    expect(isSteps([{ expected: '只有预期' }])).toBe(false)
    expect(isSteps([null])).toBe(false)
    expect(isSteps('x')).toBe(false)
    expect(isSteps(null)).toBe(false)
  })
})
