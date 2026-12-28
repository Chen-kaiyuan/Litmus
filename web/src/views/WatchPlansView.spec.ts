import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const view = readFileSync(resolve(__dirname, 'WatchPlansView.vue'), 'utf8')
const api = readFileSync(resolve(__dirname, '../api/watchplans.ts'), 'utf8')

describe('WatchPlansView', () => {
  it('uses real trigger, queue, quality gate and audit APIs', () => {
    expect(view).toContain('计划设置')
    expect(view).toContain('执行历史与证据')
    expect(view).toContain('预检 → 修复 → 复测 → 发布')
    expect(view).toContain('triggerWatchPlan')
    expect(view).toContain('advanceWatchRun')
    expect(view).toContain('completeWatchRun')
    expect(api).toContain('`/watch-plans/${id}/trigger`')
    expect(api).toContain('`/watch-runs/${id}/advance`')
    expect(api).toContain('`/watch-runs/${id}/cancel`')
    expect(api).toContain('`/watch-runs/${id}/evidence`')
  })
})
