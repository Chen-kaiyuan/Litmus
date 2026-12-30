import { createApp, nextTick, reactive, type App } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  cancelAgentRun,
  createAgentRun,
  decideCaseDraft,
  decidePendingAction,
  getAgentSession,
  listAgentEvents,
  listCaseDrafts,
  listPendingActions,
  listSessionFiles,
} from '@/api/caseDesigner'
import type {
  AgentEvent,
  AgentRun,
  AgentSession,
  CaseDraft,
  PendingAction,
  SessionFile,
} from '@/api/caseDesigner'
import { request, requestBlob } from '@/api/http'
import type { ProjectInfo } from '@/api/types'
import { useCaseDesignerStore } from '@/stores/caseDesigner'
import { useProjectsStore } from '@/stores/projects'

import CaseDesignerView from './CaseDesignerView.vue'

vi.mock('@/api/caseDesigner', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/caseDesigner')>()
  return {
    ...actual,
    getAgentSession: vi.fn(),
    createAgentRun: vi.fn(),
    cancelAgentRun: vi.fn(),
    listAgentEvents: vi.fn(),
    listPendingActions: vi.fn(),
    decidePendingAction: vi.fn(),
    listCaseDrafts: vi.fn(),
    decideCaseDraft: vi.fn(),
    listSessionFiles: vi.fn(),
  }
})

vi.mock('@/api/http', () => ({
  request: vi.fn(),
  requestBlob: vi.fn(),
  errorMessage: (error: unknown) => error instanceof Error ? error.message : '请求失败',
}))

const route = reactive({
  params: { projectId: 'p1', sessionId: 'session-1' },
  path: '/projects/p1/agent-sessions/session-1',
})

vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return {
    ...actual,
    useRoute: () => route,
    useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
  }
})

const bootOrder: string[] = []

class FakeEventSource {
  static instances: FakeEventSource[] = []

  readonly url: string
  onmessage: ((event: MessageEvent<string>) => void) | null = null
  onerror: ((event: Event) => void) | null = null
  closed = false
  private listeners = new Map<string, Array<(event: MessageEvent<string>) => void>>()

  constructor(url: string) {
    this.url = url
    FakeEventSource.instances.push(this)
    bootOrder.push('stream')
  }

  addEventListener(type: string, listener: (event: MessageEvent<string>) => void): void {
    const listeners = this.listeners.get(type) ?? []
    listeners.push(listener)
    this.listeners.set(type, listeners)
  }

  emit(type: string, data: unknown): void {
    const message = new MessageEvent(type, { data: JSON.stringify(data) })
    for (const listener of this.listeners.get(type) ?? []) listener(message)
  }

  listensTo(type: string): boolean {
    return this.listeners.has(type)
  }

  fail(): void {
    this.onerror?.(new Event('error'))
  }

  close(): void {
    this.closed = true
  }
}

function session(overrides: Partial<AgentSession> = {}): AgentSession {
  return {
    id: 'session-1',
    source: 'agent',
    project_id: 'p1',
    agent_id: 'agent-1',
    agent_version_id: 'version-1',
    agent_version: 3,
    agent_name: 'Case Designer',
    title: '测试会话',
    model: 'GLM-5.4',
    message_count: 0,
    skill_snapshot: [],
    env_id: 'env-1',
    env_snapshot: [{ key: 'API_TOKEN', is_sensitive: true, remark: '服务令牌' }],
    env_snapshot_sha256: 'environment-sha256',
    prd_source: 'text',
    prd_ref: null,
    design_ref: null,
    context_snapshotted: true,
    context_snapshot_sha256: 'context-sha256',
    status: 'waiting_approval',
    active_run_id: 'run-1',
    last_run_id: 'run-1',
    last_seq: 1,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
    ...overrides,
  }
}

function action(id: string, overrides: Partial<PendingAction> = {}): PendingAction {
  return {
    id,
    session_id: 'session-1',
    run_id: 'run-1',
    tool_call_id: `call-${id}`,
    tool_name: 'create_case',
    args: {},
    args_sha256: `sha-${id}`,
    revision: 1,
    status: 'pending',
    decision_reason: null,
    decided_by: null,
    decided_at: null,
    executed_at: null,
    expires_at: null,
    created_at: '2026-12-24T00:00:00Z',
    ...overrides,
  }
}

function caseDraft(id: string, title: string, overrides: Partial<PendingAction> = {}): CaseDraft {
  const draft = {
    module_id: 'module-1',
    title,
    precondition: '前置条件',
    priority: 'P1' as const,
    tags: ['登录'],
    steps: [{ no: 1, step: `${title}步骤`, expected: `${title}结果` }],
  }
  return {
    action: action(id, { args: draft, ...overrides }),
    draft,
    case_id: null,
    case_no: null,
  }
}

