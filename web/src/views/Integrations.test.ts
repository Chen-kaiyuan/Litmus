import { createApp, defineComponent, h, nextTick, type App, type VNode } from 'vue'
import { ElMessageBox } from 'element-plus'
import { onBeforeRouteLeave } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { NavigationGuardReturn } from 'vue-router'

import { testFigmaMCPConnection } from '@/api/admin'
import { getIntegrations, updateIntegrations } from '@/api/litmus'
import type { IntegrationInfo } from '@/api/types'

import Integrations from './IntegrationsView.vue'

vi.mock('@/api/admin', () => ({
  testFigmaMCPConnection: vi.fn(),
}))

vi.mock('@/api/litmus', () => ({
  errorMessage: (err: unknown) => err instanceof Error ? err.message : '请求失败',
  getIntegrations: vi.fn(),
  updateIntegrations: vi.fn(),
}))

vi.mock('element-plus', () => ({
  ElMessage: { success: vi.fn(), error: vi.fn() },
  ElMessageBox: { confirm: vi.fn() },
}))

const figmaWarning = '当前设计只读固定 get_design_context 和 get_screenshot；测试只验证连接，不自动保存。'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key === 'integrations.figma.warning' ? figmaWarning : key,
  }),
}))

vi.mock('vue-router', () => ({
  onBeforeRouteLeave: vi.fn(),
}))

const mounted: Array<{ app: App; container: HTMLElement }> = []

function renderSlot(slot: (() => VNode[]) | undefined): VNode[] {
  return slot?.() ?? []
}

const stubs = {
  'el-form': defineComponent({
    setup: (_, { slots, attrs }) => () => h('form', attrs, renderSlot(slots.default)),
  }),
  'el-form-item': defineComponent({
    props: { label: { type: String, default: '' } },
    setup: (props, { slots, attrs }) => () => h('label', attrs, [props.label, renderSlot(slots.default)]),
  }),
  'el-input': defineComponent({
    props: {
      modelValue: { type: [String, Number], default: '' },
      type: { type: String, default: 'text' },
      disabled: { type: Boolean, default: false },
    },
    emits: ['update:modelValue', 'change', 'blur'],
    setup: (props, { emit, attrs }) => () => h('input', {
      ...attrs,
      type: props.type,
      value: props.modelValue,
      disabled: props.disabled,
      onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).value),
      onChange: (event: Event) => emit('change', (event.target as HTMLInputElement).value),
    }),
  }),
  'el-checkbox': defineComponent({
    props: {
      modelValue: { type: Boolean, default: false },
      disabled: { type: Boolean, default: false },
    },
    emits: ['update:modelValue', 'change'],
    setup: (props, { emit, attrs, slots }) => () => h('label', attrs, [
      h('input', {
        type: 'checkbox',
        checked: props.modelValue,
        disabled: props.disabled,
        onChange: (event: Event) => {
          const value = (event.target as HTMLInputElement).checked
          emit('update:modelValue', value)
          emit('change', value)
        },
      }),
      renderSlot(slots.default),
    ]),
  }),
  'el-button': defineComponent({
    props: {
      disabled: { type: Boolean, default: false },
      loading: { type: Boolean, default: false },
    },
    emits: ['click'],
    setup: (props, { emit, attrs, slots }) => () => h('button', {
      ...attrs,
      type: 'button',
      disabled: props.disabled || props.loading,
      onClick: (event: MouseEvent) => emit('click', event),
    }, renderSlot(slots.default)),
  }),
  'el-tag': defineComponent({
    setup: (_, { slots, attrs }) => () => h('span', attrs, renderSlot(slots.default)),
  }),
  'el-alert': defineComponent({
    props: { title: { type: String, default: '' } },
    setup: (props, { slots, attrs }) => () => h('div', { ...attrs, role: 'alert' }, [props.title, renderSlot(slots.default)]),
  }),
}

const savedUrl = 'https://figma.example.com/mcp'

function integrationInfo(overrides: Partial<IntegrationInfo['figma_mcp']> = {}): IntegrationInfo {
  return {
    ai: { base_url: '', model: '', api_key: null, enabled: false },
    feishu: { app_id: '', app_secret: null, enabled: false },
    gitlab: { base_url: '', api_token: null, enabled: false },
    figma_mcp: {
      url: savedUrl,
      access_token: 'figm****oken',
      enabled: true,
      ...overrides,
    },
  }
}

async function flush(): Promise<void> {
  for (let i = 0; i < 5; i += 1) {
    await Promise.resolve()
    await nextTick()
  }
}

