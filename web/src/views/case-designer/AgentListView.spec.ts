import { existsSync } from 'node:fs'
import { resolve } from 'node:path'

import { createApp, defineComponent, h, nextTick, reactive, type App, type VNode } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { createAgent, listAgents, listAgentVersions, publishAgentVersion } from '@/api/caseDesigner'
import type { Agent, AgentVersion } from '@/api/caseDesigner'
import { getGenerationOptions } from '@/api/admin'
import type { ProjectInfo } from '@/api/types'
import { useProjectsStore } from '@/stores/projects'

import AgentListView from './AgentListView.vue'

vi.mock('@/api/caseDesigner', () => ({
  listAgents: vi.fn(),
  createAgent: vi.fn(),
  listAgentVersions: vi.fn(),
  publishAgentVersion: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  getGenerationOptions: vi.fn(),
}))

vi.mock('@/api/http', () => ({
  request: vi.fn(),
  requestBlob: vi.fn(),
  errorMessage: (err: unknown) => err instanceof Error ? err.message : '请求失败',
}))

const route = reactive({ params: { projectId: 'p1' }, path: '/projects/p1/agents' })

vi.mock('vue-router', () => ({
  useRoute: () => route,
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

const mounted: Array<{ app: App; container: HTMLElement }> = []

function slot(slotFn: (() => VNode[]) | undefined): VNode[] {
  return slotFn?.() ?? []
}

const stubs = {
  'el-dialog': defineComponent({
    props: { modelValue: Boolean, title: { type: String, default: '' } },
    emits: ['update:modelValue'],
    setup: (props, { slots, attrs }) => () => props.modelValue
      ? h('section', { ...attrs, role: 'dialog', 'aria-label': props.title }, [
          h('h2', props.title),
          slot(slots.default),
          h('footer', slot(slots.footer)),
        ])
      : null,
  }),
  'el-form': defineComponent({
    setup: (_, { slots, attrs }) => () => h('form', attrs, slot(slots.default)),
  }),
  'el-form-item': defineComponent({
    props: { label: { type: String, default: '' } },
    setup: (props, { slots, attrs }) => () => h('label', attrs, [h('span', props.label), slot(slots.default)]),
  }),
  'el-input': defineComponent({
    props: {
      modelValue: { type: [String, Number], default: '' },
      type: { type: String, default: 'text' },
      disabled: Boolean,
    },
    emits: ['update:modelValue', 'blur'],
    setup: (props, { emit, attrs }) => () => h(props.type === 'textarea' ? 'textarea' : 'input', {
      ...attrs,
      type: props.type === 'textarea' ? undefined : props.type,
      value: props.modelValue,
      disabled: props.disabled,
      onInput: (event: Event) => emit('update:modelValue', (event.target as HTMLInputElement).value),
      onBlur: (event: Event) => emit('blur', event),
    }),
  }),
  'el-input-number': defineComponent({
    props: { modelValue: { type: Number, default: 0 }, disabled: Boolean },
    emits: ['update:modelValue'],
    setup: (props, { emit, attrs }) => () => h('input', {
      ...attrs,
      type: 'number',
      value: props.modelValue,
      disabled: props.disabled,
      onInput: (event: Event) => emit('update:modelValue', Number((event.target as HTMLInputElement).value)),
    }),
  }),
  'el-select': defineComponent({
    props: { modelValue: { type: [String, Number], default: '' }, disabled: Boolean },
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
    }, slot(slots.default)),
  }),
  'el-option': defineComponent({
    props: { value: { type: [String, Number], required: true }, label: { type: String, default: '' } },
    setup: (props) => () => h('option', { value: props.value }, props.label),
  }),
  'el-button': defineComponent({
    props: { disabled: Boolean, loading: Boolean },
    emits: ['click'],
    setup: (props, { emit, attrs, slots }) => () => h('button', {
      ...attrs,
      type: 'button',
      disabled: props.disabled || props.loading,
      onClick: (event: MouseEvent) => emit('click', event),
    }, slot(slots.default)),
  }),
  'el-tag': defineComponent({
    setup: (_, { slots, attrs }) => () => h('span', attrs, slot(slots.default)),
  }),
  'el-alert': defineComponent({
    props: { title: { type: String, default: '' } },
    setup: (props, { slots, attrs }) => () => h('div', { ...attrs, role: 'alert' }, [props.title, slot(slots.default)]),
  }),
  'el-checkbox': defineComponent({
    props: { modelValue: Boolean, disabled: Boolean },
    emits: ['update:modelValue', 'change'],
    setup: (props, { emit, attrs, slots }) => () => h('span', attrs, [
      h('input', {
        type: 'checkbox',
        checked: props.modelValue,
        disabled: props.disabled,
        onChange: (event: Event) => {
          const checked = (event.target as HTMLInputElement).checked
          emit('update:modelValue', checked)
          emit('change', checked)
        },
      }),
      slot(slots.default),
    ]),
  }),
}

function agent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: 'agent-1',
    project_id: 'p1',
    name: '需求分析 Agent',
    description: '分析需求',
    latest_version_id: 'version-1',
    latest_version: 1,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
    ...overrides,
  }
}

