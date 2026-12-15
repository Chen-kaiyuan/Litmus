import { createApp, defineComponent, h, nextTick, type App, type VNode } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { getGenerationOptions } from '@/api/admin'
import { createGeneration } from '@/api/litmus'
import type { GenerationDetail, GenerationOptions } from '@/api/types'
import GenerationWizardDialog from '@/components/GenerationWizardDialog.vue'

vi.mock('@/api/admin', () => ({
  getGenerationOptions: vi.fn(),
}))

vi.mock('@/api/litmus', () => ({
  createGeneration: vi.fn(),
  errorMessage: (err: unknown) => err instanceof Error ? err.message : '请求失败',
}))

vi.mock('element-plus', () => ({
  ElMessage: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const router = vi.hoisted(() => ({ push: vi.fn() }))
vi.mock('vue-router', () => ({
  useRouter: () => ({ push: router.push }),
}))

const mounted: Array<{ app: App; container: HTMLElement }> = []

function renderSlot(slot: (() => VNode[]) | undefined): VNode[] {
  return slot?.() ?? []
}

const stubs = {
  'el-dialog': defineComponent({
    props: { modelValue: { type: Boolean, default: false }, title: { type: String, default: '' } },
    setup: (props, { slots }) => () => props.modelValue
      ? h('section', [h('h2', props.title), renderSlot(slots.default), renderSlot(slots.footer)])
      : null,
  }),
  'el-form': defineComponent({
    setup: (_, { slots }) => () => h('form', renderSlot(slots.default)),
  }),
  'el-form-item': defineComponent({
    props: { label: { type: String, default: '' } },
    setup: (props, { slots }) => () => h('label', [props.label, renderSlot(slots.default)]),
  }),
  'el-input': defineComponent({
    props: { modelValue: { type: String, default: '' }, type: { type: String, default: 'text' } },
    emits: ['update:modelValue'],
    setup: (props, { emit, attrs }) => () => h(props.type === 'textarea' ? 'textarea' : 'input', {
      ...attrs,
      type: props.type === 'textarea' ? undefined : props.type,
      value: props.modelValue,
      onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).value),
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
    props: { value: { type: [String, Number], required: true }, label: { type: String, default: '' } },
    setup: (props) => () => h('option', { value: props.value }, props.label),
  }),
  'el-radio-group': defineComponent({
    props: { modelValue: { type: String, default: '' } },
    emits: ['update:modelValue'],
    setup: (props, { emit, slots }) => () => h('select', {
      'data-test': 'prd-source',
      value: props.modelValue,
      onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLSelectElement).value),
    }, renderSlot(slots.default)),
  }),
  'el-radio-button': defineComponent({
    props: { value: { type: String, required: true } },
    setup: (props, { slots }) => () => h('option', { value: props.value }, renderSlot(slots.default)),
  }),
  'el-upload': defineComponent({
    props: { onChange: { type: Function, required: true } },
    setup: (props, { slots }) => () => h('div', [
      h('input', {
        type: 'file',
        'data-test': 'prd-file',
        onChange: (event: Event) => {
          const file = (event.target as HTMLInputElement).files?.[0]
          if (file) props.onChange({ name: file.name, raw: file })
        },
      }),
      renderSlot(slots.default),
    ]),
  }),
  'el-button': defineComponent({
    props: { disabled: { type: Boolean, default: false }, loading: { type: Boolean, default: false } },
    emits: ['click'],
    setup: (props, { emit, attrs, slots }) => () => h('button', {
      ...attrs,
      type: 'button',
      disabled: props.disabled || props.loading,
      onClick: (event: MouseEvent) => emit('click', event),
    }, renderSlot(slots.default)),
  }),
}

const designURL = 'https://www.figma.com/design/abc123/File?node-id=1-2'

function generationOptions(overrides: Partial<GenerationOptions> = {}): GenerationOptions {
  return {
    models: [{ id: '9', model_id: 'qwen3-vl-plus', display_name: 'Qwen VL', is_default: true, vision_enabled: true }],
    figma_mcp_enabled: true,
    ...overrides,
  }
}

async function flush(): Promise<void> {
  for (let i = 0; i < 6; i += 1) {
    await Promise.resolve()
    await nextTick()
  }
}

async function mountWizard(): Promise<HTMLElement> {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp(GenerationWizardDialog, { projectId: 'p1', modelValue: true })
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

async function click(container: HTMLElement, testId: string): Promise<void> {
  query(container, testId).dispatchEvent(new MouseEvent('click', { bubbles: true }))
  await flush()
}

async function upload(
  container: HTMLElement,
  name: string,
  size: number,
  content: string,
): Promise<ReturnType<typeof vi.fn>> {
  const file = new File(['x'], name, { type: 'text/plain' })
  Object.defineProperty(file, 'size', { value: size })
  const readText = vi.fn().mockResolvedValue(content)
  Object.defineProperty(file, 'text', { value: readText })
  const element = query<HTMLInputElement>(container, 'prd-file')
  Object.defineProperty(element, 'files', { configurable: true, value: [file] })
  element.dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
  return readText
}

describe('AI 生成向导的 PRD / Figma 组合输入', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(getGenerationOptions).mockResolvedValue(generationOptions())
    vi.mocked(createGeneration).mockResolvedValue({ id: 'session-1' } as GenerationDetail)
    router.push.mockResolvedValue(undefined)
  })

  afterEach(() => {
    for (const { app, container } of mounted) {
      app.unmount()
      container.remove()
    }
    mounted.length = 0
  })

  it('PRD-only 保留文本来源并提交字符串 model_id，options 只加载一次', async () => {
    const container = await mountWizard()
    await input(container, 'prd-content', '# PRD\n结算规则')
    await click(container, 'submit-generation')

    expect(getGenerationOptions).toHaveBeenCalledTimes(1)
    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'text',
      ref: undefined,
      content: '# PRD\n结算规则',
      model_id: '9',
    })
    const payload = vi.mocked(createGeneration).mock.calls[0][1]
    expect(payload).not.toHaveProperty('design_ref')
    expect(typeof payload.model_id).toBe('string')
  })

  it('design-only 使用 source:none，且不携带 PRD ref/content', async () => {
    const container = await mountWizard()
    await input(container, 'design-ref', designURL)
    await click(container, 'submit-generation')

    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'none',
      design_ref: designURL,
      model_id: '9',
    })
    const payload = vi.mocked(createGeneration).mock.calls[0][1]
    expect(payload).not.toHaveProperty('ref')
    expect(payload).not.toHaveProperty('content')
  })

  it('both 保留飞书 PRD source/ref，同时提交 design_ref 与 model_id', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'feishu')
    await input(container, 'prd-ref', 'https://example.feishu.cn/docx/prd')
    await input(container, 'design-ref', designURL)
    await click(container, 'submit-generation')

    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'feishu',
      ref: 'https://example.feishu.cn/docx/prd',
      content: undefined,
      design_ref: designURL,
      model_id: '9',
    })
  })

  it('neither 显示内联错误且不发送创建请求', async () => {
    const container = await mountWizard()
    await click(container, 'submit-generation')

    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.inputRequired')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('Figma 关闭时不显示也不提交 design，但仍可选择启用模型', async () => {
    vi.mocked(getGenerationOptions).mockResolvedValue(generationOptions({ figma_mcp_enabled: false }))
    const container = await mountWizard()
    expect(container.querySelector('[data-test="design-ref"]')).toBeNull()
    expect(query(container, 'model-selector')).toBeTruthy()

    await input(container, 'prd-content', '仅 PRD')
    await click(container, 'submit-generation')
    const payload = vi.mocked(createGeneration).mock.calls[0][1]
    expect(payload).not.toHaveProperty('design_ref')
    expect(payload.model_id).toBe('9')
  })

  it('输入 design 后仅保留视觉模型，并从非视觉默认模型自动切换', async () => {
    vi.mocked(getGenerationOptions).mockResolvedValue(generationOptions({
      models: [
        { id: '10', model_id: 'text-model', display_name: 'Text', is_default: true, vision_enabled: false },
        { id: '9', model_id: 'qwen3-vl-plus', display_name: 'Qwen VL', is_default: false, vision_enabled: true },
      ],
    }))
    const container = await mountWizard()
    expect(query<HTMLSelectElement>(container, 'model-selector').value).toBe('10')

    await input(container, 'design-ref', designURL)
    const selector = query<HTMLSelectElement>(container, 'model-selector')
    expect(Array.from(selector.options).map((option) => option.value)).toEqual(['9'])
    expect(selector.value).toBe('9')
    await click(container, 'submit-generation')
    expect(vi.mocked(createGeneration).mock.calls[0][1].model_id).toBe('9')
  })

  it('没有可用视觉模型时阻止 design 提交并给出明确提示', async () => {
    vi.mocked(getGenerationOptions).mockResolvedValue(generationOptions({
      models: [{ id: '10', model_id: 'text-model', display_name: 'Text', is_default: true, vision_enabled: false }],
    }))
    const container = await mountWizard()
    await input(container, 'design-ref', designURL)
    await click(container, 'submit-generation')

    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.noVisionModel')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('缺少 node-id 的 Figma design 链接显示内联错误且不提交', async () => {
    const container = await mountWizard()
    await input(container, 'design-ref', 'https://www.figma.com/design/abc123/File')
    await click(container, 'submit-generation')

    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.designInvalid')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('options 加载失败显示内联错误，已有 PRD 也不会误发请求', async () => {
    vi.mocked(getGenerationOptions).mockRejectedValue(new Error('options unavailable'))
    const container = await mountWizard()
    expect(query(container, 'options-error').textContent).toContain('generations.wizard.optionsLoadFailed')
    expect(query(container, 'options-error').textContent).toContain('options unavailable')

    await input(container, 'prd-content', 'PRD')
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('upload-only 读取合法文件并提交文件名 ref、文本内容和字符串 model_id', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    const readText = await upload(container, 'checkout-prd.md', 1024, '# 上传 PRD\n结算规则')
    await click(container, 'submit-generation')

    expect(readText).toHaveBeenCalledTimes(1)
    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'upload',
      ref: 'checkout-prd.md',
      content: '# 上传 PRD\n结算规则',
      model_id: '9',
    })
    expect(vi.mocked(createGeneration).mock.calls[0][1]).not.toHaveProperty('design_ref')
  })

  it('upload+design 同时提交文件名、文件内容、design_ref 和 model_id', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    const readText = await upload(container, 'payment.txt', 2048, '支付需求')
    await input(container, 'design-ref', designURL)
    await click(container, 'submit-generation')

    expect(readText).toHaveBeenCalledTimes(1)
    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'upload',
      ref: 'payment.txt',
      content: '支付需求',
      design_ref: designURL,
      model_id: '9',
    })
  })

  it('10MiB+1 文件显示内联错误、不读取内容且不能凭该文件提交', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    const readText = await upload(container, 'oversized.md', 10 * 1024 * 1024 + 1, '不得读取')

    expect(readText).not.toHaveBeenCalled()
    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.fileTooLarge')
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('雪花字符串模型 ID 原样提交，不经过 Number 转换', async () => {
    const id = '9007199254740993'
    vi.mocked(getGenerationOptions).mockResolvedValue(generationOptions({
      models: [{ id, model_id: 'qwen3-vl-plus', display_name: 'Qwen VL', is_default: true, vision_enabled: true }],
    }))
    const container = await mountWizard()
    await input(container, 'prd-content', 'PRD')
    await click(container, 'submit-generation')
    expect(vi.mocked(createGeneration).mock.calls[0][1].model_id).toBe(id)
  })
})
