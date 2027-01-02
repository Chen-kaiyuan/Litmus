import { describe, expect, it } from 'vitest'
import fs from 'node:fs'
import path from 'node:path'

describe('AuditView', () => {
  it('binds the unified prototype event table and flat replay contract', () => {
    const source = fs.readFileSync(path.resolve(process.cwd(), 'src/views/AuditView.vue'), 'utf8')
    expect(source).toContain('getAuditOverview')
    expect(source).toContain('listAuditEvents')
    expect(source).toContain('审计与事件')
    expect(source).toContain('<th>时间</th><th>类型</th><th>主体</th><th>动作</th><th>对象</th>')
    expect(source).toContain('selected.request_id')
    expect(source).toContain('selected.details')
    expect(source).toContain('agent-sessions/${auditSessionID(row)}')
  })
})
