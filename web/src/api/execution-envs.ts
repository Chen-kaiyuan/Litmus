import { request } from './http'
import { unwrapItems, type ListEnvelope } from './list'

export interface ExecutionEnv {
  id: string
  project_id?: string
  name: string
  type: 'ssh' | 'winrm' | 'browser' | 'mobile' | 'http'
  host: string
  port: number
  username: string
  status: 'ready' | 'offline' | 'error' | 'maintenance'
  executor_type: string
  capabilities?: Record<string, unknown>
  vault_ref?: string
  network?: string[]
  archived: boolean
  created_at?: string
  updated_at?: string
}

export interface ExecutionEnvInput {
  name: string
  type: ExecutionEnv['type']
  host: string
  port: number
  username: string
  status: ExecutionEnv['status']
  executor_type: string
  capabilities?: Record<string, unknown>
  vault_ref?: string
  network?: string[]
}

export interface ExecutionEnvUsage {
  env_id: string
  agent_ids: Array<string | number>
  plan_ids: Array<string | number>
  can_archive: boolean
}

export async function listTestEnvs(projectId: string, includeArchived = true): Promise<ExecutionEnv[]> {
  const response = await request<ListEnvelope<ExecutionEnv>>('GET', `/projects/${projectId}/test-envs?include_archived=${includeArchived}`)
  return unwrapItems(response)
}

export function createTestEnv(projectId: string, body: ExecutionEnvInput): Promise<ExecutionEnv> {
  return request('POST', `/projects/${projectId}/test-envs`, { body })
}

export function updateTestEnv(envId: string, body: ExecutionEnvInput): Promise<ExecutionEnv> {
  return request('PUT', `/test-envs/${envId}`, { body })
}

export function archiveTestEnv(envId: string, body: { archived: boolean }): Promise<ExecutionEnv> {
  return request('POST', `/test-envs/${envId}/archive`, { body })
}

export function getTestEnvUsage(envId: string): Promise<ExecutionEnvUsage> {
  return request('GET', `/test-envs/${envId}/usage`)
}
