import { flushPromises, mount } from '@vue/test-utils'
import ElementPlus from 'element-plus'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import IterationView from './IterationView.vue'

const api = vi.hoisted(() => ({ listIterationTasks: vi.fn(), getIterationTask: vi.fn(), getIterationRound: vi.fn(), createIterationTask: vi.fn(), runIterationRound: vi.fn(), applyIterationRound: vi.fn(), checkIterationDrift: vi.fn() }))
vi.mock('@/api/iterations', () => api)
vi.mock('@/api/agents', () => ({ listAgentCatalog: vi.fn().mockResolvedValue([{ id: '2', name: 'Case Designer', current_version: 3 }]) }))
vi.mock('@/api/evaluations', () => ({ listEvaluationSets: vi.fn().mockResolvedValue([{ id: '9', name: '用例设计评测集', current_version: 2 }]), listEvaluationRuns: vi.fn().mockResolvedValue([]), getEvaluationRun: vi.fn().mockResolvedValue({ run: { id: 'base', score: 72.4 }, bindings: [], results: [] }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { projectId: '1' }, query: {} }), useRouter: () => ({ push: vi.fn(), back: vi.fn() }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ current: { id: '1' }, canWriteCases: true }) }))

const task = { id: 'it-07', name: '自迭代任务 IT-07', project_id: '1', agent_id: '2', eval_set_id: '9', baseline_eval_run_id: 'base', optimization_target: '定向优化边界覆盖', status: 'ready', token_budget: 100000, tokens_used: 17000, max_rounds: 3, input_artifacts: '{}', low_score_threshold: 70, drift_detected: false }
const rounds = [
  { id: 'r1', round_no: 1, status: 'accepted', baseline_score: 72.4, candidate_score: 76.8, candidate_prompt: '第一版候选', tokens_used: 8000 },
  { id: 'r2', round_no: 2, status: 'accepted', baseline_score: 72.4, candidate_score: 78.1, candidate_prompt: '+ 边界清单：时间、金额、并发幂等', candidate_config_json: '{"max_steps":12}', tokens_used: 9000 },
]
const roundView = { round: rounds[1], dimension_comparison: [
  { key: 'coverage', name: '需求覆盖度', baseline: 78, candidate: 86, delta: 8, regressed: false },
  { key: 'steps', name: '步骤可执行', baseline: 81, candidate: 83, delta: 2, regressed: false },
], diagnosis: [{ dimension: '测试设计', reason: '边界值遗漏集中在月末与金额 0.01' }], results: [
  { id: 'res1', eval_item_id: '10', status: 'scored', score: 58, passed: false, reason: '未覆盖重复入账场景', output_text: '真实候选输出', dimensions_json: JSON.stringify([{ key: 'coverage', name: '需求覆盖度', score: 61, reason: '遗漏', evidence: [] }]) },
], report: { accepted: true } }

describe('IterationView prototype parity', () => {
  beforeEach(() => { vi.clearAllMocks(); api.listIterationTasks.mockResolvedValue([task]); api.getIterationTask.mockResolvedValue({ task, rounds }); api.getIterationRound.mockResolvedValue(roundView) })
  it('renders native task header, round stepper, comparisons, diagnosis and item results', async () => {
    const wrapper = mount(IterationView, { global: { plugins: [ElementPlus] }, attachTo: document.body })
    await flushPromises()
    expect(wrapper.get('.back').text()).toContain('评测中心')
    expect(wrapper.get('.page-h h1').text()).toBe('自迭代任务 IT-07')
    expect(wrapper.get('.page-h').text()).toContain('Case Designer')
    expect(wrapper.findAll('.step > .st')).toHaveLength(4)
    expect(wrapper.findAll('.step > .st')[0]?.text()).toContain('基线')
    expect(wrapper.findAll('.step > .st')[2]?.text()).toContain('78.10')
    expect(wrapper.find('.comparison-card').text()).toContain('需求覆盖度')
    expect(wrapper.find('.comparison-card').text()).toContain('86')
    expect(wrapper.findAll('.comparison-card .bar').length).toBeGreaterThanOrEqual(4)
    expect(wrapper.get('.diagnosis-card').text()).toContain('低分诊断（LLM）')
    expect(wrapper.get('.diagnosis-card').text()).toContain('月末与金额 0.01')
    expect(wrapper.get('.diagnosis-card .diff').text()).toContain('边界清单')
    expect(wrapper.get('.diagnosis-card').text()).toContain('应用为 v4 并发布')
    expect(wrapper.get('.iteration-results').text()).toContain('未覆盖重复入账场景')
    expect(wrapper.get('.iteration-results').text()).toContain('需求覆盖度 61')
    expect(wrapper.get('.iteration-results').text()).toContain('未通过')
    expect(api.getIterationRound).toHaveBeenCalledWith('it-07', 'r2')
    wrapper.unmount()
  })
})
