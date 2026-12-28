/** 一级导航模块（rail 分组；system/profile 为 rail 底部独立入口） */
export type Module = 'workbench' | 'agents' | 'testing' | 'pm' | 'knowledge' | 'code' | 'system' | 'profile'

const AGENT_WORKSPACE_SECTIONS = new Set(['dashboard', 'agents', 'skills', 'evaluations', 'iterations', 'watch-plans', 'vault', 'audit'])

/** Case Designer 项目菜单段；开关关闭时不提供新建入口，也不展示对应菜单。 */
export function caseDesignerSections(enabled: boolean): string[] {
  return enabled ? ['agents', 'agent-sessions'] : []
}

export function caseDesignerEnabledForProject(
  current: { id: string; case_designer_enabled?: boolean } | null,
  routeProjectId: string,
): boolean {
  return routeProjectId !== ''
    && current !== null
    && current.id === routeProjectId
    && current.case_designer_enabled === true
}

/** 路由归属的一级模块（纯函数，App.vue 与单测共用）。判定次序：
 *  1. 项目内且 path 第 4 段为 knowledge / skills / code → 知识库 / AI 分析模块（先于 testing，保证深链高亮）
 *  2. 其余带 projectId 的路由 → 测试管理（避免 /projects 列表页误入测试管理）
 *  3. 全局路径按 switch 归类 */
export function resolveRouteModule(params: {
  inProject: boolean
  section: string
  projectId?: string
  path: string
}): Module {
  if (params.inProject && AGENT_WORKSPACE_SECTIONS.has(params.section)) return 'agents'
  if (params.inProject && (params.section === 'knowledge' || params.section === 'skills')) return 'knowledge'
  if (params.inProject && params.section === 'code') return 'code'
  if (params.projectId) return 'testing'
  switch (params.path) {
    case '/':
      return 'workbench'
    case '/projects':
    case '/envs':
      return 'pm'
    case '/users':
    case '/job-roles':
    case '/sessions':
    case '/models':
    case '/integrations':
      return 'system'
    case '/settings':
      return 'profile'
    default:
      return 'workbench'
  }
}

/** 切换项目时的目标 section（模块锚定）：知识库模块固定落知识库页、AI 分析固定落
 *  代码分析页（锚定段含子路径，直接拼进 /projects/{id}/ 路径）；其余模块可保持的
 *  业务 section 保持，管理页（members/settings 等）回落用例库 */
export function switchTargetSection(
  selectedModule: Module,
  currentSection: string,
  keepable: Set<string>,
): string {
  if (selectedModule === 'agents') return keepable.has(currentSection) ? currentSection : 'dashboard'
  if (selectedModule === 'knowledge') return currentSection === 'skills' ? 'skills' : 'knowledge'
  if (selectedModule === 'code') return 'code/analyses'
  return keepable.has(currentSection) ? currentSection : 'cases'
}
