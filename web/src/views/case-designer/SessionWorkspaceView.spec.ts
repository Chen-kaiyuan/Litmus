import { flushPromises, mount } from '@vue/test-utils'
import ElementPlus from 'element-plus'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'

import type { AgentEvent, AgentRun, AgentSession, PendingAction, SessionFile } from '@/api/caseDesigner'
import SessionWorkspaceView from './SessionWorkspaceView.vue'

const api = vi.hoisted(() => ({
  getAgentSession: vi.fn(),
  listAgentEvents: vi.fn(),
  listPendingActions: vi.fn(),
  listSessionFiles: vi.fn(),
  listSessionInstructions: vi.fn(),
  queueSessionInstruction: vi.fn(),
  decidePendingAction: vi.fn(),
  createAgentRun: vi.fn(),
  cancelAgentRun: vi.fn(),
  agentEventStreamUrl: vi.fn((id: string, after?: number) => `/api/v1/agent-sessions/${id}/events/stream${after ? `?after_seq=${after}` : ''}`),
  downloadSessionFile: vi.fn(),
}))
vi.mock('@/api/caseDesigner', () => api)
vi.mock('@/api/http', () => ({ errorMessage: (error: unknown) => error instanceof Error ? error.message : '请求失败' }))
const route = reactive({ params: { projectId: '1', sessionId: '900' } })
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ push: vi.fn() }) }))

const session = {
  id: '900', source: 'agent', project_id: '1', agent_id: '11', agent_version_id: '12', agent_version: 1,
  agent_name: '通用 Agent', title: '生成登录用例', model: 'GLM-5.4', message_count: 3,
  status: 'waiting_approval', active_run_id: '800', last_run_id: '800', last_seq: 5,
  skill_snapshot: [], env_snapshot: [], env_id: null, env_snapshot_sha256: null,
  prd_source: 'text', prd_ref: null, design_ref: null, context_snapshotted: true,
  context_snapshot_sha256: 'abc', created_by: '1', created_at: '2026-12-30T00:00:00Z', updated_at: '2026-12-30T00:00:00Z',
} as AgentSession
const pending = {
  id: '700', session_id: '900', run_id: '800', tool_name: 'create_case', action: 'create', object: '登录用例',
  args: { title: '登录成功', summary: '新增一条正式用例' }, args_sha256: 'hash', revision: 1, status: 'pending',
} as unknown as PendingAction
const events = [
  { id: '1', session_id: '900', run_id: '800', seq: 1, type: 'user.input', payload: { input: '生成登录用例' }, created_at: '' },
  { id: '2', session_id: '900', run_id: '800', seq: 2, type: 'assistant.message', payload: { content: [{ type: 'text', text: '我会先读取需求' }] }, created_at: '' },
  { id: '3', session_id: '900', run_id: '800', seq: 3, type: 'tool.call', payload: { tool_name: 'create_case', args: { title: '登录成功' } }, created_at: '' },
  { id: '4', session_id: '900', run_id: '800', seq: 4, type: 'action.pending', payload: { action_id: '700', tool_name: 'create_case', args: { title: '登录成功' } }, created_at: '' },
  { id: '5', session_id: '900', run_id: '800', seq: 5, type: 'tool.result', payload: { tool_name: 'create_case', call_id: 'call-1', result: { content: '已生成草稿' } }, created_at: '' },
  { id: '6', session_id: '900', run_id: '800', seq: 6, type: 'usage', payload: { input_tokens: 1200, output_tokens: 240, cost: 0.03 }, created_at: '' },
].map((event) => ({ ...event, kind: 'agent_event' })) as AgentEvent[]
const files = [{ id: 'f1', session_id: '900', run_id: '800', kind: 'artifact', file_name: 'cases.md', size: 128, content_type: 'text/markdown', sha256: 'abc', created_by: '1', created_at: '' }] as SessionFile[]

class EventSourceStub {
  static instances: EventSourceStub[] = []
  url: string
  onmessage: ((event: MessageEvent) => void) | null = null
  onerror: (() => void) | null = null
  constructor(url: string) { this.url = url; EventSourceStub.instances.push(this) }
  addEventListener(): void {}
  close(): void {}
}

