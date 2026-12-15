import { createApp, defineComponent, h, nextTick, ref, type App, type VNode } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { getGenerationOptions } from '@/api/admin'
import { createGeneration } from '@/api/litmus'
import { ElMessage } from 'element-plus'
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

const mounted: Array<{ app: App; container: HTMLElement; setVisible: (value: boolean) => void }> = []

function deferred<T>(): {
  promise: Promise<T>
  resolve: (value: T) => void
  reject: (reason: unknown) => void
} {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function renderSlot(slot: (() => VNode[]) | undefined): VNode[] {
  return slot?.() ?? []
}

const stubs = {
  'el-dialog': defineComponent({
    props: {
      modelValue: { type: Boolean, default: false },
      title: { type: String, default: '' },
      showClose: { type: Boolean, default: true },
      closeOnPressEscape: { type: Boolean, default: true },
    },
    setup: (props, { slots, attrs }) => () => props.modelValue
      ? h('section', {
        'data-show-close': String(props.showClose),
        'data-close-on-press-escape': String(props.closeOnPressEscape),
        'data-before-close': String(typeof attrs['before-close'] === 'function'),
      }, [h('h2', props.title), renderSlot(slots.default), renderSlot(slots.footer)])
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
    props: { modelValue: { type: String, default: '' }, type: { type: String, default: 'text' }, disabled: { type: Boolean, default: false } },
    emits: ['update:modelValue'],
    setup: (props, { emit, attrs }) => () => h(props.type === 'textarea' ? 'textarea' : 'input', {
      ...attrs,
      disabled: props.disabled,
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
    props: { modelValue: { type: String, default: '' }, disabled: { type: Boolean, default: false } },
    emits: ['update:modelValue'],
    setup: (props, { emit, slots }) => () => h('select', {
      'data-test': 'prd-source',
      value: props.modelValue,
      disabled: props.disabled,
      onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLSelectElement).value),
    }, renderSlot(slots.default)),
  }),
  'el-radio-button': defineComponent({
    props: { value: { type: String, required: true } },
    setup: (props, { slots }) => () => h('option', { value: props.value }, renderSlot(slots.default)),
  }),
  'el-upload': defineComponent({
    props: { onChange: { type: Function, required: true }, accept: { type: String, default: '' } },
    setup: (props, { slots }) => () => h('div', [
      h('input', {
        type: 'file',
        'data-test': 'prd-file',
        accept: props.accept,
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
  let setVisible: (value: boolean) => void = () => {}
  const Host = defineComponent({
    setup: () => {
      const visible = ref(true)
      setVisible = (value: boolean) => { visible.value = value }
      return () => h(GenerationWizardDialog, {
        projectId: 'p1',
        modelValue: visible.value,
        'onUpdate:modelValue': (value: boolean) => { visible.value = value },
      })
    },
  })
  const app = createApp(Host)
  for (const [name, component] of Object.entries(stubs)) app.component(name, component)
  app.mount(container)
  mounted.push({ app, container, setVisible })
  await flush()
  return container
}

async function setDialogVisible(container: HTMLElement, value: boolean): Promise<void> {
  const mountedWizard = mounted.find(({ container: element }) => element === container)
  if (!mountedWizard) throw new Error('找不到向导实例')
  mountedWizard.setVisible(value)
  await flush()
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
  content: string | Promise<string>,
): Promise<ReturnType<typeof vi.fn>> {
  const file = new File(['x'], name, { type: 'text/plain' })
  Object.defineProperty(file, 'size', { value: size })
  const readText = vi.fn().mockReturnValue(content instanceof Promise ? content : Promise.resolve(content))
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

  it('PRD-only 保留文本来源并提交字符串 model_id，首次打开 options 加载一次', async () => {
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

  it('options 首次失败可重试，之后每次打开刷新并采用新默认/Figma 状态', async () => {
    const refreshedRequest = deferred<GenerationOptions>()
    vi.mocked(getGenerationOptions)
      .mockRejectedValueOnce(new Error('temporary failure'))
      .mockResolvedValueOnce(generationOptions())
      .mockReturnValueOnce(refreshedRequest.promise)
    const container = await mountWizard()
    expect(query(container, 'options-error').textContent).toContain('temporary failure')

    await click(container, 'retry-options')
    expect(getGenerationOptions).toHaveBeenCalledTimes(2)
    expect(query<HTMLSelectElement>(container, 'model-selector').value).toBe('9')
    await input(container, 'design-ref', designURL)
    await setDialogVisible(container, false)
    await setDialogVisible(container, true)

    expect(getGenerationOptions).toHaveBeenCalledTimes(3)
    expect(container.querySelector('[data-test="design-ref"]')).toBeNull()
    expect(query<HTMLButtonElement>(container, 'submit-generation').disabled).toBe(true)
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()

    refreshedRequest.resolve(generationOptions({
      figma_mcp_enabled: false,
      models: [{ id: '9007199254740995', model_id: 'new-model', display_name: 'New', is_default: true, vision_enabled: false }],
    }))
    await flush()
    expect(container.querySelector('[data-test="design-ref"]')).toBeNull()
    expect(query<HTMLSelectElement>(container, 'model-selector').value).toBe('9007199254740995')
    await input(container, 'prd-content', '刷新后的 PRD')
    await click(container, 'submit-generation')
    expect(vi.mocked(createGeneration).mock.calls[0][1]).toMatchObject({
      source: 'text', content: '刷新后的 PRD', model_id: '9007199254740995',
    })
  })

  it('close/reopen 后旧 options 慢成功响应不得覆盖最新默认与 Figma 状态', async () => {
    const oldRequest = deferred<GenerationOptions>()
    const newRequest = deferred<GenerationOptions>()
    vi.mocked(getGenerationOptions)
      .mockReturnValueOnce(oldRequest.promise)
      .mockReturnValueOnce(newRequest.promise)
    const container = await mountWizard()
    await setDialogVisible(container, false)
    await setDialogVisible(container, true)
    expect(getGenerationOptions).toHaveBeenCalledTimes(2)

    newRequest.resolve(generationOptions({
      figma_mcp_enabled: false,
      models: [{ id: '11', model_id: 'new-model', display_name: 'New', is_default: true, vision_enabled: false }],
    }))
    await flush()
    oldRequest.resolve(generationOptions())
    await flush()

    expect(container.querySelector('[data-test="options-error"]')).toBeNull()
    expect(container.querySelector('[data-test="design-ref"]')).toBeNull()
    expect(query<HTMLSelectElement>(container, 'model-selector').value).toBe('11')
  })

  it('close/reopen 后旧 options 慢失败响应不得破坏最新成功状态', async () => {
    const oldRequest = deferred<GenerationOptions>()
    const newRequest = deferred<GenerationOptions>()
    vi.mocked(getGenerationOptions)
      .mockReturnValueOnce(oldRequest.promise)
      .mockReturnValueOnce(newRequest.promise)
    const container = await mountWizard()
    await setDialogVisible(container, false)
    await setDialogVisible(container, true)
    newRequest.resolve(generationOptions({
      models: [{ id: '12', model_id: 'latest', display_name: 'Latest', is_default: true, vision_enabled: true }],
    }))
    await flush()
    oldRequest.reject(new Error('stale failure'))
    await flush()

    expect(container.querySelector('[data-test="options-error"]')).toBeNull()
    expect(query<HTMLSelectElement>(container, 'model-selector').value).toBe('12')
    expect(query(container, 'design-ref')).toBeTruthy()
  })

  it('options 重试立即清旧错误并在 loading 期间防重复请求', async () => {
    const retryRequest = deferred<GenerationOptions>()
    vi.mocked(getGenerationOptions)
      .mockRejectedValueOnce(new Error('temporary failure'))
      .mockReturnValueOnce(retryRequest.promise)
    const container = await mountWizard()
    query(container, 'retry-options').dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await nextTick()

    expect(container.querySelector('[data-test="options-error"]')).toBeNull()
    expect(query<HTMLButtonElement>(container, 'submit-generation').disabled).toBe(true)
    await click(container, 'submit-generation')
    expect(getGenerationOptions).toHaveBeenCalledTimes(2)
    expect(createGeneration).not.toHaveBeenCalled()
    retryRequest.resolve(generationOptions())
    await flush()
    expect(query<HTMLSelectElement>(container, 'model-selector').value).toBe('9')
  })

  it('options 失败后关闭重开可重新加载', async () => {
    vi.mocked(getGenerationOptions)
      .mockRejectedValueOnce(new Error('temporary failure'))
      .mockResolvedValue(generationOptions())
    const container = await mountWizard()
    await setDialogVisible(container, false)
    await setDialogVisible(container, true)

    expect(getGenerationOptions).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[data-test="options-error"]')).toBeNull()
    expect(query<HTMLSelectElement>(container, 'model-selector').value).toBe('9')
  })

  it('连续 A/B 上传时旧慢读取不得覆盖新文件，读取中禁止提交', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    const readA = deferred<string>()
    const readB = deferred<string>()
    await upload(container, 'a.md', 10, readA.promise)
    expect(query<HTMLButtonElement>(container, 'submit-generation').disabled).toBe(true)
    await upload(container, 'b.md', 10, readB.promise)

    readB.resolve('新文件 B')
    await flush()
    readA.resolve('旧文件 A')
    await flush()
    await click(container, 'submit-generation')

    expect(createGeneration).toHaveBeenCalledTimes(1)
    expect(vi.mocked(createGeneration).mock.calls[0][1]).toMatchObject({
      source: 'upload', ref: 'b.md', content: '新文件 B', model_id: '9',
    })
  })

  it('关闭重开后旧文件读取不得写入新表单', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    const readA = deferred<string>()
    await upload(container, 'a.md', 10, readA.promise)
    await setDialogVisible(container, false)
    await setDialogVisible(container, true)
    await select(container, 'prd-source', 'upload')
    readA.resolve('旧文件 A')
    await flush()

    expect(query<HTMLTextAreaElement>(container, 'prd-content').value).toBe('')
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('合法 A 后选择超限 B 会清空 A，且不能凭 A 提交', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    await upload(container, 'a.md', 10, '旧 A')
    await upload(container, 'b.md', 10 * 1024 * 1024 + 1, '不得读取')

    expect(query<HTMLTextAreaElement>(container, 'prd-content').value).toBe('')
    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.fileTooLarge')
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('合法 A 后读取失败的 B 保持无文件状态，不显示旧读取错误', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    await upload(container, 'a.md', 10, '旧 A')
    const readB = deferred<string>()
    await upload(container, 'b.md', 10, readB.promise)
    readB.reject(new Error('read failed'))
    await flush()

    expect(query<HTMLTextAreaElement>(container, 'prd-content').value).toBe('')
    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.readFailed')
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('非法文件后切到 text 的合法 PRD 可提交，不受旧 fileError 阻断', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    await upload(container, 'binary.png', 10, '不得读取')
    await select(container, 'prd-source', 'text')
    await input(container, 'prd-content', '切换后的合法 PRD')
    await click(container, 'submit-generation')

    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'text', ref: undefined, content: '切换后的合法 PRD', model_id: '9',
    })
  })

  it('非法文件后无 PRD 的有效 design-only 可提交', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    await upload(container, 'binary.png', 10, '不得读取')
    await input(container, 'design-ref', designURL)
    await click(container, 'submit-generation')

    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'none', design_ref: designURL, model_id: '9',
    })
  })

  it('upload pending 切到 text 输入后，旧读取不得覆盖手工内容', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    const readA = deferred<string>()
    await upload(container, 'a.md', 10, readA.promise)
    await select(container, 'prd-source', 'text')
    await input(container, 'prd-content', '手工 PRD')
    readA.resolve('过期上传内容')
    await flush()

    expect(query<HTMLTextAreaElement>(container, 'prd-content').value).toBe('手工 PRD')
    await click(container, 'submit-generation')
    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'text', ref: undefined, content: '手工 PRD', model_id: '9',
    })
  })

  it('缩短超限正文后立即清除旧校验提示', async () => {
    const container = await mountWizard()
    await input(container, 'prd-content', 'a'.repeat(200 * 1024 + 1))
    await click(container, 'submit-generation')
    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.contentTooLarge')

    await input(container, 'prd-content', '合法 PRD')
    expect(container.querySelector('[data-test="wizard-error"]')).toBeNull()
    await click(container, 'submit-generation')
    expect(createGeneration).toHaveBeenCalledTimes(1)
  })

  it('补充空输入后立即清除旧必填提示', async () => {
    const container = await mountWizard()
    await click(container, 'submit-generation')
    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.inputRequired')

    await input(container, 'prd-content', '补充 PRD')
    expect(container.querySelector('[data-test="wizard-error"]')).toBeNull()
    await click(container, 'submit-generation')
    expect(createGeneration).toHaveBeenCalledTimes(1)
  })

  it('不支持的上传扩展名 inline 拒绝且不读取，accept 与校验一致', async () => {
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    expect(query<HTMLInputElement>(container, 'prd-file').accept).toBe('.md,.markdown,.txt,.text')
    const readText = await upload(container, 'binary.png', 10, '乱码')

    expect(readText).not.toHaveBeenCalled()
    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.unsupportedFileType')
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('恰好 200KiB 的上传 PRD 可提交', async () => {
    const content = 'a'.repeat(200 * 1024)
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    await upload(container, 'exact.md', 200 * 1024, content)
    await click(container, 'submit-generation')

    expect(createGeneration).toHaveBeenCalledWith('p1', {
      source: 'upload', ref: 'exact.md', content, model_id: '9',
    })
  })

  it('200KiB+1 的上传 PRD 拒绝且不能凭旧文件提交', async () => {
    const content = 'a'.repeat(200 * 1024 + 1)
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    await upload(container, 'a.md', 10, '旧 A')
    await upload(container, 'oversized.md', 200 * 1024 + 1, content)

    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.contentTooLarge')
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('多字节 PRD 按 UTF-8 字节数判断 200KiB 边界', async () => {
    const exact = '中'.repeat(Math.floor(200 * 1024 / 3)) + 'aa'
    const container = await mountWizard()
    await select(container, 'prd-source', 'upload')
    await upload(container, 'exact.md', 10, exact)
    await click(container, 'submit-generation')
    expect(createGeneration).toHaveBeenCalledTimes(1)
    await setDialogVisible(container, false)
    await setDialogVisible(container, true)
    await select(container, 'prd-source', 'upload')

    const over = `${exact}a`
    expect(over.length).toBeLessThan(200 * 1024)
    await upload(container, 'over.md', 10, over)
    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.contentTooLarge')
    await click(container, 'submit-generation')
    expect(createGeneration).toHaveBeenCalledTimes(1)
  })

  it('粘贴 PRD 在 submit 前按 UTF-8 字节数拒绝 200KiB+1', async () => {
    const container = await mountWizard()
    await input(container, 'prd-content', '中'.repeat(Math.floor(200 * 1024 / 3)) + 'aaa')
    await click(container, 'submit-generation')

    expect(query(container, 'wizard-error').textContent).toContain('generations.wizard.contentTooLarge')
    expect(createGeneration).not.toHaveBeenCalled()
  })

  it('pending 提交禁用关闭交互，外部关闭重开后旧响应不得影响新会话', async () => {
    const firstRequest = deferred<GenerationDetail>()
    const secondRequest = deferred<GenerationDetail>()
    vi.mocked(createGeneration)
      .mockReturnValueOnce(firstRequest.promise)
      .mockReturnValueOnce(secondRequest.promise)
    const container = await mountWizard()
    await input(container, 'prd-content', '第一次 PRD')
    query(container, 'submit-generation').dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await nextTick()

    expect(createGeneration).toHaveBeenCalledTimes(1)
    expect(query<HTMLButtonElement>(container, 'submit-generation').disabled).toBe(true)
    expect(query<HTMLSelectElement>(container, 'prd-source').disabled).toBe(true)
    expect(query<HTMLButtonElement>(container, 'cancel-generation').disabled).toBe(true)
    const dialog = container.querySelector('section')!
    expect(dialog.getAttribute('data-show-close')).toBe('false')
    expect(dialog.getAttribute('data-close-on-press-escape')).toBe('false')
    expect(dialog.getAttribute('data-before-close')).toBe('true')

    await setDialogVisible(container, false)
    await setDialogVisible(container, true)
    expect(query<HTMLTextAreaElement>(container, 'prd-content').value).toBe('')
    await input(container, 'prd-content', '第二次 PRD')
    query(container, 'submit-generation').dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await nextTick()
    expect(createGeneration).toHaveBeenCalledTimes(2)

    firstRequest.resolve({ id: 'session-1' } as GenerationDetail)
    await flush()
    expect(router.push).not.toHaveBeenCalled()
    expect(vi.mocked(ElMessage.success)).not.toHaveBeenCalled()
    expect(query<HTMLTextAreaElement>(container, 'prd-content').value).toBe('第二次 PRD')
    expect(query<HTMLButtonElement>(container, 'submit-generation').disabled).toBe(true)

    secondRequest.resolve({ id: 'session-2' } as GenerationDetail)
    await flush()
    expect(router.push).toHaveBeenCalledWith({
      name: 'generation-review', params: { projectId: 'p1', sessionId: 'session-2' },
    })
    expect(vi.mocked(ElMessage.success)).toHaveBeenCalledTimes(1)
  })

  it('没有视觉模型时保留原 PRD 模型选择，删除 design 后恢复', async () => {
    vi.mocked(getGenerationOptions).mockResolvedValue(generationOptions({
      models: [{ id: '10', model_id: 'text-model', display_name: 'Text', is_default: true, vision_enabled: false }],
    }))
    const container = await mountWizard()
    await input(container, 'design-ref', designURL)
    await click(container, 'submit-generation')
    expect(createGeneration).not.toHaveBeenCalled()

    await input(container, 'design-ref', '')
    const selector = query<HTMLSelectElement>(container, 'model-selector')
    expect(selector.value).toBe('10')
    expect(Array.from(selector.options).map((option) => option.value)).toEqual(['10'])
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
