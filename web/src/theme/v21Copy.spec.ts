import { describe, expect, it } from 'vitest'
import fs from 'node:fs'
import path from 'node:path'

const copy = [
  ['case-designer/SessionListView.vue', '一次测试任务 = 一个会话；事件流是唯一真相源'],
  ['WatchPlansView.vue', 'Deployments：每次触发新建会话；无人值守只使用内置工具，建缺陷仍需审批'],
  ['SkillsView.vue', '从知识库提炼的领域检查清单 · 版本化 · 挂载到 Agent（单版本 ≤ 20 MB / 200 文件）'],
  ['ExecutionEnvsView.vue', 'Environment 是蓝图，创建会话时固化为快照；密钥不进 Agent 定义'],
  ['VaultView.vue', '只写不回显 · AES-256-GCM · 按 URL 模式匹配注入'],
]

describe('V2.1 prototype unique copy', () => {
  it.each(copy)('%s keeps the exact prototype copy', (file, text) => {
    const source = fs.readFileSync(path.resolve(process.cwd(), 'src/views', file), 'utf8')
    expect(source).toContain(text)
  })
})