function planAction(overrides: Partial<PendingAction> = {}): PendingAction {
  return action('plan-1', {
    tool_name: 'propose_plan',
    args: {
      project_id: 'p1',
      modules: [{ name: '登录模块', cases: ['账号锁定', '退出登录'] }],
    },
    args_sha256: 'plan-original-sha256',
    status: 'executed',
    ...overrides,
  })
}

function run(overrides: Partial<AgentRun> = {}): AgentRun {
  return {
    id: 'run-new',
    session_id: 'session-1',
    attempt: 2,
    input: '生成用例',
    dry_run: false,
    revision_of_action_id: null,
    status: 'queued',
    cancel_requested: false,
    model_runtime_snapshot: {
      api_format: 'openai-chat',
      model_id: 'gpt-test',
      display_name: 'Test Model',
      base_url: 'https://models.example.com/v1',
      temperature: 0,
      vision_enabled: false,
    },
    error_code: null,
    error_message: null,
    input_tokens: 0,
    output_tokens: 0,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    started_at: null,
    finished_at: null,
    ...overrides,
  }
}

function event(seq: number, type: string, payload: Record<string, unknown> = {}, runId = 'run-1'): AgentEvent {
  return {
    kind: 'agent_event',
    id: `event-${seq}`,
    session_id: 'session-1',
    run_id: runId,
    seq,
    type,
    payload,
    created_at: '2026-12-24T00:00:00Z',
  }
}

function sessionFile(id: string, kind: SessionFile['kind'], fileName: string): SessionFile {
  return {
    id,
    session_id: 'session-1',
    run_id: kind === 'upload' ? null : 'run-1',
    kind,
    file_name: fileName,
    size: 12,
    content_type: 'text/plain',
    sha256: `file-sha-${id}`,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
  }
}

function project(): ProjectInfo & { case_designer_enabled: boolean } {
  return {
    id: 'p1',
    name: '项目一',
    code: 'P1',
    description: '',
    impact_ends: [],
    feishu_chat_id: null,
    gitlab_project_id: null,
    case_designer_enabled: true,
    created_by: 'user-1',
    created_at: '2026-12-24T00:00:00Z',
    updated_at: '2026-12-24T00:00:00Z',
  }
}

let currentSession: AgentSession
let currentActions: PendingAction[]
let currentDrafts: CaseDraft[]
let currentEvents: AgentEvent[]
let currentFiles: SessionFile[]

const mounted: Array<{ app: App; container: HTMLElement }> = []

async function flush(): Promise<void> {
  for (let index = 0; index < 12; index += 1) {
    await Promise.resolve()
    await nextTick()
  }
}

