import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import ExecutionEnvsView from './ExecutionEnvsView.vue'
import { archiveTestEnv, getTestEnvUsage } from '@/api/execution-envs'

vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: 'project-1' } }) }))
vi.mock('@/stores/projects', () => ({
  useProjectsStore: () => ({ current: { id: 'project-1' }, canWritePlans: true }),
}))
vi.mock('@/api/execution-envs', () => ({
  listTestEnvs: vi.fn().mockResolvedValue([{ id: 'env-stable-1', name: 'Staging', type: 'ssh', host: '10.0.0.8', port: 22, username: 'tester', status: 'ready', executor_type: 'ssh', archived: false }]),
  createTestEnv: vi.fn(), updateTestEnv: vi.fn(),
  archiveTestEnv: vi.fn().mockResolvedValue({ id: 'env-stable-1', archived: true }),
  getTestEnvUsage: vi.fn().mockResolvedValue({ env_id: 'env-stable-1', agent_ids: ['agent-1'], plan_ids: ['plan-1'], can_archive: true }),
}))

const slot = defineComponent({ setup: (_, { slots }) => () => h('div', slots.default?.()) })
const button = defineComponent({
  props: { dataTest: { type: String, default: '' } }, emits: ['click'],
  setup: (props, { slots, emit }) => () => h('button', { 'data-test': props.dataTest, onClick: () => emit('click') }, slots.default?.()),
})

function mountView() {
  return shallowMount(ExecutionEnvsView, {
    global: {
      stubs: {
        'el-card': slot, 'el-button': button, 'el-tag': slot, 'el-table': slot,
        'el-table-column': defineComponent({ props: { label: { type: String, default: '' } }, setup: (props, { slots }) => () => h('div', [props.label, slots.default?.({ row: { id: 'env-stable-1', name: 'Staging', type: 'ssh', host: '10.0.0.8', port: 22, username: 'tester', status: 'ready', executor_type: 'ssh', archived: false } })]) }),
        'el-dialog': defineComponent({ setup: (_, { slots }) => () => h('div', [slots.default?.(), slots.footer?.()]) }),
        'el-form': slot, 'el-form-item': slot, 'el-input': true, 'el-input-number': true,
        'el-select': true, 'el-option': true, 'el-switch': true, 'el-empty': true, 'el-alert': slot,
        'el-descriptions': slot, 'el-descriptions-item': slot,
      },
      directives: { loading: () => undefined },
    },
  })
}

describe('ExecutionEnvsView', () => {
  beforeEach(() => vi.clearAllMocks())

  it('renders archived metadata and real Agent/Plan usage', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.text()).toContain('Staging')
    expect(wrapper.text()).toContain('env-stable-1')
    expect(wrapper.text()).toContain('SSH')
    await wrapper.find('[data-test="env-usage"]').trigger('click')
    await flushPromises()
    expect(getTestEnvUsage).toHaveBeenCalledWith('env-stable-1')
    expect(wrapper.text()).toContain('agent-1')
    expect(wrapper.text()).toContain('plan-1')
  })

  it('archives without deleting history', async () => {
    const wrapper = mountView()
    await flushPromises()
    await wrapper.find('[data-test="archive-env"]').trigger('click')
    expect(archiveTestEnv).toHaveBeenCalledWith('env-stable-1', { archived: true })
  })
})
