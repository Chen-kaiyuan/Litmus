import { expect, test, type Page, type Route } from '@playwright/test'

import { controllableEventSourceScript } from './support/eventsource'

const NOW = '2026-12-24T00:00:00Z'
const SESSION_ID = 'session-1'
const PROJECT_ID = 'p1'
const PRD_REF = 'https://prd.example.test/login'
const FIGMA_REF = 'https://www.figma.com/design/login?node-id=1-2'

interface TestGate {
  readonly passed: Promise<void>
  release(): void
}

function createTestGate(): TestGate {
  let release!: () => void
  const passed = new Promise<void>((resolve) => { release = resolve })
  return { passed, release }
}

interface CaseDesignerLifecycleGates {
  planExecuted: TestGate
  caseExecuted: Record<string, TestGate>
  revisionWaitingApproval: TestGate
  dryRunSucceeded: TestGate
}

function createLifecycleGates(): CaseDesignerLifecycleGates {
  return {
    planExecuted: createTestGate(),
    caseExecuted: {
      1: createTestGate(),
      2: createTestGate(),
    },
    revisionWaitingApproval: createTestGate(),
    dryRunSucceeded: createTestGate(),
  }
}

interface MockState {
  session: Record<string, unknown>
  actions: Array<Record<string, any>>
  drafts: Array<Record<string, any>>
  events: Array<Record<string, any>>
  files: Array<Record<string, unknown>>
  caseDecisions: Array<Record<string, unknown>>
  runRequests: Array<Record<string, unknown>>
  replayRequests: string[]
  lastRun?: Record<string, unknown>
}

function modelSnapshot() {
  return {
    api_format: 'openai-chat',
    model_id: 'gpt-case-designer',
    display_name: 'Case Designer Vision',
    base_url: 'https://models.example.test/v1',
    temperature: 0.2,
    vision_enabled: true,
  }
}

function agent() {
  return {
    id: 'agent-1', project_id: PROJECT_ID, name: '登录设计 Agent', description: '生成登录用例',
    latest_version_id: 'version-2', latest_version: 2, created_by: 'user-1',
    created_at: NOW, updated_at: NOW,
  }
}

function agentVersion() {
  return {
    id: 'version-2', agent_id: 'agent-1', version: 2, model_id: 'model-1',
    model_snapshot: modelSnapshot(), system_prompt: '先计划，再逐条创建用例',
    tool_policies: { propose_plan: 'ask', create_case: 'ask', read_prd: 'allow', figma_context: 'allow' },
    max_steps: 20, max_input_tokens: 4000, max_output_tokens: 2000,
    approval_timeout_seconds: 900, created_by: 'user-1', created_at: NOW,
  }
}

function session(overrides: Record<string, unknown> = {}) {
  return {
    id: SESSION_ID, source: 'agent', project_id: PROJECT_ID, agent_id: 'agent-1',
    agent_version_id: 'version-2', agent_version: 2, env_id: 'env-1',
    env_snapshot: [{ key: 'BASE_PATH', is_sensitive: false, remark: '公开基础路径' }],
    env_snapshot_sha256: 'a'.repeat(64), prd_source: 'url', prd_ref: PRD_REF,
    design_ref: FIGMA_REF, context_snapshotted: true, context_snapshot_sha256: 'b'.repeat(64),
    status: 'waiting_approval', active_run_id: 'run-1', last_run_id: 'run-1', last_seq: 2,
    created_by: 'user-1', created_at: NOW, updated_at: NOW, ...overrides,
  }
}

function action(id: string, toolName: 'propose_plan' | 'create_case', overrides: Record<string, unknown> = {}) {
  return {
    id, session_id: SESSION_ID, run_id: 'run-1', tool_call_id: `call-${id}`, tool_name: toolName,
    args: {}, args_sha256: id === 'plan-1' ? 'c'.repeat(64) : id === '1' ? 'd'.repeat(64) : 'e'.repeat(64),
    revision: 1, status: 'pending', decision_reason: null, decided_by: null, decided_at: null,
    executed_at: null, expires_at: '2026-12-24T00:15:00Z', created_at: NOW, ...overrides,
  }
}

