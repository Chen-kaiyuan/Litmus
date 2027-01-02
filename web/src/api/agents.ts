import type { components } from './schema'
import { request } from './http'
import { unwrapItems, type ListEnvelope } from './list'

export type AgentKind = 'requirement_analyst' | 'test_designer' | 'data_builder' | 'code_reviewer' | 'security' | 'general' | 'custom'
export type ToolPolicy = 'allow' | 'deny' | 'ask'

export interface AgentCatalogItem {
  id: string
  project_id?: string
  name: string
  kind: AgentKind
  description?: string
  enabled: boolean
  current_version: number
  created_at: string
  updated_at: string
  score?: number | null
  runs_total?: number
  runs_7d?: number
  tool_count?: number
  skill_count?: number
  model_name?: string
  trend?: Array<{ date: string; runs: number }>
}

export interface AgentOverviewResponse {
  agent: AgentCatalogItem
  score?: number | null
  runs_total?: number
  runs_7d?: number
  tool_count?: number
  skill_count?: number
  model_name?: string
  trend?: Array<{ date: string; runs: number }>
}

export interface AgentMCPConfig {
  name: string
  endpoint: string
  transport?: string
  vault_ref?: string
}

export interface AgentRAGConfig {
  top_k: number
  document_ids?: Array<string | number>
}

export interface AgentVersionInfo {
  id: string
  agent_id: string
  version: number
  system_prompt: string
  model_id: string
  temperature?: number
  context_tokens: number
  max_steps: number
  max_input_tokens: number
  max_output_tokens: number
  tool_policies: Record<string, ToolPolicy>
  skill_ids: Array<string | number>
  rag: AgentRAGConfig
  mcp: AgentMCPConfig[]
  created_by?: string
  created_at?: string
}

export interface AgentDetail {
  agent: AgentCatalogItem
  version: AgentVersionInfo
}

export interface AgentConfigInput {
  name: string
  kind: AgentKind
  description: string
  system_prompt: string
  model_id: string
  temperature?: number
  context_tokens: number
  max_steps: number
  max_input_tokens: number
  max_output_tokens: number
  tool_policies: Record<string, ToolPolicy>
  skill_ids: Array<string | number>
  rag: AgentRAGConfig
  mcp: AgentMCPConfig[]
}

export type AgentDiff = components['schemas']['AgentV21DiffResponse']
export type AgentTrialResult = components['schemas']['AgentV21TrialResponse']

export async function listAgentCatalog(projectId: string, q = '', includeDisabled = true): Promise<AgentCatalogItem[]> {
  const params = new URLSearchParams({ include_disabled: String(includeDisabled) })
  if (q) params.set('q', q)
  const response = await request<ListEnvelope<AgentCatalogItem | AgentOverviewResponse>>('GET', `/projects/${projectId}/agent-catalog?${params.toString()}`)
  return unwrapItems(response).map((item) => 'agent' in item
    ? { ...item.agent, score: item.score, runs_total: item.runs_total, runs_7d: item.runs_7d, tool_count: item.tool_count, skill_count: item.skill_count, model_name: item.model_name, trend: item.trend }
    : item)
}

export function createAgent(projectId: string, body: AgentConfigInput): Promise<AgentDetail> {
  return request('POST', `/projects/${projectId}/agent-catalog`, { body })
}

export function trialAgent(projectId: string, body: AgentConfigInput): Promise<AgentTrialResult> {
  return request('POST', `/projects/${projectId}/agent-catalog/trial`, { body })
}

export function getAgentCatalog(agentId: string, version?: number): Promise<AgentDetail> {
  const suffix = version ? `?version=${version}` : ''
  return request('GET', `/agent-catalog/${agentId}${suffix}`)
}

export async function listAgentCatalogVersions(agentId: string): Promise<AgentVersionInfo[]> {
  const response = await request<ListEnvelope<AgentVersionInfo>>('GET', `/agent-catalog/${agentId}/versions`)
  return unwrapItems(response)
}

export function publishAgentVersion(agentId: string, body: AgentConfigInput): Promise<AgentDetail> {
  return request('POST', `/agent-catalog/${agentId}/versions`, { body })
}

export function rollbackAgentVersion(agentId: string, body: { version: number }): Promise<AgentDetail> {
  return request('POST', `/agent-catalog/${agentId}/rollback`, { body })
}

export function diffAgentVersions(agentId: string, from: number, to: number): Promise<AgentDiff> {
  return request('GET', `/agent-catalog/${agentId}/diff?from=${from}&to=${to}`)
}

export function setAgentEnabled(agentId: string, body: { enabled: boolean }): Promise<AgentCatalogItem> {
  return request('POST', `/agent-catalog/${agentId}/enabled`, { body })
}

export function cloneAgent(agentId: string, body: { name: string }): Promise<AgentDetail> {
  return request('POST', `/agent-catalog/${agentId}/clone`, { body })
}

export function testAgentMCP(agentId: string, body: { endpoint: string; timeout_ms?: number }): Promise<{ endpoint: string; reachable: boolean; status_code?: number }> {
  return request('POST', `/agent-catalog/${agentId}/mcp/test`, { body })
}