describe('SessionWorkspaceView 通用会话工作台', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    EventSourceStub.instances = []
    vi.stubGlobal('EventSource', EventSourceStub)
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:file'), revokeObjectURL: vi.fn() }))
    api.getAgentSession.mockResolvedValue(session)
    api.listAgentEvents.mockResolvedValue({ items: events, next_after_seq: 6, has_more: false })
    api.listPendingActions.mockResolvedValue([pending])
    api.listSessionFiles.mockResolvedValue(files)
    api.listSessionInstructions.mockResolvedValue({ items: [], total: 0, limit: 50, offset: 0 })
    api.decidePendingAction.mockResolvedValue({ ...pending, status: 'approved' })
    api.createAgentRun.mockResolvedValue({ id: '801', status: 'running' } as AgentRun)
    api.queueSessionInstruction.mockResolvedValue({ id: '1', status: 'queued' })
    api.cancelAgentRun.mockResolvedValue({ id: '800', status: 'cancelled' } as AgentRun)
    api.downloadSessionFile.mockResolvedValue(new Blob(['draft']))
  })
  afterEach(() => vi.unstubAllGlobals())

  async function mountView() {
    const wrapper = mount(SessionWorkspaceView, { global: { plugins: [ElementPlus] }, attachTo: document.body })
    await flushPromises()
    return wrapper
  }

  it('渲染 Agent、事件流、工具卡片、审批、产物和 SSE', async () => {
    const wrapper = await mountView()
    expect(wrapper.find('.sess-h').text()).toContain('通用 Agent')
    expect(wrapper.find('.sess-h').text()).toContain('GLM-5.4')
    expect(wrapper.find('.stream').text()).toContain('我会先读取需求')
    expect(wrapper.find('.tcard').text()).toContain('create_case')
    expect(wrapper.findAll('.tcard')).toHaveLength(1)
    expect(wrapper.find('.tcard .tb2').text()).toContain('参数')
    expect(wrapper.find('.tcard .tb2').text()).toContain('结果')
    expect(wrapper.find('.tcard .tb2').text()).toContain('登录成功')
    expect(wrapper.find('.tcard .tb2').text()).toContain('已生成草稿')
    expect(wrapper.find('.usage').text()).toContain('1,200')
    expect(wrapper.find('.usage').text()).toContain('240')
    expect(wrapper.find('.ev.user').text()).toContain('生成登录用例')
    expect(wrapper.find('.ev.agent').text()).toContain('我会先读取需求')
    expect(wrapper.find('.sess-h .av').text()).toBe('通用')
    expect(wrapper.find('.waitcard').text()).toContain('登录成功')
    expect(wrapper.find('.waitcard .acts').text()).toContain('批准并执行')
    expect(wrapper.find('.side .chips').text()).toContain('任务信息')
    expect(wrapper.find('.side .chips').text()).toContain('产物 1')
    expect(wrapper.find('.side .chips').text()).toContain('线程')
    expect(wrapper.find('.session-files').text()).toContain('cases.md')
    expect(EventSourceStub.instances[0]?.url).toContain('/agent-sessions/900/events/stream')
    await wrapper.get('[data-testid="approve-tool"]').trigger('click')
    await flushPromises()
    expect(api.decidePendingAction).toHaveBeenCalledWith('700', expect.objectContaining({ decision: 'approved', revision: 1, args_sha256: 'hash' }))
    expect(wrapper.find('[data-testid="reject-tool"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('运行中发送补充指令而非创建新 Run，并可打断', async () => {
    api.getAgentSession.mockResolvedValue({ ...session, status: 'running', active_run_id: '800' })
    const wrapper = await mountView()
    await wrapper.get('textarea[data-testid="session-composer"]').setValue('补充异常路径')
    await wrapper.get('[data-testid="send-session-message"]').trigger('click')
    await flushPromises()
    expect(api.queueSessionInstruction).toHaveBeenCalledWith('900', expect.objectContaining({ input: '补充异常路径' }))
    expect(api.createAgentRun).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="interrupt-session"]').trigger('click')
    await flushPromises()
    expect(api.cancelAgentRun).toHaveBeenCalledWith('900')
    wrapper.unmount()
  })

  it('空闲时发送消息创建真实 Run，产物可下载', async () => {
    api.getAgentSession.mockResolvedValue({ ...session, status: 'completed', active_run_id: null })
    const wrapper = await mountView()
    await wrapper.get('textarea[data-testid="session-composer"]').setValue('再生成边界用例')
    await wrapper.get('[data-testid="send-session-message"]').trigger('click')
    await flushPromises()
    expect(api.createAgentRun).toHaveBeenCalledWith('900', expect.objectContaining({ input: '再生成边界用例', dry_run: false }))
    await wrapper.get('[data-testid="download-file-f1"]').trigger('click')
    expect(api.downloadSessionFile).toHaveBeenCalledWith('f1')
    wrapper.unmount()
  })
})
