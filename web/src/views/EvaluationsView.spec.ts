import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import EvaluationsView from './EvaluationsView.vue'
import { getEvaluationSet, listEvaluationSetVersions } from '@/api/evaluations'

vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: '1' } }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: '1' }, canWriteCases: true }) }))
vi.mock('@/api/agents', () => ({ listAgentCatalog: vi.fn().mockResolvedValue([{ id: '2', name: 'Reviewer', latest_version: 1 }]) }))

const rubric = {
  pass_threshold: 60,
  dimensions: [
    { key: 'functional_completion', name: '功能完成度', weight: 35, description: '', prompt: '' },
    { key: 'software_engineering', name: '软件工程', weight: 25, description: '', prompt: '' },
    { key: 'test_design', name: '测试设计', weight: 25, description: '', prompt: '' },
    { key: 'context_understanding', name: '上下文理解', weight: 15, description: '', prompt: '' },
  ],
  assertions: [],
}
const setView = {
  set: { id: '9', project_id: '1', name: 'Release Evaluation', source: 'run_records' as const, current_version: 1, rubric_json: '{}', created_by: '1' },
  rubric,
  items: [{ id: '10', eval_set_id: '9', version: 0, ordinal: 0, fingerprint: 'fp', query: 'login', expected: 'token', source_type: 'run_records', source_run_id: '20' }],
}
vi.mock('@/api/evaluations', () => ({
  listEvaluationSets: vi.fn().mockResolvedValue([]),
  createEvaluationSet: vi.fn(), updateEvaluationSet: vi.fn(),
  getEvaluationSet: vi.fn(),
  listEvaluationSetVersions: vi.fn().mockResolvedValue([{ version: 1, item_count: 1 }]),
  publishEvaluationSet: vi.fn(), previewEvaluation: vi.fn(), importEvaluationRuns: vi.fn(),
  runEvaluation: vi.fn(), listEvaluationRuns: vi.fn().mockResolvedValue([]), getEvaluationRun: vi.fn(),
}))

const slotComponent = defineComponent({ setup: (_, { slots }) => () => h('div', [slots.header?.(), slots.default?.()]) })
const tabPane = defineComponent({
  props: { label: { type: String, required: true } },
  setup: (props, { slots }) => () => h('section', [h('h2', props.label), slots.default?.()]),
})
const table = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  emits: ['row-click'],
  setup: (props, { slots, emit }) => () => h('div', [slots.default?.(), ...props.data.map((row, index) => h('button', {
    class: index === 0 ? 'eval-set-row' : '', onClick: () => emit('row-click', row),
  }, 'open'))]),
})

describe('EvaluationsView', () => {
  beforeEach(async () => {
    vi.clearAllMocks()
    const api = await import('@/api/evaluations')
    vi.mocked(api.listEvaluationSets).mockResolvedValue([setView.set])
    vi.mocked(api.getEvaluationSet).mockResolvedValue(setView)
    vi.mocked(api.listEvaluationRuns).mockResolvedValue([])
  })

  it('opens a real set and exposes all six functional tabs and four rubric dimensions', async () => {
    const wrapper = shallowMount(EvaluationsView, { global: { stubs: {
      'el-tabs': slotComponent, 'el-tab-pane': tabPane, 'el-card': slotComponent,
      'el-table': table, 'el-table-column': defineComponent({ setup: () => () => h('div') }),
      'el-row': slotComponent, 'el-col': slotComponent, 'el-form': slotComponent, 'el-form-item': slotComponent,
      'el-button': defineComponent({ setup: (_, { slots }) => () => h('button', slots.default?.()) }),
      'el-input': true, 'el-select': true, 'el-option': true, 'el-tag': true, 'el-empty': true,
      'el-alert': true, 'el-divider': true, 'el-upload': true, 'el-input-number': true,
      'el-radio-group': slotComponent, 'el-radio-button': true, 'el-date-picker': true,
    }, directives: { loading: () => undefined } } })
    await flushPromises()
    await wrapper.find('.eval-set-row').trigger('click')
    await flushPromises()
    expect(getEvaluationSet).toHaveBeenCalledWith('9')
    expect(listEvaluationSetVersions).toHaveBeenCalledWith('9')
    for (const label of ['数据', '版本', '编辑', '规则', '合成', '运行']) expect(wrapper.text()).toContain(label)
    for (const label of ['功能完成度', '软件工程', '测试设计', '上下文理解']) expect(wrapper.text()).toContain(label)
    expect(wrapper.text()).toContain('Release Evaluation')
  })
})