function version(number: number, overrides: Partial<AgentVersion> = {}): AgentVersion {
  return {
    id: `version-${number}`,
    agent_id: 'agent-1',
    version: number,
    model_id: 'model-1',
    model_snapshot: {
      api_format: 'openai-chat',
      model_id: 'gpt-4o',
      display_name: '视觉模型',
      base_url: 'https://models.example.com/v1',
      temperature: 0.2,
      vision_enabled: true,
    },
    system_prompt: number === 1 ? 'v1 prompt' : 'v2 prompt',
    tool_policies: {},
    max_steps: 20,
    max_input_tokens: 4000,
    max_output_tokens: 2000,
    approval_timeout_seconds: 900,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    ...overrides,
  }
}

function project(enabled: boolean, id = 'p1'): ProjectInfo & { case_designer_enabled: boolean } {
  return {
    id,
    name: id === 'p1' ? '项目一' : '项目二',
    code: 'P1',
    description: '',
    impact_ends: [],
    feishu_chat_id: null,
    gitlab_project_id: null,
    case_designer_enabled: enabled,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
  }
}

async function flush(): Promise<void> {
  for (let i = 0; i < 8; i += 1) {
    await Promise.resolve()
    await nextTick()
  }
}

function deferred<T>(): { promise: Promise<T>; resolve: (value: T) => void } {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((res) => {
    resolve = res
  })
  return { promise, resolve }
}

async function mountView(enabled = true, flushAfter = true): Promise<HTMLElement> {
  const pinia = createPinia()
  setActivePinia(pinia)
  const projects = useProjectsStore()
  projects.current = project(enabled)

  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp(AgentListView)
  app.use(pinia)
  for (const [name, component] of Object.entries(stubs)) app.component(name, component)
  app.directive('loading', {})
  app.mount(container)
  mounted.push({ app, container })
  if (flushAfter) await flush()
  return container
}

function button(root: ParentNode, text: string): HTMLButtonElement {
  const found = Array.from(root.querySelectorAll('button')).find((item) => item.textContent?.trim() === text)
  if (!found) throw new Error(`缺少按钮：${text}`)
  return found
}

async function clickButton(root: ParentNode, text: string): Promise<void> {
  button(root, text).dispatchEvent(new MouseEvent('click', { bubbles: true }))
  await flush()
}

function field(root: ParentNode, label: string): HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement {
  const labelElement = Array.from(root.querySelectorAll('label')).find((item) =>
    item.querySelector('span')?.textContent?.trim() === label,
  )
  const control = labelElement?.querySelector<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>('input, textarea, select')
  if (!control) throw new Error(`缺少字段：${label}`)
  return control
}

async function input(root: ParentNode, label: string, value: string): Promise<void> {
  const control = field(root, label)
  control.value = value
  control.dispatchEvent(new Event('input', { bubbles: true }))
  await flush()
}

async function select(root: ParentNode, label: string, value: string): Promise<void> {
  const control = field(root, label)
  control.value = value
  control.dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
}

