import { describe, expect, it } from 'vitest'
import fs from 'node:fs'
import path from 'node:path'

describe('V2.1 visual specification', () => {
  it('uses the required primary, background and font stack', () => {
    const tokens = fs.readFileSync(path.resolve(process.cwd(), 'src/theme/tokens.css'), 'utf8')
    const style = fs.readFileSync(path.resolve(process.cwd(), 'src/style.css'), 'utf8')
    expect(tokens).toContain('--primary: #5566E5')
    expect(tokens).toContain('--bg: #F7F8FC')
    expect(style).toContain('Inter')
    expect(style).toContain('PingFang SC')
  })

  it('uses a dark rail and aligns cards, tables and tabs', () => {
    const app = fs.readFileSync(path.resolve(process.cwd(), 'src/App.vue'), 'utf8')
    const style = fs.readFileSync(path.resolve(process.cwd(), 'src/style.css'), 'utf8')
    expect(app).toContain('--v21-rail-bg: #111827')
    expect(style).toContain('border-radius: 10px')
    expect(style).toContain('.el-table__header-wrapper th')
    expect(style).toContain('.el-tabs__active-bar')
  })
})