async function mountIntegrations(): Promise<HTMLElement> {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp(Integrations)
  app.directive('loading', {})
  for (const [name, component] of Object.entries(stubs)) app.component(name, component)
  app.mount(container)
  mounted.push({ app, container })
  await flush()
  return container
}

function deferred<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason: Error) => void } {
  let resolve!: (value: T) => void
  let reject!: (reason: Error) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function runLeaveGuard(name: string): Promise<NavigationGuardReturn> {
  const guard = vi.mocked(onBeforeRouteLeave).mock.calls.at(-1)?.[0]
  if (!guard) throw new Error('未注册离开守卫')
  return guard({ name } as never, {} as never, () => undefined)
}

function query<T extends HTMLElement = HTMLElement>(container: HTMLElement, testId: string): T {
  const element = container.querySelector<T>(`[data-test="${testId}"]`)
  if (!element) throw new Error(`缺少元素 ${testId}`)
  return element
}

async function click(container: HTMLElement, testId: string): Promise<void> {
  query(container, testId).dispatchEvent(new MouseEvent('click', { bubbles: true }))
  await flush()
}

async function input(container: HTMLElement, testId: string, value: string): Promise<void> {
  const element = query<HTMLInputElement>(container, testId)
  element.value = value
  element.dispatchEvent(new Event('input', { bubbles: true }))
  await flush()
}

async function toggle(container: HTMLElement, testId: string, checked: boolean): Promise<void> {
  const element = query(container, testId).querySelector<HTMLInputElement>('input')
  if (!element) throw new Error(`缺少复选框 ${testId}`)
  element.checked = checked
  element.dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
}

describe('Figma MCP 集成配置', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(getIntegrations).mockResolvedValue(integrationInfo())
    vi.mocked(updateIntegrations).mockResolvedValue(integrationInfo())
    vi.mocked(testFigmaMCPConnection).mockResolvedValue()
    vi.mocked(ElMessageBox.confirm).mockResolvedValue('confirm' as never)
  })

  afterEach(() => {
    for (const { app, container } of mounted) {
      app.unmount()
      container.remove()
    }
    mounted.length = 0
  })

  it('回显 URL 与连接状态但不回显 Token，并展示固定工具及不自动保存警告', async () => {
    const container = await mountIntegrations()
    expect(query<HTMLInputElement>(container, 'figma-url').value).toBe(savedUrl)
    const token = query<HTMLInputElement>(container, 'figma-token')
    expect(token.type).toBe('password')
    expect(token.value).toBe('')
    expect(token.placeholder).toBe('figm****oken')
    expect(query(container, 'figma-state').textContent).toContain('integrations.common.enabled')
    expect(container.textContent).toContain(figmaWarning)
  })

  it('未勾选清除且 Token 留空时保存省略 access_token，保留旧 Token', async () => {
    const container = await mountIntegrations()
    await click(container, 'save-figma')
    expect(updateIntegrations).toHaveBeenCalledWith({ figma_mcp: { url: savedUrl } })
    const payload = vi.mocked(updateIntegrations).mock.calls[0][0].figma_mcp
    expect(payload && 'access_token' in payload).toBe(false)
    expect(testFigmaMCPConnection).not.toHaveBeenCalled()
  })

  it('只有显式勾选清除 Token 才 PATCH access_token:null', async () => {
    const container = await mountIntegrations()
    await toggle(container, 'figma-clear-token', true)
    await click(container, 'save-figma')
    expect(updateIntegrations).toHaveBeenCalledWith({
      figma_mcp: { url: savedUrl, access_token: null },
    })
  })

  it('已保存 URL 且 Token 留空时使用空 body saved test，复用已存 Token 且不自动保存', async () => {
    const container = await mountIntegrations()
    await click(container, 'test-figma')
    expect(testFigmaMCPConnection).toHaveBeenCalledWith({})
    expect(updateIntegrations).not.toHaveBeenCalled()
    expect(query(container, 'figma-test-result').textContent).toContain('integrations.figma.testSucceeded')
  })

  it('URL 改动后的候选测试不继承旧 Token，也不自动保存', async () => {
    const container = await mountIntegrations()
    await input(container, 'figma-url', 'https://other.example.com/mcp')
    await click(container, 'test-figma')
    expect(testFigmaMCPConnection).toHaveBeenCalledWith({ url: 'https://other.example.com/mcp' })
    const payload = vi.mocked(testFigmaMCPConnection).mock.calls[0][0]
    expect(payload && 'access_token' in payload).toBe(false)
    expect(JSON.stringify(payload)).not.toContain('figm****oken')
    expect(updateIntegrations).not.toHaveBeenCalled()
  })

  it('提供新 Token 时只测试候选新值，失败内联可见且不保存', async () => {
    vi.mocked(testFigmaMCPConnection).mockRejectedValue(new Error('Figma 连接失败'))
    const container = await mountIntegrations()
    await input(container, 'figma-token', 'new-figma-token')
    await click(container, 'test-figma')
    expect(testFigmaMCPConnection).toHaveBeenCalledWith({
      url: savedUrl,
      access_token: 'new-figma-token',
    })
    expect(updateIntegrations).not.toHaveBeenCalled()
    expect(query(container, 'figma-test-result').textContent).toContain('Figma 连接失败')
  })

  it('clearToken 后直接测试同 URL 发送显式 {url}，绝不走 saved test 复用旧 Token', async () => {
    const container = await mountIntegrations()
    await toggle(container, 'figma-clear-token', true)
    await click(container, 'test-figma')
    expect(testFigmaMCPConnection).toHaveBeenCalledWith({ url: savedUrl })
    const payload = vi.mocked(testFigmaMCPConnection).mock.calls[0][0]
    expect(payload && 'access_token' in payload).toBe(false)
  })

  it('clearToken 前已输入新 Token，测试仍忽略被禁用字段且不发送该值', async () => {
    const container = await mountIntegrations()
    await input(container, 'figma-token', 'must-not-send')
    await toggle(container, 'figma-clear-token', true)
    await click(container, 'test-figma')
    expect(testFigmaMCPConnection).toHaveBeenCalledWith({ url: savedUrl })
    expect(JSON.stringify(vi.mocked(testFigmaMCPConnection).mock.calls[0][0])).not.toContain('must-not-send')
  })

  it('慢保存和测试期间锁定 Figma 字段及另一操作，防止 stale callback 覆盖新表单', async () => {
    const savePending = deferred<IntegrationInfo>()
    vi.mocked(updateIntegrations).mockReturnValueOnce(savePending.promise)
    const container = await mountIntegrations()
    await input(container, 'figma-url', 'https://candidate.example.com/mcp')
    const saveClick = click(container, 'save-figma')
    await nextTick()
    expect(query<HTMLInputElement>(container, 'figma-url').disabled).toBe(true)
    expect(query<HTMLInputElement>(container, 'figma-token').disabled).toBe(true)
    expect(query<HTMLButtonElement>(container, 'test-figma').disabled).toBe(true)
    savePending.resolve(integrationInfo({ url: savedUrl }))
    await saveClick
    expect(query<HTMLInputElement>(container, 'figma-url').disabled).toBe(false)

    const testPending = deferred<void>()
    vi.mocked(testFigmaMCPConnection).mockReturnValueOnce(testPending.promise)
    const testClick = click(container, 'test-figma')
    await nextTick()
    expect(query<HTMLInputElement>(container, 'figma-url').disabled).toBe(true)
    expect(query<HTMLButtonElement>(container, 'save-figma').disabled).toBe(true)
    testPending.resolve()
    await testClick
    expect(query<HTMLInputElement>(container, 'figma-url').disabled).toBe(false)
  })

  it('Figma 测试完成后 URL、Token、clearToken 任一变化都清除旧结果', async () => {
    const container = await mountIntegrations()
    await click(container, 'test-figma')
    expect(query(container, 'figma-test-result').textContent).toContain('integrations.figma.testSucceeded')
    await input(container, 'figma-url', 'https://changed.example.com/mcp')
    expect(container.querySelector('[data-test="figma-test-result"]')).toBeNull()

    await input(container, 'figma-token', 'candidate-token')
    await click(container, 'test-figma')
    await input(container, 'figma-token', 'changed-token')
    expect(container.querySelector('[data-test="figma-test-result"]')).toBeNull()

    await toggle(container, 'figma-clear-token', true)
    await click(container, 'test-figma')
    await toggle(container, 'figma-clear-token', false)
    expect(container.querySelector('[data-test="figma-test-result"]')).toBeNull()
  })

  it('真实离开守卫对脏 Figma login 导航放行，其他导航仍确认', async () => {
    const container = await mountIntegrations()
    await input(container, 'figma-url', 'https://dirty.example.com/mcp')
    await expect(runLeaveGuard('login')).resolves.toBe(true)
    expect(ElMessageBox.confirm).not.toHaveBeenCalled()
    await expect(runLeaveGuard('home')).resolves.toBe(true)
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)
  })

  it('初始 GET 失败无 saved snapshot 时当前 Figma 输入也触发 dirty guard', async () => {
    vi.mocked(getIntegrations).mockRejectedValue(new Error('加载失败'))
    const container = await mountIntegrations()
    await input(container, 'figma-url', 'https://offline.example.com/mcp')
    await expect(runLeaveGuard('home')).resolves.toBe(true)
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)
  })
})