function caseDraft(id: string, title: string, overrides: Record<string, unknown> = {}) {
  const draft = {
    module_id: 'module-login', title, precondition: '已注册账号', priority: 'P1', tags: ['登录'],
    requirement: 'REQ-LOGIN', steps: [{ no: 1, step: `${title}步骤`, expected: `${title}结果` }],
  }
  return { action: action(id, 'create_case', { args: draft, ...overrides }), draft, case_id: null, case_no: null }
}

function event(seq: number, type: string, payload: Record<string, unknown>, id = `event-${seq}`) {
  return {
    kind: 'agent_event', id, session_id: SESSION_ID, run_id: 'run-1', seq, type, payload, created_at: NOW,
  }
}

function run(overrides: Record<string, unknown> = {}) {
  return {
    id: 'run-2', session_id: SESSION_ID, attempt: 2, input: '检查登录场景', dry_run: false,
    revision_of_action_id: null, status: 'succeeded', cancel_requested: false,
    model_runtime_snapshot: modelSnapshot(), error_code: null, error_message: null,
    input_tokens: 10, output_tokens: 20, created_by: 'user-1', created_at: NOW,
    started_at: NOW, finished_at: NOW, ...overrides,
  }
}

function sessionFile(id: string, kind: 'upload' | 'context' | 'artifact', fileName: string, size = 12) {
  return {
    id, session_id: SESSION_ID, run_id: kind === 'upload' ? null : 'run-1', kind, file_name: fileName,
    size, content_type: 'text/plain', sha256: 'f'.repeat(64), created_by: 'user-1', created_at: NOW,
  }
}

function initialState(overrides: Partial<MockState> = {}): MockState {
  return {
    session: session(),
    actions: [
      action('plan-1', 'propose_plan', { args: { modules: [{ name: '登录', cases: ['账号锁定', '退出登录'] }] } }),
      caseDraft('1', '账号锁定').action,
      caseDraft('2', '退出登录').action,
    ],
    drafts: [caseDraft('1', '账号锁定'), caseDraft('2', '退出登录')],
    events: [
      event(1, 'approval.requested', { action_id: 'plan-1', revision: 1 }),
      event(2, 'approval.requested', { action_id: '2', revision: 1 }),
    ],
    files: [sessionFile('file-prd', 'context', 'prd-snapshot.txt'), sessionFile('file-figma', 'context', 'figma-snapshot.txt')],
    caseDecisions: [], runRequests: [], replayRequests: [], ...overrides,
  }
}

async function fulfillJson(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
}

