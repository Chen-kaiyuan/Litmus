import { createApp, defineComponent, h, nextTick, type App, type VNode } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { getGeneration } from '@/api/litmus'
import type { GenerationDetail } from '@/api/types'

import GenerationReviewView from './GenerationReviewView.vue'

vi.mock('@/api/litmus', () => ({
  errorMessage: (err: unknown) => err instanceof Error ? err.message : '请求失败',
  generateCases: vi.fn(),
  getGeneration: vi.fn(),
  regenerateGeneration: vi.fn(),
  updateCaseDraft: vi.fn(),
  updatePlanItem: vi.fn(),
}))

vi.mock('element-plus', () => ({
  ElMessage: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
  ElMessageBox: { confirm: vi.fn() },
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const router = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }))
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { projectId: 'p1', sessionId: 's1' } }),
  useRouter: () => router,
}))

const stores = vi.hoisted(() => ({
  projects: { canWriteGenerations: true, fetchCurrent: vi.fn() },
  cases: {
    modules: [],
    moduleTree: [],
    init: vi.fn(),
    memberName: (id: string) => `user-${id}`,
  },
}))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => stores.projects }))
vi.mock('@/stores/cases', () => ({ useCasesStore: () => stores.cases }))

const mounted: Array<{ app: App; container: HTMLElement }> = []

function renderSlot(slot: (() => VNode[]) | undefined): VNode[] {
  return slot?.() ?? []
}

const stubs = {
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
  'el-tag': defineComponent({
    setup: (_, { slots }) => () => h('span', renderSlot(slots.default)),
  }),
  'el-table': defineComponent({
    setup: (_, { slots }) => () => h('div', { class: 'table-stub' }, renderSlot(slots.default)),
  }),
  'el-table-column': defineComponent({ setup: () => () => null }),
  'el-alert': defineComponent({
    props: { title: { type: String, default: '' } },
    setup: (props, { slots }) => () => h('div', { role: 'alert' }, [props.title, renderSlot(slots.default)]),
  }),
  'el-result': defineComponent({
    props: { title: { type: String, default: '' } },
    setup: (props, { slots }) => () => h('section', [
      props.title,
      renderSlot(slots['sub-title']),
      renderSlot(slots.extra),
    ]),
  }),
  'el-tree-select': defineComponent({
    setup: () => () => h('select'),
  }),
}

function generationDetail(overrides: Partial<GenerationDetail> = {}): GenerationDetail {
  return {
    id: 's1',
    project_id: 'p1',
    created_by: 'u1',
    prd_source: 'none',
    prd_ref: null,
    status: 'plan_review',
    provider_type: 'openai-chat',
    model: 'qwen3-vl-plus',
    model_id: null,
    error: null,
    created_at: '2026-12-15T01:00:00Z',
    updated_at: '2026-12-15T01:00:00Z',
    design: {
      design_ref: 'https://www.figma.com/design/abc123/File?node-id=1-2',
      file_key: 'abc123',
      node_id: '1:2',
      content: '结算页画框\n主要按钮：确认支付',
      mime: 'image/png',
      created_at: '2026-12-15T01:00:00Z',
    },
    plan_items: [{
      id: 'plan-1',
      session_id: 's1',
      module_name: '结算',
      scope: '支付成功路径',
      priority: 'P1',
      notes: '',
      adopted: null,
      created_at: '2026-12-15T01:00:00Z',
    }],
    case_drafts: [],
    ...overrides,
  }
}

async function flush(): Promise<void> {
  for (let i = 0; i < 6; i += 1) {
    await Promise.resolve()
    await nextTick()
  }
}

async function mountReview(): Promise<HTMLElement> {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp(GenerationReviewView)
  app.directive('loading', {})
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

describe('AI 生成审阅的 Figma 设计快照', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    stores.projects.fetchCurrent.mockResolvedValue(undefined)
    stores.cases.init.mockResolvedValue(undefined)
    vi.mocked(getGeneration).mockResolvedValue(generationDetail())
  })

  afterEach(() => {
    for (const { app, container } of mounted) {
      app.unmount()
      container.remove()
    }
    mounted.length = 0
  })

  it('展示 design_ref、file_key、node_id、mime 与保留换行的文本，不展示截图', async () => {
    const container = await mountReview()
    const design = query(container, 'generation-design')

    expect(design.textContent).toContain('https://www.figma.com/design/abc123/File?node-id=1-2')
    expect(design.textContent).toContain('abc123')
    expect(design.textContent).toContain('1:2')
    expect(design.textContent).toContain('image/png')
    const content = query(container, 'design-content')
    expect(content.tagName).toBe('PRE')
    expect(content.textContent).toBe('结算页画框\n主要按钮：确认支付')
    expect(container.querySelector('img')).toBeNull()
    expect(container.innerHTML).not.toContain('base64')
    expect(container.textContent).toContain('generations.review.planTitle')
    expect(getGeneration).toHaveBeenCalledWith('s1')
  })

  it('没有 design 时不渲染空设计区域', async () => {
    vi.mocked(getGeneration).mockResolvedValue(generationDetail({ design: undefined }))
    const container = await mountReview()

    expect(container.querySelector('[data-test="generation-design"]')).toBeNull()
    expect(container.textContent).toContain('generations.review.planTitle')
  })

  it('失败状态仍展示既有错误信息', async () => {
    vi.mocked(getGeneration).mockResolvedValue(generationDetail({
      status: 'failed',
      design: undefined,
      error: 'provider failed',
    }))
    const container = await mountReview()

    expect(container.textContent).toContain('generations.review.failedTitle')
    expect(container.textContent).toContain('provider failed')
    expect(container.textContent).toContain('generations.review.retry')
  })
})
