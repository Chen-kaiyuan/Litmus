import { beforeEach, describe, expect, it, vi } from 'vitest'
import { request } from './http'
import { listAgentCatalog, listAgentCatalogVersions } from './agents'
import { listTestEnvs } from './execution-envs'
import { listEvaluationSets } from './evaluations'
import { listIterationTasks } from './iterations'

vi.mock('./http', () => ({ request: vi.fn() }))

describe('list API items envelopes', () => {
  beforeEach(() => vi.mocked(request).mockReset())

  it('unwraps agent catalog and version items', async () => {
    const agent = { id: 'a1', name: 'Agent', kind: 'custom', enabled: true, current_version: 1 }
    vi.mocked(request).mockResolvedValue({ items: [agent] })
    await expect(listAgentCatalog('p1')).resolves.toEqual([agent])
    const version = { id: 'v1', agent_id: 'a1', version: 1 }
    vi.mocked(request).mockResolvedValue({ items: [version] })
    await expect(listAgentCatalogVersions('a1')).resolves.toEqual([version])
  })

  it('unwraps test environments', async () => {
    const env = { id: 'e1', name: 'Env', type: 'ssh', archived: false }
    vi.mocked(request).mockResolvedValue({ items: [env] })
    await expect(listTestEnvs('p1', false)).resolves.toEqual([env])
  })

  it('keeps existing flat evaluation and iteration arrays compatible', async () => {
    const sets = [{ id: 's1', name: 'Set' }]
    vi.mocked(request).mockResolvedValue(sets)
    await expect(listEvaluationSets('p1')).resolves.toEqual(sets)
    const tasks = [{ id: 't1', name: 'Task' }]
    vi.mocked(request).mockResolvedValue(tasks)
    await expect(listIterationTasks('p1')).resolves.toEqual(tasks)
  })
})
