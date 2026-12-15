import { createApp, defineComponent, h, nextTick, type App, type VNode } from 'vue'
import { ElMessageBox } from 'element-plus'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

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
    props: { modelValue: { type: Number, default: 0 } },
    emits: ['update:modelValue', 'change'],
    setup: (props, { emit, attrs }) => () => h('input', {
      ...attrs,
      type: 'number',
      value: props.modelValue,
      onInput: (event: Event) => emit('update:modelValue', Number((event.target as HTMLInputElement).value)),
    }),
  }),
  'el-select': defineComponent({
    props: { modelValue: { type: [String, Number], default: '' } },
    emits: ['update:modelValue', 'change'],
    setup: (props, { emit, attrs, slots }) => () => h('select', {
      ...attrs,
      value: props.modelValue,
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
    },
    emits: ['update:modelValue', 'close'],
    setup: (props, { slots, attrs }) => () => props.modelValue
      ? h('section', { ...attrs, class: 'drawer-stub' }, [h('h2', props.title), renderSlot(slots.default), renderSlot(slots.footer)])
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

  it('新建要求非空 API Key，保存后刷新模型与生成选项', async () => {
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
    expect(getGenerationOptions).toHaveBeenCalledTimes(2)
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
    expect(getGenerationOptions).toHaveBeenCalledTimes(2)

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
