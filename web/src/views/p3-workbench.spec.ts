import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

const read = (file: string) => readFileSync(resolve(__dirname, file), 'utf8')

describe('P3 evaluation iteration and watch prototype', () => {
  it('provides dataset cards, four sources, Rubric/tasks and session replay', () => {
    const view = read('EvaluationsView.vue')
    expect(view).toContain('eval-set-grid')
    expect(view).toContain('评测任务')
    expect(view).toContain('Rubric 规则')
    expect(view).toContain('上传 JSONL')
    expect(view).toContain('粘贴 JSON')
    expect(view).toContain('AI 生成')
    expect(view).toContain('从 Session 导入')
    expect(view).toContain('会话回放')
    expect(view).toContain('binding.session_id')
  })

  it('provides iteration stepper, dimension comparison, diagnosis and candidate diff', () => {
    const view = read('IterationView.vue')
    expect(view).toContain('iteration-stepper')
    expect(view).toContain('dimension-compare')
    expect(view).toContain('低分诊断')
    expect(view).toContain('候选变更 diff')
    expect(view).toContain('会话回放')
  })

  it('provides watch cards, three trigger forms, run history and session replay', () => {
    const view = read('WatchPlansView.vue')
    expect(view).toContain('watch-card-grid')
    expect(view).toContain('cron')
    expect(view).toContain('webhook')
    expect(view).toContain('IM')
    expect(view).toContain('agent_session_id')
    expect(view).toContain('会话回放')
  })
})
