import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import AgentsView from './AgentsView.vue'
import { cloneAgent, rollbackAgentVersion, trialAgent } from '@/api/agents'

const push = vi.fn()
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: 'project-1' } }), useRouter: () => ({ push }) }))
vi.mock('@/stores/projects', () => ({
  useProjectsStore: () => ({ current: { id: 'project-1', case_designer_enabled: true }, canWriteCases: true }),
}))
vi.mock('@/api/agents', () => ({
  listAgentCatalog: vi.fn().mockResolvedValue([{ id: 'agent-stable-1', name: 'Code Reviewer', kind: 'code_reviewer', description: 'Review', enabled: true, current_version: 2, created_at: '', updated_at: '', score: 92.5, runs_total: 128, runs_7d: 12, tool_count: 4, skill_count: 2, model_name: 'GLM-5.4', trend: [{ date: '2026-12-29', runs: 5 }, { date: '2026-12-30', runs: 7 }] }]),
  getAgentCatalog: vi.fn().mockResolvedValue({
    agent: { id: 'agent-stable-1', name: 'Code Reviewer', kind: 'code_reviewer', enabled: true, current_version: 2 },
    version: { id: 'version-2', agent_id: 'agent-stable-1', version: 2, system_prompt: 'prompt v2', model_id: 'model-1', context_tokens: 32000, max_steps: 10, max_input_tokens: 10000, max_output_tokens: 2000, tool_policies: { get_case: 'allow' }, skill_ids: ['skill-1'], rag: { top_k: 4, document_ids: ['doc-1'] }, mcp: [{ name: 'tools', endpoint: 'https://mcp.example.test' }] },
  }),
  listAgentCatalogVersions: vi.fn().mockResolvedValue([
    { id: 'version-2', version: 2, system_prompt: 'prompt v2' },
    { id: 'version-1', version: 1, system_prompt: 'prompt v1' },
  ]),
  createAgent: vi.fn(), publishAgentVersion: vi.fn(), rollbackAgentVersion: vi.fn().mockResolvedValue({ version: 3 }),
  diffAgentVersions: vi.fn().mockResolvedValue({ from_version: 1, to_version: 2, changed_fields: ['max_steps', 'tool_policies', 'skills'], unified_diff: '-  "max_steps": 12\n+  "max_steps": 13' }),
  setAgentEnabled: vi.fn(), cloneAgent: vi.fn().mockResolvedValue({ id: 'agent-clone' }),
  trialAgent: vi.fn().mockResolvedValue({
    agent: {}, version: {}, dry_run: true, budget: 'insufficient', warnings: ['dry-run warning'],
    estimated_input_tokens: 999, estimated_output_tokens: 500,
    usage: { estimated_input_tokens: 999, estimated_output_tokens: 500 },
  }), testAgentMCP: vi.fn(),
}))
vi.mock('@/api/caseDesigner', () => ({ listAgentSessions: vi.fn().mockResolvedValue({ items: [{ id: 'session-1', name: '最近会话', agent_id: 'agent-stable-1', status: 'completed', message_count: 3 }], total: 1 }) }))
vi.mock('@/api/evaluations', () => ({ listEvaluationSets: vi.fn().mockResolvedValue([{ id: 'eval-1', name: '核心评测集' }]), listEvaluationRuns: vi.fn().mockResolvedValue([{ id: 'run-1', status: 'succeeded', score: 92.5, eval_set_id: 'eval-1', agent_id: 'agent-stable-1' }]) }))

const slot = defineComponent({ setup: (_, { slots }) => () => h('div', slots.default?.()) })
const button = defineComponent({
  props: { dataTest: { type: String, default: '' } },
  emits: ['click'],
  setup: (props, { slots, emit }) => () => h('button', { 'data-test': props.dataTest, onClick: (event: Event) => emit('click', event) }, slots.default?.()),
})
const table = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  setup: (props, { slots }) => () => h('div', [slots.default?.(), ...props.data.map((row) => h('div', JSON.stringify(row)))]),
})