function deferred<T>(): {
  promise: Promise<T>
  resolve: (value: T) => void
  reject: (reason: Error) => void
} {
  let resolve!: (value: T) => void
  let reject!: (reason: Error) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function mountView(flushAfter = true): Promise<{ app: App; container: HTMLElement }> {
  const pinia = createPinia()
  setActivePinia(pinia)
  useProjectsStore().current = project()
  const container = document.createElement('div')
  document.body.appendChild(container)
  const app = createApp(CaseDesignerView)
  app.use(pinia)
  app.mount(container)
  const instance = { app, container }
  mounted.push(instance)
  if (flushAfter) await flush()
  return instance
}

function button(root: ParentNode, text: string): HTMLButtonElement {
  const found = Array.from(root.querySelectorAll('button')).find((item) => item.textContent?.trim() === text)
  if (!found) throw new Error(`缺少按钮：${text}`)
  return found
}

async function click(root: ParentNode, text: string): Promise<void> {
  button(root, text).dispatchEvent(new MouseEvent('click', { bubbles: true }))
  await flush()
}

function field(root: ParentNode, labelText: string): HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement {
  const label = Array.from(root.querySelectorAll('label')).find((item) => item.textContent?.includes(labelText))
  const control = label?.querySelector<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>('input, textarea, select')
  if (!control) throw new Error(`缺少字段：${labelText}`)
  return control
}

async function input(root: ParentNode, label: string, value: string): Promise<void> {
  const control = field(root, label)
  control.value = value
  control.dispatchEvent(new Event('input', { bubbles: true }))
  await flush()
}

async function check(root: ParentNode, label: string): Promise<void> {
  const control = field(root, label) as HTMLInputElement
  control.checked = true
  control.dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
}

function draftCard(root: ParentNode, sha: string): HTMLElement {
  const card = Array.from(root.querySelectorAll<HTMLElement>('.case-draft'))
    .find((item) => item.textContent?.includes(sha))
  if (!card) throw new Error(`缺少草稿 ${sha}`)
  return card
}

function persistentSources(): FakeEventSource[] {
  return FakeEventSource.instances.filter((source) => source.listensTo('run.created'))
}

function deltaSources(): FakeEventSource[] {
  return FakeEventSource.instances.filter((source) => source.listensTo('assistant.delta'))
}

describe('CaseDesignerView 交互式审批工作流', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    FakeEventSource.instances = []
    bootOrder.length = 0
    vi.stubGlobal('EventSource', FakeEventSource)
    route.params = { projectId: 'p1', sessionId: 'session-1' }
    route.path = '/projects/p1/agent-sessions/session-1'
    currentSession = session()
    currentActions = [planAction(), action('1'), action('2')]
    currentDrafts = [caseDraft('1', '第一条用例'), caseDraft('2', '第二条用例')]
    currentEvents = [event(1, 'run.created', { attempt: 1, dry_run: false })]
    currentFiles = [sessionFile('upload-1', 'upload', 'requirements.txt'), sessionFile('artifact-1', 'artifact', 'artifact.json')]

    vi.mocked(getAgentSession).mockImplementation(async () => {
      bootOrder.push('session')
      return currentSession
    })
    vi.mocked(listAgentEvents).mockImplementation(async (_sessionId, afterSeq = 0) => {
      bootOrder.push('events')
      return { items: currentEvents.filter((item) => item.seq > afterSeq) }
    })
    vi.mocked(listPendingActions).mockImplementation(async () => currentActions)
    vi.mocked(listCaseDrafts).mockImplementation(async () => currentDrafts)
    vi.mocked(listSessionFiles).mockImplementation(async () => currentFiles)
    vi.mocked(requestBlob).mockResolvedValue(new Blob(['artifact']))
    vi.mocked(request).mockResolvedValue(sessionFile('upload-2', 'upload', 'notes.txt'))
  })

  afterEach(() => {
    for (const { app, container } of mounted) {
      app.unmount()
      container.remove()
    }
    mounted.length = 0
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('同一响应两条 create_case 只批准所选第二条，随后以服务端快照刷新', async () => {
    const { container } = await mountView()
    const second = currentDrafts[1]!
    vi.mocked(decideCaseDraft).mockImplementation(async () => {
      const approved = { ...second, action: { ...second.action, status: 'approved' as const } }
      currentDrafts = [currentDrafts[0]!, approved]
      currentActions = [planAction(), currentActions[1]!, approved.action]
      return approved
    })

    draftCard(container, second.action.args_sha256).querySelector<HTMLButtonElement>('button.approve-action')!
      .dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flush()

    expect(decideCaseDraft).toHaveBeenCalledTimes(1)
    expect(decideCaseDraft).toHaveBeenCalledWith('2', {
      revision: 1,
      args_sha256: second.action.args_sha256,
      decision: 'approved',
      reason: '',
    })
    expect(draftCard(container, 'sha-1').textContent).toContain('待审批')
    expect(draftCard(container, 'sha-2').textContent).toContain('已批准')
    expect(draftCard(container, 'sha-2').textContent).toContain('sha-2')
  })

  it('计划卡片展示参数并逐条审批，计划未执行前隐藏用例写操作，expired 禁止执行且参数不可编辑', async () => {
    currentActions = [planAction({ status: 'pending' }), planAction({ id: 'plan-expired', status: 'expired' }), action('1')]
    currentDrafts = [caseDraft('1', '待计划批准后处理')]
    const { container } = await mountView()

    expect(container.textContent).toContain('登录模块')
    expect(container.textContent).toContain('已超时')
    expect(container.querySelector('.case-draft .approve-action')).toBeNull()
    expect(container.querySelector('.approval-card--expired button')).toBeNull()
    expect(container.querySelectorAll('.approval-card input, .approval-card textarea')).toHaveLength(0)

    vi.mocked(decidePendingAction).mockImplementation(async () => {
      const approved = planAction({ status: 'approved' })
      currentActions = [approved, planAction({ id: 'plan-expired', status: 'expired' }), action('1')]
      return approved
    })
    await click(container, '批准计划')

    expect(decidePendingAction).toHaveBeenCalledWith('plan-1', {
      revision: 1,
      args_sha256: 'plan-original-sha256',
      decision: 'approved',
      reason: '',
    })
    expect(container.textContent).toContain('已批准，等待服务端执行')
    expect(container.querySelector('.case-draft .approve-action')).toBeNull()
    expect(container.querySelectorAll('.approval-card input, .approval-card textarea')).toHaveLength(0)
  })

  it('追问只创建带 revision_of_action_id 的 Run，服务端返回后旧 revision 显示 superseded 且不可执行', async () => {
    const { container } = await mountView()
    const original = currentDrafts[1]!
    const revised = caseDraft('3', '第二条用例新 revision', {
      revision: 2,
      status: 'pending',
      args_sha256: 'sha-3',
    })
    vi.mocked(createAgentRun).mockImplementation(async (_sessionId, body) => {
      currentDrafts = [
        currentDrafts[0]!,
        { ...original, action: { ...original.action, status: 'superseded' } },
        revised,
      ]
      currentActions = [planAction(), currentActions[1]!, currentDrafts[1]!.action, revised.action]
      currentSession = session({ active_run_id: 'run-new', last_run_id: 'run-new' })
      return run({ input: body.input, revision_of_action_id: body.revision_of_action_id ?? null })
    })

    await click(draftCard(container, 'sha-2'), '追问修订')
    expect((field(container, '追问来源 Action') as HTMLSelectElement).value).toBe('2')
    await input(container, '消息或追问', '请把退出后的缓存检查也加入步骤')
    await click(container, '创建 Run')

    expect(createAgentRun).toHaveBeenCalledTimes(1)
    expect(createAgentRun).toHaveBeenCalledWith('session-1', expect.objectContaining({
      input: '请把退出后的缓存检查也加入步骤',
      dry_run: false,
      revision_of_action_id: '2',
    }))
    expect(decideCaseDraft).not.toHaveBeenCalled()
    expect(draftCard(container, 'sha-2').textContent).toContain('superseded')
    expect(draftCard(container, 'sha-2').querySelector('.approve-action')).toBeNull()
    expect(draftCard(container, 'sha-3').textContent).toContain('revision 2')
  })

  it('打断调用持久 cancel 并采用返回的 cancel_requested/cancelling 状态', async () => {
    currentSession = session({ status: 'running' })
    currentActions = [planAction()]
    currentDrafts = []
    const { container } = await mountView()
    vi.mocked(cancelAgentRun).mockImplementation(async () => {
      currentSession = session({ status: 'cancelling' })
      currentActions = [planAction(), action('old', { status: 'superseded' })]
      return run({ id: 'run-1', status: 'cancelling', cancel_requested: true })
    })

    await click(container, '打断运行')

    expect(cancelAgentRun).toHaveBeenCalledTimes(1)
    expect(cancelAgentRun).toHaveBeenCalledWith('session-1')
    expect(container.querySelector('.run-controls')?.textContent).toContain('正在打断')
    expect(container.querySelector('.run-controls')?.textContent).toContain('取消意图已持久化')
    expect(button(container, '打断运行').disabled).toBe(true)
  })

  it('创建后的 queued Run 在服务端 succeeded 后进入终态并可再次创建', async () => {
    currentSession = session({ status: 'idle', active_run_id: null, last_run_id: null, last_seq: 0 })
    currentActions = []
    currentDrafts = []
    currentFiles = []
    currentEvents = []
    const { container } = await mountView()
    await input(container, '消息或追问', '第一轮生成')
    vi.mocked(createAgentRun).mockImplementation(async (_sessionId, body) => {
      currentSession = session({ status: 'queued', active_run_id: 'run-new', last_run_id: 'run-new', last_seq: 1 })
      currentEvents = [event(1, 'run.created', { attempt: 2, dry_run: false }, 'run-new')]
      return run({ input: body.input, status: 'queued' })
    })
    await click(container, '创建 Run')

    expect(container.querySelector('.run-controls code')?.textContent).toBe('running')
    expect(button(container, '创建 Run').disabled).toBe(true)

    currentSession = session({ status: 'completed', active_run_id: null, last_run_id: 'run-new', last_seq: 2 })
    currentEvents = [...currentEvents, event(2, 'run.succeeded', { attempt: 2 }, 'run-new')]
    const source = persistentSources()[0]!
    source.emit('run.created', currentEvents[0])
    source.emit('run.succeeded', currentEvents[1])
    await flush()

    expect(container.querySelector('.run-controls code')?.textContent).toBe('completed')
    expect(container.querySelector('.run-controls')?.textContent).toContain('当前 Run 已到终态，可以创建新的 Run')
    expect(button(container, '创建 Run').disabled).toBe(false)

    await input(container, '消息或追问', '第二轮生成')
    await click(container, '创建 Run')
    expect(createAgentRun).toHaveBeenCalledTimes(2)
  })

  it('取消后的 cancelling Run 在服务端 cancelled 后进入终态并可再次创建', async () => {
    currentSession = session({ status: 'running', active_run_id: 'run-1', last_run_id: 'run-1', last_seq: 1 })
    currentActions = [planAction()]
    currentDrafts = []
    currentEvents = [event(1, 'run.created', { attempt: 1, dry_run: false }, 'run-1')]
    const { container } = await mountView()
    vi.mocked(cancelAgentRun).mockImplementation(async () => {
      currentSession = session({ status: 'cancelling', active_run_id: 'run-1', last_run_id: 'run-1', last_seq: 2 })
      currentEvents = [...currentEvents, event(2, 'run.cancel_requested', { reason: 'user' }, 'run-1')]
      return run({ id: 'run-1', attempt: 1, status: 'cancelling', cancel_requested: true })
    })
    await click(container, '打断运行')
    expect(container.querySelector('.run-controls code')?.textContent).toBe('cancelling')

    currentSession = session({ status: 'cancelled', active_run_id: null, last_run_id: 'run-1', last_seq: 3 })
    currentEvents = [...currentEvents, event(3, 'run.cancelled', { reason: 'user' }, 'run-1')]
    const source = persistentSources()[0]!
    source.emit('run.cancel_requested', currentEvents[1])
    source.emit('run.cancelled', currentEvents[2])
    await flush()

    expect(container.querySelector('.run-controls code')?.textContent).toBe('cancelled')
    expect(container.querySelector('.run-controls')?.textContent).toContain('当前 Run 已到终态，可以创建新的 Run')
    expect(button(container, '创建 Run').disabled).toBe(false)
  })

  it('旧 Run 的历史取消意图在无当前 Run 和新 Run 排队时均不显示', async () => {
    currentSession = session({ status: 'cancelled', active_run_id: null, last_run_id: 'run-old', last_seq: 2 })
    currentActions = []
    currentDrafts = []
    currentEvents = [
      event(1, 'run.cancel_requested', { reason: 'user' }, 'run-old'),
      event(2, 'run.cancelled', { reason: 'user' }, 'run-old'),
    ]
    const { container } = await mountView()
    expect(container.querySelector('.cancel-persisted')).toBeNull()

    vi.mocked(createAgentRun).mockImplementation(async (_sessionId, body) => {
      currentSession = session({ status: 'queued', active_run_id: 'run-new', last_run_id: 'run-new', last_seq: 3 })
      currentEvents = [...currentEvents, event(3, 'run.created', { attempt: 2, dry_run: false }, 'run-new')]
      return run({ input: body.input, status: 'queued', cancel_requested: false })
    })
    await input(container, '消息或追问', '取消后的新一轮')
    await click(container, '创建 Run')

    expect(container.querySelector('.run-controls code')?.textContent).toBe('running')
    expect(container.querySelector('.cancel-persisted')).toBeNull()
  })

  it('deferred create 挂起时切换 Session，B 控件可用且 A 成功不写 B store/composer', async () => {
    currentSession = session({ status: 'idle', active_run_id: null, last_run_id: null })
    currentActions = []
    currentDrafts = []
    currentEvents = []
    currentFiles = []
    const pendingA = deferred<AgentRun>()
    vi.mocked(getAgentSession).mockImplementation(async (id) => id === 'session-1'
      ? currentSession
      : session({ id: 'session-2', status: 'idle', active_run_id: null, last_run_id: null, last_seq: 0 }))
    vi.mocked(listAgentEvents).mockImplementation(async (id) => ({ items: id === 'session-2' ? [] : currentEvents }))
    vi.mocked(createAgentRun).mockReturnValueOnce(pendingA.promise)
    const { container } = await mountView()
    await input(container, '消息或追问', 'A 的创建请求')
    await click(container, '创建 Run')
    expect(button(container, '正在创建 Run').disabled).toBe(true)
    expect(createAgentRun).toHaveBeenCalledWith('session-1', expect.anything())

    route.params = { projectId: 'p1', sessionId: 'session-2' }
    route.path = '/projects/p1/agent-sessions/session-2'
    await flush()
    expect(container.textContent).toContain('Session session-2')
    expect(button(container, '创建 Run').disabled).toBe(false)
    await input(container, '消息或追问', 'B 的草稿必须保留')

    pendingA.resolve(run({ id: 'run-a', session_id: 'session-1', input: 'A 的创建请求' }))
    await flush()

    expect(useCaseDesignerStore().session?.id).toBe('session-2')
    expect(useCaseDesignerStore().runs.map((item) => item.id)).not.toContain('run-a')
    expect((field(container, '消息或追问') as HTMLTextAreaElement).value).toBe('B 的草稿必须保留')
    expect(container.textContent).not.toContain('A 的创建请求')
    expect(container.querySelector('.page-error')).toBeNull()
    expect(button(container, '创建 Run').disabled).toBe(false)
  })

  it('deferred create 在新 Session 中失败后不写 B error，也不清理 B 的新操作 pending', async () => {
    currentSession = session({ status: 'idle', active_run_id: null, last_run_id: null })
    currentActions = []
    currentDrafts = []
    currentEvents = []
    currentFiles = []
    const pendingA = deferred<AgentRun>()
    const pendingB = deferred<AgentRun>()
    let sessionB = session({ id: 'session-2', status: 'idle', active_run_id: null, last_run_id: null, last_seq: 0 })
    vi.mocked(listAgentEvents).mockImplementation(async (id) => ({ items: id === 'session-2' ? [] : currentEvents }))
    vi.mocked(getAgentSession).mockImplementation(async (id) => id === 'session-1' ? currentSession : sessionB)
    vi.mocked(createAgentRun).mockImplementation((id) => id === 'session-1' ? pendingA.promise : pendingB.promise)
    const { container } = await mountView()
    await input(container, '消息或追问', 'A 请求')
    await click(container, '创建 Run')

    route.params = { projectId: 'p1', sessionId: 'session-2' }
    route.path = '/projects/p1/agent-sessions/session-2'
    await flush()
    await input(container, '消息或追问', 'B 请求')
    await click(container, '创建 Run')
    expect(button(container, '正在创建 Run').disabled).toBe(true)

    pendingA.reject(new Error('A create failed'))
    await flush()

    expect(container.querySelector('.page-error')).toBeNull()
    expect(container.textContent).not.toContain('A create failed')
    expect(button(container, '正在创建 Run').disabled).toBe(true)
    expect(useCaseDesignerStore().session?.id).toBe('session-2')

    sessionB = session({ id: 'session-2', status: 'queued', active_run_id: 'run-b', last_run_id: 'run-b' })
    pendingB.resolve(run({ id: 'run-b', session_id: 'session-2', input: 'B 请求' }))
    await flush()
    expect(useCaseDesignerStore().runs.map((item) => item.id)).toEqual(['run-b'])
  })

  it('B 刷新失败后 deferred A create 成功也不遗留 A Run', async () => {
    currentSession = session({ status: 'idle', active_run_id: null, last_run_id: null })
    currentActions = []
    currentDrafts = []
    currentEvents = []
    currentFiles = []
    const pendingA = deferred<AgentRun>()
    vi.mocked(createAgentRun).mockReturnValueOnce(pendingA.promise)
    vi.mocked(getAgentSession).mockImplementation(async (id) => {
      if (id === 'session-2') throw new Error('B refresh failed')
      return currentSession
    })
    const { container } = await mountView()
    await input(container, '消息或追问', 'A 请求')
    await click(container, '创建 Run')

    route.params = { projectId: 'p1', sessionId: 'session-2' }
    route.path = '/projects/p1/agent-sessions/session-2'
    await flush()
    expect(container.querySelector('.page-error')?.textContent).toContain('B refresh failed')

    pendingA.resolve(run({ id: 'run-a', session_id: 'session-1', input: 'A 请求' }))
    await flush()

    expect(useCaseDesignerStore().runs).toEqual([])
    expect(useCaseDesignerStore().session).toBeNull()
    expect(container.textContent).not.toContain('A 请求')
    expect(container.querySelector('.page-error')?.textContent).toBe('B refresh failed')
  })

  it('deferred cancel 挂起时切换 Session，B 可打断且 A 成功不写 B store/error/pending', async () => {
    currentSession = session({ status: 'running' })
    currentActions = [planAction()]
    currentDrafts = []
    currentFiles = []
    const pendingA = deferred<AgentRun>()
    const pendingB = deferred<AgentRun>()
    vi.mocked(getAgentSession).mockImplementation(async (id) => id === 'session-1'
      ? currentSession
      : session({ id: 'session-2', status: 'running', active_run_id: 'run-b', last_run_id: 'run-b' }))
    vi.mocked(cancelAgentRun).mockImplementation((id) => id === 'session-1' ? pendingA.promise : pendingB.promise)
    const { container } = await mountView()
    await click(container, '打断运行')
    expect(button(container, '正在提交打断').disabled).toBe(true)
    expect(cancelAgentRun).toHaveBeenCalledWith('session-1')

    route.params = { projectId: 'p1', sessionId: 'session-2' }
    route.path = '/projects/p1/agent-sessions/session-2'
    await flush()
    expect(container.textContent).toContain('Session session-2')
    expect(button(container, '打断运行').disabled).toBe(false)
    await click(container, '打断运行')
    expect(button(container, '正在提交打断').disabled).toBe(true)

    pendingA.resolve(run({ id: 'run-a', session_id: 'session-1', status: 'cancelling', cancel_requested: true }))
    await flush()

    expect(useCaseDesignerStore().session?.id).toBe('session-2')
    expect(useCaseDesignerStore().runs.map((item) => item.id)).not.toContain('run-a')
    expect(container.querySelector('.page-error')).toBeNull()
    expect(button(container, '正在提交打断').disabled).toBe(true)

    pendingB.resolve(run({ id: 'run-b', session_id: 'session-2', status: 'cancelling', cancel_requested: true }))
    await flush()
    expect(useCaseDesignerStore().runs.map((item) => item.id)).toEqual(['run-b'])
  })

  it('deferred cancel 在新 Session 中失败后不写 B error，B 控件保持服务派生状态', async () => {
    currentSession = session({ status: 'running' })
    currentActions = [planAction()]
    currentDrafts = []
    currentFiles = []
    const pendingA = deferred<AgentRun>()
    vi.mocked(getAgentSession).mockImplementation(async (id) => id === 'session-1'
      ? currentSession
      : session({ id: 'session-2', status: 'running', active_run_id: 'run-b', last_run_id: 'run-b' }))
    vi.mocked(cancelAgentRun).mockReturnValueOnce(pendingA.promise)
    const { container } = await mountView()
    await click(container, '打断运行')

    route.params = { projectId: 'p1', sessionId: 'session-2' }
    route.path = '/projects/p1/agent-sessions/session-2'
    await flush()
    expect(button(container, '打断运行').disabled).toBe(false)

    pendingA.reject(new Error('A cancel failed'))
    await flush()

    expect(container.querySelector('.page-error')).toBeNull()
    expect(container.textContent).not.toContain('A cancel failed')
    expect(useCaseDesignerStore().session?.id).toBe('session-2')
    expect(useCaseDesignerStore().runs).toEqual([])
    expect(button(container, '打断运行').disabled).toBe(false)
  })

  it('Dry-run 在创建前要求明确确认，创建后显示醒目的仅模拟徽标', async () => {
    currentSession = session({ status: 'idle', active_run_id: null, last_run_id: null })
    currentActions = []
    currentDrafts = []
    currentFiles = []
    const { container } = await mountView()
    await input(container, '消息或追问', '只模拟生成，不要写入')
    await check(container, 'Dry-run（仅模拟，不写用例）')
    await click(container, '创建 Run')
    expect(createAgentRun).not.toHaveBeenCalled()
    expect(container.textContent).toContain('请确认 Dry-run')

    vi.mocked(createAgentRun).mockImplementation(async (_sessionId, body) => {
      currentSession = session({ status: 'queued', active_run_id: 'run-dry', last_run_id: 'run-dry' })
      return run({ id: 'run-dry', input: body.input, dry_run: true })
    })
    await check(container, '确认 Dry-run 不会创建正式用例或产物')
    await click(container, '创建 Run')

    expect(createAgentRun).toHaveBeenCalledWith('session-1', expect.objectContaining({ dry_run: true }))
    expect(container.querySelector('.dry-run-badge')?.textContent).toContain('Dry-run')
    expect(container.querySelector('.run-controls')?.textContent).toContain('仅模拟')
  })

  it('上传使用 FormData，大小与扩展名有前端提示，产物下载走 requestBlob，列表区分 upload/artifact', async () => {
    const createObjectURL = vi.fn(() => 'blob:download')
    const revokeObjectURL = vi.fn()
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL, revokeObjectURL }))
    const { container } = await mountView()

    expect(container.querySelectorAll('.session-file--upload')).toHaveLength(1)
    expect(container.querySelectorAll('.session-file--artifact')).toHaveLength(1)
    expect(container.querySelector('.session-file-panel')?.textContent).toContain('最大 10MiB')
    expect(container.querySelector('.session-file-panel')?.textContent).toContain('服务端校验')

    const fileInput = field(container, '选择 Session 文件') as HTMLInputElement
    const invalid = new File(['bad'], 'payload.exe', { type: 'application/octet-stream' })
    Object.defineProperty(fileInput, 'files', { configurable: true, value: [invalid] })
    fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    await click(container, '上传文件')
    expect(request).not.toHaveBeenCalled()
    expect(container.querySelector('.upload-error')?.textContent).toContain('扩展名')

    const oversized = new File(['large'], 'large.txt', { type: 'text/plain' })
    Object.defineProperty(oversized, 'size', { value: 10 * 1024 * 1024 + 1 })
    Object.defineProperty(fileInput, 'files', { configurable: true, value: [oversized] })
    fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    await click(container, '上传文件')
    expect(request).not.toHaveBeenCalled()
    expect(container.querySelector('.upload-error')?.textContent).toContain('10MiB')

    const valid = new File(['notes'], 'notes.txt', { type: 'text/plain' })
    Object.defineProperty(fileInput, 'files', { configurable: true, value: [valid] })
    fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    vi.mocked(request).mockImplementation(async () => {
      currentFiles = [sessionFile('upload-2', 'upload', 'notes.txt'), ...currentFiles]
      return currentFiles[0]
    })
    await click(container, '上传文件')

    expect(request).toHaveBeenCalledWith('POST', '/agent-sessions/session-1/files', {
      body: expect.any(FormData),
    })
    const form = vi.mocked(request).mock.calls[0]?.[2]?.body as FormData
    const uploaded = form.get('file') as File
    expect(uploaded.name).toBe(valid.name)
    expect(uploaded.size).toBe(valid.size)
    expect(uploaded.type).toBe(valid.type)
    expect(container.querySelectorAll('.session-file--upload')).toHaveLength(2)

    const download = container.querySelector<HTMLButtonElement>('button[aria-label="下载 artifact.json"]')!
    download.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flush()
    expect(requestBlob).toHaveBeenCalledWith('/session-files/artifact-1/content')
    expect(createObjectURL).toHaveBeenCalled()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:download')
  })

  it('mount 先恢复 Session 和事件快照再连接，重连去重，delta 只更新当前草稿，unmount 关闭流', async () => {
    vi.useFakeTimers()
    const { app, container } = await mountView()
    expect(bootOrder.indexOf('session')).toBeLessThan(bootOrder.indexOf('events'))
    expect(bootOrder.indexOf('events')).toBeLessThan(bootOrder.indexOf('stream'))
    expect(container.querySelectorAll('.event-timeline .semantic-event')).toHaveLength(1)

    const source = persistentSources()[0]!
    source.emit('run.created', currentEvents[0])
    source.emit('assistant.message', event(2, 'assistant.message', {
      content: [{ type: 'text', text: '持久消息' }],
    }))
    await flush()
    source.fail()
    await vi.advanceTimersByTimeAsync(3000)
    await flush()
    const reconnected = persistentSources()[1]!
    expect(reconnected.url).toContain('after_seq=2')
    reconnected.emit('assistant.message', event(2, 'assistant.message', {
      content: [{ type: 'text', text: '持久消息' }],
    }))
    reconnected.emit('run.started', event(3, 'run.started', { fencing_token: 1 }))
    await flush()
    expect(container.querySelectorAll('.event-timeline .semantic-event')).toHaveLength(3)
    expect(new Set(Array.from(container.querySelectorAll('.event-seq')).map((item) => item.textContent)).size).toBe(3)

    const delta = deltaSources()[0]!
    delta.emit('assistant.delta', {
      kind: 'assistant_delta', session_id: 'session-1', run_id: 'run-1', type: 'assistant.delta',
      delta: '当前', created_at: '2026-12-24T00:00:00Z',
    })
    delta.emit('assistant.delta', {
      kind: 'assistant_delta', session_id: 'session-1', run_id: 'run-1', type: 'assistant.delta',
      delta: '草稿', created_at: '2026-12-24T00:00:00Z',
    })
    await flush()
    expect(container.querySelectorAll('.assistant-draft')).toHaveLength(1)
    expect(container.querySelector('.assistant-draft')?.textContent).toContain('当前草稿')
    expect(container.querySelectorAll('.event-timeline .semantic-event')).toHaveLength(3)

    delta.emit('assistant.delta', {
      kind: 'assistant_delta', session_id: 'session-1', run_id: 'run-new', type: 'assistant.delta',
      delta: '新 Run 草稿', created_at: '2026-12-24T00:00:00Z',
    })
    await flush()
    expect(container.querySelectorAll('.assistant-draft')).toHaveLength(1)
    expect(container.querySelector('.assistant-draft')?.textContent).toContain('新 Run 草稿')
    expect(container.querySelector('.assistant-draft')?.textContent).not.toContain('当前草稿')

    app.unmount()
    expect(FakeEventSource.instances.every((item) => item.closed)).toBe(true)
  })

  it('拒绝跨项目 Session，不读取快照也不连接 SSE', async () => {
    currentSession = session({ project_id: 'p2' })
    const { container } = await mountView()

    expect(container.querySelector('[role="alert"]')?.textContent).toContain('不属于当前项目')
    expect(listAgentEvents).not.toHaveBeenCalled()
    expect(listPendingActions).not.toHaveBeenCalled()
    expect(FakeEventSource.instances).toHaveLength(0)
  })

  it('注册项目内 Agent Session 详情路由', async () => {
    const { default: router } = await import('@/router')
    const resolved = router.resolve('/projects/p1/agent-sessions/session-1')
    expect(resolved.name).toBe('agent-session-detail')
    expect(resolved.meta.requiresAuth).toBe(true)
  })
})
