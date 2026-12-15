import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { ProjectInfo } from '@/api/types'

import { useAuthStore, type CurrentUser } from './auth'
import { useProjectsStore } from './projects'

// mock API 层：权限判定只消费 auth.user（身份权限），不依赖真实网络
vi.mock('@/api/litmus', () => ({
  createProject: vi.fn(),
  getProject: vi.fn(),
  listProjects: vi.fn(),
  updateProject: vi.fn(),
}))

/** 构造登录用户（identity_permissions 默认 null = 不限制） */
function user(overrides: Partial<CurrentUser> = {}): CurrentUser {
  return {
    id: '900000000000000001',
    username: 'tester',
    display_name: '测试',
    job_role: null,
    is_admin: false,
    identity_permissions: null,
    ...overrides,
  }
}

/** 构造当前项目快照（项目成员制已删除，权限全部收归身份） */
function project(): ProjectInfo {
  return {
    id: '900000000000000101',
    name: '代码分析项目',
    code: 'CA01',
    description: '',
    impact_ends: [],
    feishu_chat_id: null,
    gitlab_project_id: 42,
    created_by: '900000000000000001',
    created_at: '2026-12-07T00:00:00Z',
    updated_at: '2026-12-07T00:00:00Z',
  }
}

/** 装配 pinia 并注入用户与当前项目，返回 projects store 供断言 */
function setup(u: CurrentUser) {
  setActivePinia(createPinia())
  const auth = useAuthStore()
  auth.user = u
  const projects = useProjectsStore()
  projects.current = project()
  return projects
}

describe('身份权限判定（项目成员制已删除，权限收归 identity_permissions）', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('全局管理员：读写全放行（identityAllows 内直过）', () => {
    const projects = setup(user({ is_admin: true }))
    expect(projects.canWriteCodes).toBe(true)
    expect(projects.canDeleteCodes).toBe(true)
  })

  it('普通用户身份未配置（null）：不限制，读写全放行', () => {
    const projects = setup(user())
    expect(projects.canWriteCodes).toBe(true)
    expect(projects.canDeleteCodes).toBe(true)
  })

  it('身份权限收窄：仅命中 codes:write 时可发起，删除被拒', () => {
    const projects = setup(user({ identity_permissions: ['cases:write'] }))
    expect(projects.canWriteCodes).toBe(false) // cases 域不覆盖 codes 域
    expect(projects.canDeleteCodes).toBe(false)

    const narrowed = setup(user({ identity_permissions: ['codes:write'] }))
    expect(narrowed.canWriteCodes).toBe(true)
    expect(narrowed.canDeleteCodes).toBe(false) // write 不放行 delete
  })

  it('身份权限收窄：codes:delete 放行删除但不含写', () => {
    const projects = setup(user({ identity_permissions: ['codes:delete'] }))
    expect(projects.canDeleteCodes).toBe(true)
    expect(projects.canWriteCodes).toBe(false)
  })

  it('身份权限 * 通配：全放行', () => {
    const projects = setup(user({ identity_permissions: ['*'] }))
    expect(projects.canWriteCodes).toBe(true)
    expect(projects.canDeleteCodes).toBe(true)
    expect(projects.canWriteCases).toBe(true)
    expect(projects.canWriteDefects).toBe(true)
  })

  it('身份权限空数组：视为未配置不限制', () => {
    const projects = setup(user({ identity_permissions: [] }))
    expect(projects.canWriteCodes).toBe(true)
    expect(projects.canDeleteCodes).toBe(true)
  })

  it('身份收窄后 admin 仍全放行（admin 优先级最高）', () => {
    const projects = setup(user({ is_admin: true, identity_permissions: ['cases:read'] }))
    expect(projects.canWriteCodes).toBe(true)
    expect(projects.canDeleteCodes).toBe(true)
  })

  it('canManageProject：仅全局管理员（项目创建/修改/删除收归管理员）', () => {
    expect(setup(user({ is_admin: true })).canManageProject).toBe(true)
    expect(setup(user()).canManageProject).toBe(false)
    expect(setup(user({ identity_permissions: ['projects:write'] })).canManageProject).toBe(false)
  })
})
