import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import SkillsView from './SkillsView.vue'

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { projectId: 'project-1' } }),
  useRouter: () => ({ replace: vi.fn() }),
}))

vi.mock('@/stores/projects', () => ({
  useProjectsStore: () => ({
    current: { id: 'project-1', code: 'DEMO', name: 'Demo' },
    currentLoading: false,
    canWriteCases: true,
    fetchCurrent: vi.fn().mockResolvedValue({}),
  }),
}))

vi.mock('@/api/caseDesigner', () => ({
  listAgents: vi.fn().mockResolvedValue([{ id: 'agent-1', name: 'Mounted Agent' }]),
}))

vi.mock('@/api/skills', () => ({
  listSkills: vi.fn().mockResolvedValue([{
    id: 'skill-stable-1', project_id: 'project-1', name: 'Stable Review', description: 'Review requirements',
    origin: 'manual', from: '', source_document_id: null, current_version: 2,
    market_entry_id: null, market_version: 0, created_by: 'user-1',
    created_at: '2026-12-28T00:00:00Z', updated_at: '2026-12-28T00:00:00Z',
  }]),
  createSkill: vi.fn(), getSkill: vi.fn(), listSkillVersions: vi.fn(), createSkillVersion: vi.fn(),
  getSkillVersion: vi.fn(), diffSkillVersions: vi.fn(), downloadSkill: vi.fn(),
  listSkillMounts: vi.fn().mockResolvedValue([{
    id: 'mount-1', project_id: 'project-1', agent_id: 'agent-1', agent_name: 'Mounted Agent',
    skill_id: 'skill-stable-1', skill_name: 'Stable Review', skill_version: 2,
    created_by: 'user-1', created_at: '2026-12-28T00:00:00Z',
  }]),
  mountSkill: vi.fn(), unmountSkill: vi.fn(),
  listSkillMarket: vi.fn().mockResolvedValue([{
    id: 'market-1', slug: 'requirement-review', name: 'Requirement Review', publisher: 'Litmus',
    description: 'Market description', permissions: ['cases:read'], latest_version: 2,
    created_at: '2026-12-28T00:00:00Z', updated_at: '2026-12-28T00:00:00Z',
  }]),
  getSkillMarketEntry: vi.fn(), getSkillMarketVersion: vi.fn(), installSkillMarketEntry: vi.fn(),
}))

const slotComponent = defineComponent({
  setup: (_, { slots }) => () => h('div', slots.default?.()),
})

const tabPane = defineComponent({
  props: { label: { type: String, required: true } },
  setup: (props, { slots }) => () => h('section', [h('h2', props.label), slots.default?.()]),
})

const tableComponent = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  setup: (props, { slots }) => () => h('div', [
    slots.default?.(),
    ...props.data.map((row) => {
      const record = row as Record<string, string>
      return h('div', `${record.agent_name ?? ''} ${record.skill_name ?? ''} ${record.skill_id ?? ''}`)
    }),
  ]),
})

describe('SkillsView', () => {
  beforeEach(() => vi.clearAllMocks())

  it('renders stable IDs and all three functional tabs with real API data', async () => {
    const wrapper = shallowMount(SkillsView, {
      global: {
        stubs: {
          'el-tabs': slotComponent,
          'el-tab-pane': tabPane,
          'el-card': slotComponent,
          'el-button': defineComponent({
            setup: (_, { slots }) => () => h('button', slots.default?.()),
          }),
          'el-tag': slotComponent,
          'el-input': true,
          'el-empty': true,
          'el-alert': true,
          'el-option': true,
          'el-select': true,
          'el-table': tableComponent,
          'el-table-column': defineComponent({
            props: { label: { type: String, default: '' } },
            setup: (props) => () => h('div', props.label),
          }),
          'el-dialog': defineComponent({
            setup: (_, { slots }) => () => h('div', [slots.default?.(), slots.footer?.()]),
          }),
          'el-form': slotComponent,
          'el-form-item': slotComponent,
        },
        directives: { loading: () => undefined },
      },
    })
    await flushPromises()

    expect(wrapper.text()).toContain('我的技能包')
    expect(wrapper.text()).toContain('Skills 市场')
    expect(wrapper.text()).toContain('挂载映射')
    expect(wrapper.text()).toContain('Stable Review')
    expect(wrapper.text()).toContain('skill-stable-1')
    expect(wrapper.find('.grid.g3').exists()).toBe(true)
    expect(wrapper.find('.grid.g3 .card').text()).toContain('v2')
    expect(wrapper.find('.grid.g3 .card').text()).toContain('人工创建')
    expect(wrapper.find('.grid.g3 .card').text()).toContain('挂载 1')
    expect(wrapper.text()).toContain('从知识库提炼')
    await wrapper.findAll('.skill-tools .chip')[1]?.trigger('click')
    expect(wrapper.text()).toContain('Requirement Review')
    await wrapper.findAll('.skill-tools .chip')[2]?.trigger('click')
    expect(wrapper.text()).toContain('Mounted Agent')
  })
})
