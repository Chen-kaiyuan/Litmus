import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import HomeView from './HomeView.vue'

vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: 'p1' } }), useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: 'p1', name: '真实项目' } }) }))
vi.mock('@/api/agents', () => ({ listAgentCatalog: vi.fn().mockResolvedValue([
  { id: 'a1', name: 'Case Designer', kind: 'test_designer', enabled: true, current_version: 3, score: 92.5, runs_total: 128, runs_7d: 12 },
  { id: 'a2', name: 'Runner', kind: 'custom', enabled: true, current_version: 2, score: null, runs_total: 3, runs_7d: 1 },
]) }))
vi.mock('@/api/caseDesigner', () => ({
  listAgentSessions: vi.fn().mockResolvedValue({ items: [
    { id: 's1', name: '支付链路评审', agent_name: 'Case Designer', status: 'requires_action', message_count: 4 },
    { id: 's2', name: '已完成回归', agent_name: 'Runner', status: 'completed', message_count: 8 },
  ], total: 2 }),
  listPendingActions: vi.fn().mockImplementation((id: string) => Promise.resolve(id === 's1' ? [{ id: 'wait-1', tool_name: 'create_case', action: 'create', status: 'pending' }] : [])),
}))
vi.mock('@/api/iterations', () => ({
  listIterationTasks: vi.fn().mockResolvedValue([{ id: 'it1', created_at: new Date().toISOString(), status: 'succeeded', best_round_id: 'round-1' }]),
  getIterationRound: vi.fn().mockResolvedValue({ round: { baseline_score: 80, candidate_score: 88.4 } }),
}))
const slot = defineComponent({ setup: (_, { slots }) => () => h('div', slots.default?.()) })

describe('Agent workbench dashboard', () => {
  beforeEach(() => vi.clearAllMocks())
  it('renders real KPI, quality ranking, approvals, sessions and monthly iteration delta', async () => {
    const wrapper = shallowMount(HomeView, { global: { stubs: { 'el-card': slot, 'el-tag': slot, 'el-empty': true, 'el-button': slot }, directives: { loading: () => undefined } } })
    await flushPromises()
    expect(wrapper.text()).toContain('真实项目')
    expect(wrapper.text()).toContain('活跃会话')
    expect(wrapper.text()).toContain('待我审批')
    expect(wrapper.text()).toContain('测试 Agents')
    expect(wrapper.text()).toContain('本月自迭代提升')
    expect(wrapper.text()).toContain('+8.4')
    expect(wrapper.text()).toContain('Case Designer')
    expect(wrapper.text()).toContain('92.5')
    expect(wrapper.text()).toContain('create_case')
    expect(wrapper.text()).toContain('支付链路评审')
    expect(wrapper.find('.quality-progress').attributes('style')).toContain('92.5%')
  })
})