async function installApi(page: Page, state: MockState, existingSessions: Array<Record<string, unknown>> = [], gates?: CaseDesignerLifecycleGates) {
  await page.route('**/api/v1/**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const path = url.pathname.slice('/api/v1'.length)
    const method = request.method()
    const body = (request.headers()['content-type'] ?? '').includes('application/json')
      ? request.postDataJSON() as Record<string, unknown>
      : {}

    if (path === '/auth/me') {
      return fulfillJson(route, {
        id: 'user-1', username: 'reviewer', display_name: '审批人', job_role: null,
        is_admin: false, identity_permissions: null,
      })
    }
    if (path === '/projects' && method === 'GET') {
      return fulfillJson(route, [{
        id: PROJECT_ID, name: '项目一', code: 'P1', description: '', impact_ends: ['Web'],
        feishu_chat_id: null, gitlab_project_id: null, case_designer_enabled: true,
        created_by: 'user-1', created_at: NOW, updated_at: NOW,
      }])
    }
    if (path === `/projects/${PROJECT_ID}` && method === 'GET') {
      return fulfillJson(route, {
        id: PROJECT_ID, name: '项目一', code: 'P1', description: '', impact_ends: ['Web'],
        feishu_chat_id: null, gitlab_project_id: null, case_designer_enabled: true,
        created_by: 'user-1', created_at: NOW, updated_at: NOW,
      })
    }
    if (path === `/agent-sessions/${SESSION_ID}` && method === 'GET') return fulfillJson(route, state.session)
    if (path === `/agent-sessions/${SESSION_ID}/pending-actions`) return fulfillJson(route, state.actions)
    if (path === `/agent-sessions/${SESSION_ID}/case-drafts`) return fulfillJson(route, state.drafts)
    if (path === `/agent-sessions/${SESSION_ID}/files` && method === 'GET') return fulfillJson(route, state.files)
    if (path === `/agent-sessions/${SESSION_ID}/events` && method === 'GET') {
      state.replayRequests.push(url.search)
      const after = Number(url.searchParams.get('after_seq') ?? 0)
      return fulfillJson(route, { items: state.events.filter((item) => Number(item.seq) > after) })
    }
    if (path === '/pending-actions/plan-1/decisions' && method === 'POST') {
      expect(body).toMatchObject({ revision: 1, args_sha256: 'c'.repeat(64), decision: 'approved', reason: '' })
      const approved = { ...state.actions[0], status: 'approved', decided_by: 'user-1', decided_at: NOW }
      state.actions[0] = approved
      void gates?.planExecuted.passed.then(() => {
        state.actions[0] = { ...approved, status: 'executed', executed_at: NOW }
      })
      return fulfillJson(route, approved)
    }
    const decision = path.match(/^\/case-drafts\/([^/]+)\/decisions$/)
    if (decision && method === 'POST') {
      state.caseDecisions.push({ action_id: decision[1], ...body })
      const index = state.drafts.findIndex((draft) => draft.action.id === decision[1])
      const current = state.drafts[index]
      const approved = {
        ...current,
        action: { ...current.action, status: 'approved', revision: body.revision, args_sha256: body.args_sha256,
          decided_by: 'user-1', decided_at: NOW, executed_at: null },
        case_id: null, case_no: null,
      }
      state.drafts[index] = approved
      state.actions = state.actions.map((item) => item.id === decision[1] ? approved.action : item)
      void gates?.caseExecuted[decision[1]]?.passed.then(() => {
        const executed = {
          ...approved,
          action: { ...approved.action, status: 'executed', executed_at: NOW },
          case_id: `case-${decision[1]}`, case_no: `P1-TC-00${decision[1]}`,
        }
        state.drafts[index] = executed
        state.actions = state.actions.map((item) => item.id === decision[1] ? executed.action : item)
      })
      return fulfillJson(route, approved)
    }
    if (path === `/agent-sessions/${SESSION_ID}/runs` && method === 'POST') {
      state.runRequests.push(body)
      if (body.revision_of_action_id === '2') {
        const queued = run({
          input: body.input, revision_of_action_id: '2', status: 'queued',
          started_at: null, finished_at: null, input_tokens: 0, output_tokens: 0,
        })
        state.lastRun = queued
        state.session = session({ status: 'queued', active_run_id: 'run-2', last_run_id: 'run-2', last_seq: 2 })
        void gates?.revisionWaitingApproval.passed.then(() => {
          const revised = caseDraft('2', '退出登录（缓存检查）', {
            revision: 2, run_id: 'run-2', args_sha256: '0'.repeat(64),
          })
          state.drafts = [state.drafts[0], revised]
          state.actions = [state.actions[0], state.drafts[0].action, revised.action]
          state.lastRun = { ...queued, status: 'waiting_approval' }
          state.session = session({ active_run_id: 'run-2', last_run_id: 'run-2', last_seq: 2 })
        })
        return fulfillJson(route, queued, 202)
      }
      const queued = run({
        id: 'run-dry', input: body.input, dry_run: true, revision_of_action_id: null,
        status: 'queued', started_at: null, finished_at: null, input_tokens: 0, output_tokens: 0,
      })
      state.lastRun = queued
      state.session = session({ status: 'queued', active_run_id: 'run-dry', last_run_id: 'run-dry', last_seq: 0 })
      void gates?.dryRunSucceeded.passed.then(() => {
        state.lastRun = { ...queued, status: 'succeeded', started_at: NOW, finished_at: NOW }
        state.session = session({ status: 'completed', active_run_id: null, last_run_id: 'run-dry', last_seq: 2 })
      })
      return fulfillJson(route, queued, 202)
    }
    if (path === `/agent-sessions/${SESSION_ID}/files` && method === 'POST') {
      const contentType = request.headers()['content-type'] ?? ''
      expect(contentType).toContain('multipart/form-data; boundary=')
      const raw = request.postDataBuffer()?.toString('utf8') ?? ''
      expect(raw).toContain('name="file"; filename="review-note.txt"')
      expect(raw).toContain('browser upload body')
      const uploaded = sessionFile('file-uploaded', 'upload', 'review-note.txt', 19)
      state.files = [uploaded, ...state.files]
      return fulfillJson(route, uploaded, 201)
    }
    if (path === '/session-files/file-uploaded/content' && method === 'GET') {
      return route.fulfill({ status: 200, contentType: 'text/plain', body: 'browser upload body' })
    }
    if (path === '/generation-options') return fulfillJson(route, { models: [], figma_mcp_enabled: true })
    if (path === `/projects/${PROJECT_ID}/agents`) return fulfillJson(route, [agent()])
    if (path === '/agents/agent-1/versions') return fulfillJson(route, [agentVersion()])
    if (path === `/projects/${PROJECT_ID}/agent-sessions` && method === 'GET') {
      return fulfillJson(route, { items: existingSessions, total: existingSessions.length })
    }
    if (path === `/projects/${PROJECT_ID}/agent-sessions` && method === 'POST') {
      expect(body).toMatchObject({
        agent_id: 'agent-1', env_id: 'env-1', prd_source: 'url', prd_ref: PRD_REF, design_ref: FIGMA_REF,
      })
      expect(String(body.client_request_id)).toHaveLength(36)
      const created = session({ id: 'session-new', status: 'idle', active_run_id: null, last_run_id: null, last_seq: 0 })
      existingSessions.unshift(created)
      return fulfillJson(route, created, 201)
    }
    if (path === '/envs' && method === 'GET') {
      return fulfillJson(route, [{
        id: 'env-1', name: '预发环境', description: '', status: 'enabled', created_by: 'user-1',
        created_at: NOW, updated_at: NOW, project_count: 1, var_count: 0,
      }])
    }
    if (path === '/envs/env-1' && method === 'GET') {
      return fulfillJson(route, {
        id: 'env-1', name: '预发环境', description: '', status: 'enabled', created_by: 'user-1',
        created_at: NOW, updated_at: NOW, project_count: 1, var_count: 0, vars: [],
        projects: [{ project_id: PROJECT_ID, project_name: '项目一', created_at: NOW }],
      })
    }
    throw new Error(`Unmocked ${method} ${url.pathname}${url.search}`)
  })
}

