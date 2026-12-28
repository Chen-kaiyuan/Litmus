import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import KnowledgeSkillDistillDialog from './KnowledgeSkillDistillDialog.vue'
import { distillKnowledgeSkill } from '@/api/skills'

vi.mock('@/api/skills', () => ({
  previewKnowledgeSkill: vi.fn().mockResolvedValue({
    source_document_id: 'doc-1', source_title: 'Review Standard', name: 'Review Standard',
    checklist_count: 8,
    content_md: `# Review Standard\n${Array.from({ length: 8 }, (_, index) => `- Check ${index + 1}`).join('\n')}`,
  }),
  distillKnowledgeSkill: vi.fn().mockResolvedValue({
    id: 'version-1', skill_id: 'skill-1', project_id: 'project-1', name: 'Edited Skill', version: 1,
  }),
}))

const slots = defineComponent({ setup: (_, { slots }) => () => h('div', slots.default?.()) })

describe('KnowledgeSkillDistillDialog', () => {
  it('previews at most eight checklist items and saves edited SKILL.md as v1', async () => {
    const wrapper = shallowMount(KnowledgeSkillDistillDialog, {
      props: { modelValue: true, docId: 'doc-1' },
      global: {
        stubs: {
          'el-dialog': defineComponent({
            setup: (_, { slots }) => () => h('div', [slots.default?.(), slots.footer?.()]),
          }),
          'el-form': slots, 'el-form-item': slots,
          'el-input': defineComponent({
            props: { modelValue: { type: String, default: '' } },
            setup: (props) => () => h('div', props.modelValue),
          }),
          'el-button': defineComponent({ setup: (_, { slots }) => () => h('button', slots.default?.()) }),
          'el-tag': slots, 'el-alert': slots,
        },
        directives: { loading: () => undefined },
      },
    })
    await flushPromises()

    expect(wrapper.text()).toContain('Review Standard')
    expect(wrapper.text()).toContain('Check 8')
    expect(wrapper.text()).not.toContain('Check 9')
    expect(wrapper.text()).toContain('# Review Standard')

    await wrapper.vm.save()
    expect(distillKnowledgeSkill).toHaveBeenCalledWith('doc-1', {
      name: 'Review Standard',
      description: '',
      content_md: `# Review Standard\n${Array.from({ length: 8 }, (_, index) => `- Check ${index + 1}`).join('\n')}`,
      files: [],
    })
    expect(wrapper.emitted('saved')).toHaveLength(1)
  })
})
