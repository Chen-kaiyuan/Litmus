import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

const root = resolve(process.cwd(), 'src')
const read = (path: string) => readFileSync(resolve(root, path), 'utf8')

describe('P4 support workbench and V2 navigation', () => {
  it('provides Vault, Workers, audit replay and execution environment prototype fields', () => {
    expect(read('views/VaultView.vue')).toContain('URL 模式')
    expect(read('views/WorkersView.vue')).toContain('云沙箱池')
    expect(read('views/WorkersView.vue')).toContain('Worker 协议')
    expect(read('views/AuditView.vue')).toContain('agent_session_id')
    expect(read('views/ExecutionEnvsView.vue')).toContain('network')
  })

  it('keeps only approved cases in the module tree and links agent provenance to sessions', () => {
    const view = read('views/CasesView.vue')
    expect(view).toContain('自动化接口')
    expect(view).toContain('Web UI')
    expect(view).toContain('移动 App')
    expect(view).toContain('性能')
    expect(view).toContain('来源会话')
    expect(view).toContain('agent_session_id')
  })

  it('removes V1 routes and uses the V2 module navigation', () => {
    const router = read('router/index.ts')
    for (const view of ['PlansView.vue', 'DefectsView.vue', 'DefectDetailView.vue', 'ProjectsView.vue', 'DashboardView.vue']) expect(router).not.toContain(`@/views/${view}`)
    const app = read('App.vue')
    for (const label of ['工作台', '测试 Agents', '知识库', '用例库', '测试会话', '评测中心', '系统']) expect(app).toContain(label)
    expect(app).not.toContain("path: '/plans'")
    expect(app).not.toContain("path: '/defects'")
    expect(app).not.toContain("path: '/projects'")
  })
})
