import { request } from './http'
import type { components } from './schema'
import { unwrapItems, type ListEnvelope } from './list'

export type IterationTask = components['schemas']['IterationTask']
export type IterationRound = components['schemas']['IterationRound']
export type IterationResult = components['schemas']['IterationResult']
export type IterationTaskView = components['schemas']['IterationTaskView']
export type IterationRoundView = components['schemas']['IterationRoundView']
export type CreateIterationTaskInput = components['schemas']['CreateIterationTaskInput']
export type RunIterationRoundInput = components['schemas']['RunIterationRoundInput']

export async function listIterationTasks(projectId: string, agentId = '', status = ''): Promise<IterationTask[]> {
  const params = new URLSearchParams()
  if (agentId) params.set('agent_id', agentId)
  if (status) params.set('status', status)
  const suffix = params.size ? `?${params}` : ''
  const response = await request<ListEnvelope<IterationTask>>('GET', `/projects/${projectId}/iteration-tasks${suffix}`)
  return unwrapItems(response)
}

export function createIterationTask(projectId: string, body: CreateIterationTaskInput): Promise<IterationTask> {
  return request('POST', `/projects/${projectId}/iteration-tasks`, { body })
}

export function getIterationTask(taskId: string): Promise<IterationTaskView> {
  return request('GET', `/iteration-tasks/${taskId}`)
}

export function runIterationRound(taskId: string, body: RunIterationRoundInput): Promise<IterationRoundView> {
  return request('POST', `/iteration-tasks/${taskId}/rounds`, { body })
}

export function getIterationRound(taskId: string, roundId: string): Promise<IterationRoundView> {
  return request('GET', `/iteration-tasks/${taskId}/rounds/${roundId}`)
}

export function checkIterationDrift(taskId: string, inputArtifacts: string): Promise<IterationTask> {
  return request('POST', `/iteration-tasks/${taskId}/drift`, { body: { input_artifacts: inputArtifacts } })
}

export function applyIterationRound(taskId: string, roundId: string): Promise<components['schemas']['AgentVersionInfo']> {
  return request('POST', `/iteration-tasks/${taskId}/rounds/${roundId}/apply`, {})
}
