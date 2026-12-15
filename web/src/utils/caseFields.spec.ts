import { describe, expect, it } from 'vitest'

import { caseFieldLabel } from './caseFields'

// 冲突/版本 diff 的字段名本地化：依赖 i18n 实例加载 zh-CN 文案
describe('caseFieldLabel', () => {
  it('已知字段返回中文标签', () => {
    expect(caseFieldLabel('module_id')).toBe('所属模块')
    expect(caseFieldLabel('title')).toBe('标题')
    expect(caseFieldLabel('steps')).toBe('步骤表')
    expect(caseFieldLabel('expected')).toBe('预期结果')
  })

  it('未知字段回退原值（避免 diff 渲染露出 i18n key）', () => {
    expect(caseFieldLabel('no_such_field')).toBe('no_such_field')
  })
})
