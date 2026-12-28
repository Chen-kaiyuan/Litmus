import { describe, expect, it } from 'vitest'
import fs from 'node:fs'
import path from 'node:path'

const views = ['WatchPlansView.vue', 'IterationView.vue', 'VaultView.vue']

describe('V2.1 project route context', () => {
  it.each(views)('%s derives projectId from route params with project-store fallback', (view) => {
    const source = fs.readFileSync(path.resolve(process.cwd(), 'src/views', view), 'utf8')
    expect(source).toContain("String(route.params.projectId ?? projects.current?.id ?? '')")
    expect(source).toContain('projectId.value')
    expect(source).not.toContain("localStorage.getItem('litmus_current_project_id')")
  })

  it('keeps the self-iteration navigation on the plural iterations route', () => {
    const router = fs.readFileSync(path.resolve(process.cwd(), 'src/router/index.ts'), 'utf8')
    const app = fs.readFileSync(path.resolve(process.cwd(), 'src/App.vue'), 'utf8')
    expect(router).toContain("path: '/projects/:projectId/iterations'")
    expect(app).toContain("{ section: 'iterations'")
    expect(app).not.toContain("{ section: 'iteration',")
  })
})
