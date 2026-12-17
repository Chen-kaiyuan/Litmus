import { createApp, defineComponent, h, nextTick, type App, type PropType, type VNode } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { onBeforeRouteLeave } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { NavigationGuardReturn } from 'vue-router'

import {
  createAIModel,
  deleteAIModel,
  getGenerationOptions,
  listAIModels,
  setDefaultAIModel,
  testAIModelCandidate,
  testSavedAIModel,
  updateAIModel,
} from '@/api/admin'
import type { AIModelInfo } from '@/api/types'

import Models from './Models.vue'

vi.mock('@/api/admin', () => ({
  listAIModels: vi.fn(),
  createAIModel: vi.fn(),
  updateAIModel: vi.fn(),
  deleteAIModel: vi.fn(),
  setDefaultAIModel: vi.fn(),
  testAIModelCandidate: vi.fn(),
  testSavedAIModel: vi.fn(),
  getGenerationOptions: vi.fn(),
}))

vi.mock('@/api/http', () => ({
  errorMessage: (err: unknown) => err instanceof Error ? err.message : '请求失败',
}))

vi.mock('element-plus', () => ({
  ElMessage: { success: vi.fn(), error: vi.fn() },
  ElMessageBox: { confirm: vi.fn() },
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key === 'models.drawer.apiKeyRequired' ? '请输入 API Key' : key,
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
  'el-input-number': defineComponent({
    props: { modelValue: { type: Number, default: 0 }, disabled: { type: Boolean, default: false } },
    emits: ['update:modelValue', 'change'],
    setup: (props, { emit, attrs }) => () => h('input', {
      ...attrs,
      type: 'number',
      value: props.modelValue,
      disabled: props.disabled,
      onInput: (event: Event) => emit('update:modelValue', Number((event.target as HTMLInputElement).value)),
    }),
  }),
  'el-select': defineComponent({
    props: { modelValue: { type: [String, Number], default: '' }, disabled: { type: Boolean, default: false } },
    emits: ['update:modelValue', 'change'],
    setup: (props, { emit, attrs, slots }) => () => h('select', {
      ...attrs,
      value: props.modelValue,
      disabled: props.disabled,
      onChange: (event: Event) => {
        const value = (event.target as HTMLSelectElement).value
        emit('update:modelValue', value)
        emit('change', value)
      },
    }, renderSlot(slots.default)),
  }),
  'el-option': defineComponent({
    props: {
      value: { type: [String, Number], required: true },
      label: { type: String, default: '' },
    },
    setup: (props) => () => h('option', { value: props.value }, props.label),
  }),
  'el-switch': defineComponent({
    props: {
      modelValue: { type: Boolean, default: false },
      disabled: { type: Boolean, default: false },
    },
    emits: ['update:modelValue', 'change'],
    setup: (props, { emit, attrs }) => () => h('input', {
      ...attrs,
      type: 'checkbox',
      checked: props.modelValue,
      disabled: props.disabled,
      onChange: (event: Event) => {
        const value = (event.target as HTMLInputElement).checked
        emit('update:modelValue', value)
        emit('change', value)
      },
    }),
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
  'el-drawer': defineComponent({
    props: {
      modelValue: { type: Boolean, default: false },
      title: { type: String, default: '' },
      beforeClose: { type: Function as PropType<(done: () => void) => void>, default: undefined },
    },
    emits: ['update:modelValue', 'close'],
    setup: (props, { slots, attrs, emit }) => () => props.modelValue
      ? h('section', { ...attrs, class: 'drawer-stub' }, [
          h('h2', props.title),
          h('button', {
            'data-test': 'drawer-close',
            type: 'button',
            onClick: () => {
              if (props.beforeClose) props.beforeClose(() => undefined)
              else emit('update:modelValue', false)
            },
          }, '关闭'),
          renderSlot(slots.default),
          renderSlot(slots.footer),
        ])
      : null,
  }),
  'el-tag': defineComponent({
    setup: (_, { slots, attrs }) => () => h('span', attrs, renderSlot(slots.default)),
  }),
  'el-alert': defineComponent({
    props: { title: { type: String, default: '' } },
    setup: (props, { slots, attrs }) => () => h('div', { ...attrs, role: 'alert' }, [props.title, renderSlot(slots.default)]),
  }),
}

function model(overrides: Partial<AIModelInfo> = {}): AIModelInfo {
  return {
    id: '1',
    api_format: 'openai-chat',
    model_id: 'gpt-4o',
    display_name: '默认模型',
    base_url: 'https://api.openai.com/v1',
    api_key: 'sk-t****cret',
    temperature: 0.2,
    vision_enabled: true,
    enabled: true,
    is_default: true,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    ...overrides,
  }
}

async function flush(): Promise<void> {
  for (let i = 0; i < 5; i += 1) {
    await Promise.resolve()
    await nextTick()
  }
}

async function mountModels(): Promise<HTMLElement> {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp(Models)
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

async function clickButtonText(container: HTMLElement, text: string): Promise<void> {
  const button = Array.from(container.querySelectorAll('button')).find((item) => item.textContent === text)
  if (!button) throw new Error(`缺少按钮 ${text}`)
  button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  await flush()
}

async function input(container: HTMLElement, testId: string, value: string): Promise<void> {
  const element = query<HTMLInputElement>(container, testId)
  element.value = value
  element.dispatchEvent(new Event('input', { bubbles: true }))
  await flush()
}

async function select(container: HTMLElement, testId: string, value: string): Promise<void> {
  const element = query<HTMLSelectElement>(container, testId)
  element.value = value
  element.dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
}

async function toggle(container: HTMLElement, testId: string, checked: boolean): Promise<void> {
  const element = query<HTMLInputElement>(container, testId)
  element.checked = checked
  element.dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
}

describe('管理员 AI 模型配置', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(listAIModels).mockResolvedValue([
      model(),
      model({ id: '2', display_name: '备用模型', model_id: 'claude-sonnet', api_format: 'anthropic-messages', is_default: false }),
    ])
    vi.mocked(getGenerationOptions).mockResolvedValue({ models: [], figma_mcp_enabled: false })
    vi.mocked(createAIModel).mockResolvedValue(model({ id: '3' }))
    vi.mocked(updateAIModel).mockResolvedValue(model())
    vi.mocked(deleteAIModel).mockResolvedValue()
    vi.mocked(setDefaultAIModel).mockResolvedValue()
    vi.mocked(testAIModelCandidate).mockResolvedValue()
    vi.mocked(testSavedAIModel).mockResolvedValue()
    vi.mocked(ElMessageBox.confirm).mockResolvedValue('confirm' as never)
  })

  afterEach(() => {
    for (const { app, container } of mounted) {
      app.unmount()
      container.remove()
    }
    mounted.length = 0
  })

  it('展示模型与默认标记，新建默认值及协议切换符合约定且不覆盖自定义 URL', async () => {
    const container = await mountModels()
    expect(container.textContent).toContain('默认模型')
    expect(container.textContent).toContain('gpt-4o')
    expect(container.textContent).toContain('openai-chat')
    expect(container.textContent).toContain('sk-t****cret')
    expect(container.textContent).toContain('models.list.default')

    await click(container, 'new-model')
    expect(query<HTMLSelectElement>(container, 'model-protocol').value).toBe('openai-chat')
    expect(query<HTMLInputElement>(container, 'model-base-url').value).toBe('https://api.openai.com/v1')
    expect(query<HTMLInputElement>(container, 'model-temperature').value).toBe('0.2')
    expect(query<HTMLInputElement>(container, 'model-vision').checked).toBe(true)
    expect(query<HTMLInputElement>(container, 'model-enabled').checked).toBe(true)
    expect(Array.from(query<HTMLSelectElement>(container, 'model-protocol').options).map((option) => option.value)).toEqual([
      'openai-chat',
      'openai-responses',
      'anthropic-messages',
    ])

    await select(container, 'model-protocol', 'anthropic-messages')
    expect(query<HTMLInputElement>(container, 'model-base-url').value).toBe('https://api.anthropic.com')
    await select(container, 'model-protocol', 'openai-responses')
    expect(query<HTMLInputElement>(container, 'model-base-url').value).toBe('https://api.openai.com/v1')

    await input(container, 'model-base-url', 'https://gateway.example.com/custom')
    await select(container, 'model-protocol', 'anthropic-messages')
    expect(query<HTMLInputElement>(container, 'model-base-url').value).toBe('https://gateway.example.com/custom')
  })

  it('脏表单取消确认后保持打开，确认放弃才关闭；无修改可直接关闭', async () => {
    const container = await mountModels()
    await click(container, 'new-model')
    await clickButtonText(container, 'common.cancel')
    expect(ElMessageBox.confirm).not.toHaveBeenCalled()
    expect(container.querySelector('[data-test="model-display-name"]')).toBeNull()

    await click(container, 'new-model')
    await input(container, 'model-display-name', '尚未保存的名称')
    vi.mocked(ElMessageBox.confirm).mockRejectedValueOnce(new Error('cancel'))
    await clickButtonText(container, 'common.cancel')
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)
    expect(query<HTMLInputElement>(container, 'model-display-name').value).toBe('尚未保存的名称')

    await clickButtonText(container, 'common.cancel')
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[data-test="model-display-name"]')).toBeNull()
  })

  it('抽屉关闭图标或 Esc 的 before-close 入口同样拦截脏表单', async () => {
    const container = await mountModels()
    await click(container, 'new-model')
    await input(container, 'model-id', 'dirty-model')
    vi.mocked(ElMessageBox.confirm).mockRejectedValueOnce(new Error('cancel'))
    await click(container, 'drawer-close')
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)
    expect(query<HTMLInputElement>(container, 'model-id').value).toBe('dirty-model')

    await click(container, 'drawer-close')
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[data-test="model-id"]')).toBeNull()
  })

  it('模型列表只请求 listAIModels，加载失败与空态区分且可重试', async () => {
    vi.mocked(listAIModels).mockRejectedValueOnce(new Error('模型加载失败')).mockResolvedValueOnce([])
    vi.mocked(getGenerationOptions).mockRejectedValueOnce(new Error('options 不应被请求'))
    const container = await mountModels()
    expect(getGenerationOptions).not.toHaveBeenCalled()
    expect(query(container, 'model-action-error').textContent).toContain('模型加载失败')
    expect(container.textContent).not.toContain('models.empty')
    expect(query<HTMLButtonElement>(container, 'retry-models').disabled).toBe(false)

    await click(container, 'retry-models')
    expect(getGenerationOptions).not.toHaveBeenCalled()
    expect(container.querySelector('[data-test="model-action-error"]')).toBeNull()
    expect(container.textContent).toContain('models.empty')
  })

  it('options 失败不会阻断模型列表或产生页面请求', async () => {
    vi.mocked(getGenerationOptions).mockRejectedValue(new Error('options 失败'))
    const container = await mountModels()
    expect(getGenerationOptions).not.toHaveBeenCalled()
    expect(container.querySelector('[data-test="model-action-error"]')).toBeNull()
    expect(container.textContent).toContain('默认模型')
  })

  it('新建写成功但刷新失败仍提示保存成功，保留旧列表并显示独立刷新错误与重试', async () => {
    vi.mocked(listAIModels).mockResolvedValueOnce([model()]).mockRejectedValueOnce(new Error('刷新接口失败'))
    const container = await mountModels()
    await click(container, 'new-model')
    await input(container, 'model-id', 'gpt-new')
    await input(container, 'model-api-key', 'secret')
    await click(container, 'save-model')
    expect(createAIModel).toHaveBeenCalled()
    expect(ElMessage.success).toHaveBeenCalledWith('models.saved')
    expect(query(container, 'model-action-error').textContent).toContain('models.refreshFailed')
    expect(container.textContent).toContain('默认模型')
    expect(query<HTMLButtonElement>(container, 'retry-models').disabled).toBe(false)
  })

  it('删除写成功但刷新失败不误报删除失败，成功重试清除旧错误', async () => {
    vi.mocked(listAIModels)
      .mockResolvedValueOnce([model(), model({ id: '2', display_name: '备用模型', is_default: false })])
      .mockRejectedValueOnce(new Error('刷新接口失败'))
      .mockResolvedValueOnce([model()])
    const container = await mountModels()
    await click(container, 'delete-model-2')
    expect(deleteAIModel).toHaveBeenCalledWith('2')
    expect(ElMessage.success).toHaveBeenCalledWith('models.deleted')
    expect(query(container, 'model-action-error').textContent).toContain('models.refreshFailed')
    expect(container.textContent).toContain('备用模型')

    await click(container, 'retry-models')
    expect(container.querySelector('[data-test="model-action-error"]')).toBeNull()
    expect(container.textContent).not.toContain('备用模型')
  })

  it('任一 deferred 行操作 pending 时其他行 default、enabled、delete 均不可点击', async () => {
    const pending = deferred<void>()
    vi.mocked(setDefaultAIModel).mockReturnValue(pending.promise)
    const container = await mountModels()
    const clickPromise = click(container, 'default-model-2').catch(() => undefined)
    await nextTick()
    try {
      expect(query<HTMLButtonElement>(container, 'default-model-2').disabled).toBe(true)
      expect(query<HTMLInputElement>(container, 'enabled-model-2').disabled).toBe(true)
      expect(query<HTMLButtonElement>(container, 'delete-model-2').disabled).toBe(true)
    } finally {
      pending.resolve()
      await clickPromise
    }
  })

  it('慢测试期间表单、保存与取消被锁定，完成后仍对应原请求', async () => {
    const pending = deferred<void>()
    vi.mocked(testAIModelCandidate).mockReturnValue(pending.promise)
    const container = await mountModels()
    await click(container, 'new-model')
    await input(container, 'model-id', 'slow-candidate')
    await input(container, 'model-api-key', 'secret')
    const clickPromise = click(container, 'test-model')
    await nextTick()
    expect(query<HTMLInputElement>(container, 'model-id').disabled).toBe(true)
    await expect(runLeaveGuard('home')).resolves.toBe(false)
    expect(query<HTMLButtonElement>(container, 'save-model').disabled).toBe(true)
    const cancel = Array.from(container.querySelectorAll('button')).find((button) => button.textContent === 'common.cancel')
    expect(cancel?.disabled).toBe(true)
    pending.resolve()
    await clickPromise
    await flush()
    expect(query(container, 'model-test-result').textContent).toContain('models.drawer.testSucceeded')
    expect(query<HTMLInputElement>(container, 'model-id').disabled).toBe(false)
  })

  it('慢保存期间锁定模型 ID 和取消，防止旧响应覆盖新输入', async () => {
    const pending = deferred<AIModelInfo>()
    vi.mocked(updateAIModel).mockReturnValue(pending.promise)
    const container = await mountModels()
    await click(container, 'edit-model-1')
    const clickPromise = click(container, 'save-model')
    await nextTick()
    expect(query<HTMLInputElement>(container, 'model-id').disabled).toBe(true)
    const cancel = Array.from(container.querySelectorAll('button')).find((button) => button.textContent === 'common.cancel')
    expect(cancel?.disabled).toBe(true)
    pending.resolve(model())
    await clickPromise
    expect(ElMessage.success).toHaveBeenCalledWith('models.saved')
  })

  it('测试完成后修改字段清除旧结果，重新打开抽屉也清状态', async () => {
    const container = await mountModels()
    await click(container, 'new-model')
    await input(container, 'model-id', 'candidate')
    await input(container, 'model-api-key', 'secret')
    await click(container, 'test-model')
    expect(query(container, 'model-test-result').textContent).toContain('models.drawer.testSucceeded')
    await input(container, 'model-id', 'candidate-2')
    expect(container.querySelector('[data-test="model-test-result"]')).toBeNull()

    await clickButtonText(container, 'common.cancel')
    await click(container, 'new-model')
    expect(container.querySelector('[data-test="model-test-result"]')).toBeNull()
  })

  it('真实离开守卫对脏表单 login 导航直接放行，其他页面仍需确认', async () => {
    const container = await mountModels()
    await click(container, 'new-model')
    await input(container, 'model-id', 'dirty')
    await expect(runLeaveGuard('login')).resolves.toBe(true)
    expect(ElMessageBox.confirm).not.toHaveBeenCalled()
    await expect(runLeaveGuard('home')).resolves.toBe(true)
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)
  })

  it('新建要求非空 API Key，保存后刷新模型列表', async () => {
    const container = await mountModels()
    await click(container, 'new-model')
    await input(container, 'model-display-name', 'GPT 4.1')
    await input(container, 'model-id', 'gpt-4.1')
    await click(container, 'save-model')
    expect(createAIModel).not.toHaveBeenCalled()
    expect(query(container, 'model-form-error').textContent).toContain('API Key')

    await input(container, 'model-api-key', 'sk-new-secret')
    await click(container, 'save-model')
    expect(createAIModel).toHaveBeenCalledWith({
      api_format: 'openai-chat',
      model_id: 'gpt-4.1',
      display_name: 'GPT 4.1',
      base_url: 'https://api.openai.com/v1',
      api_key: 'sk-new-secret',
      temperature: 0.2,
      vision_enabled: true,
      enabled: true,
    })
    expect(listAIModels).toHaveBeenCalledTimes(2)
    expect(getGenerationOptions).not.toHaveBeenCalled()
    expect(ElMessageBox.confirm).not.toHaveBeenCalled()
  })

  it('编辑表单密钥初始为空，空密钥保存绝不回传列表掩码', async () => {
    const container = await mountModels()
    await click(container, 'edit-model-1')
    const keyInput = query<HTMLInputElement>(container, 'model-api-key')
    expect(keyInput.type).toBe('password')
    expect(keyInput.value).toBe('')
    expect(keyInput.placeholder).toBe('sk-t****cret')

    await input(container, 'model-display-name', '改名模型')
    await click(container, 'save-model')
    expect(updateAIModel).toHaveBeenCalledTimes(1)
    const [id, payload] = vi.mocked(updateAIModel).mock.calls[0]
    expect(id).toBe('1')
    expect(payload).toMatchObject({ display_name: '改名模型', model_id: 'gpt-4o', api_format: 'openai-chat' })
    expect('api_key' in payload).toBe(false)
    expect(JSON.stringify(payload)).not.toContain('sk-t****cret')
    expect(createAIModel).not.toHaveBeenCalled()
  })

  it('候选连接测试必须有密钥，成功与失败均内联展示且不自动保存', async () => {
    const container = await mountModels()
    await click(container, 'new-model')
    await input(container, 'model-id', 'gpt-candidate')
    await click(container, 'test-model')
    expect(testAIModelCandidate).not.toHaveBeenCalled()
    expect(query(container, 'model-form-error').textContent).toContain('API Key')

    await input(container, 'model-api-key', 'candidate-secret')
    vi.mocked(testAIModelCandidate).mockRejectedValueOnce(new Error('候选连接失败'))
    await click(container, 'test-model')
    expect(testAIModelCandidate).toHaveBeenCalledWith(expect.objectContaining({
      api_format: 'openai-chat',
      model_id: 'gpt-candidate',
      base_url: 'https://api.openai.com/v1',
      api_key: 'candidate-secret',
    }))
    expect(query(container, 'model-test-result').textContent).toContain('候选连接失败')
    expect(createAIModel).not.toHaveBeenCalled()
    expect(updateAIModel).not.toHaveBeenCalled()

    await click(container, 'test-model')
    expect(query(container, 'model-test-result').textContent).toContain('models.drawer.testSucceeded')
    expect(createAIModel).not.toHaveBeenCalled()
  })

  it('编辑时空密钥测试走 saved model test 端点复用已存密钥', async () => {
    const container = await mountModels()
    await click(container, 'edit-model-1')
    await click(container, 'test-model')
    expect(testSavedAIModel).toHaveBeenCalledWith('1', expect.objectContaining({
      model_id: 'gpt-4o',
      base_url: 'https://api.openai.com/v1',
      api_key: '',
    }))
    expect(testAIModelCandidate).not.toHaveBeenCalled()
    expect(updateAIModel).not.toHaveBeenCalled()
  })

  it('默认模型的启用开关禁用并说明，可切换其他模型为默认并刷新', async () => {
    const container = await mountModels()
    expect(query<HTMLInputElement>(container, 'enabled-model-1').disabled).toBe(true)
    expect(container.textContent).toContain('models.list.defaultEnabledHint')

    await click(container, 'default-model-2')
    expect(setDefaultAIModel).toHaveBeenCalledWith('2')
    expect(listAIModels).toHaveBeenCalledTimes(2)
    expect(getGenerationOptions).not.toHaveBeenCalled()

    await toggle(container, 'enabled-model-2', false)
    expect(updateAIModel).toHaveBeenCalledWith('2', { enabled: false })
  })

  it('默认模型删除或引用冲突直接内联显示后端错误', async () => {
    vi.mocked(deleteAIModel).mockRejectedValue(new Error('默认模型不可删除'))
    const container = await mountModels()
    await click(container, 'delete-model-1')
    expect(deleteAIModel).toHaveBeenCalledWith('1')
    expect(query(container, 'model-action-error').textContent).toContain('默认模型不可删除')
    expect(listAIModels).toHaveBeenCalledTimes(1)
  })
})
