import { flushPromises, mount } from '@vue/test-utils'
import ElementPlus from 'element-plus'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import EvaluationsView from './EvaluationsView.vue'
import { getEvaluationRun, getEvaluationSet, listEvaluationRuns } from '@/api/evaluations'

const api = vi.hoisted(() => ({
  listEvaluationSets: vi.fn(), createEvaluationSet: vi.fn(), updateEvaluationSet: vi.fn(),
  getEvaluationSet: vi.fn(), listEvaluationSetVersions: vi.fn(), publishEvaluationSet: vi.fn(),
  previewEvaluation: vi.fn(), importEvaluationRuns: vi.fn(), runEvaluation: vi.fn(),
  listEvaluationRuns: vi.fn(), getEvaluationRun: vi.fn(),
}))
vi.mock('@/api/evaluations', () => api)
vi.mock('@/api/agents', () => ({ listAgentCatalog: vi.fn().mockResolvedValue([{ id: '2', name: 'Case Designer', current_version: 3 }]) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: '1' } }), useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: '1' }, canWriteCases: true }) }))
vi.mock('@/api/http', () => ({ errorMessage: (error: unknown) => error instanceof Error ? error.message : '请求失败' }))

const rubric = { pass_threshold: 60, dimensions: [
  { key: 'functional_completion', name: '功能完成度', weight: 35, description: '完成需求', prompt: '检查完成度' },
  { key: 'software_engineering', name: '软件工程', weight: 25, description: '', prompt: '' },
  { key: 'test_design', name: '测试设计', weight: 25, description: '', prompt: '' },
  { key: 'context_understanding', name: '上下文理解', weight: 15, description: '', prompt: '' },
], assertions: [] }
const set = { id: '9', project_id: '1', name: '用例设计评测集', source: 'run_records' as const, current_version: 2, item_count: 1, updated_at: '2026-12-18', description: '历史会话 1 · 人工标注', rubric_json: '{}', created_by: '1' }
const setView = { set, rubric, items: [{ id: '10', eval_set_id: '9', version: 0, ordinal: 0, fingerprint: 'fp', query: 'login', expected: 'token', source_type: 'run_records', source_run_id: '20' }] }
const run = { id: 'run-1', eval_set_id: '9', agent_id: '2', agent_version: 3, eval_set_version: 2, status: 'succeeded', score: 91, passed_count: 1, scored_count: 1, system_error_count: 0 }
const runView = { run, bindings: [], results: [{ result: { id: 'r1', eval_run_id: 'run-1', eval_item_id: '10', score: 91, passed: true, reason: '覆盖完整', status: 'scored' }, dimensions: [{ key: 'functional_completion', name: '功能完成度', weight: 35, score: 91, reason: '覆盖完整', evidence: [] }] }] }

describe('EvaluationsView prototype parity', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    api.listEvaluationSets.mockResolvedValue([set])
    api.getEvaluationSet.mockResolvedValue(setView)
    api.listEvaluationSetVersions.mockResolvedValue([{ version: 2, item_count: 1 }])
    api.listEvaluationRuns.mockResolvedValue([run])
    api.getEvaluationRun.mockResolvedValue(runView)
  })
  async function mountView() {
    const wrapper = mount(EvaluationsView, { global: { plugins: [ElementPlus] }, attachTo: document.body })
    await flushPromises()
    return wrapper
  }

  it('renders native dataset cards, Rubric and real task tables', async () => {
    const wrapper = await mountView()
    expect(wrapper.get('.page-h h1').text()).toBe('评测中心')
    expect(wrapper.findAll('.grid.g3 > .card.dataset-card')).toHaveLength(1)
    expect(wrapper.get('.dataset-card b').text()).toBe('用例设计评测集')
    expect(wrapper.get('.dataset-card').text()).toContain('输入：历史会话 1')
    expect(wrapper.get('.dataset-card').text()).toContain('期望：人工标注')
    expect(wrapper.get('.rubric-table').text()).toContain('功能完成度 / 软件工程 / 测试设计 / 上下文理解')
    expect(wrapper.get('.rubric-table').text()).toContain('Case Designer')
    expect(wrapper.get('.evaluation-tasks').text()).toContain('run-1')
    expect(wrapper.get('.evaluation-tasks').text()).toContain('91')
    expect(wrapper.get('.evaluation-tasks').text()).toContain('1/1')
    expect(listEvaluationRuns).toHaveBeenCalledWith('9')
    wrapper.unmount()
  })

  it('opens four real source choices, dataset items and per-item results', async () => {
    const wrapper = await mountView()
    await wrapper.get('[data-test="new-dataset"]').trigger('click')
    await flushPromises()
    for (const text of ['上传文件', '粘贴 JSON', 'AI 生成', '从 Session 导入']) expect(document.body.textContent).toContain(text)
    await wrapper.get('.dataset-card').trigger('click')
    await flushPromises()
    expect(getEvaluationSet).toHaveBeenCalledWith('9')
    expect(document.body.textContent).toContain('login')
    expect(document.body.textContent).toContain('token')
    await wrapper.get('.evaluation-tasks tbody tr').trigger('click')
    await flushPromises()
    expect(getEvaluationRun).toHaveBeenCalledWith('run-1')
    expect(document.body.textContent).toContain('覆盖完整')
    expect(document.body.textContent).toContain('功能完成度')
    wrapper.unmount()
  })
})
