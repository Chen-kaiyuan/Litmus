import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import HomeView from './HomeView.vue'

const decidePendingAction = vi.hoisted(() => vi.fn().mockResolvedValue({}))
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: 'p1' } }), useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: 'p1', name: '真实项目' } }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { display_name: '陈凯远' } }) }))
vi.mock('@/api/agents', () => ({ listAgentCatalog: vi.fn().mockResolvedValue([
  { id: 'a1', name: 'Case Designer', kind: 'test_designer', enabled: true, current_version: 3, score: 92.5, runs_total: 128, runs_7d: 12 },
  { id: 'a2', name: 'Code Reviewer', kind: 'custom', enabled: true, current_version: 2, score: 81, runs_total: 3, runs_7d: 1 },
]) }))
vi.mock('@/api/caseDesigner', () => ({
  listAgentSessions: vi.fn().mockResolvedValue({ items: [
    { id: 's1', source: 'agent', title: '支付链路评审', agent_id: 'a1', agent_name: 'Case Designer', agent_version: 3, status: 'requires_action', last_seq: 4, message_count: 4, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:08:00Z' },
    { id: 's2', source: 'agent', title: '已完成回归', agent_id: 'a2', agent_name: 'Code Reviewer', agent_version: 2, status: 'succeeded', last_seq: 8, message_count: 8, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:08:00Z' },
  ], total: 2 }),
  listPendingActions: vi.fn().mockImplementation((id: string) => Promise.resolve(id === 's1' ? [{ id: 'wait-1', session_id: 's1', run_id: 'r1', tool_call_id: 'tc1', tool_name: 'create_case', args: { title: '支付边界' }, revision: 1, args_sha256: 'hash', status: 'pending', created_at: '2026-01-01T00:00:00Z' }] : [])),
  listAgentEvents: vi.fn().mockImplementation((id: string) => Promise.resolve({ items: [{ id, kind: 'agent_event', type: id === 's1' ? 'approval.requested' : 'run.cancelled', created_at: new Date().toISOString() }] })),
  decidePendingAction,
}))
vi.mock('@/api/iterations', () => ({
  listIterationTasks: vi.fn().mockResolvedValue([{ id: 'it1', created_at: new Date().toISOString(), status: 'applied', best_round_id: 'round-1' }]),
  getIterationRound: vi.fn().mockResolvedValue({ round: { baseline_score: 80, candidate_score: 88.4 } }),
}))

describe('prototype dashboard', () => {
  beforeEach(() => { vi.clearAllMocks(); decidePendingAction.mockResolvedValue({}) })
  it('matches the native prototype DOM, SVG icons, sparkline and real metrics', async () => {
    const wrapper = mount(HomeView)
    await flushPromises()
    expect(wrapper.find('.page-h h1').text()).toBe('工作台')
    expect(wrapper.findAll('.grid.g4 .kpi')).toHaveLength(4)
    expect(wrapper.find('.dash').exists()).toBe(true)
    expect(wrapper.find('.sess .si .av').text()).toBe('CA')
    expect(wrapper.findAll('.rk .av').map((node) => node.text())).toEqual(['1', '2'])
    expect(wrapper.findAll('.rk')[1].text()).toContain('Code Reviewer')
    expect(wrapper.text()).toContain('+8.4')
    expect(wrapper.find('.rk .n').text()).toBe('92.5')
    expect(wrapper.find('.spark').attributes('viewBox')).toBe('0 0 520 120')
    expect(wrapper.find('.spark polyline').exists()).toBe(true)
    expect(wrapper.findAll('.spark circle')).toHaveLength(1)
    expect(wrapper.findAll('svg.ic use').length).toBeGreaterThanOrEqual(8)
    expect(wrapper.find('[data-act="new-agent"]').exists()).toBe(true)
    expect(wrapper.find('[data-act="new-session"]').exists()).toBe(true)
    expect(wrapper.find('[data-act="ap-ok"]').exists()).toBe(true)
    expect(wrapper.find('[data-act="ap-rej"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('create_case')
    expect(wrapper.text()).toContain('支付链路评审')
    expect(wrapper.text()).toContain('4 事件')
    expect(wrapper.find('.dash > .card:nth-child(2) .ch .chip').text()).toBe('2 事件')
    expect(wrapper.find('.rk .tr i').attributes('style')).toContain('92.5%')
  })

  it('submits a real approval decision from the prototype action button', async () => {
    const wrapper = mount(HomeView)
    await flushPromises()
    await wrapper.find('[data-act="ap-ok"]').trigger('click')
    expect(decidePendingAction).toHaveBeenCalledWith('wait-1', expect.objectContaining({ decision: 'approved', revision: 1, args_sha256: 'hash' }))
  })
})