async function openPage(page: Page, path: string, state: MockState, theme: 'light' | 'dark' = 'light', sessions: Array<Record<string, unknown>> = [], gates?: CaseDesignerLifecycleGates) {
  await page.addInitScript(({ script, selectedTheme }) => {
    localStorage.setItem('litmus.theme', selectedTheme)
    const install = new Function(script)
    install()
  }, { script: controllableEventSourceScript, selectedTheme: theme })
  await installApi(page, state, sessions, gates)
  await page.goto(path)
}

async function openReview(page: Page, state: MockState, theme: 'light' | 'dark' = 'light', gates?: CaseDesignerLifecycleGates) {
  await openPage(page, `/projects/${PROJECT_ID}/agent-sessions/${SESSION_ID}`, state, theme, [], gates)
  await expect(page.getByRole('heading', { name: 'Agent Session 设计审批' })).toBeVisible()
}

async function selectElementPlus(page: Page, formLabel: string, option: string) {
  const item = page.locator('.el-form-item').filter({ has: page.locator('.el-form-item__label', { hasText: formLabel }) })
  await item.locator('.el-select').click()
  await page.getByRole('option', { name: option, exact: true }).click()
}

test('case designer review gates case writes, reviews two drafts, revises and reconnects SSE without duplicates', async ({ page }) => {
  const state = initialState()
  const gates = createLifecycleGates()
  await openReview(page, state, 'light', gates)

  await expect(page.getByTestId('revision-2')).toHaveText('1')
  await expect(page.getByTestId('case-draft-2')).toBeVisible()
  await expect(page.getByTestId('approve-plan')).toBeVisible()
  await expect(page.getByTestId('case-draft-1')).toBeVisible()
  await expect(page.getByTestId('approve-1')).toHaveCount(0)
  await expect(page.getByTestId('approve-2')).toHaveCount(0)
  expect(state.caseDecisions).toHaveLength(0)

  await page.getByTestId('approve-plan').click()
  await expect(page.locator('.plan-review')).toContainText('已批准，等待服务端执行；已审批参数不可编辑。')
  await expect(page.getByTestId('approve-1')).toHaveCount(0)
  await expect(page.getByTestId('approve-2')).toHaveCount(0)
  expect(state.actions[0].status).toBe('approved')
  gates.planExecuted.release()
  await page.reload()
  await expect(page.getByTestId('approve-1')).toBeVisible()
  await expect(page.getByTestId('approve-2')).toBeVisible()

  await page.getByTestId('approve-1').click()
  await expect(page.getByTestId('case-draft-1')).toContainText('已批准')
  await expect(page.getByTestId('case-draft-1')).not.toContainText('已创建用例')
  await expect(page.getByTestId('approve-2')).toBeVisible()
  expect(state.drafts[0]).toMatchObject({ case_id: null, case_no: null, action: { status: 'approved' } })
  gates.caseExecuted['1']!.release()
  await page.reload()
  await expect(page.getByTestId('case-draft-1')).toContainText('P1-TC-001')
  await expect(page.getByTestId('approve-2')).toBeVisible()

  await page.getByTestId('approve-2').click()
  await expect(page.getByTestId('case-draft-2')).toContainText('已批准')
  await expect(page.getByTestId('case-draft-2')).not.toContainText('已创建用例')
  expect(state.drafts[1]).toMatchObject({ case_id: null, case_no: null, action: { status: 'approved' } })
  gates.caseExecuted['2']!.release()
  await page.reload()
  await expect(page.getByTestId('case-draft-2')).toContainText('P1-TC-002')
  expect(state.caseDecisions.map((item) => item.action_id)).toEqual(['1', '2'])

  const originalSecond = state.drafts[1]
  const pendingSecond = { ...originalSecond, action: { ...originalSecond.action, status: 'pending' }, case_id: null, case_no: null }
  state.drafts = [state.drafts[0], pendingSecond]
  state.actions = [state.actions[0], state.drafts[0].action, pendingSecond.action]
  await page.reload()
  await expect(page.getByTestId('clarify-action-2')).toBeVisible()
  await page.getByTestId('clarify-action-2').click()
  await page.getByTestId('clarification-input').fill('请补充退出后的缓存检查')
  const createRunResponse = page.waitForResponse((response) =>
    response.request().method() === 'POST' && response.url().endsWith(`/api/v1/agent-sessions/${SESSION_ID}/runs`))
  await page.getByTestId('clarification-submit').click()
  const createdRunResponse = await createRunResponse
  expect(createdRunResponse.status()).toBe(202)
  expect(await createdRunResponse.json()).toMatchObject({ id: 'run-2', status: 'queued', finished_at: null })
  await expect(page.locator('.run-state')).toContainText('waiting_approval')
  await expect(page.getByTestId('revision-2')).toHaveText('1')
  expect(state.session).toMatchObject({ status: 'queued', active_run_id: 'run-2' })
  expect(state.drafts[1].action.revision).toBe(1)
  expect(state.lastRun).toMatchObject({ status: 'queued' })

  gates.revisionWaitingApproval.release()
  await page.reload()
  await expect(page.getByTestId('revision-2')).toHaveText('2')

  state.events.push(
    event(3, 'plan.approved', { action_id: 'plan-1', revision: 1 }),
    event(4, 'approval.requested', { action_id: '2', revision: 2 }),
  )
  let releaseReplay!: () => void
  const replayResponseGate = new Promise<void>((resolve) => { releaseReplay = resolve })
  await page.route(new RegExp(`/api/v1/agent-sessions/${SESSION_ID}/events\\?after_seq=2$`), async (route) => {
    state.replayRequests.push(new URL(route.request().url()).search)
    await replayResponseGate
    await fulfillJson(route, { items: state.events.filter((item) => Number(item.seq) > 2) })
  })

  await page.evaluate(() => window.__litmusTestEventSource.closeWithError(0))
  await expect.poll(() => page.evaluate(() => window.__litmusTestEventSource.sources.length)).toBeGreaterThan(2)
  await expect.poll(() => page.evaluate(() => window.__litmusTestEventSource.sources.map((source) => source.url)))
    .toContain(`/api/v1/agent-sessions/${SESSION_ID}/events/stream?after_seq=2`)
  const liveFourth = event(4, 'approval.requested', { action_id: '2', revision: 2 })
  const emittedTypes = await page.evaluate((payload) => {
    const observed: string[] = []
    const sources = window.__litmusTestEventSource.sources
    const source = sources[sources.length - 1] as unknown as EventSource
    source.addEventListener('approval.requested', () => { observed.push('approval.requested') })
    source.addEventListener('assistant.message', () => { observed.push('assistant.message') })
    window.__litmusTestEventSource.reconnectWithGap(payload)
    window.__litmusTestEventSource.reconnectWithGap(payload)
    return observed
  }, liveFourth)
  expect(emittedTypes).toEqual(['approval.requested', 'approval.requested'])
  await expect.poll(() => state.replayRequests.filter((query) => query.includes('after_seq='))).toEqual(['?after_seq=2'])
  releaseReplay()

  const timeline = page.locator('.semantic-event')
  await expect(timeline).toHaveCount(4)
  await expect(timeline.locator('.event-seq')).toHaveText(['#1', '#2', '#3', '#4'])
  await expect(timeline.filter({ has: page.locator('.event-seq', { hasText: '#3' }) })).toHaveCount(1)
  await expect(timeline.filter({ has: page.locator('.event-seq', { hasText: '#4' }) })).toHaveCount(1)
  await expect(timeline.last()).toContainText('approval.requested')
  await expect(timeline.last()).toContainText('"revision": 2')
  await expect(page.getByTestId('revision-2')).toHaveText('2')
  expect(state.replayRequests.filter((query) => query.includes('after_seq='))).toEqual(['?after_seq=2'])
  expect(state.runRequests).toHaveLength(1)
  expect(state.runRequests[0]).toMatchObject({
    input: '请补充退出后的缓存检查', dry_run: false, revision_of_action_id: '2',
  })
})

