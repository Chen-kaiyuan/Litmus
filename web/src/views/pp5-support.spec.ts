import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

const read = (name: string) => readFileSync(resolve(process.cwd(), 'src/views', name), 'utf8')

describe('PP5 support prototype structure', () => {
  it('uses native case tree and approved provenance table', () => {
    const source = read('CasesView.vue')
    expect(source).toContain('grid-template-columns:220px')
    expect(source).toContain('<th>编号</th><th>标题</th><th>模块</th><th>优先级</th><th>来源</th><th>版本</th><th>更新</th>')
    expect(source).toContain('草稿不进入用例库')
    expect(source).toContain('agent-sessions/${row.agent_session_id}')
  })
  it('uses three-column skills and document knowledge workspaces', () => {
    expect(read('SkillsView.vue')).toContain('grid g3')
    expect(read('SkillsView.vue')).toContain('查看 / 版本')
    expect(read('KnowledgeView.vue')).toContain('FTS5 三源搜索')
    expect(read('KnowledgeView.vue')).toContain('KnowledgeSkillDistillDialog')
    expect(read('KnowledgeView.vue')).toContain('KnowledgeDocVersionPanel')
  })
  it('uses native support tables, worker pool and environment snapshot cards', () => {
    expect(read('VaultView.vue')).toContain('<th>名称</th><th>URL 模式</th><th>类型</th><th>密文</th><th>使用</th><th>最近轮换</th>')
    expect(read('WorkersView.vue')).toContain('云沙箱池')
    expect(read('WorkersView.vue')).toContain('Worker 协议')
    expect(read('AuditView.vue')).toContain('回放会话')
    expect(read('ExecutionEnvsView.vue')).toContain('env_snapshot 不可变')
    expect(read('ExecutionEnvsView.vue')).toContain('grid g3')
  })
})
