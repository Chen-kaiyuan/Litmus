import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import AgentsView from './AgentsView.vue'
import { cloneAgent, rollbackAgentVersion, trialAgent } from '@/api/agents'

vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: 'project-1' } }) }))
vi.mock('@/stores/projects', () => ({
  useProjectsStore: () => ({ current: { id: 'project-1', case_designer_enabled: true }, canWriteCases: true }),
}))
vi.mock('@/api/agents', () => ({
  listAgentCatalog: vi.fn().mockResolvedValue([{ id: 'agent-stable-1', name: 'Code Reviewer', kind: 'code_reviewer', description: 'Review', enabled: true, current_version: 2, created_at: '', updated_at: '' }]),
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

const slot = defineComponent({ setup: (_, { slots }) => () => h('div', slots.default?.()) })
const button = defineComponent({
  props: { dataTest: { type: String, default: '' } },
  emits: ['click'],
  setup: (props, { slots, emit }) => () => h('button', { 'data-test': props.dataTest, onClick: () => emit('click') }, slots.default?.()),
})
const table = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  setup: (props, { slots }) => () => h('div', [slots.default?.(), ...props.data.map((row) => h('div', JSON.stringify(row)))]),
})

function mountView() {
  return shallowMount(AgentsView, {
    global: {
      stubs: {
        'el-card': slot, 'el-button': button, 'el-tag': slot, 'el-tabs': slot, 'el-tab-pane': slot,
        'el-dialog': defineComponent({ setup: (_, { slots }) => () => h('div', [slots.default?.(), slots.footer?.()]) }),
        'el-form': slot, 'el-form-item': slot, 'el-table': table,
        'el-table-column': defineComponent({ props: { label: { type: String, default: '' } }, setup: (props, { slots }) => () => h('div', [props.label, slots.default?.({ row: { version: 2 } })]) }),
        'el-input': true, 'el-input-number': true, 'el-select': true, 'el-option': true, 'el-switch': true,
        'el-empty': true, 'el-alert': true, 'el-descriptions': slot, 'el-descriptions-item': slot,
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
})
