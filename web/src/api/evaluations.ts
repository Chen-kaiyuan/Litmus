import { request } from './http'
import type { components } from './schema'
import { unwrapItems, type ListEnvelope } from './list'

export type EvalSet = components['schemas']['EvalSet']
export type EvalItem = components['schemas']['EvalItem']
export type EvalItemInput = components['schemas']['EvalItemInput']
export type EvalRubric = components['schemas']['EvalRubric']
export type EvalRubricDimension = components['schemas']['EvalRubricDimension']
export type EvalSetVersion = components['schemas']['EvalSetVersion']
export type EvalPreview = components['schemas']['EvalPreview']
export type EvalRunFilter = components['schemas']['EvalRunFilter']
export type RunEvaluationInput = components['schemas']['RunEvaluationInput']
export type EvalRun = components['schemas']['EvalRun']
export type EvalResult = components['schemas']['EvalResult']
export type EvalDimensionResult = components['schemas']['EvalDimensionResult']
export type EvalRunBinding = components['schemas']['EvalRunBinding']

export interface EvalSetView {
  set: EvalSet
  items?: EvalItem[]
  rubric: EvalRubric
}

export interface EvalResultView {
  result: EvalResult & { revision_feedback?: string }
  dimensions?: EvalDimensionResult[]
}

export interface EvalRunView {
  run: EvalRun & {
    scored_count?: number
    system_error_count?: number
    passed_count?: number
    score?: number | null
    pass_rate?: number | null
    next_agent_unlocked?: boolean
  }
  results: EvalResultView[]
  bindings: EvalRunBinding[]
}

export async function listEvaluationSets(projectId: string, search = '', source = ''): Promise<EvalSet[]> {
  const params = new URLSearchParams()
  if (search) params.set('search', search)
  if (source) params.set('source', source)
  const suffix = params.size ? `?${params.toString()}` : ''
  const response = await request<ListEnvelope<EvalSet>>('GET', `/projects/${projectId}/eval-sets${suffix}`)
  return unwrapItems(response)
}

export function createEvaluationSet(projectId: string, body: Record<string, unknown>): Promise<EvalSetView> {
  return request('POST', `/projects/${projectId}/eval-sets`, { body })
}

export function getEvaluationSet(setId: string, version?: number): Promise<EvalSetView> {
  const suffix = version ? `?version=${version}` : ''
  return request('GET', `/eval-sets/${setId}${suffix}`)
}

export function updateEvaluationSet(setId: string, body: Record<string, unknown>): Promise<EvalSetView> {
  return request('PATCH', `/eval-sets/${setId}`, { body })
}

export function listEvaluationSetVersions(setId: string): Promise<EvalSetVersion[]> {
  return request('GET', `/eval-sets/${setId}/versions`)
}

export function publishEvaluationSet(setId: string): Promise<EvalSetVersion> {
  return request('POST', `/eval-sets/${setId}/versions`)
}

export function previewEvaluation(body: Record<string, unknown>): Promise<EvalPreview> {
  return request('POST', '/evaluations/preview', { body })
}

export function importEvaluationRuns(body: Record<string, unknown>): Promise<EvalSetView> {
  return request('POST', '/evaluations/import-runs', { body })
}

export function importEvaluationCases(body: Record<string, unknown>): Promise<EvalSetView> {
  return request('POST', '/evaluations/import-cases', { body })
}

export function runEvaluation(setId: string, body: RunEvaluationInput): Promise<EvalRunView> {
  return request('POST', `/eval-sets/${setId}/runs`, { body })
}

export function listEvaluationRuns(setId: string): Promise<EvalRun[]> {
  return request('GET', `/eval-sets/${setId}/runs`)
}

export function getEvaluationRun(runId: string): Promise<EvalRunView> {
  return request('GET', `/eval-runs/${runId}`)
}
