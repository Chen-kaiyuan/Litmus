import { beforeEach, describe, expect, it, vi } from 'vitest'
import { request } from './http'
import {
  getEvaluationRun,
  getEvaluationSet,
  importEvaluationRuns,
  listEvaluationSets,
  previewEvaluation,
  publishEvaluationSet,
  runEvaluation,
} from './evaluations'

vi.mock('./http', () => ({ request: vi.fn() }))

describe('evaluations API', () => {
  beforeEach(() => vi.mocked(request).mockReset())

  it('uses the generated eval-set paths and immutable versions', async () => {
    vi.mocked(request).mockResolvedValue([])
    await listEvaluationSets('p1', 'release', 'run_records')
    expect(request).toHaveBeenCalledWith('GET', '/projects/p1/eval-sets?search=release&source=run_records')
    await getEvaluationSet('set1', 2)
    expect(request).toHaveBeenCalledWith('GET', '/eval-sets/set1?version=2')
    await publishEvaluationSet('set1')
    expect(request).toHaveBeenCalledWith('POST', '/eval-sets/set1/versions')
  })

  it('supports preview, online sampling, real runs and evidence results', async () => {
    vi.mocked(request).mockResolvedValue({})
    await previewEvaluation({ source: 'free_text', text: 'login\nempty token' })
    expect(request).toHaveBeenCalledWith('POST', '/evaluations/preview', { body: { source: 'free_text', text: 'login\nempty token' } })
    await importEvaluationRuns({ project_id: '7543322884657254400', name: 'sample', filter: { project_id: '7543322884657254400', sample_rate: 0.2, sample_seed: 's' } })
    expect(request).toHaveBeenCalledWith('POST', '/evaluations/import-runs', { body: { project_id: '7543322884657254400', name: 'sample', filter: { project_id: '7543322884657254400', sample_rate: 0.2, sample_seed: 's' } } })
    await runEvaluation('set1', { agent_id: '7543322884657254401', agent_version: 1, judge_model_id: '7543322884657254402', bindings: { '7543322884657254403': '7543322884657254404' } })
    expect(request).toHaveBeenCalledWith('POST', '/eval-sets/set1/runs', { body: { agent_id: '7543322884657254401', agent_version: 1, judge_model_id: '7543322884657254402', bindings: { '7543322884657254403': '7543322884657254404' } } })
    await getEvaluationRun('run1')
    expect(request).toHaveBeenCalledWith('GET', '/eval-runs/run1')
  })
})
