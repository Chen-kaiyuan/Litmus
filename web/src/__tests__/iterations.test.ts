import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import ElementPlus from 'element-plus'
import { createPinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import IterationView from '../views/IterationView.vue'

const mocks = vi.hoisted(() => ({
  request: vi.fn(),
  listTasks: vi.fn(),
  getTask: vi.fn(),
  getRound: vi.fn(),
  createTask: vi.fn(),
  runRound: vi.fn(),
  drift: vi.fn(),
  apply: vi.fn(),
}))
vi.mock('../api/http', () => ({ request: mocks.request, ApiError: class ApiError extends Error {} }))
vi.mock('../api/iterations', () => ({
  listIterationTasks: mocks.listTasks,
  getIterationTask: mocks.getTask,
  getIterationRound: mocks.getRound,
  createIterationTask: mocks.createTask,
  runIterationRound: mocks.runRound,
  checkIterationDrift: mocks.drift,
  applyIterationRound: mocks.apply,
}))
vi.mock('../api/agents', () => ({ listAgentCatalog: vi.fn().mockResolvedValue([{ id: '7', name: '生产 Agent', latest_version: 1 }]) }))
vi.mock('../api/evaluations', () => ({ listEvaluationSets: vi.fn().mockResolvedValue([{ id: '3', name: 'set' }]), listEvaluationRuns: vi.fn().mockResolvedValue([]), getEvaluationRun: vi.fn().mockResolvedValue({ bindings: [] }) }))
vi.mock('element-plus', async () => {
  const actual = await vi.importActual<typeof import('element-plus')>('element-plus')
  return { ...actual, ElMessage: { success: vi.fn(), error: vi.fn(), warning: vi.fn() }, ElMessageBox: { confirm: vi.fn() } }
})

describe('iteration API 与页面', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.request.mockResolvedValue({})
    mocks.listTasks.mockResolvedValue([])
    mocks.getTask.mockResolvedValue({ task: {}, rounds: [] })
  })

  it('列表与创建严格使用平铺任务契约和字符串 ID', async () => {
    const api = await vi.importActual<typeof import('../api/iterations')>('../api/iterations')
    await api.listIterationTasks('9007199254740993', '7', 'ready')
    expect(mocks.request.mock.calls[0][1]).toBe('/projects/9007199254740993/iteration-tasks?agent_id=7&status=ready')
    await api.createIterationTask('1', { agent_id: '7', agent_version: 1, eval_set_id: '3', eval_set_version: 1, baseline_eval_run_id: '9', judge_model_id: '11', name: 'sandbox', optimization_target: 'improve' })
    expect(mocks.request.mock.calls[1][2].body.agent_id).toBe('7')
    expect(mocks.request.mock.calls[1][2].body.baseline_eval_run_id).toBe('9')
  })

  it('运行、漂移、人工应用是不同端点，应用是唯一生产写入', async () => {
    const api = await vi.importActual<typeof import('../api/iterations')>('../api/iterations')
    await api.runIterationRound('5', { candidate_prompt: 'candidate', candidate_config: { model_id: '9007199254740993' } })
    await api.checkIterationDrift('5', '{"doc":"v2"}')
    await api.applyIterationRound('5', '13')
    expect(mocks.request.mock.calls.map(call => [call[0], call[1]])).toEqual([
      ['POST', '/iteration-tasks/5/rounds'],
      ['POST', '/iteration-tasks/5/drift'],
      ['POST', '/iteration-tasks/5/rounds/13/apply'],
    ])
    expect(mocks.request.mock.calls[0][2].body.candidate_config.model_id).toBe('9007199254740993')
  })

  it('真实默认创建表单提交后端接受的 prompt strategy', async () => {
    const { listEvaluationRuns } = await import('../api/evaluations')
    vi.mocked(listEvaluationRuns).mockResolvedValue([{ id: '9', agent_id: '7', judge_model_id: '11', status: 'succeeded', score: 90 } as never])
    mocks.createTask.mockResolvedValue({ id: '5' })
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/projects/:projectId/iterations', component: IterationView }] })
    await router.push('/projects/1/iterations')
    await router.isReady()
    const wrapper = mount(IterationView, { global: { plugins: [router, ElementPlus, createPinia()] } })
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === '新建迭代任务')?.trigger('click')
    await flushPromises()
    const selects = wrapper.findAllComponents({ name: 'ElSelect' })
    selects[1].vm.$emit('update:modelValue', '7')
    selects[2].vm.$emit('update:modelValue', '3')
    selects[2].vm.$emit('change', '3')
    await flushPromises()
    const baselineSelect = wrapper.findAllComponents({ name: 'ElSelect' })[3]
    baselineSelect.vm.$emit('update:modelValue', '9')
    const inputs = wrapper.findAllComponents({ name: 'ElInput' })
    await inputs[0].setValue('默认策略契约')
    await inputs[1].setValue('提升真实评分')
    await wrapper.findAll('button').find(button => button.text() === '创建')?.trigger('click')
    await flushPromises()
    expect(mocks.createTask).toHaveBeenCalledOnce()
    expect(mocks.createTask.mock.calls[0][1].strategy).toBe('prompt')
  })

  it('渲染五 tab、真实分数与失败报告，未评分显示空值', async () => {
    const task = { id: '5', project_id: '1', agent_id: '7', name: '改进登录', status: 'ready', optimization_target: '提升测试', input_artifacts: '{}', max_rounds: 3, token_budget: 1000, rounds_used: 1, best_round_no: 1, best_score: 88.5, judge_model_id: '11', baseline_eval_run_id: '9' }
    const round = { id: '13', iteration_task_id: '5', round_no: 1, status: 'accepted', candidate_prompt: 'sandbox', candidate_config_json: '{}', baseline_score: 80, candidate_score: 88.5, tokens_used: 100, dimension_comparison_json: '[]', diagnosis_json: '[]', report_json: '{}' }
    const result = { id: '21', iteration_round_id: '13', eval_item_id: '31', status: 'system_error', score: null, passed: null, reason: 'provider failed', output_text: '', evaluation_prompt: '', assertion_results_json: '[]', dimensions_json: '[]', evidence_json: '[]', judge_model_id: '11', judge_model_name: 'Opus' }
    const scored = { ...result, id: '22', status: 'succeeded', score: 88.5, passed: true, reason: '', output_text: '中文前缀证据内容', dimensions_json: JSON.stringify([{ key: 'context_understanding', name: '上下文理解', weight: 15, score: 88.5, quantile: 'good', reason: 'aligned', evidence: [{ source_type: 'sandbox_output', run_id: '0', session_id: '0', start: 12, end: 18, quote: '证据' }] }]), evidence_json: '[]' }
    mocks.listTasks.mockResolvedValue([task])
    mocks.getTask.mockResolvedValue({ task, rounds: [round] })
    mocks.getRound.mockResolvedValue({ round, results: [result, scored], dimension_comparison: [{ key: 'test_design', name: '测试设计', baseline: 80, candidate: 88.5, delta: 8.5, regressed: false }], diagnosis: [], report: { reason: 'real comparison' } })
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/projects/:projectId/iterations', component: IterationView }] })
    await router.push('/projects/1/iterations')
    await router.isReady()
    const wrapper = mount(IterationView, { global: { plugins: [router, ElementPlus, createPinia()] } })
    await flushPromises()
    expect(wrapper.text()).toContain('自迭代')
    for (const label of ['概览', '运行', '优化', '复盘', '设置']) expect(wrapper.text()).toContain(label)
    expect(wrapper.text()).toContain('改进登录')
    expect(wrapper.text()).not.toContain('undefined')
    await wrapper.find('tbody tr').trigger('click')
    await flushPromises()
    expect(mocks.getTask).toHaveBeenCalledWith('5')
    expect(mocks.getRound).toHaveBeenCalledWith('5', '13')
    expect(wrapper.text()).toContain('88.50')
    const tabs = wrapper.findAll('.el-tabs__item')
    await tabs.find(node => node.text() === '复盘')?.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('provider failed')
    expect(wrapper.text()).toContain('real comparison')
    const evidenceButton = wrapper.findAll('button').find(button => button.text().includes('定位证据 1'))
    await evidenceButton?.trigger('click')
    await flushPromises()
    expect(wrapper.find('mark').text()).toBe('证据')
  })
})
