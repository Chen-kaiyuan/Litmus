import { request } from './http'
import type { components } from './schema'

export type WatchPlan = components['schemas']['WatchPlan']
export type WatchRun = components['schemas']['WatchRun']
export type WatchPlanInput = components['schemas']['WatchPlanInput']
export type WatchTriggerInput = components['schemas']['WatchTriggerInput']
export type WatchCompleteInput = components['schemas']['WatchCompleteInput']
export type WatchAdvanceInput = components['schemas']['WatchAdvanceInput']

export function listWatchPlans(projectId: string, agentId = '', status = ''): Promise<WatchPlan[]> {
  const params = new URLSearchParams()
  if (agentId) params.set('agent_id', agentId)
  if (status) params.set('status', status)
  const suffix = params.size ? `?${params}` : ''
  return request('GET', `/projects/${projectId}/watch-plans${suffix}`)
}
export function createWatchPlan(projectId: string, body: WatchPlanInput): Promise<WatchPlan> {
  return request('POST', `/projects/${projectId}/watch-plans`, { body })
}
export function updateWatchPlan(id: string, body: WatchPlanInput): Promise<WatchPlan> {
  return request('PATCH', `/watch-plans/${id}`, { body })
}
export function deleteWatchPlan(id: string): Promise<void> {
  return request('DELETE', `/watch-plans/${id}`)
}
export function setWatchPlanEnabled(id: string, enabled: boolean): Promise<void> {
  return request('POST', `/watch-plans/${id}/enabled`, { body: { enabled } })
}
export function triggerWatchPlan(id: string, body: WatchTriggerInput): Promise<WatchRun> {
  return request('POST', `/watch-plans/${id}/trigger`, { body })
}
export function startNextWatchRun(id: string): Promise<void> {
  return request('POST', `/watch-plans/${id}/start-next`)
}
export function listWatchRuns(planId: string, status = '', limit = 50): Promise<WatchRun[]> {
  const params = new URLSearchParams()
  if (status) params.set('status', status)
  params.set('limit', String(limit))
  return request('GET', `/watch-plans/${planId}/runs?${params}`)
}
export function completeWatchRun(id: string, body: WatchCompleteInput): Promise<WatchRun> {
  return request('POST', `/watch-runs/${id}/complete`, { body })
}
export function advanceWatchRun(id: string, body: WatchAdvanceInput): Promise<WatchRun> {
  return request('POST', `/watch-runs/${id}/advance`, { body })
}
export function cancelWatchRun(id: string): Promise<void> {
  return request('POST', `/watch-runs/${id}/cancel`)
}
export function appendWatchRunEvidence(id: string, evidence: Record<string, unknown>): Promise<void> {
  return request('POST', `/watch-runs/${id}/evidence`, { body: { evidence } })
}
