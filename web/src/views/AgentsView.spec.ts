import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import AgentsView from './AgentsView.vue'
import { createAgent, setAgentEnabled } from '@/api/agents'

const push = vi.fn()
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: 'project-1' } }), useRouter: () => ({ push }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: 'project-1' }, canWriteCases: true }) }))
vi.mock('@/api/agents', () => ({
  listAgentCatalog: vi.fn().mockResolvedValue([
    { id: 'agent-stable-1', name: 'Code Reviewer', kind: 'code_reviewer', description: 'Review pull requests', enabled: true, current_version: 2, created_at: '', updated_at: '', score: 92.5, runs_total: 128, runs_7d: 12, tool_count: 4, skill_count: 2, model_name: 'GLM-5.4', trend: [] },
    { id: 'agent-stable-2', name: 'Case Designer', kind: 'test_designer', description: 'Design cases', enabled: false, current_version: 3, created_at: '', updated_at: '', score: null, runs_total: 20, runs_7d: 3, tool_count: 2, skill_count: 1, model_name: 'GPT-4.1', trend: [] },
  ]),
  createAgent: vi.fn(), setAgentEnabled: vi.fn().mockResolvedValue({}),
}))

function mountView() {
  return mount(AgentsView, {
    global: {
      directives: { loading: () => undefined },
      stubs: {
        'el-dialog': { template: '<div><slot /><slot name="footer" /></div>' },
        'el-form': { template: '<form><slot /></form>' },
        'el-form-item': { template: '<label><slot /></label>' },
        'el-input': true, 'el-input-number': true, 'el-select': true, 'el-option': true, 'el-button': { template: '<button><slot /></button>' },
      },
    },
  })
}

describe('AgentsView prototype catalog', () => {
  beforeEach(() => vi.clearAllMocks())

  it('ports the prototype card DOM and all five real metrics', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('.page-h h1').text()).toContain('测试 Agents')
    expect(wrapper.find('.grid.g3').exists()).toBe(true)
    const card = wrapper.find('.acard')
    expect(card.find('.hd .av').text()).toBe('CO')
    expect(card.find('.hd .nm b').text()).toBe('Code Reviewer')
    expect(card.find('.hd .nm span').text()).toBe('代码审查 · GLM-5.4')
    expect(card.findAll('.hd .chip').map((chip) => chip.text())).toEqual(['v2', '代码审查'])
    expect(card.find('.desc').text()).toBe('Review pull requests')
    const stats = card.findAll('.stats > div')
    expect(stats).toHaveLength(5)
    expect(stats.map((item) => item.text())).toEqual(['评测分92.5', '累计运行128', '近 7 天12', '工具4', 'Skills2'])
    expect(card.find('.acts .chip.g').text()).toBe('启用')
    expect(card.find('[data-test="start-agent-session"]').text()).toBe('发起会话')
    expect(card.find('[data-test="start-agent-session"]').classes()).toEqual(expect.arrayContaining(['btn', 'sm', 'p']))
    expect(card.find('[data-test="open-agent"]').text()).toBe('详情 · 配置 · 版本')
    expect(card.find('[data-test="open-agent"]').classes()).toEqual(expect.arrayContaining(['btn', 'sm']))
    expect(card.find('.ic-btn').exists()).toBe(false)
    expect(wrapper.find('[data-test="agent-migration-note"]').text()).toContain('把 V1 的 AI 能力升级为 Agent：')
    expect(wrapper.find('[data-test="agent-migration-note"]').text()).toContain('历史记录迁移为只读会话')
    expect(wrapper.find('.agent-card-grid').exists()).toBe(false)
    expect(wrapper.findAll('.acard')).toHaveLength(2)
  })

  it('filters by kind and opens the full-page detail route', async () => {
    const wrapper = mountView()
    await flushPromises()
    const filters = wrapper.findAll('[data-test="agent-kind-filter"]')
    expect(filters.slice(0, 3).map((item) => item.text())).toEqual(['全部 2', '代码审查 1', '测试设计 1'])
    await filters[2].trigger('click')
    expect(wrapper.findAll('.acard')).toHaveLength(1)
    expect(wrapper.find('.acard .hd .av').text()).toBe('CA')
    await wrapper.find('[data-test="open-agent"]').trigger('click')
    expect(push).toHaveBeenCalledWith({ name: 'project-agent-detail', params: { projectId: 'project-1', agentId: 'agent-stable-2' } })
  })

  it('starts sessions and toggles agents by stable ID', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-test="start-agent-session"]').trigger('click')
    expect(push).toHaveBeenCalledWith({ name: 'agent-session-new', params: { projectId: 'project-1' }, query: { agent_id: 'agent-stable-1', create: '1' } })
    await wrapper.find('[data-test="toggle-agent"]').trigger('click')
    expect(setAgentEnabled).toHaveBeenCalledWith('agent-stable-1', { enabled: false })
  })

  it('imports the prototype template as a real local agent', async () => {
    const wrapper = mountView()
    await flushPromises()
    const importButton = wrapper.findAll('button').find((button) => button.text() === '导入模板')!
    await importButton.trigger('click')
    await wrapper.find('[data-test="create-agent"]').trigger('click')
    expect(createAgent).toHaveBeenCalledWith('project-1', expect.objectContaining({ name: 'Case Designer', kind: 'test_designer', system_prompt: expect.stringContaining('test cases') }))
  })
})
