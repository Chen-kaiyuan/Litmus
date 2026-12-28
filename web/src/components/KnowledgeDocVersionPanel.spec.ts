import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import KnowledgeDocVersionPanel from './KnowledgeDocVersionPanel.vue'
import { diffKnowledgeVersions } from '@/api/skills'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/stores/projects', () => ({ useProjectsStore: () => ({ canWriteKnowledge: true }) }))
vi.mock('@/api/litmus', () => ({
  errorMessage: (error: unknown) => String(error),
  fetchAllUsers: vi.fn().mockResolvedValue([]),
  listKnowledgeDocVersions: vi.fn().mockResolvedValue([
    { version: 2, created_by: 'user-1', created_at: '2026-12-28T00:00:00Z' },
    { version: 1, created_by: 'user-1', created_at: '2026-12-27T00:00:00Z' },
  ]),
  getKnowledgeDocVersion: vi.fn(),
  restoreKnowledgeDocVersion: vi.fn(),
}))
vi.mock('@/api/skills', () => ({
  diffKnowledgeVersions: vi.fn().mockResolvedValue({
    from_version: 1, to_version: 2, unified_diff: '--- old\n+++ new\n-old\n+new',
  }),
}))

const slot = defineComponent({ setup: (_, { slots }) => () => h('div', slots.default?.()) })

describe('KnowledgeDocVersionPanel diff', () => {
  it('compares immutable knowledge versions with the real diff API', async () => {
    const wrapper = shallowMount(KnowledgeDocVersionPanel, {
      props: { modelValue: false, docId: 'doc-1' },
      global: {
        stubs: {
          'el-drawer': slot, 'el-table': slot, 'el-table-column': true, 'el-tag': slot,
          'el-select': slot, 'el-option': true, 'el-button': slot,
        },
        directives: { loading: () => undefined },
      },
    })
    await wrapper.setProps({ modelValue: true })
    await flushPromises()
    await wrapper.vm.compareVersions()

    expect(diffKnowledgeVersions).toHaveBeenCalledWith('doc-1', 1, 2)
    expect(wrapper.text()).toContain('--- old')
    expect(wrapper.text()).toContain('+new')
  })
})
