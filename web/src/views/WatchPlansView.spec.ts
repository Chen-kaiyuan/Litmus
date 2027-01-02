import { flushPromises, mount } from '@vue/test-utils'
import ElementPlus from 'element-plus'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import WatchPlansView from './WatchPlansView.vue'

const api = vi.hoisted(() => ({ listWatchPlans: vi.fn(), listWatchRuns: vi.fn(), createWatchPlan: vi.fn(), updateWatchPlan: vi.fn(), setWatchPlanEnabled: vi.fn(), triggerWatchPlan: vi.fn(), startNextWatchRun: vi.fn(), deleteWatchPlan: vi.fn(), completeWatchRun: vi.fn(), advanceWatchRun: vi.fn(), cancelWatchRun: vi.fn() }))
vi.mock('@/api/watchplans', () => api)
vi.mock('@/api/agents', () => ({ listAgentCatalog: vi.fn().mockResolvedValue([{ id: '3', name: 'Code Reviewer', current_version: 3 }]) }))
vi.mock('@/api/execution-envs', () => ({ listTestEnvs: vi.fn().mockResolvedValue([{ id: 'env-1', name: '测试环境' }]) }))
vi.mock('@/api/agent-sessions', () => ({ getAgentSession: vi.fn().mockResolvedValue({ session: { id: 'sess-1', status: 'completed', events: [] } }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: '1' }, query: {} }), useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: '1' }, canWriteCases: true }) }))

const plans = [
  { id: 'plan-1', project_id: '1', agent_id: '3', name: '每日主分支回归', trigger_type: 'cron', trigger_config: '0 0 3 * * *', session_id: 'sess-1', input_artifacts: '{}', enabled: true, updated_at: '2027-01-02' },
  { id: 'plan-2', project_id: '1', agent_id: '3', name: '关键 PR 自动评审', trigger_type: 'webhook', trigger_config: 'GitHub · pull_request', session_id: 'sess-1', input_artifacts: '{}', enabled: true, updated_at: '2027-01-02' },
  { id: 'plan-3', project_id: '1', agent_id: '3', name: 'IM 会话内回归', trigger_type: 'git_hook', trigger_config: '企业微信 · 默认会话', session_id: 'sess-1', input_artifacts: '{}', enabled: false, updated_at: '2027-01-02' },
]
const run = (id: string, sessionId: string, status = 'success') => ({ id, watch_plan_id: 'plan-1', agent_session_id: sessionId, trigger_type: 'cron', status, started_at: '2027-01-02T03:00:00Z', created_at: '2027-01-02T03:00:00Z', completed_at: '2027-01-02T03:04:18Z' })

describe('WatchPlansView prototype parity', () => {
  beforeEach(() => { vi.clearAllMocks(); api.listWatchPlans.mockResolvedValue(plans); api.listWatchRuns.mockResolvedValue([run('run-1', 'sess-1'), run('run-2', 'sess-2', 'running')]) })
  it('renders native duty cards and real session-linked execution records', async () => {
    const wrapper = mount(WatchPlansView, { global: { plugins: [ElementPlus] }, attachTo: document.body })
    await flushPromises()
    expect(wrapper.get('.page-h h1').text()).toBe('值守任务')
    const cards = wrapper.findAll('.grid.g2 > .card')
    expect(cards).toHaveLength(3)
    expect(cards[0]?.text()).toContain('每日主分支回归')
    expect(cards[0]?.text()).toContain('Code Reviewer v3')
    expect(cards[0]?.text()).toContain('0 0 3 * * *')
    expect(cards[0]?.find('use[href="#i-cal"]').exists()).toBe(true)
    expect(cards[1]?.find('use[href="#i-git"]').exists()).toBe(true)
    expect(cards[2]?.find('use[href="#i-msg"]').exists()).toBe(true)
    expect(cards[0]?.text()).toContain('上次')
    expect(cards[0]?.text()).toContain('下次')
    expect(cards[0]?.find('button.chip.g').text()).toBe('启用')
    expect(wrapper.get('.watch-runs thead').text()).toBe('值守会话结果触发用时')
    expect(wrapper.get('.watch-runs').text()).toContain('run-1')
    expect(wrapper.get('.watch-runs').text()).toContain('4m 18s')
    const replay = wrapper.find('.watch-runs a[href*="/agent-sessions/sess-1"]')
    expect(replay.exists()).toBe(true)
    expect(replay.text()).toContain('回放')
    await wrapper.get('[data-test="new-watch"]').trigger('click')
    expect(document.body.textContent).toContain('Cron 定时')
    expect(document.body.textContent).toContain('Webhook')
    expect(document.body.textContent).toContain('IM 会话触发')
    wrapper.unmount()
  })
})