test('case designer review renders light and dark semantic tokens', async ({ page }) => {
  const state = initialState()
  await openReview(page, state, 'light')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  const light = await page.locator('html').evaluate((element) => {
    const style = getComputedStyle(element)
    return { background: style.getPropertyValue('--litmus-bg').trim(), text: style.getPropertyValue('--litmus-text').trim() }
  })
  expect(light).toEqual({ background: '#f5f6f8', text: '#1f2329' })

  await page.emulateMedia({ colorScheme: 'dark' })
  await page.evaluate(() => {
    localStorage.setItem('litmus.theme', 'dark')
    document.documentElement.dataset.theme = 'dark'
  })
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  const dark = await page.locator('html').evaluate((element) => {
    const style = getComputedStyle(element)
    return { background: style.getPropertyValue('--litmus-bg').trim(), text: style.getPropertyValue('--litmus-text').trim() }
  })
  expect(dark).toEqual({ background: '#17191d', text: '#f0f1f2' })
  expect(dark).not.toEqual(light)
  await expect(page.getByTestId('case-draft-2')).toBeVisible()
})

test('case designer review shows PRD and Figma immutable context snapshot files', async ({ page }) => {
  const state = initialState()
  await openReview(page, state)
  await expect(page.getByTestId('context-snapshot')).toContainText('钉版与环境快照')
  await expect(page.getByText('prd-snapshot.txt', { exact: true })).toBeVisible()
  await expect(page.getByText('figma-snapshot.txt', { exact: true })).toBeVisible()
})