function mountView() {
  return shallowMount(AgentsView, {
    global: {
      stubs: {
        'el-card': slot, 'el-button': button, 'el-tag': slot, 'el-tabs': slot,
        'el-tab-pane': defineComponent({ props: { label: { type: String, default: '' } }, setup: (props, { slots }) => () => h('div', [props.label, slots.default?.()]) }),
        'el-dialog': defineComponent({ setup: (_, { slots }) => () => h('div', [slots.default?.(), slots.footer?.()]) }),
        'el-form': slot, 'el-form-item': slot, 'el-table': table,
        'el-table-column': defineComponent({ props: { label: { type: String, default: '' } }, setup: (props, { slots }) => () => h('div', [props.label, slots.default?.({ row: { version: 2 } })]) }),
        'el-input': true, 'el-input-number': true, 'el-select': true, 'el-option': true, 'el-switch': true,
        'el-empty': true, 'el-alert': true, 'el-descriptions': slot,
        'el-descriptions-item': defineComponent({ props: { label: { type: String, default: '' } }, setup: (props, { slots }) => () => h('div', [props.label, slots.default?.()]) }),
      },
      directives: { loading: () => undefined },
    },
  })
}

describe('AgentsView', () => {
  beforeEach(() => vi.clearAllMocks())

  it('renders stable IDs, immutable versions and structured config', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.text()).toContain('Code Reviewer')
    expect(wrapper.text()).toContain('agent-stable-1')
    expect(wrapper.text()).toContain('prompt v2')
    expect(wrapper.text()).toContain('prompt v1')
    expect(wrapper.text()).toContain('tool_policies')
    expect(wrapper.text()).toContain('RAG')
    expect(wrapper.text()).toContain('MCP')
    expect(wrapper.text()).toContain('max_steps、tool_policies、skills')
    expect(wrapper.text()).toContain('"max_steps": 13')
    expect(wrapper.text()).toContain('试运行（不写库）')
  })

  it('renders the real dry-run usage, budget and warnings contract', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-test="run-trial"]').trigger('click')
    await flushPromises()
    expect(trialAgent).toHaveBeenCalled()
    const description = wrapper.find('el-alert-stub').attributes('description')
    expect(description).toContain('预计输入 999 / 输出上限 500 tokens')
    expect(description).toContain('预算 insufficient')
    expect(description).toContain('dry-run warning')
  })

  it('clones by stable ID and rollbacks by inserting a new version', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-test="clone-agent"]').trigger('click')
    expect(cloneAgent).toHaveBeenCalledWith('agent-stable-1', { name: 'Code Reviewer 副本' })
    await wrapper.find('[data-test="rollback-agent"]').trigger('click')
    expect(rollbackAgentVersion).toHaveBeenCalledWith('agent-stable-1', { version: 1 })
  })

  it('renders the prototype card grid, four detail tabs and real catalog metrics', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('.agent-card-grid').exists()).toBe(true)
    expect(wrapper.find('.agent-card').text()).toContain('v2')
    expect(wrapper.find('.agent-card').text()).toContain('92.5')
    expect(wrapper.find('.agent-card').text()).toContain('128')
    expect(wrapper.find('.agent-card').text()).toContain('12')
    expect(wrapper.find('.agent-card').text()).toContain('4 工具')
    expect(wrapper.find('.agent-card').text()).toContain('2 Skills')
    for (const label of ['概览', '配置', '版本', '评测']) expect(wrapper.text()).toContain(label)
    expect(wrapper.text()).toContain('最近会话')
    expect(wrapper.text()).toContain('核心评测集')
    expect(wrapper.find('.agent-trend').exists()).toBe(true)
  })

  it('reuses the universal session creation route from cards and detail', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-test="start-agent-session"]').trigger('click')
    expect(push).toHaveBeenCalledWith({ name: 'agent-session-new', params: { projectId: 'project-1' }, query: { agent_id: 'agent-stable-1', create: '1' } })
  })
})
