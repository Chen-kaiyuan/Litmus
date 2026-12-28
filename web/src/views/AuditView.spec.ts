import { describe, expect, it } from 'vitest'
import fs from 'node:fs'
import path from 'node:path'

describe('AuditView', () => {
  it('binds overview, global filters and flat event contract', () => {
    const source = fs.readFileSync(path.resolve(process.cwd(), 'src/views/AuditView.vue'), 'utf8')
    expect(source).toContain('getAuditOverview')
    expect(source).toContain('listAuditEvents')
    expect(source).toContain('overview.succeeded')
    expect(source).toContain('overview.by_source')
    expect(source).toContain('prop="request_id"')
    expect(source).toContain('selected.details')
    expect(source).toContain('filters.from')
    expect(source).toContain('filters.to')
  })
})
