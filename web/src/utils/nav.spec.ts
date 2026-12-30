import { describe, expect, it } from 'vitest'
import { caseDesignerEnabledForProject, caseDesignerSections, resolveRouteModule, switchTargetSection } from './nav'

const KEEPABLE = new Set(['cases', 'knowledge', 'agents', 'skills', 'execution-envs', 'agent-sessions', 'watch-plans', 'evaluations', 'iterations', 'workers', 'vault', 'audit'])

describe('V2.1 导航归属', () => {
  it.each([
    ['cases', 'testing'], ['agents', 'agents'], ['execution-envs', 'agents'], ['knowledge', 'knowledge'], ['skills', 'knowledge'],
    ['agent-sessions', 'sessions'], ['watch-plans', 'sessions'], ['evaluations', 'evals'], ['iterations', 'evals'],
    ['workers', 'system'], ['vault', 'system'], ['audit', 'system'],
  ])('%s → %s', (section, module) => {
    expect(resolveRouteModule({ inProject: true, section, projectId: 'p1', path: `/projects/p1/${section}` })).toBe(module)
  })
  it('全局管理页归系统，根路径归工作台', () => {
    expect(resolveRouteModule({ inProject: false, section: '', path: '/models' })).toBe('system')
    expect(resolveRouteModule({ inProject: false, section: '', path: '/' })).toBe('workbench')
  })
})

describe('通用 Agent 会话导航', () => {
  it('会话路由不依赖旧 Case Designer 项目开关', () => {
    expect(resolveRouteModule({ inProject: true, section: 'agent-sessions', projectId: 'a', path: '/projects/a/agent-sessions' })).toBe('sessions')
    expect(caseDesignerSections(false)).toEqual([])
    expect(caseDesignerEnabledForProject({ id: 'a', case_designer_enabled: false }, 'a')).toBe(false)
    expect(caseDesignerEnabledForProject({ id: 'a' }, 'b')).toBe(false)
  })
})

describe('切换项目锚点', () => {
  it.each([
    ['knowledge', 'cases', 'knowledge'], ['agents', 'cases', 'agents'], ['testing', 'cases', 'cases'],
    ['sessions', 'cases', 'agent-sessions'], ['evals', 'cases', 'evaluations'], ['system', 'cases', 'vault'],
  ] as const)('%s 从 %s 切项目到 %s', (module, section, target) => {
    expect(switchTargetSection(module, section, KEEPABLE)).toBe(target)
  })
  it('同模块保持当前 section', () => {
    expect(switchTargetSection('agents', 'execution-envs', KEEPABLE)).toBe('execution-envs')
    expect(switchTargetSection('evals', 'iterations', KEEPABLE)).toBe('iterations')
  })
})
