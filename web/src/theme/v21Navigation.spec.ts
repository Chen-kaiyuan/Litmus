import { describe, expect, it } from 'vitest'
import fs from 'node:fs'
import path from 'node:path'
import { resolveRouteModule } from '../utils/nav'

describe('V2.1 eight-module navigation', () => {
  it('groups all eight workspaces under the agents rail', () => {
    for (const section of ['dashboard', 'agents', 'skills', 'evaluations', 'iterations', 'watch-plans', 'vault', 'audit']) {
      expect(resolveRouteModule({ inProject: true, section, projectId: '1', path: `/projects/1/${section}` })).toBe('agents')
    }
  })

  it('renders all eight real module labels', () => {
    const source = fs.readFileSync(path.resolve(process.cwd(), 'src/App.vue'), 'utf8')
    for (const label of ['概览', 'Agents', 'Skills', '评测', '自迭代', '值守', 'Vault', '审计']) {
      expect(source).toContain(`'${label}'`)
    }
  })
})
