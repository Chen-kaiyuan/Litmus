import { request, requestBlob } from './http'
import type { components } from './schema'

export type Agent = components['schemas']['AgentInfo']
export type AgentVersion = components['schemas']['AgentVersionInfo']
export type AgentVersionInput = components['schemas']['AgentVersionInput']
export type CreateAgentRequest = components['schemas']['CreateAgentRequest']
export type AgentSession = components['schemas']['AgentSessionInfo']
export type AgentSessionListItem = components['schemas']['AgentSessionListItem']
export type AgentSessionListResponse = components['schemas']['AgentSessionListResponse']
export type AgentSessionStatus = components['schemas']['AgentSessionStatus']
export type CreateAgentSessionRequest = components['schemas']['CreateAgentSessionRequest']
export type AgentRun = components['schemas']['RunInfo']
export type CreateAgentRunRequest = components['schemas']['CreateAgentRunRequest']
export type AgentEvent = components['schemas']['AgentEventInfo']
export type AgentEventListResponse = components['schemas']['AgentEventListResponse']
export type AgentStreamEvent = components['schemas']['AgentStreamEvent']
export type PendingAction = components['schemas']['PendingActionInfo']
export type PendingActionDecisionRequest = components['schemas']['PendingActionDecisionRequest']
export type CaseDraft = components['schemas']['CaseDraftView']
export type SessionFile = components['schemas']['SessionFileInfo']
export type SessionInstruction = components['schemas']['SessionInstructionInfo']
export type SessionInstructionListResponse = components['schemas']['SessionInstructionListResponse']
export type QueueSessionInstructionRequest = components['schemas']['QueueSessionInstructionRequest']

export interface AgentSessionListQuery {
  include_legacy?: boolean
  status?: AgentSessionStatus
  limit?: number
  offset?: number
}

function queryString(query: Record<string, string | number | boolean | undefined>): string {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined) params.set(key, String(value))
  }
  const result = params.toString()
  return result ? `?${result}` : ''
}

export function listAgents(projectId: string): Promise<Agent[]> {
  return request<Agent[]>('GET', `/projects/${projectId}/agents`)
}

export function createAgent(projectId: string, body: CreateAgentRequest): Promise<Agent> {
  return request<Agent>('POST', `/projects/${projectId}/agents`, { body })
}

export function getAgent(agentId: string): Promise<Agent> {
  return request<Agent>('GET', `/agents/${agentId}`)
}

export function listAgentVersions(agentId: string): Promise<AgentVersion[]> {
  return request<AgentVersion[]>('GET', `/agents/${agentId}/versions`)
}

export function publishAgentVersion(agentId: string, body: AgentVersionInput): Promise<AgentVersion> {
  return request<AgentVersion>('POST', `/agents/${agentId}/versions`, { body })
}

export function listAgentSessions(
  projectId: string,
  query: AgentSessionListQuery = {},
): Promise<AgentSessionListResponse> {
  return request<AgentSessionListResponse>(
    'GET',
    `/projects/${projectId}/agent-sessions${queryString({ ...query })}`,
  )
}

export function createAgentSession(projectId: string, body: CreateAgentSessionRequest): Promise<AgentSession> {
  return request<AgentSession>('POST', `/projects/${projectId}/agent-sessions`, { body })
}

export function getAgentSession(sessionId: string): Promise<AgentSession> {
  return request<AgentSession>('GET', `/agent-sessions/${sessionId}`)
}

export function createAgentRun(sessionId: string, body: CreateAgentRunRequest): Promise<AgentRun> {
  return request<AgentRun>('POST', `/agent-sessions/${sessionId}/runs`, { body })
}

export function cancelAgentRun(sessionId: string): Promise<AgentRun> {
  return request<AgentRun>('POST', `/agent-sessions/${sessionId}/cancel`)
}

export function listAgentEvents(sessionId: string, afterSeq?: number, limit?: number): Promise<AgentEventListResponse> {
  return request<AgentEventListResponse>(
    'GET',
    `/agent-sessions/${sessionId}/events${queryString({ after_seq: afterSeq, limit })}`,
  )
}

export function agentEventStreamUrl(sessionId: string, afterSeq?: number): string {
  return `/api/v1/agent-sessions/${sessionId}/events/stream${queryString({ after_seq: afterSeq })}`
}

export function listPendingActions(sessionId: string): Promise<PendingAction[]> {
  return request<PendingAction[]>('GET', `/agent-sessions/${sessionId}/pending-actions`)
}

export function decidePendingAction(
  actionId: string,
  body: PendingActionDecisionRequest,
): Promise<PendingAction> {
  return request<PendingAction>('POST', `/pending-actions/${actionId}/decisions`, { body })
}

export function listCaseDrafts(sessionId: string): Promise<CaseDraft[]> {
  return request<CaseDraft[]>('GET', `/agent-sessions/${sessionId}/case-drafts`)
}

export function decideCaseDraft(actionId: string, body: PendingActionDecisionRequest): Promise<CaseDraft> {
  return request<CaseDraft>('POST', `/case-drafts/${actionId}/decisions`, { body })
}

export function queueSessionInstruction(
  sessionId: string,
  body: QueueSessionInstructionRequest,
): Promise<SessionInstruction> {
  return request<SessionInstruction>('POST', `/agent-sessions/${sessionId}/instructions`, { body })
}

export function listSessionInstructions(sessionId: string): Promise<SessionInstructionListResponse> {
  return request<SessionInstructionListResponse>('GET', `/agent-sessions/${sessionId}/instructions?limit=200&offset=0`)
}

export function listSessionFiles(sessionId: string): Promise<SessionFile[]> {
  return request<SessionFile[]>('GET', `/agent-sessions/${sessionId}/files`)
}

export function uploadSessionFile(sessionId: string, file: File): Promise<SessionFile> {
  const body = new FormData()
  body.append('file', file)
  return request<SessionFile>('POST', `/agent-sessions/${sessionId}/files`, { body })
}

export function downloadSessionFile(fileId: string): Promise<Blob> {
  return requestBlob(`/session-files/${fileId}/content`)
}
