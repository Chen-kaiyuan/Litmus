import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import type { CaseInfo } from '@/api/types'

vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: '1' }, path: '/projects/1/cases' }), useRouter: () => ({ push: vi.fn(), replace: vi.fn() }) }))
vi.mock('vue-i18n', async (importOriginal) => ({ ...await importOriginal<typeof import('vue-i18n')>(), useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/api/litmus', () => ({
  listCaseModules: vi.fn().mockResolvedValue([]),
  listCases: vi.fn().mockResolvedValue({ items: [{ id: '1', project_id: '1', module_id: '', case_no: 'TC-000001', title: '正式用例', precondition: '', priority: 'P1', tags: [], requirement: '', steps: [], version: 1, created_by: '1', source: 'agent', agent_session_id: '901', source_agent_id: '801', agent_run_id: '902', updated_at: '2026-01-01T00:00:00Z', created_at: '2026-01-01T00:00:00Z' } as CaseInfo], total: 1 }),
  errorMessage: (err: unknown) => String(err),
}))
vi.mock('@/stores/caseModules', () => ({ useCaseModulesStore: () => ({ modules: [], fetchModules: vi.fn(), createModule: vi.fn(), updateModule: vi.fn(), deleteModule: vi.fn() }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: '1', code: 'LITMUS' }, currentLoading: false, fetchCurrent: vi.fn().mockResolvedValue(undefined), canWriteCases: true, canDeleteCases: true }) }))
vi.mock('@/components/ModuleTreePanel.vue', () => ({ default: defineComponent({ template: '<div class="case-module-tree" />' }) }))
vi.mock('@/components/CaseModuleDialog.vue', () => ({ default: defineComponent({ template: '<div />' }) }))
vi.mock('@/components/CaseEditorDrawer.vue', () => ({ default: defineComponent({ template: '<div />' }) }))
vi.mock('@/components/CaseVersionDrawer.vue', () => ({ default: defineComponent({ template: '<div />' }) }))

import CasesView from './CasesView.vue'

describe('CasesView prototype', () => {
  beforeEach(() => setActivePinia(createPinia()))
  it('renders formal approved cases and links agent provenance to the source session', async () => {
    const wrapper = mount(CasesView, { global: {
      stubs: {
        'el-icon': true,
        'el-table': { props: ['data'], template: '<div><slot /></div>' },
        'el-table-column': {
          props: ['prop', 'label'],
          setup: () => ({ sampleRow: { id: '1', case_no: 'TC-000001', title: '正式用例', priority: 'P1', source: 'agent', agent_session_id: '901', updated_at: '2026-01-01T00:00:00Z' } }),
          template: '<div><template v-if="prop">{{ sampleRow[prop] }}</template><slot :row="sampleRow" /></div>',
        },
      },
      directives: { loading: {} },
    } })
    await flushPromises()
    expect(wrapper.find('.case-module-tree').exists()).toBe(true)
    expect(wrapper.text()).toContain('TC-000001')
    expect(wrapper.text()).toContain('Agent')
    const replay = wrapper.find('a[href="/projects/1/agent-sessions/901"]')
    expect(replay.exists()).toBe(true)
    expect(replay.text()).toContain('来源会话')
  })
})
