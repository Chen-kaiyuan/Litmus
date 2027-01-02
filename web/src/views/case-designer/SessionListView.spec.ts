import { createApp, defineComponent, h, nextTick, reactive, type App, type VNode } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  createAgentSession,
  listAgents,
  listAgentSessions,
  listAgentVersions,
} from '@/api/caseDesigner'
import type { Agent, AgentSession, AgentSessionListItem, AgentVersion } from '@/api/caseDesigner'
import { getEnv, listEnvs } from '@/api/litmus'
import type { EnvDetail, EnvInfo, ProjectInfo } from '@/api/types'
import { useProjectsStore } from '@/stores/projects'

import SessionCreateDialog from '@/components/case-designer/SessionCreateDialog.vue'
import SessionListView from './SessionListView.vue'

vi.mock('@/api/caseDesigner', () => ({
  listAgents: vi.fn(),
  listAgentVersions: vi.fn(),
  listAgentSessions: vi.fn(),
  createAgentSession: vi.fn(),
}))

vi.mock('@/api/litmus', () => ({
  listEnvs: vi.fn(),
  getEnv: vi.fn(),
  listProjects: vi.fn(),
  getProject: vi.fn(),
  createProject: vi.fn(),
  updateProject: vi.fn(),
}))

vi.mock('@/api/http', () => ({
  request: vi.fn(),
  requestBlob: vi.fn(),
  errorMessage: (err: unknown) => err instanceof Error ? err.message : '请求失败',
}))

const route = reactive({ params: { projectId: 'p1' }, path: '/projects/p1/agent-sessions' })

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
    latest_version_id: 'version-2',
    latest_version: 2,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
    ...overrides,
  }
}