test('case designer review disables all write operations after approval expiry', async ({ page }) => {
  const expiredPlan = action('plan-1', 'propose_plan', { status: 'expired', expires_at: NOW })
  const expiredDrafts = [
    caseDraft('1', '账号锁定', { status: 'expired', expires_at: NOW }),
    caseDraft('2', '退出登录', { status: 'expired', expires_at: NOW }),
  ]
  const state = initialState({
    actions: [expiredPlan, ...expiredDrafts.map((draft) => draft.action)], drafts: expiredDrafts,
  })
  await openReview(page, state)
  await expect(page.getByTestId('approve-plan')).toHaveCount(0)
  await expect(page.getByTestId('approve-1')).toHaveCount(0)
  await expect(page.getByTestId('approve-2')).toHaveCount(0)
  await expect(page.getByTestId('clarify-action-2')).toHaveCount(0)
  await expect(page.getByTestId('case-draft-2')).toContainText('审批已超时，禁止执行')
  await expect(page.getByTestId('clarification-submit')).toBeDisabled()
  expect(state.caseDecisions).toHaveLength(0)
  expect(state.runRequests).toHaveLength(0)
})

test('case designer review requires explicit dry-run confirmation and sends a simulated run', async ({ page }) => {
  const state = initialState({ session: session({ status: 'idle', active_run_id: null, last_run_id: null, last_seq: 0 }), actions: [], drafts: [], events: [] })
  const gates = createLifecycleGates()
  await openReview(page, state, 'light', gates)
  await page.getByTestId('clarification-input').fill('只模拟登录设计')
  await page.getByTestId('dry-run').check()
  await page.getByTestId('clarification-submit').click()
  await expect(page.getByRole('alert')).toContainText('请确认 Dry-run')
  expect(state.runRequests).toHaveLength(0)
  await page.getByTestId('dry-run-confirm').check()
  const createRunResponse = page.waitForResponse((response) =>
    response.request().method() === 'POST' && response.url().endsWith(`/api/v1/agent-sessions/${SESSION_ID}/runs`))
  await page.getByTestId('clarification-submit').click()
  const createdRunResponse = await createRunResponse
  expect(createdRunResponse.status()).toBe(202)
  expect(await createdRunResponse.json()).toMatchObject({ id: 'run-dry', status: 'queued', finished_at: null })
  await expect(page.locator('.run-state')).toContainText('running')
  expect(state.session).toMatchObject({ status: 'queued', active_run_id: 'run-dry' })
  expect(state.lastRun).toMatchObject({ status: 'queued' })
  gates.dryRunSucceeded.release()
  state.events = [
    event(1, 'run.created', { attempt: 1, dry_run: true }, 'event-dry'),
    event(2, 'tool.simulated', { result: { content: '仅模拟，不写正式用例或产物' } }, 'event-simulated'),
  ]
  await page.evaluate(({ created, simulated }) => {
    window.__litmusTestEventSource.emitNamed('run.created', created, 0)
    window.__litmusTestEventSource.emitNamed('tool.simulated', simulated, 0)
  }, {
    created: event(1, 'run.created', { attempt: 1, dry_run: true }, 'event-dry'),
    simulated: event(2, 'tool.simulated', { result: { content: '仅模拟，不写正式用例或产物' } }, 'event-simulated'),
  })
  await expect(page.getByText('Dry-run · 仅模拟', { exact: true })).toBeVisible()
  await expect(page.getByText('仅模拟，不写正式用例或产物', { exact: true })).toBeVisible()
  await expect(page.locator('.run-state')).toContainText('completed')
  expect(state.lastRun).toMatchObject({ status: 'succeeded', finished_at: NOW })
  expect(state.runRequests).toHaveLength(1)
  expect(state.runRequests[0]).toMatchObject({ input: '只模拟登录设计', dry_run: true })
  expect(state.caseDecisions).toHaveLength(0)
})

