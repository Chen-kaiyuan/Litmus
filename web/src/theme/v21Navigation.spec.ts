import { describe, expect, it } from 'vitest'
import fs from 'node:fs'
import path from 'node:path'
import { resolveRouteModule } from '../utils/nav'

describe('V2.1 final module navigation', () => {
  it('routes every V2 section to its workbench module', () => {
    const groups: Record<string, string> = {
      agents: 'agents', 'execution-envs': 'agents', skills: 'knowledge',
      evaluations: 'evals', iterations: 'evals', 'agent-sessions': 'sessions', 'watch-plans': 'sessions',
      workers: 'system', vault: 'system', audit: 'system', cases: 'testing',
    }
    for (const [section, module] of Object.entries(groups)) {
      expect(resolveRouteModule({ inProject: true, section, projectId: '1', path: `/projects/1/${section}` })).toBe(module)
    }
  })

  it('renders the seven top-level module labels and support entries', () => {
    const source = fs.readFileSync(path.resolve(process.cwd(), 'src/App.vue'), 'utf8')
    for (const label of ['工作台', '测试 Agents', '知识库', '用例库', '测试会话', '评测中心', '系统', 'Skills', '执行环境', '自迭代', '值守任务', 'Workers', 'Vault', '审计']) {
      expect(source).toContain(label)
    }
  })
})
