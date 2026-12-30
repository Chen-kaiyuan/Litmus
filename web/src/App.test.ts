import { createApp, nextTick, reactive } from 'vue'
import { createPinia } from 'pinia'
import { describe, expect, it, vi } from 'vitest'
import { isNavigationFailure } from 'vue-router'

import { useAuthStore } from '@/stores/auth'
import { useProjectsStore } from '@/stores/projects'

import App from './App.vue'

vi.mock('vue-router', async () => ({
  useRoute: () => reactive({ name: 'models', path: '/models', params: {} }),
  useRouter: () => ({ push: vi.fn().mockResolvedValue({ type: 16 }) }),
  RouterView: () => null,
  RouterLink: { template: '<a><slot /></a>' },
  isNavigationFailure: (failure: { type?: number } | undefined) => failure?.type === 16,
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))

vi.mock('@element-plus/icons-vue', () => {
  const Icon = { template: '<span />' }
  return Object.fromEntries([
    'HomeFilled', 'Tickets', 'Folder', 'Files', 'Reading', 'MagicStick', 'User', 'UserFilled',
    'CollectionTag', 'Switch', 'Connection', 'Setting', 'Operation', 'ArrowDown',
    'Fold', 'Expand', 'Lock', 'Search', 'Loading',
  ].map((name) => [name, Icon]))
})

vi.mock('@/api/http', () => ({
  ApiError: class ApiError extends Error {},
  errorMessage: () => '',
}))

function mountApp() {
  const app = createApp(App)
  const pinia = createPinia()
  app.use(pinia)
  const auth = useAuthStore()
  auth.user = {
    id: '1', username: 'admin', display_name: '管理员', job_role: null,
    is_admin: true, identity_permissions: null,
  }
  const projects = useProjectsStore()
  projects.activeProjectId = 'p1'
  app.component('RouterView', { template: '<div />' })
  app.component('RouterLink', { template: '<a><slot /></a>' })
  const stub = { template: '<div><slot /><slot name="content" /></div>' }
  for (const name of ['el-container', 'el-aside', 'el-header', 'el-main', 'el-tooltip', 'el-icon', 'el-tag', 'el-menu', 'el-menu-item', 'el-scrollbar', 'el-select', 'el-option', 'el-button']) {
    app.component(name, stub)
  }
  app.directive('loading', {})
  const container = document.createElement('div')
  document.body.appendChild(container)
  app.mount(container)
  return { app, container }
}

describe('App 品牌与导航状态', () => {
  it('侧栏使用统一闪电 Logo', () => {
    const { app, container } = mountApp()

    const logo = container.querySelector<HTMLImageElement>('.rail-brand img')
    expect(logo?.getAttribute('src')).toBe('/favicon.svg')
    expect(logo?.getAttribute('alt')).toBe('app.title')

    app.unmount()
    container.remove()
  })

  it('router.push 返回 navigation failure 时不提前切换 selectedModule', async () => {
    const { app, container } = mountApp()
    await nextTick()

    const buttons = Array.from(container.querySelectorAll('button.rail-item'))
    const workbenchButton = buttons.find((button) => button.classList.contains('active'))
    const targetButton = buttons.find((button) => button !== workbenchButton && (button as HTMLElement).title !== 'logout')
    expect(targetButton).toBeDefined()
    targetButton!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await nextTick()
    await Promise.resolve()
    await nextTick()

    expect(isNavigationFailure({ type: 16 })).toBe(true)
    expect(workbenchButton?.classList.contains('active')).toBe(true)
    expect(targetButton?.classList.contains('active')).toBe(false)
    app.unmount()
    container.remove()
  })
})