test('case designer review uploads real multipart data and downloads the returned blob', async ({ page }) => {
  const state = initialState()
  await openReview(page, state)
  await page.locator('input[type=file]').setInputFiles({
    name: 'review-note.txt', mimeType: 'text/plain', buffer: Buffer.from('browser upload body'),
  })
  await page.getByRole('button', { name: '上传文件', exact: true }).click()
  await expect(page.getByText('review-note.txt', { exact: true })).toBeVisible()
  const downloadPromise = page.waitForEvent('download')
  await page.getByRole('button', { name: '下载 review-note.txt', exact: true }).click()
  const download = await downloadPromise
  expect(download.suggestedFilename()).toBe('review-note.txt')
  const stream = await download.createReadStream()
  const chunks: Buffer[] = []
  for await (const chunk of stream!) chunks.push(Buffer.from(chunk))
  expect(Buffer.concat(chunks).toString('utf8')).toBe('browser upload body')
})

test('case designer review creates a pinned session with PRD/Figma and keeps legacy sessions read-only', async ({ page }) => {
  const state = initialState()
  const existing = [session({ id: 'session-old', agent_version: 2 }), {
    id: 'legacy-generation-7', source: 'generation', legacy_id: '7', project_id: PROJECT_ID,
    status: 'completed', active_run_id: null, last_run_id: null, last_seq: 0,
    created_by: 'user-1', created_at: NOW, updated_at: NOW,
  }]
  await openPage(page, `/projects/${PROJECT_ID}/agent-sessions`, state, 'light', existing)
  await expect(page.getByTestId('legacy-session')).toContainText('Legacy 只读')
  await expect(page.getByTestId('legacy-session').getByRole('link')).toHaveAttribute('href', `/projects/${PROJECT_ID}/generations/7`)
  await expect(page.getByTestId('legacy-session').getByRole('button')).toHaveCount(0)

  await page.getByTestId('new-agent-session').click()
  await selectElementPlus(page, 'Agent', '登录设计 Agent')
  await selectElementPlus(page, '环境', '预发环境')
  await selectElementPlus(page, 'PRDSource', 'url')
  await page.getByLabel('PRDRef', { exact: true }).fill(PRD_REF)
  await page.getByLabel('DesignRef', { exact: true }).fill(FIGMA_REF)
  await expect(page.getByLabel('PRDRef', { exact: true })).toHaveValue(PRD_REF)
  await expect(page.getByLabel('DesignRef', { exact: true })).toHaveValue(FIGMA_REF)
  const dialog = page.getByRole('dialog', { name: '新建 Session' })
  await expect(dialog.getByText('不可变版本 v2', { exact: true })).toBeVisible()
  await expect(dialog.getByText('是', { exact: true })).toBeVisible()
  await dialog.getByText('确认使用当前钉版模型与环境创建', { exact: true }).click()
  await expect(page.getByLabel('确认使用当前钉版模型与环境创建')).toBeChecked()
  await page.getByRole('button', { name: '创建 Session', exact: true }).click()
  await expect(page.getByTestId('agent-session-session-new')).toContainText('v2')
  await expect(page.getByTestId('agent-session-session-old')).toContainText('v2')
})
