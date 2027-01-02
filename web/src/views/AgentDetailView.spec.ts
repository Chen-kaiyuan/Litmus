import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import AgentDetailView from './AgentDetailView.vue'
import { publishAgentVersion, rollbackAgentVersion, diffAgentVersions } from '@/api/agents'
import { mountSkill, unmountSkill } from '@/api/skills'

const push = vi.fn()
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: 'project-1', agentId: 'agent-1' } }), useRouter: () => ({ push }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: 'project-1' }, canWriteCases: true }) }))
vi.mock('@/api/agents', () => ({
  getAgentCatalog: vi.fn().mockResolvedValue({ agent: { id: 'agent-1', name: 'Code Reviewer', kind: 'code_reviewer', description: 'Review PRs', enabled: true, current_version: 2, created_at: '', updated_at: '' }, version: { id: 'version-2', agent_id: 'agent-1', version: 2, system_prompt: 'Review carefully', model_id: '12', temperature: 0.4, context_tokens: 16000, max_steps: 8, max_input_tokens: 12000, max_output_tokens: 4000, tool_policies: { 'fs:read': 'allow', 'shell:execute': 'ask' }, skill_ids: ['skill-1'], rag: { top_k: 5, document_ids: [7] }, mcp: [{ name: 'gitlab', endpoint: 'https://mcp.example.com' }], created_at: '2027-01-01T00:00:00Z' } }),
  listAgentCatalog: vi.fn().mockResolvedValue([{ id: 'agent-1', name: 'Code Reviewer', kind: 'code_reviewer', description: 'Review PRs', enabled: true, current_version: 2, score: 92.5, runs_total: 128, runs_7d: 12, tool_count: 2, skill_count: 1, model_name: 'GLM-5.4', trend: [] }]),
  listAgentCatalogVersions: vi.fn().mockResolvedValue([
    { id: 'version-2', agent_id: 'agent-1', version: 2, system_prompt: 'Review carefully', model_id: '12', context_tokens: 16000, max_steps: 8, max_input_tokens: 12000, max_output_tokens: 4000, tool_policies: {}, skill_ids: [], rag: { top_k: 5 }, mcp: [], created_by: 'alice', created_at: '2027-01-02T00:00:00Z' },
    { id: 'version-1', agent_id: 'agent-1', version: 1, system_prompt: 'Review', model_id: '12', context_tokens: 16000, max_steps: 8, max_input_tokens: 12000, max_output_tokens: 4000, tool_policies: {}, skill_ids: [], rag: { top_k: 5 }, mcp: [], created_by: 'alice', created_at: '2027-01-01T00:00:00Z' },
  ]),
  publishAgentVersion: vi.fn().mockResolvedValue({}), rollbackAgentVersion: vi.fn().mockResolvedValue({}),
  diffAgentVersions: vi.fn().mockResolvedValue({ agent_id: 'agent-1', from_version: 1, to_version: 2, changed_fields: ['system_prompt'], unified_diff: '-Review\n+Review carefully' }),
  setAgentEnabled: vi.fn(), cloneAgent: vi.fn().mockResolvedValue({}), testAgentMCP: vi.fn().mockResolvedValue({ reachable: true, endpoint: 'https://mcp.example.com' }),
}))
vi.mock('@/api/skills', () => ({
  listSkills: vi.fn().mockResolvedValue([{ id: 'skill-1', name: 'review-checklist', current_version: 2 }, { id: 'skill-2', name: 'security-baseline', current_version: 1 }]),
  listSkillMounts: vi.fn().mockResolvedValue([{ id: 'mount-1', project_id: 'project-1', agent_id: 'agent-1', skill_id: 'skill-1', created_at: '' }]),
  mountSkill: vi.fn().mockResolvedValue({}), unmountSkill: vi.fn().mockResolvedValue(undefined),
}))
vi.mock('@/api/caseDesigner', () => ({ listAgentSessions: vi.fn().mockResolvedValue({ items: [{ id: 'session-1', agent_id: 'agent-1', title: 'Review PR #42', status: 'succeeded', created_at: '2027-01-02T00:00:00Z' }] }) }))
vi.mock('@/api/admin', () => ({ listAIModels: vi.fn().mockResolvedValue([{ id: 12, name: 'GLM-5.4' }]) }))
vi.mock('@/api/litmus', () => ({ listKnowledgeDocs: vi.fn().mockResolvedValue([{ id: 7, title: 'Review Standard' }, { id: 8, title: 'Security Standard' }]) }))
vi.mock('@/api/evaluations', () => ({
  listEvaluationSets: vi.fn().mockResolvedValue([{ id: 'set-1', project_id: 'project-1', name: 'Review benchmark', source: 'manual', agent_id: 'agent-1', current_version: 1, rubric_json: '', created_by: 'alice' }]),
  getEvaluationSet: vi.fn().mockResolvedValue({ rubric: { dimensions: [{ key: 'accuracy', name: '准确性', weight: 40 }, { key: 'coverage', name: '覆盖度', weight: 30 }, { key: 'actionable', name: '可执行性', weight: 20 }, { key: 'format', name: '格式规范', weight: 10 }] } }),
  listEvaluationRuns: vi.fn().mockResolvedValue([
    { id: 'run-1', eval_set_id: 'set-1', agent_id: 'agent-1', agent_version_id: 'version-1', score: 88, pass_rate: 80, status: 'completed', total_count: 10, created_at: '2027-01-01T00:00:00Z' },
    { id: 'run-2', eval_set_id: 'set-1', agent_id: 'agent-1', agent_version_id: 'version-2', score: 92.5, pass_rate: 90, status: 'completed', total_count: 10, created_at: '2027-01-02T00:00:00Z' },
  ]),
}))

