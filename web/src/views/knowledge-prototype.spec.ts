import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

const root = resolve(process.cwd(), 'src')
const read = (path: string) => readFileSync(resolve(root, path), 'utf8')

describe('Knowledge prototype workbench', () => {
  it('keeps directory, three-source FTS search, Markdown, versions and real Skill distillation', () => {
    const view = read('views/KnowledgeView.vue')
    const editor = read('components/KnowledgeDocEditDrawer.vue')
    const versions = read('components/KnowledgeDocVersionPanel.vue')
    const distill = read('components/KnowledgeSkillDistillDialog.vue')
    expect(view).toContain('KnowledgeNodeTreePanel')
    expect(view).toContain('searchKnowledge(projectId.value, q)')
    expect(view).toContain('docResults')
    expect(view).toContain('defectResults')
    expect(view).toContain('caseResults')
    expect(editor).toContain('renderMarkdown(form.contentMd)')
    expect(editor).toContain('KnowledgeDocVersionPanel')
    expect(editor).toContain('KnowledgeSkillDistillDialog')
    expect(versions).toContain('compareVersions')
    expect(distill).toContain('previewKnowledgeSkill(props.docId)')
    expect(distill).toContain('distillKnowledgeSkill(props.docId')
    expect(distill).toContain('保存 Skill v1')
  })
})
