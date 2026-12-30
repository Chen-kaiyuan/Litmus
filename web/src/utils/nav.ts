/** V2.1 一级导航模块；system/profile 也可作为 rail 底部入口。 */
export type Module = 'workbench' | 'agents' | 'testing' | 'knowledge' | 'sessions' | 'evals' | 'system' | 'profile'

const MODULE_SECTIONS: Record<string, Module> = {
  cases: 'testing', generations: 'testing',
  agents: 'agents', 'execution-envs': 'agents',
  knowledge: 'knowledge', skills: 'knowledge',
  'agent-sessions': 'sessions', 'watch-plans': 'sessions',
  evaluations: 'evals', iterations: 'evals',
  workers: 'system', vault: 'system', audit: 'system', settings: 'system',
}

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

export function resolveRouteModule(params: { inProject: boolean; section: string; projectId?: string; path: string }): Module {
  if (params.inProject && MODULE_SECTIONS[params.section]) return MODULE_SECTIONS[params.section]
  switch (params.path) {
    case '/': return 'workbench'
    case '/users': case '/job-roles': case '/sessions': case '/models': case '/integrations': return 'system'
    case '/settings': return 'profile'
    default: return params.projectId ? 'testing' : 'workbench'
  }
}

export function switchTargetSection(selectedModule: Module, currentSection: string, keepable: Set<string>): string {
  const fallback: Partial<Record<Module, string>> = { agents: 'agents', knowledge: 'knowledge', testing: 'cases', sessions: 'agent-sessions', evals: 'evaluations', system: 'vault' }
  if (MODULE_SECTIONS[currentSection] === selectedModule && keepable.has(currentSection)) return currentSection
  return fallback[selectedModule] ?? 'agents'
}
