import { request } from './http'
import type { components } from './schema'

export type AuditEvent = components['schemas']['AuditEvent']
export type AuditEventPage = components['schemas']['AuditEventPage']
export type AuditOverview = components['schemas']['AuditOverview']
export type AuditSourceCount = components['schemas']['AuditOverviewCount']
export type AuditQuery = {
  source?: string
  status?: string
  q?: string
  from?: string
  to?: string
  limit?: number
  offset?: number
}

function query(params: AuditQuery): string {
  const values = new URLSearchParams()
  Object.entries(params).forEach(([key, value]) => {
    if (value !== undefined && value !== '') values.set(key, String(value))
  })
  const encoded = values.toString()
  return encoded ? `?${encoded}` : ''
}

export function getAuditOverview(projectId: string, params: AuditQuery = {}): Promise<AuditOverview> {
  return request('GET', `/projects/${projectId}/audit/overview${query(params)}`)
}

export function listAuditEvents(projectId: string, params: AuditQuery = {}): Promise<AuditEventPage> {
  return request('GET', `/projects/${projectId}/audit/events${query(params)}`)
}
