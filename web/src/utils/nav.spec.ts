import { describe, expect, it } from 'vitest'

import { caseDesignerEnabledForProject, caseDesignerSections, resolveRouteModule, switchTargetSection } from './nav'

// 与 App.vue 的 KEEPABLE_SECTIONS 保持一致
const KEEPABLE = new Set(['cases', 'plans', 'defects', 'knowledge', 'dashboard', ...caseDesignerSections(true)])

describe('resolveRouteModule 路由归属模块判定', () => {
  it('项目内深链 /projects/:id/knowledge 归知识库模块（先于 testing 判定）', () => {
    expect(
      resolveRouteModule({ inProject: true, section: 'knowledge', projectId: 'p1', path: '/projects/p1/knowledge' }),
    ).toBe('knowledge')
  })

  it('项目内 Skills 深链归 Agent 工作台模块', () => {
    expect(
      resolveRouteModule({ inProject: true, section: 'skills', projectId: 'p1', path: '/projects/p1/skills' }),
    ).toBe('agents')
  })

  it('项目内 AI 分析三个子路由均归 code 模块（先于 testing 判定）', () => {
    expect(
      resolveRouteModule({ inProject: true, section: 'code', projectId: 'p1', path: '/projects/p1/code/analyses' }),
    ).toBe('code')
    expect(
      resolveRouteModule({ inProject: true, section: 'code', projectId: 'p1', path: '/projects/p1/code/reports' }),
    ).toBe('code')
    expect(
      resolveRouteModule({ inProject: true, section: 'code', projectId: 'p1', path: '/projects/p1/code/reports/9' }),
    ).toBe('code')
    expect(
      resolveRouteModule({ inProject: true, section: 'code', projectId: 'p1', path: '/projects/p1/code/settings' }),
    ).toBe('code')
  })

  it('其他项目路由归测试管理', () => {
    expect(resolveRouteModule({ inProject: true, section: 'cases', projectId: 'p1', path: '/projects/p1/cases' })).toBe('testing')
    expect(resolveRouteModule({ inProject: true, section: 'settings', projectId: 'p1', path: '/projects/p1/settings' })).toBe('testing')
  })

  it('/projects 归项目管理（无 projectId，避免列表页误入测试管理）', () => {
    expect(resolveRouteModule({ inProject: false, section: '', path: '/projects' })).toBe('pm')
    expect(resolveRouteModule({ inProject: false, section: '', path: '/envs' })).toBe('pm')
  })

  it('/users、/models 等管理页归系统设置', () => {
    expect(resolveRouteModule({ inProject: false, section: '', path: '/users' })).toBe('system')
    expect(resolveRouteModule({ inProject: false, section: '', path: '/job-roles' })).toBe('system')
    expect(resolveRouteModule({ inProject: false, section: '', path: '/models' })).toBe('system')
    expect(resolveRouteModule({ inProject: false, section: '', path: '/integrations' })).toBe('system')
  })

  it('/ 归工作台', () => {
    expect(resolveRouteModule({ inProject: false, section: '', path: '/' })).toBe('workbench')
  })
})

describe('Case Designer 导航 section', () => {
  it('仅在项目开关开启时提供 Agent 与 Agent Session 入口', () => {
    expect(caseDesignerSections(false)).toEqual([])
    expect(caseDesignerSections(true)).toEqual(['agents', 'agent-sessions'])
  })
})

describe('Case Designer 项目路由归属门控', () => {
  it('current 与路由项目不匹配时不得沿用其他项目开关', () => {
    expect(caseDesignerEnabledForProject({ id: 'a', case_designer_enabled: true }, 'a')).toBe(true)
    expect(caseDesignerEnabledForProject({ id: 'a', case_designer_enabled: true }, 'b')).toBe(false)
    expect(caseDesignerEnabledForProject({ id: 'b', case_designer_enabled: true }, 'a')).toBe(false)
    expect(caseDesignerEnabledForProject({ id: 'a', case_designer_enabled: false }, 'a')).toBe(false)
    expect(caseDesignerEnabledForProject(null, 'a')).toBe(false)
  })
})

describe('switchTargetSection 切换项目目标 section', () => {
  it('知识库模块内切项目固定落知识库页（模块锚定）', () => {
    expect(switchTargetSection('knowledge', 'cases', KEEPABLE)).toBe('knowledge')
    expect(switchTargetSection('knowledge', '', KEEPABLE)).toBe('knowledge')
  })

  it('知识库模块切项目保持 Skills 页面', () => {
    expect(switchTargetSection('knowledge', 'skills', KEEPABLE)).toBe('skills')
  })

  it('AI 分析模块内切项目固定落代码分析页（模块锚定，含子路径）', () => {
    expect(switchTargetSection('code', 'cases', KEEPABLE)).toBe('code/analyses')
    expect(switchTargetSection('code', '', KEEPABLE)).toBe('code/analyses')
  })

  it('测试管理模块下可保持业务 section', () => {
    expect(switchTargetSection('testing', 'cases', KEEPABLE)).toBe('cases')
    expect(switchTargetSection('testing', 'defects', KEEPABLE)).toBe('defects')
  })

  it('Agent 列表切换项目时保持各自 section', () => {
    expect(switchTargetSection('testing', 'agents', KEEPABLE)).toBe('agents')
    expect(switchTargetSection('testing', 'agent-sessions', KEEPABLE)).toBe('agent-sessions')
  })

  it('settings 管理页回落用例库', () => {
    expect(switchTargetSection('testing', 'settings', KEEPABLE)).toBe('cases')
  })
})
