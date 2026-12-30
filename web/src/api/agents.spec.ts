import { beforeEach, describe, expect, it, vi } from 'vitest'
import { listAgentCatalog } from './agents'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('./http', () => ({ request: get }))
vi.mock('./list', () => ({ unwrapItems: <T>(value: unknown): T[] => {
  if (Array.isArray(value)) return value as T[]
  if (value && typeof value === 'object' && 'data' in value) {
    const data = (value as { data: unknown }).data
    if (Array.isArray(data)) return data as T[]
    if (data && typeof data === 'object' && 'items' in data) return (data as { items: T[] }).items
  }
  if (value && typeof value === 'object' && 'items' in value) return (value as { items: T[] }).items
  return []
} }))

describe('agent catalog workbench contract', () => {
  beforeEach(() => vi.clearAllMocks())
  it('flattens the real AgentOverview without dropping catalog statistics', async () => {
    get.mockResolvedValue({ data: { items: [{ agent: { id: 'a1', name: 'Case Designer', kind: 'code_reviewer', description: '真实描述', current_version: 3, enabled: true }, score: 92.5, runs_total: 128, runs_7d: 12, tool_count: 4, skill_count: 2, model_name: 'GLM-5.4', trend: [{ date: '2026-12-30', runs: 3 }] }] } })
    await expect(listAgentCatalog('p1')).resolves.toEqual([{ id: 'a1', name: 'Case Designer', kind: 'code_reviewer', description: '真实描述', current_version: 3, enabled: true, score: 92.5, runs_total: 128, runs_7d: 12, tool_count: 4, skill_count: 2, model_name: 'GLM-5.4', trend: [{ date: '2026-12-30', runs: 3 }] }])
  })
})
