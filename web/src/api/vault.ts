import { request } from './http'

type ApiOptions = { method?: string; body?: unknown }
function apiFetch<T>(path: string, options: ApiOptions = {}): Promise<T> {
  return request<T>(options.method || 'GET', path, { body: options.body })
}

export interface VaultSecret {
  id: string
  project_id: string
  name: string
  type: 'bearer' | 'api_key' | 'header' | 'basic'
  scope: 'private' | 'shared'
  description?: string
  target_url_patterns: string[]
  masked_value: string
  header_name: string
  version: number
  status: string
  created_by: string
  rotation_interval_days: number
  next_rotation_at?: string
  rotation_due: boolean
  last_rotated_at?: string
  created_at: string
  updated_at: string
}

export interface VaultSecretInput {
  name: string
  type: VaultSecret['type']
  scope: VaultSecret['scope']
  description: string
  target_url_patterns: string[]
  value: string
  header_name: string
  rotation_interval_days: number
}

export interface VaultInjectionResult {
  secret_id: string
  version: number
  allowed: boolean
  header_name: string
}

export interface Worker {
  id: string
  project_id: string
  name: string
  registration_token?: string
  enabled: boolean
  status: string
  hostname: string
  version: string
  environment_info: Record<string, string>
  capabilities: string[]
  running_tasks: number
  waiting_tasks: number
  labels: string[]
  agent_ids: string[]
  upgrade_status: string
  upgrade_target_version: string
  callback_url: string
  last_heartbeat_at?: string
  created_by: string
  created_at: string
  updated_at: string
}

export interface WorkerInput {
  name: string
  labels: string[]
  agent_ids: string[]
}

export interface SecurityAudit {
  id: string
  project_id: string
  actor_user_id?: string
  action: string
  resource_type: string
  resource_id?: string
  request_id: string
  details: Record<string, unknown>
  created_at: string
}

export function listVaultSecrets(projectId: string): Promise<VaultSecret[]> {
  return apiFetch<VaultSecret[]>(`/projects/${projectId}/vault/secrets`)
}

export function createVaultSecret(projectId: string, input: VaultSecretInput): Promise<VaultSecret> {
  return apiFetch<VaultSecret>(`/projects/${projectId}/vault/secrets`, { method: 'POST', body: input })
}

export function updateVaultSecret(id: string, input: Pick<VaultSecretInput, 'name' | 'description' | 'target_url_patterns' | 'rotation_interval_days'>): Promise<VaultSecret> {
  return apiFetch<VaultSecret>(`/vault/secrets/${id}`, { method: 'PATCH', body: input })
}

export function deleteVaultSecret(id: string): Promise<void> {
  return apiFetch<void>(`/vault/secrets/${id}`, { method: 'DELETE' })
}

export function rotateVaultSecret(id: string, value: string): Promise<VaultSecret> {
  return apiFetch<VaultSecret>(`/vault/secrets/${id}/rotate`, { method: 'POST', body: { value } })
}

export function setVaultGrant(id: string, userId: string, granted: boolean): Promise<VaultSecret> {
  return apiFetch<VaultSecret>(`/vault/secrets/${id}/grant`, { method: granted ? 'PUT' : 'DELETE', body: { user_id: userId } })
}

export function injectVaultSecret(id: string, input: { target_url: string; method: string; headers?: Record<string, string>; body?: string }): Promise<VaultInjectionResult> {
  return apiFetch<VaultInjectionResult>(`/vault/secrets/${id}/inject`, { method: 'POST', body: input })
}

export function listWorkers(projectId: string): Promise<Worker[]> {
  return apiFetch<Worker[]>(`/projects/${projectId}/workers`)
}

export function createWorker(projectId: string, input: WorkerInput): Promise<Worker> {
  return apiFetch<Worker>(`/projects/${projectId}/workers`, { method: 'POST', body: input })
}

export function setWorkerEnabled(id: string, enabled: boolean): Promise<Worker> {
  return apiFetch<Worker>(`/workers/${id}`, { method: 'PATCH', body: { enabled } })
}

export function upgradeWorker(id: string, targetVersion: string): Promise<Worker> {
  return apiFetch<Worker>(`/workers/${id}/upgrade`, { method: 'POST', body: { target_version: targetVersion } })
}

export function rotateWorkerToken(id: string): Promise<Worker> {
  return apiFetch<Worker>(`/workers/${id}/rotate-token`, { method: 'POST', body: {} })
}

export function listSecurityAudits(projectId: string, filters: { resource_type?: string; resource_id?: string } = {}): Promise<SecurityAudit[]> {
  const query = new URLSearchParams()
  if (filters.resource_type) query.set('resource_type', filters.resource_type)
  if (filters.resource_id) query.set('resource_id', filters.resource_id)
  query.set('limit', '200')
  return apiFetch<SecurityAudit[]>(`/projects/${projectId}/security-audits?${query.toString()}`)
}