function mountView() {
  return mount(AgentDetailView, { global: { directives: { loading: () => undefined }, stubs: { 'el-dialog': { template: '<div><slot /><slot name="footer" /></div>' }, 'el-button': { template: '<button><slot /></button>' } } } })
}

describe('AgentDetailView prototype detail', () => {
  beforeEach(() => vi.clearAllMocks())

  it('renders the full-page header, three KPIs, trend, permissions and recent sessions', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('.sess-h .av').text()).toBe('CO')
    expect(wrapper.find('.sess-h .ti').text()).toContain('Code Reviewer')
    expect(wrapper.findAll('.tabs .tab')).toHaveLength(4)
    expect(wrapper.findAll('[data-test="agent-kpi"] .l').map((item) => item.text())).toEqual(['评测分', '累计运行', '近 7 天运行'])
    expect(wrapper.find('[data-test="score-trend"] polyline').exists()).toBe(true)
    expect(wrapper.find('[data-test="score-trend"] svg').attributes('viewBox')).toBe('0 0 520 140')
    expect(wrapper.find('[data-test="score-trend"] svg').attributes('style')).toContain('height: 140px')
    expect(wrapper.find('[data-test="agent-permissions"]').text()).toContain('fs:read')
    expect(wrapper.find('[data-test="agent-knowledge"]').text()).toContain('Review Standard')
    expect(wrapper.find('[data-test="recent-session"]').text()).toContain('Review PR #42')
    await wrapper.find('.back').trigger('click')
    expect(push).toHaveBeenCalledWith({ name: 'project-agents', params: { projectId: 'project-1' } })
  })

  it('publishes edited config and mounts/removes stable skill IDs', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-test="tab-cfg"]').trigger('click')
    await wrapper.find('[data-test="agent-prompt"]').setValue('Review with citations')
    await wrapper.find('[data-test="save-agent-version"]').trigger('click')
    expect(publishAgentVersion).toHaveBeenCalledWith('agent-1', expect.objectContaining({ system_prompt: 'Review with citations', model_id: '12' }))
    expect(vi.mocked(publishAgentVersion).mock.calls[0][1]).not.toHaveProperty('temperature')
    await wrapper.find('[data-test="open-skill-picker"]').trigger('click')
    await wrapper.find('[data-test="skill-choice"]').setValue('skill-2')
    await wrapper.find('[data-test="confirm-mount-skill"]').trigger('click')
    expect(mountSkill).toHaveBeenCalledWith('project-1', { agent_id: 'agent-1', skill_id: 'skill-2' })
    await wrapper.find('[data-test="unmount-skill"]').trigger('click')
    expect(unmountSkill).toHaveBeenCalledWith('project-1', 'agent-1', 'skill-1')
  })

  it('compares immutable versions and appends a rollback version', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-test="tab-ver"]').trigger('click')
    expect(wrapper.findAll('[data-test="agent-version-row"]')).toHaveLength(2)
    await wrapper.find('[data-test="compare-versions"]').trigger('click')
    expect(diffAgentVersions).toHaveBeenCalledWith('agent-1', 1, 2)
    expect(wrapper.find('.diff .del').text()).toContain('Review')
    expect(wrapper.find('.diff .add').text()).toContain('Review carefully')
    await wrapper.findAll('[data-test="version-rollback"]')[1].trigger('click')
    expect(rollbackAgentVersion).toHaveBeenCalledWith('agent-1', { version: 1 })
  })

  it('renders weighted rubric bars and real agent evaluation tasks', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-test="tab-ev"]').trigger('click')
    expect(wrapper.findAll('[data-test="rubric-item"]')).toHaveLength(4)
    expect(wrapper.find('[data-test="rubric-item"]').text()).toContain('准确性')
    expect(wrapper.find('[data-test="rubric-item"] .bar .f').attributes('style')).toContain('40%')
    expect(wrapper.findAll('[data-test="evaluation-run"]')).toHaveLength(2)
    expect(wrapper.find('[data-test="evaluation-run"]').text()).toContain('92.5')
  })
})