describe('Agent 列表与不可变版本', () => {
  it('聚焦组件仅位于 components/case-designer', () => {
    for (const name of ['AgentEditor.vue', 'VersionPinPanel.vue', 'SessionCreateDialog.vue']) {
      expect(existsSync(resolve(process.cwd(), 'src/components/case-designer', name))).toBe(true)
      expect(existsSync(resolve(process.cwd(), 'src/views/case-designer', name))).toBe(false)
    }
  })

  beforeEach(() => {
    vi.clearAllMocks()
    route.params.projectId = 'p1'
    route.path = '/projects/p1/agents'
    vi.mocked(listAgents).mockResolvedValue([])
    vi.mocked(listAgentVersions).mockResolvedValue([version(1)])
    vi.mocked(getGenerationOptions).mockResolvedValue({
      models: [{ id: 'model-1', display_name: '视觉模型', model_id: 'gpt-4o', is_default: true, vision_enabled: true }],
      figma_mcp_enabled: true,
    })
    vi.mocked(createAgent).mockResolvedValue(agent())
    vi.mocked(publishAgentVersion).mockResolvedValue(version(2))
  })

  afterEach(() => {
    for (const { app, container } of mounted) {
      app.unmount()
      container.remove()
    }
    mounted.length = 0
  })

  it('通过草稿表单创建 Agent 与首个版本', async () => {
    const container = await mountView()
    await clickButton(container, '新建 Agent')
    const dialog = container.querySelector('[role="dialog"][aria-label="新建 Agent"]')
    expect(dialog).not.toBeNull()

    await input(dialog!, 'Agent 名称', '支付需求 Agent')
    await input(dialog!, 'Agent 描述', '覆盖支付规则')
    await select(dialog!, '模型', 'model-1')
    await input(dialog!, 'System Prompt', '先阅读 PRD，再提出测试计划')
    await input(dialog!, '最大步数', '12')
    await input(dialog!, '输入 Token 预算', '6000')
    await input(dialog!, '输出 Token 预算', '3000')
    await input(dialog!, '审批超时（秒）', '600')
    vi.mocked(createAgent).mockResolvedValueOnce(agent({
      id: 'agent-new',
      name: '支付需求 Agent',
      description: '覆盖支付规则',
    }))
    await clickButton(dialog!, '创建 Agent')

    expect(createAgent).toHaveBeenCalledWith('p1', {
      name: '支付需求 Agent',
      description: '覆盖支付规则',
      version: {
        model_id: 'model-1',
        system_prompt: '先阅读 PRD，再提出测试计划',
        max_steps: 12,
        max_input_tokens: 6000,
        max_output_tokens: 3000,
        approval_timeout_seconds: 600,
      },
    })
    expect(container.querySelector('.agent-list')?.textContent).toContain('支付需求 Agent')
    expect(container.querySelector('.agent-list')?.textContent).toContain('v1')
  })

  it('从当前版本复制草稿并发布新版本，保留工具策略且不重写旧版本', async () => {
    const current = agent()
    const pinnedV1 = version(1, {
      tool_policies: { read_prd: 'deny', search_knowledge: 'allow', create_case: 'ask' },
    })
    vi.mocked(listAgents).mockResolvedValue([current])
    vi.mocked(listAgentVersions).mockResolvedValue([pinnedV1])
    const container = await mountView()

    const row = container.querySelector('.agent-row')
    expect(row?.textContent).toContain('v1')
    await clickButton(row!, '发布新版本')
    const dialog = container.querySelector('[role="dialog"][aria-label="发布新版本"]')
    expect(field(dialog!, 'System Prompt').value).toBe('v1 prompt')

    await input(dialog!, 'System Prompt', 'v2 draft prompt')
    await clickButton(dialog!, '确认发布')

    expect(publishAgentVersion).toHaveBeenCalledWith('agent-1', {
      model_id: 'model-1',
      system_prompt: 'v2 draft prompt',
      tool_policies: { read_prd: 'deny', search_knowledge: 'allow', create_case: 'ask' },
      max_steps: 20,
      max_input_tokens: 4000,
      max_output_tokens: 2000,
      approval_timeout_seconds: 900,
    })
    expect(listAgentVersions).toHaveBeenCalledWith('agent-1')
    expect(container.querySelector('.agent-row')?.textContent).toContain('v2')
    expect(pinnedV1.system_prompt).toBe('v1 prompt')
  })

  it('A 慢 B 快时旧项目列表与版本响应不得覆盖新项目', async () => {
    const slowA = deferred<Agent[]>()
    const agentA = agent({ id: 'agent-a', project_id: 'p1', name: '项目 A Agent' })
    const agentB = agent({
      id: 'agent-b',
      project_id: 'p2',
      name: '项目 B Agent',
      latest_version_id: 'version-agent-b',
    })
    vi.mocked(listAgents).mockImplementation(async (id) => id === 'p1' ? slowA.promise : [agentB])
    vi.mocked(listAgentVersions).mockImplementation(async (agentId) => [
      version(1, { id: `version-${agentId}`, agent_id: agentId }),
    ])
    const container = await mountView(true, false)

    useProjectsStore().current = project(true, 'p2')
    route.params.projectId = 'p2'
    route.path = '/projects/p2/agents'
    await flush()
    expect(container.querySelector('.agent-list')?.textContent).toContain('项目 B Agent')
    expect(listAgentVersions).toHaveBeenCalledWith('agent-b')

    slowA.resolve([agentA])
    await flush()
    expect(container.querySelector('.agent-list')?.textContent).toContain('项目 B Agent')
    expect(container.querySelector('.agent-list')?.textContent).not.toContain('项目 A Agent')
    expect(container.textContent).not.toContain('version-agent-a')
    expect(listAgentVersions).not.toHaveBeenCalledWith('agent-a')
  })

  it('仅在 current 与路由项目匹配时采用 Case Designer 开关', async () => {
    const container = await mountView(false)
    const hasCreateButton = () => Array.from(container.querySelectorAll('button')).some((item) =>
      item.textContent === '新建 Agent',
    )
    expect(hasCreateButton()).toBe(false)

    useProjectsStore().current = project(true, 'p2')
    await flush()
    expect(hasCreateButton()).toBe(false)

    route.params.projectId = 'p2'
    route.path = '/projects/p2/agents'
    await flush()
    expect(hasCreateButton()).toBe(true)
  })

  it('创建 API 失败时在当前弹窗内显示服务端错误', async () => {
    const container = await mountView()
    await clickButton(container, '新建 Agent')
    const dialog = container.querySelector('[role="dialog"][aria-label="新建 Agent"]')!
    await input(dialog, 'Agent 名称', '支付 Agent')
    await input(dialog, 'System Prompt', '分析支付需求')
    vi.mocked(createAgent).mockRejectedValueOnce(new Error('服务端创建失败'))

    await clickButton(dialog, '创建 Agent')
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('服务端创建失败')
    expect(container.querySelector('[role="dialog"][aria-label="新建 Agent"]')).not.toBeNull()
  })

  it('发布 API 失败时在当前弹窗内显示服务端错误且保留旧版本', async () => {
    vi.mocked(listAgents).mockResolvedValue([agent()])
    const container = await mountView()
    await clickButton(container.querySelector('.agent-row')!, '发布新版本')
    const dialog = container.querySelector('[role="dialog"][aria-label="发布新版本"]')!
    vi.mocked(publishAgentVersion).mockRejectedValueOnce(new Error('服务端发布失败'))

    await clickButton(dialog, '确认发布')
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('服务端发布失败')
    expect(container.querySelector('[role="dialog"][aria-label="发布新版本"]')).not.toBeNull()
    expect(container.querySelector('.agent-row')?.textContent).toContain('v1')
  })

  it('创建成功后的版本刷新失败不伪装成创建失败且关闭弹窗', async () => {
    const container = await mountView()
    await clickButton(container, '新建 Agent')
    const dialog = container.querySelector('[role="dialog"][aria-label="新建 Agent"]')!
    await input(dialog, 'Agent 名称', '创建成功 Agent')
    await input(dialog, 'System Prompt', '分析需求')
    vi.mocked(createAgent).mockResolvedValueOnce(agent({ id: 'agent-new', name: '创建成功 Agent' }))
    vi.mocked(listAgentVersions).mockRejectedValueOnce(new Error('版本服务暂不可用'))

    await clickButton(dialog, '创建 Agent')
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(container.querySelector('.agent-list')?.textContent).toContain('创建成功 Agent')
    expect(container.querySelector('.agent-page > [role="alert"]')?.textContent).toContain('创建成功')
    expect(container.querySelector('.agent-page > [role="alert"]')?.textContent).toContain('版本刷新失败')
  })

  it('项目开关关闭时保留只读列表但不显示新建与发布按钮', async () => {
    vi.mocked(listAgents).mockResolvedValue([agent()])
    const container = await mountView(false)

    expect(container.querySelector('.agent-row')?.textContent).toContain('需求分析 Agent')
    expect(Array.from(container.querySelectorAll('button')).some((item) => item.textContent === '新建 Agent')).toBe(false)
    expect(Array.from(container.querySelectorAll('button')).some((item) => item.textContent === '发布新版本')).toBe(false)
    expect(createAgent).not.toHaveBeenCalled()
    expect(publishAgentVersion).not.toHaveBeenCalled()
  })
})
