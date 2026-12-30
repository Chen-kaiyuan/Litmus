import { createRouter, createWebHistory } from 'vue-router'

import HomeView from '@/views/HomeView.vue'
import { useAuthStore } from '@/stores/auth'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'home', component: HomeView, meta: { requiresAuth: true } },
    { path: '/login', name: 'login', component: () => import('@/views/LoginView.vue') },
    { path: '/projects', name: 'projects', component: () => import('@/views/ProjectsView.vue'), meta: { requiresAuth: true } },
    {
      path: '/projects/:projectId/cases',
      name: 'project-cases',
      component: () => import('@/views/CasesView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/agents',
      name: 'project-agents',
      component: () => import('@/views/AgentsView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/evaluations',
      name: 'project-evaluations',
      component: () => import('@/views/EvaluationsView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/iterations',
      name: 'project-iterations',
      component: () => import('@/views/IterationView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/vault',
      name: 'project-vault',
      component: () => import('@/views/VaultView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/audit',
      name: 'project-audit',
      component: () => import('@/views/AuditView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/watch-plans',
      name: 'project-watch-plans',
      component: () => import('@/views/WatchPlansView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/execution-envs',
      name: 'project-execution-envs',
      component: () => import('@/views/ExecutionEnvsView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/agent-sessions',
      name: 'project-agent-sessions',
      component: () => import('@/views/case-designer/SessionListView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/agent-sessions/new',
      name: 'agent-session-new',
      component: () => import('@/views/case-designer/SessionListView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/agent-sessions/:sessionId',
      name: 'agent-session-detail',
      component: () => import('@/views/case-designer/SessionWorkspaceView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/generations/:sessionId',
      name: 'generation-review',
      component: () => import('@/views/GenerationReviewView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/plans',
      name: 'project-plans',
      component: () => import('@/views/PlansView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/knowledge',
      name: 'project-knowledge',
      component: () => import('@/views/KnowledgeView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/skills',
      name: 'project-skills',
      component: () => import('@/views/SkillsView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/code/analyses',
      name: 'project-code-analyses',
      component: () => import('@/views/CodeAnalysisView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/code/reports',
      name: 'project-code-reports',
      component: () => import('@/views/AnalysisReportsView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/code/reports/:analysisId',
      name: 'code-report-detail',
      component: () => import('@/views/CodeReportDetailView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/code/settings',
      name: 'project-code-settings',
      component: () => import('@/views/CodeAnalysisSettingsView.vue'),
      meta: { requiresAuth: true, requiresAdmin: true },
    },
    {
      path: '/projects/:projectId/dashboard',
      name: 'project-dashboard',
      component: () => import('@/views/DashboardView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/defects',
      name: 'project-defects',
      component: () => import('@/views/DefectsView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/defects/:defectId',
      name: 'defect-detail',
      component: () => import('@/views/DefectDetailView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/defect-drafts',
      name: 'project-defect-drafts',
      component: () => import('@/views/DefectDraftsView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/plans/:planId/execute',
      name: 'plan-execute',
      component: () => import('@/views/PlanExecuteView.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/projects/:projectId/settings',
      name: 'project-settings',
      component: () => import('@/views/ProjectSettingsView.vue'),
      meta: { requiresAuth: true, requiresAdmin: true },
    },
    { path: '/envs', name: 'envs', component: () => import('@/views/EnvsView.vue'), meta: { requiresAuth: true } },
    {
      path: '/users',
      name: 'users',
      component: () => import('@/views/UsersView.vue'),
      meta: { requiresAuth: true, requiresAdmin: true },
    },
    {
      path: '/job-roles',
      name: 'job-roles',
      component: () => import('@/views/JobRolesView.vue'),
      meta: { requiresAuth: true, requiresAdmin: true },
    },
    {
      path: '/sessions',
      name: 'sessions',
      component: () => import('@/views/SessionsView.vue'),
      meta: { requiresAuth: true, requiresAdmin: true },
    },
    {
      path: '/models',
      name: 'models',
      component: () => import('@/views/admin/Models.vue'),
      meta: { requiresAuth: true, requiresAdmin: true },
    },
    {
      path: '/integrations',
      name: 'integrations',
      component: () => import('@/views/IntegrationsView.vue'),
      meta: { requiresAuth: true, requiresAdmin: true },
    },
    {
      path: '/settings',
      name: 'settings',
      component: () => import('@/views/SettingsView.vue'),
      meta: { requiresAuth: true },
    },
    { path: '/:pathMatch(.*)*', name: 'not-found', redirect: '/' },
  ],
})

// 路由守卫：未登录访问受保护页面跳登录页（记录回跳地址）；已登录访问登录页回首页；
// requiresAdmin 页面（用户管理/AI 分析-页面设置）非全局管理员回首页兜底（后端 403 为最终防线）
router.beforeEach(async (to) => {
  const auth = useAuthStore()

  if (to.meta.requiresAuth) {
    if (!auth.user && !auth.checked) {
      await auth.fetchMe()
    }
    if (!auth.user) {
      return { name: 'login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : {} }
    }
    if (to.meta.requiresAdmin && !auth.user.is_admin) {
      return { name: 'home' }
    }
    return true
  }

  if (to.name === 'login' && auth.user) {
    return { name: 'home' }
  }
  return true
})

export default router