function version(
  number: number,
  overrides: Partial<AgentVersion> = {},
): AgentVersion {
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
    system_prompt: `v${number} prompt`,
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

function session(overrides: Partial<AgentSession> = {}): AgentSession {
  return {
    id: 'session-old',
    source: 'agent',
    project_id: 'p1',
    agent_id: 'agent-1',
    agent_version_id: 'version-1',
    agent_version: 1,
    agent_name: 'Case Designer',
    title: '登录测试会话',
    model: 'GLM-5.4',
    message_count: 2,
    skill_snapshot: [],
    env_id: 'env-1',
    env_snapshot: [
      { key: 'API_TOKEN', is_sensitive: true, remark: '服务令牌' },
      { key: 'BASE_PATH', is_sensitive: false, remark: '基础路径' },
    ],
    env_snapshot_sha256: 'a'.repeat(64),
    prd_source: 'text',
    prd_ref: null,
    design_ref: null,
    context_snapshotted: false,
    context_snapshot_sha256: null,
    status: 'idle',
    active_run_id: null,
    last_run_id: null,
    last_seq: 0,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
    ...overrides,
  }
}

function legacyGeneration(): AgentSessionListItem {
  return {
    id: 'legacy-generation-7',
    source: 'generation',
    legacy_id: '7',
    project_id: 'p1',
    status: 'completed',
    active_run_id: null,
    last_run_id: null,
    last_seq: 0,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
  }
}

function legacyCodeAnalysis(): AgentSessionListItem {
  return {
    id: 'legacy-code-99',
    source: 'code_analysis',
    legacy_id: '99',
    project_id: 'p1',
    status: 'completed',
    active_run_id: null,
    last_run_id: null,
    last_seq: 0,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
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

function env(overrides: Partial<EnvDetail> = {}): EnvDetail {
  return {
    id: 'env-1',
    name: ' staging ',
    description: '预发环境',
    status: 'enabled',
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
    project_count: 1,
    var_count: 2,
    vars: [],
    projects: [{ project_id: 'p1', project_name: '项目一', created_at: '2026-12-24T00:00:00Z' }],
    ...overrides,
  }
}

async function flush(): Promise<void> {
  for (let i = 0; i < 8; i += 1) {
    await Promise.resolve()
    await nextTick()
  }
}

async function mountView(enabled = true, flushAfter = true): Promise<HTMLElement> {
  const pinia = createPinia()
  setActivePinia(pinia)
  const projects = useProjectsStore()
  projects.current = project(enabled)

  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp(SessionListView)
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

async function check(root: ParentNode, label: string): Promise<void> {
  const control = field(root, label) as HTMLInputElement
  control.checked = true
  control.dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
}

function deferred<T>(): { promise: Promise<T>; resolve: (value: T) => void } {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((res) => {
    resolve = res
  })
  return { promise, resolve }
}

describe('Agent Session 合并列表与钉版创建', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    route.params.projectId = 'p1'
    route.path = '/projects/p1/agent-sessions'
    vi.mocked(listAgents).mockResolvedValue([agent()])
    vi.mocked(listAgentVersions).mockImplementation(async () => [version(1), version(2)])
    vi.mocked(listAgentSessions).mockResolvedValue({ items: [session()], total: 1 })
    vi.mocked(listEnvs).mockResolvedValue([env()])
    vi.mocked(getEnv).mockResolvedValue(env())
    vi.mocked(createAgentSession).mockResolvedValue(session({
      id: 'session-new',
      agent_version_id: 'version-2',
      agent_version: 2,
      skill_snapshot: [],
    }))
  })

  afterEach(() => {
    for (const { app, container } of mounted) {
      app.unmount()
      container.remove()
    }
    mounted.length = 0
  })

  it('合并 Agent 与 Legacy 行，Legacy 只读并跳旧向导或代码报告，敏感值不渲染', async () => {
    const sensitiveSession = session({
      env_snapshot: [
        { key: 'API_TOKEN', is_sensitive: true, remark: '服务令牌', value: 'env-plaintext-secret', value_cipher: 'cipher-secret' },
      ] as unknown as AgentSession['env_snapshot'],
    })
    const unsafeVersion = version(1, {
      model_snapshot: {
        ...version(1).model_snapshot,
        api_key: 'model-plaintext-secret',
      } as unknown as AgentVersion['model_snapshot'],
    })
    vi.mocked(listAgentSessions).mockResolvedValue({
      items: [sensitiveSession, legacyGeneration(), legacyCodeAnalysis()],
      total: 3,
    })
    vi.mocked(listAgentVersions).mockResolvedValue([unsafeVersion, version(2)])
    vi.mocked(listEnvs).mockResolvedValue([
      { ...env(), value: 'env-list-plaintext-secret' } as unknown as EnvInfo,
    ])
    const container = await mountView()

    expect(button(container, '新建会话')).toBeDefined()
    const generationLink = container.querySelector<HTMLAnchorElement>('a[href="/projects/p1/generations/7"]')
    expect(generationLink?.textContent).toContain('旧生成 7')
    expect(container.querySelector('a[href="/projects/p1/code/reports/99"]')).not.toBeNull()
    expect(container.querySelectorAll('.session-row--legacy')).toHaveLength(2)
    expect(container.textContent).not.toContain('运行 Legacy')
    expect(Array.from(container.querySelectorAll('.session-row--legacy button')).some((item) =>
      /运行|审批/.test(item.textContent ?? ''),
    )).toBe(false)

    const oldRow = container.querySelector('.session-row--agent')
    expect(oldRow?.textContent).toContain('v1')
    expect(oldRow?.textContent).toContain('a'.repeat(64))
    const details = oldRow?.querySelector<HTMLDetailsElement>('details.session-pin-details')
    if (details) details.open = true
    await flush()
    expect(container.textContent).toContain('API_TOKEN')
    expect(container.textContent).toContain('敏感')
    expect(container.textContent).not.toContain('env-plaintext-secret')
    expect(container.textContent).not.toContain('cipher-secret')
    expect(container.textContent).not.toContain('model-plaintext-secret')
    expect(container.textContent).not.toContain('env-list-plaintext-secret')
  })

  it('创建 Session 时选择 Agent 与环境、确认当前 v2，client_request_id 防双击且旧 Session 仍钉 v1', async () => {
    const container = await mountView()
    await clickButton(container, '新建会话')
    const dialog = container.querySelector('[role="dialog"][aria-label="新建 Session"]')
    expect(dialog).not.toBeNull()

    await select(dialog!, 'Agent', 'agent-1')
    await select(dialog!, '环境', 'env-1')
    expect(dialog?.textContent).toContain('当前版本 v2')
    await select(dialog!, 'PRDSource', 'text')
    await input(dialog!, 'PRDContent', '登录失败五次后锁定账号')
    await check(dialog!, '确认当前版本')

    const pending = deferred<AgentSession>()
    vi.mocked(createAgentSession).mockReturnValueOnce(pending.promise)
    const createButton = button(dialog!, '创建 Session')
    createButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flush()
    createButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flush()

    expect(createAgentSession).toHaveBeenCalledTimes(1)
    const request = vi.mocked(createAgentSession).mock.calls[0]?.[1]
    expect(request).toMatchObject({
      agent_id: 'agent-1',
      env_id: 'env-1',
      prd_source: 'text',
      prd_content: '登录失败五次后锁定账号',
    })
    expect(request?.client_request_id.length).toBeGreaterThanOrEqual(8)
    expect(request).not.toHaveProperty('prd_ref')
    expect(request).not.toHaveProperty('design_ref')

    pending.resolve(session({ id: 'session-new', agent_version_id: 'version-2', agent_version: 2 }))
    await flush()
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    const rows = Array.from(container.querySelectorAll('.session-row--agent'))
    expect(rows).toHaveLength(2)
    expect(rows.find((row) => row.textContent?.includes('session-old'))?.textContent).toContain('v1')
    expect(rows.find((row) => row.textContent?.includes('session-new'))?.textContent).toContain('v2')
  })

  it('按 PRD 来源校验必填组合，并拒绝非视觉模型使用 Figma DesignRef', async () => {
    const textAgent = agent({ id: 'agent-text', name: '文本 Agent', latest_version: 1, latest_version_id: 'version-1' })
    const visionAgent = agent({ id: 'agent-vision', name: '视觉 Agent', latest_version: 3, latest_version_id: 'version-3' })
    const nonVision = version(1, {
      agent_id: 'agent-text',
      model_snapshot: { ...version(1).model_snapshot, vision_enabled: false },
    })
    const vision = version(3, { agent_id: 'agent-vision' })
    vi.mocked(listAgents).mockResolvedValue([textAgent, visionAgent])
    vi.mocked(listAgentVersions).mockImplementation(async (agentId) => agentId === 'agent-text' ? [nonVision] : [vision])
    vi.mocked(listAgentSessions).mockResolvedValue({ items: [], total: 0 })
    vi.mocked(createAgentSession).mockResolvedValue(session({
      id: 'session-vision',
      agent_id: 'agent-vision',
      agent_version_id: 'version-3',
      agent_version: 3,
      skill_snapshot: [],
    }))
    const container = await mountView()
    await clickButton(container, '新建会话')
    const dialog = container.querySelector('[role="dialog"][aria-label="新建 Session"]')!

    await select(dialog, 'Agent', 'agent-text')
    await select(dialog, 'PRDSource', 'text')
    await check(dialog, '确认当前版本')
    await clickButton(dialog, '创建 Session')
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('PRDContent')
    expect(createAgentSession).not.toHaveBeenCalled()

    await select(dialog, 'PRDSource', 'url')
    await clickButton(dialog, '创建 Session')
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('PRDRef')
    expect(createAgentSession).not.toHaveBeenCalled()

    await input(dialog, 'PRDRef', 'https://prd.example.com/login')
    await input(dialog, 'DesignRef', 'https://www.figma.com/design/frame?node-id=1-2')
    await clickButton(dialog, '创建 Session')
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('视觉')
    expect(createAgentSession).not.toHaveBeenCalled()

    await select(dialog, 'Agent', 'agent-vision')
    expect(dialog.textContent).toContain('当前版本 v3')
    expect(field(dialog, '确认当前版本')).toHaveProperty('checked', false)
    await clickButton(dialog, '创建 Session')
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('确认当前版本')
    expect(createAgentSession).not.toHaveBeenCalled()

    await check(dialog, '确认当前版本')
    await clickButton(dialog, '创建 Session')
    expect(createAgentSession).toHaveBeenCalledWith('p1', expect.objectContaining({
      agent_id: 'agent-vision',
      prd_source: 'url',
      prd_ref: 'https://prd.example.com/login',
      design_ref: 'https://www.figma.com/design/frame?node-id=1-2',
    }))
  })

  it('同一 Agent 的当前版本变化后必须重新确认', async () => {
    const onSubmit = vi.fn()
    const props = reactive({
      modelValue: true,
      agents: [agent()],
      envs: [env()],
      versionsByAgent: { 'agent-1': [version(2)] },
      submitting: false,
      error: '',
      onSubmit,
    })
    const container = document.createElement('div')
    document.body.appendChild(container)
    const app = createApp(defineComponent({
      setup: () => () => h(SessionCreateDialog, props),
    }))
    for (const [name, component] of Object.entries(stubs)) app.component(name, component)
    app.mount(container)
    mounted.push({ app, container })
    await flush()

    await select(container, 'Agent', 'agent-1')
    await check(container, '确认当前版本')
    expect(field(container, '确认当前版本')).toHaveProperty('checked', true)

    props.agents = [agent({ latest_version_id: 'version-3', latest_version: 3 })]
    props.versionsByAgent = { 'agent-1': [version(2), version(3)] }
    await flush()
    expect(container.textContent).toContain('当前版本 v3')
    expect(field(container, '确认当前版本')).toHaveProperty('checked', false)
    await clickButton(container, '创建 Session')
    expect(onSubmit).not.toHaveBeenCalled()

    await check(container, '确认当前版本')
    await clickButton(container, '创建 Session')
    expect(onSubmit).toHaveBeenCalledTimes(1)
  })

  it('环境下拉仅显示关联当前项目的可用环境', async () => {
    const candidates = [
      env({ id: 'env-linked', name: '已关联环境' }),
      env({ id: 'env-unlinked', name: '未关联环境', projects: [], project_count: 0 }),
      env({
        id: 'env-other',
        name: '其他项目环境',
        projects: [{ project_id: 'p2', project_name: '项目二', created_at: '2026-12-24T00:00:00Z' }],
      }),
      env({ id: 'env-disabled', name: '已停用环境', status: 'disabled' }),
    ]
    vi.mocked(listEnvs).mockResolvedValue(candidates)
    vi.mocked(getEnv).mockImplementation(async (envId) => {
      const detail = candidates.find((candidate) => candidate.id === envId)
      if (!detail) throw new Error(`未知环境 ${envId}`)
      return detail
    })
    const container = await mountView()
    await clickButton(container, '新建会话')
    const dialog = container.querySelector('[role="dialog"][aria-label="新建 Session"]')!

    const values = Array.from(field(dialog, '环境').querySelectorAll('option')).map((option) => option.value)
    expect(values).toEqual(['', 'env-linked'])
    expect(dialog.textContent).not.toContain('未关联环境')
    expect(dialog.textContent).not.toContain('其他项目环境')
    expect(dialog.textContent).not.toContain('已停用环境')
  })

  it('A 慢 B 快时旧项目会话、版本与环境响应不得覆盖新项目', async () => {
    const slowA = deferred<{ items: AgentSessionListItem[]; total: number }>()
    const agentA = agent({ id: 'agent-a', project_id: 'p1', name: '项目 A Agent' })
    const agentB = agent({ id: 'agent-b', project_id: 'p2', name: '项目 B Agent' })
    const sessionA = session({ id: 'session-a', project_id: 'p1', agent_id: 'agent-a' })
    const sessionB = session({ id: 'session-b', project_id: 'p2', agent_id: 'agent-b' })
    const envA = env({ id: 'env-a', name: '项目 A 环境' })
    const envB = env({
      id: 'env-b',
      name: '项目 B 环境',
      projects: [{ project_id: 'p2', project_name: '项目二', created_at: '2026-12-24T00:00:00Z' }],
    })
    vi.mocked(listAgentSessions).mockImplementation(async (id) =>
      id === 'p1' ? slowA.promise : { items: [sessionB], total: 1 },
    )
    vi.mocked(listAgents).mockImplementation(async (id) => id === 'p1' ? [agentA] : [agentB])
    vi.mocked(listAgentVersions).mockImplementation(async (agentId) => [
      version(2, { id: `version-${agentId}`, agent_id: agentId }),
    ])
    vi.mocked(listEnvs).mockResolvedValue([envA, envB])
    vi.mocked(getEnv).mockImplementation(async (envId) => envId === 'env-a' ? envA : envB)
    const container = await mountView(true, false)

    useProjectsStore().current = project(true, 'p2')
    route.params.projectId = 'p2'
    route.path = '/projects/p2/agent-sessions'
    await flush()
    expect(container.querySelector('.session-list')?.textContent).toContain('session-b')
    await clickButton(container, '新建会话')
    const dialog = container.querySelector('[role="dialog"][aria-label="新建 Session"]')!
    expect(Array.from(field(dialog, '环境').querySelectorAll('option')).map((option) => option.value))
      .toEqual(['', 'env-b'])

    slowA.resolve({ items: [sessionA], total: 1 })
    await flush()
    expect(container.querySelector('.session-list')?.textContent).toContain('session-b')
    expect(container.querySelector('.session-list')?.textContent).not.toContain('session-a')
    expect(container.textContent).not.toContain('version-agent-a')
    expect(listAgentVersions).not.toHaveBeenCalledWith('agent-a')
    expect(Array.from(field(dialog, '环境').querySelectorAll('option')).map((option) => option.value))
      .toEqual(['', 'env-b'])
  })

  it('通用会话不受 Case Designer 项目开关限制，并随路由项目重新加载', async () => {
    const container = await mountView(false)
    const hasCreateButton = () => Array.from(container.querySelectorAll('button')).some((item) =>
      item.textContent === '新建会话',
    )
    expect(hasCreateButton()).toBe(true)

    useProjectsStore().current = project(true, 'p2')
    await flush()
    expect(hasCreateButton()).toBe(true)

    route.params.projectId = 'p2'
    route.path = '/projects/p2/agent-sessions'
    await flush()
    expect(hasCreateButton()).toBe(true)
  })

  it('项目开关关闭时仍可新建通用会话，Legacy 历史入口保持只读', async () => {
    vi.mocked(listAgentSessions).mockResolvedValue({ items: [legacyGeneration()], total: 1 })
    const container = await mountView(false)

    expect(Array.from(container.querySelectorAll('button')).some((item) => item.textContent === '新建会话')).toBe(true)
    expect(container.querySelector<HTMLAnchorElement>('a[href="/projects/p1/generations/7"]')?.textContent).toContain('旧生成 7')
    expect(createAgentSession).not.toHaveBeenCalled()
  })

  it('提供状态 chips、搜索和包含真实摘要的会话表格', async () => {
    vi.mocked(listAgentSessions).mockResolvedValue({
      items: [session(), session({ id: 'session-boundary', title: '边界用例会话', agent_name: '通用 Agent', model: 'GLM-5.4', status: 'completed', message_count: 8 })],
      total: 2,
    })
    const container = await mountView(true)
    expect(container.querySelector('#sess-tb')?.textContent).toContain('GLM-5.4')
    expect(container.querySelector('#sess-tb')?.textContent).toContain('通用 Agent')
    expect(container.querySelector('#sess-tb')?.textContent).toContain('8')
    expect(container.querySelector('.page-h h1')?.textContent).toBe('测试会话')
    expect(container.querySelector('.page-h .sub')?.textContent).toBe('一次测试任务 = 一个会话；事件流是唯一真相源')
    expect(container.querySelectorAll('.card > .ch > button.chip')).toHaveLength(6)
    expect(container.querySelectorAll('#sess-tb thead th')).toHaveLength(10)
    expect(container.querySelector('.session-row--agent .av')?.textContent).toBe('CA')
    expect(container.querySelector('.session-row--agent .pill')).not.toBeNull()
    expect(container.querySelector('#sess-q')?.getAttribute('placeholder')).toBe('搜索会话 / Agent / 发起人')
    expect(container.querySelector('.page-h .btn.p')?.textContent).toContain('新建会话')

    container.querySelector<HTMLButtonElement>('[data-testid="status-running"]')!.click()
    await flush()
    expect(vi.mocked(listAgentSessions).mock.calls.at(-1)?.[1]).toMatchObject({ status: 'running' })

    const search = container.querySelector<HTMLInputElement>('[data-testid="session-search"]')!
    search.value = '边界'
    search.dispatchEvent(new Event('input'))
    await flush()
    expect(container.querySelectorAll('.session-row--agent')).toHaveLength(1)
    expect(container.querySelector('.session-row--agent')?.textContent).toContain('边界用例会话')
  })
})
