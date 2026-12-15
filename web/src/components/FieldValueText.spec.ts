import ElementPlus from 'element-plus'
import { createApp, h, nextTick, reactive, type App } from 'vue'
import { afterEach, describe, expect, it } from 'vitest'

import FieldValueText from './FieldValueText.vue'

const mounted: Array<{ app: App; container: HTMLElement }> = []

// 与 main.ts 一致注册 ElementPlus，渲染真实 el-tag
function mountValue(value: unknown) {
  const props = reactive({ value })
  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp({
    render: () => h(FieldValueText, { value: props.value }),
  })
  app.use(ElementPlus)
  app.mount(container)
  mounted.push({ app, container })
  return { container, props }
}

afterEach(() => {
  for (const { app, container } of mounted) {
    app.unmount()
    container.remove()
  }
  mounted.length = 0
})

// 冲突/版本 diff 的字段值三分支渲染：tags / steps / 文本
describe('FieldValueText', () => {
  it('标量值渲染为文本', () => {
    expect(mountValue('登录失败').container.textContent).toBe('登录失败')
    expect(mountValue(42).container.textContent).toBe('42')
    expect(mountValue(true).container.textContent).toBe('true')
  })

  it('null/undefined/空字符串渲染占位符 —', () => {
    expect(mountValue(null).container.textContent).toBe('—')
    expect(mountValue(undefined).container.textContent).toBe('—')
    expect(mountValue('').container.textContent).toBe('—')
  })

  it('普通对象渲染 JSON 序列化文本', () => {
    expect(mountValue({ a: 1, b: 'x' }).container.textContent).toBe('{"a":1,"b":"x"}')
  })

  it('空数组落到文本分支渲染 []', () => {
    expect(mountValue([]).container.textContent).toBe('[]')
  })

  it('字符串数组渲染 el-tag 标签组', () => {
    const { container } = mountValue(['冒烟', '回归'])
    expect(container.querySelector('.value-tags')).not.toBeNull()
    expect(container.querySelectorAll('.value-tags .el-tag')).toHaveLength(2)
    expect(container.textContent).toContain('冒烟')
    expect(container.textContent).toContain('回归')
  })

  it('steps 数组渲染有序清单，含操作步骤与预期结果', () => {
    const { container } = mountValue([
      { step: '打开登录页', expected: '显示登录表单' },
      { step: '输入错误密码提交', expected: '提示用户名或密码错误' },
    ])
    expect(container.querySelector('ol.value-steps')).not.toBeNull()
    expect(container.querySelectorAll('.value-steps li')).toHaveLength(2)
    expect(container.textContent).toContain('打开登录页')
    expect(container.textContent).toContain('预期：显示登录表单')
    expect(container.textContent).toContain('预期：提示用户名或密码错误')
  })

  it('值变化后切换渲染分支（props 响应式）', async () => {
    const { container, props } = mountValue('旧值')
    expect(container.querySelector('.value-text')).not.toBeNull()
    props.value = ['新标签']
    await nextTick()
    expect(container.querySelector('.value-tags')).not.toBeNull()
    expect(container.textContent).toContain('新标签')
  })
})
