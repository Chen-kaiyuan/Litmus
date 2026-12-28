<script setup lang="ts">
import { computed, ref, watch, type Component } from 'vue'
import { useRoute, useRouter, isNavigationFailure, type NavigationFailure } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  Calendar,
  CollectionTag,
  Connection,
  DataBoard,
  Document,
  Folder,
  HomeFilled,
  MagicStick,
  Monitor,
  Reading,
  Setting,
  Switch,
  Tickets,
  Tools,
  User,
  Warning,
} from '@element-plus/icons-vue'

import { ApiError } from '@/api/http'
import { useAuthStore } from '@/stores/auth'
import { useProjectsStore } from '@/stores/projects'
import { caseDesignerEnabledForProject, caseDesignerSections, resolveRouteModule, switchTargetSection, type Module } from '@/utils/nav'

// 全局布局（双层侧栏导航，MeterSphere v2 式）：56px 图标 rail（工作台/测试管理/项目管理/
// 知识库/AI 分析 + 底部系统设置(admin)/个人设置）+ 200px 二级菜单栏。测试管理/知识库/AI 分析
// 二级栏顶部为项目切换器，未选项目时内嵌项目选择面板；其余模块为静态二级菜单。顶栏保持
//「项目名 / 页面名」面包屑 + 用户显示名/身份标签/退出。登录页不渲染壳。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const projects = useProjectsStore()

const showChrome = computed(() => route.name !== 'login')

const projectId = computed(() => (typeof route.params.projectId === 'string' ? route.params.projectId : ''))
const inProject = computed(() => projectId.value !== '')
// V2.1 Agent 工作台独立成一级模块，不再混入测试管理菜单。

/** 当前路由归属的一级模块（knowledge 深链优先判定，其余 projectId 路由归测试管理） */
const routeModule = computed<Module>(() =>
  resolveRouteModule({
    inProject: inProject.value,
    section: routeSection(),
    projectId: projectId.value,
    path: route.path,
  }),
)

/** rail 选中模块（跟随路由；点击 testing/knowledge 且无记忆项目时不导航，二级栏显示选择面板） */
const selectedModule = ref<Module>('workbench')

// 选中「测试管理/知识库/AI 分析」时拉取项目列表（store 内有加载态/已加载防抖，重复调用幂等）。
// 此 watch 必须先于下方 routeModule 的 immediate watch 注册：首屏直达项目页时，
// selectedModule 被同步赋值也能入队触发本次拉取
watch(selectedModule, (m) => {
  if (m === 'agents' || m === 'testing' || m === 'knowledge' || m === 'code') void projects.fetchList()
})

// 路由归属模块变化时同步选中模块（immediate 覆盖首屏）
watch(routeModule, (m) => {
  selectedModule.value = m
}, { immediate: true })

// 项目上下文：进入项目路由时确保 current 已加载（菜单可见性用）并同步记忆项目。
// 404/403（项目已删/无权限）时清除记忆项目；网络错误保留待重试。错误提示与回跳
// 交由具体页面处理，这里静默忽略；离开项目路由清空 current 缓存。
watch(
  projectId,
  (id) => {
    if (id) {
      projects.setActiveProject(id)
      if (projects.current?.id !== id) {
        void projects.fetchCurrent(id).catch((err: unknown) => {
          if (err instanceof ApiError && (err.status === 404 || err.status === 403)) {
            projects.clearActiveProject()
          }
        })
      }
    } else {
      projects.clearCurrent()
    }
  },
  { immediate: true },
)

const userName = computed(() => {
  const u = auth.user
  return u ? u.display_name || u.username : ''
})
const userJobRole = computed(() => auth.user?.job_role ?? null)

/** rail 一级模块（系统设置/个人设置移至 rail 底部独立图标，不在此列） */
const railModules = computed<Array<{ key: Module; label: string; icon: Component }>>(() => [
  { key: 'workbench', label: t('nav.workbench'), icon: HomeFilled },
  { key: 'agents', label: 'Agent 工作台', icon: MagicStick },
  { key: 'testing', label: t('nav.testing'), icon: Tickets },
  { key: 'pm', label: t('nav.projectManagement'), icon: Folder },
  { key: 'knowledge', label: t('nav.knowledge'), icon: Reading },
  { key: 'code', label: t('nav.code'), icon: MagicStick },
])

/** 点击 rail：切换模块；testing/knowledge/code 有记忆项目则直达（用例库/知识库/代码分析），
 *  否则留在原地展示选择面板 */
async function onRailClick(m: Module): Promise<void> {
  let path = '/'
  switch (m) {
    case 'agents': {
      const id = projects.activeProjectId
      if (!id) {
        selectedModule.value = m
        return
      }
      path = `/projects/${id}/dashboard`
      break
    }
    case 'testing': {
      const id = projects.activeProjectId
      if (!id) {
        selectedModule.value = m
        return
      }
      path = `/projects/${id}/cases`
      break
    }
    case 'knowledge': {
      const id = projects.activeProjectId
      if (!id) {
        selectedModule.value = m
        return
      }
      path = `/projects/${id}/knowledge`
      break
    }
    case 'code': {
      const id = projects.activeProjectId
      if (!id) {
        selectedModule.value = m
        return
      }
      path = `/projects/${id}/code/analyses`
      break
    }
    case 'workbench':
      path = '/'
      break
    case 'pm':
      path = '/projects'
      break
    case 'system':
      path = '/users'
      break
    case 'profile':
      path = '/settings'
      break
  }
  const failure = await router.push(path) as NavigationFailure | void
  if (isNavigationFailure(failure)) return
  selectedModule.value = m
}

/** 项目内二级菜单：testing = 用例库/测试计划/缺陷/看板（项目设置仅全局管理员，模板内渲染）；
 *  knowledge = 仅知识库；code = 代码分析/分析报告/页面设置（页面设置仅全局管理员） */
const projectMenu = computed(() => {
  if (selectedModule.value === 'agents') {
    return [
      { section: 'dashboard', label: '概览', icon: MagicStick },
      { section: 'agents', label: 'Agents', icon: MagicStick },
      { section: 'skills', label: 'Skills', icon: MagicStick },
      { section: 'evaluations', label: '评测', icon: MagicStick },
      { section: 'iterations', label: '自迭代', icon: MagicStick },
      { section: 'watch-plans', label: '值守', icon: MagicStick },
      { section: 'vault', label: 'Vault', icon: MagicStick },
      { section: 'audit', label: '审计', icon: MagicStick },
    ]
  }
  if (selectedModule.value === 'knowledge') {
    return [
      { section: 'knowledge', label: t('nav.projectKnowledge'), icon: Reading },
      { section: 'skills', label: 'Skills 技能包', icon: MagicStick },
    ]
  }
  if (selectedModule.value === 'code') {
    // section 直接带子路径（code/analyses 等），模板 index 拼路由即得三级路径
    const items: Array<{ section: string; label: string; icon: Component }> = [
      { section: 'code/analyses', label: t('nav.projectCodeAnalyses'), icon: MagicStick },
      { section: 'code/reports', label: t('nav.projectCodeReports'), icon: Document },
    ]
    if (auth.user?.is_admin) {
      items.push({ section: 'code/settings', label: t('nav.projectCodeSettings'), icon: Setting })
    }
    return items
  }
  const items: Array<{ section: string; label: string; icon: Component }> = [
    { section: 'cases', label: t('nav.projectCases'), icon: Document },
    { section: 'plans', label: t('nav.projectPlans'), icon: Calendar },
    { section: 'execution-envs', label: '执行环境', icon: Monitor },
    { section: 'defects', label: t('nav.projectDefects'), icon: Warning },
    { section: 'dashboard', label: t('nav.projectDashboard'), icon: DataBoard },
  ]
  return items
})

/** 非测试/知识库模块的二级菜单（testing 与 knowledge 模块由项目切换器 + 项目菜单单独渲染） */
const subnavItems = computed(() => {
  switch (selectedModule.value) {
    case 'workbench':
      return [{ path: '/', label: t('nav.home'), icon: HomeFilled }]
    case 'pm':
      return [
        { path: '/projects', label: t('nav.projectList'), icon: Folder },
        { path: '/envs', label: t('nav.envManage'), icon: Monitor },
      ]
    case 'system':
      return [
        { path: '/users', label: t('nav.users'), icon: User },
        { path: '/job-roles', label: t('nav.jobRoles'), icon: CollectionTag },
        { path: '/sessions', label: t('nav.sessions'), icon: Switch },
        { path: '/models', label: t('nav.models'), icon: MagicStick },
        { path: '/integrations', label: t('nav.integrations'), icon: Connection },
      ]
    case 'profile':
      return [{ path: '/settings', label: t('nav.settings'), icon: Setting }]
    default:
      return []
  }
})

/** 项目切换器当前值：路由内以 projectId 为准，否则取记忆的选中项目 */
const switcherValue = computed(() => projectId.value || projects.activeProjectId || '')

/** 路径段 → 菜单 section 归属（详情/执行/草稿页归入所属一级菜单高亮；code 模块
 *  三子路由（analyses/reports/settings）与报告详情统一归 code 段，菜单高亮按子段细分） */
const SECTION_MAP: Record<string, string> = {
  cases: 'cases',
  generations: 'cases',
  agents: 'agents',
  'agent-sessions': 'agent-sessions',
  'execution-envs': 'execution-envs',
  plans: 'plans',
  defects: 'defects',
  'defect-drafts': 'defects',
  knowledge: 'knowledge',
  skills: 'skills',
  code: 'code',
  dashboard: 'dashboard',
  evaluations: 'evaluations',
  iterations: 'iterations',
  'watch-plans': 'watch-plans',
  vault: 'vault',
  audit: 'audit',
  settings: 'settings',
}

/** code 模块菜单段（analyses/reports）；settings 段虽与项目设置重名但 code 模块内
 *  路由第 4 段恒为 code，pageTitle/activeIndex 均按子段区分 */
const CODE_SUBS = ['analyses', 'reports', 'settings']

function routeSection(): string {
  if (!inProject.value) return ''
  return SECTION_MAP[route.path.split('/')[3] ?? ''] ?? ''
}

/** code 模块当前子段（analyses/reports/settings；未知段回落 analyses） */
function routeCodeSub(): string {
  const sub = route.path.split('/')[4] ?? ''
  return CODE_SUBS.includes(sub) ? sub : 'analyses'
}

/** 当前激活菜单项（el-menu router 模式高亮；项目子页归入所属一级菜单，code 模块按
 *  子段精确到三级菜单项，报告详情页高亮 reports 项） */
const activeIndex = computed(() => {
  if (!inProject.value) return route.path
  const section = routeSection()
  if (section === 'code') return `/projects/${projectId.value}/code/${routeCodeSub()}`
  return section ? `/projects/${projectId.value}/${section}` : route.path
})

/** 切换项目时可直接保持的业务 section（settings 等管理页回落用例库；
 *  knowledge 在列纯防御——testing 模块下路由 section 不可能为 knowledge；
 *  code 模块由 switchTargetSection 锚定，不在此列） */
const KEEPABLE_SECTIONS = new Set(['cases', 'plans', 'defects', 'knowledge', 'dashboard', 'agents', 'skills', 'evaluations', 'iterations', 'watch-plans', 'vault', 'audit'])

/** 切换/选中项目：knowledge 模块锚定固定落知识库页；其余可保持 section 保持，否则回落到用例库 */
function onSwitchProject(newId: string): void {
  if (!newId || newId === projectId.value) return
  const nextCaseDesignerEnabled = caseDesignerEnabledForProject(projects.current, newId)
  const keepable = new Set([...KEEPABLE_SECTIONS, ...caseDesignerSections(nextCaseDesignerEnabled)])
  const target = switchTargetSection(selectedModule.value, routeSection(), keepable)
  void router.push(`/projects/${newId}/${target}`)
}

/** 选择面板点选项目（与切换器共用跳转逻辑） */
function pickProject(id: string): void {
  onSwitchProject(id)
}

/** 顶栏面包屑项目名（项目加载中/不可用时显示占位） */
const projectLabel = computed(() => projects.current?.name || t('nav.projectUnavailable'))

/** 顶栏面包屑：项目内 = 项目名 / 页面名，否则页面名 */
const pageTitle = computed(() => {
  if (!inProject.value) {
    const titles: Record<string, string> = {
      '/': t('nav.home'),
      '/projects': t('nav.projectList'),
      '/envs': t('nav.envManage'),
      '/users': t('nav.users'),
      '/job-roles': t('nav.jobRoles'),
      '/sessions': t('nav.sessions'),
      '/models': t('nav.models'),
      '/integrations': t('nav.integrations'),
      '/settings': t('nav.settings'),
    }
    return titles[route.path] ?? ''
  }
  const labels: Record<string, string> = {
    cases: t('nav.projectCases'),
    agents: 'Agent 管理',
    'agent-sessions': 'Agent 会话',
    evaluations: '评测与 Rubric',
    iterations: '自迭代',
    vault: '安全与 Worker',
    audit: '系统审计',
    'watch-plans': '值守计划',
    plans: t('nav.projectPlans'),
    defects: t('nav.projectDefects'),
    knowledge: t('nav.projectKnowledge'),
    skills: 'Skills 技能包',
    dashboard: t('nav.projectDashboard'),
    settings: t('nav.projectSettings'),
  }
  if (routeSection() === 'code') {
    const codeLabels: Record<string, string> = {
      analyses: t('nav.projectCodeAnalyses'),
      reports: t('nav.projectCodeReports'),
      settings: t('nav.projectCodeSettings'),
    }
    return codeLabels[routeCodeSub()] ?? ''
  }
  return labels[routeSection()] ?? ''
})

async function onLogout(): Promise<void> {
  await auth.logout()
  // 登出清空项目会话缓存（选中项目/当前项目/列表）
  projects.resetSession()
  await router.push({ name: 'login' })
}
</script>

<template>
  <RouterView v-if="!showChrome" />
  <el-container v-else class="layout">
    <aside class="rail">
      <RouterLink class="rail-brand" to="/" :title="t('app.title')">
        <img class="rail-brand-logo" src="/favicon.svg" :alt="t('app.title')">
      </RouterLink>
      <nav class="rail-nav">
        <el-tooltip v-for="m in railModules" :key="m.key" :content="m.label" placement="right">
          <button class="rail-item" :class="{ active: selectedModule === m.key }" @click="onRailClick(m.key)">
            <el-icon><component :is="m.icon" /></el-icon>
          </button>
        </el-tooltip>
      </nav>
      <div class="rail-spacer" />
      <!-- rail 底部：系统设置（仅全局管理员）+ 个人设置 -->
      <el-tooltip v-if="auth.user?.is_admin" :content="t('nav.system')" placement="right">
        <button
          class="rail-item"
          :class="{ active: selectedModule === 'system' }"
          @click="onRailClick('system')"
        >
          <el-icon><Setting /></el-icon>
        </button>
      </el-tooltip>
      <el-tooltip :content="t('nav.settings')" placement="right">
        <button
          class="rail-item"
          :class="{ active: selectedModule === 'profile' }"
          @click="onRailClick('profile')"
        >
          <el-icon><User /></el-icon>
        </button>
      </el-tooltip>
    </aside>

    <el-aside class="subnav" width="200px">
      <!-- testing / knowledge / code 模块共用：项目切换器 + 项目菜单 + 未选项目时的选择面板 -->
      <template v-if="selectedModule === 'agents' || selectedModule === 'testing' || selectedModule === 'knowledge' || selectedModule === 'code'">
        <div class="subnav-head">
          <el-select
            class="project-switcher"
            :model-value="switcherValue"
            filterable
            :loading="projects.listLoading"
            :placeholder="t('nav.pickProject')"
            popper-class="project-switcher-popper"
            @change="onSwitchProject"
          >
            <!-- label 拼「编号 名称」：选中态与下拉选项显示格式统一（code 为空回落项目名） -->
            <el-option
              v-for="p in projects.list"
              :key="p.id"
              :value="p.id"
              :label="p.code ? p.code + ' ' + p.name : p.name"
            >
              <span class="option-code">{{ p.code }}</span>
              <span class="option-name">{{ p.name }}</span>
            </el-option>
          </el-select>
        </div>
        <el-scrollbar v-if="switcherValue" class="menu-scroll">
          <el-menu :router="true" :default-active="activeIndex">
            <el-menu-item
              v-for="item in projectMenu"
              :key="item.section"
              :index="`/projects/${projectId}/${item.section}`"
            >
              <el-icon><component :is="item.icon" /></el-icon>
              <template #title>{{ item.label }}</template>
            </el-menu-item>
            <el-menu-item
              v-if="selectedModule === 'testing' && projects.canManageProject"
              :index="`/projects/${projectId}/settings`"
            >
              <el-icon><Tools /></el-icon>
              <template #title>{{ t('nav.projectSettings') }}</template>
            </el-menu-item>
          </el-menu>
        </el-scrollbar>
        <div v-else v-loading="projects.listLoading" class="project-picker">
          <div class="picker-title">{{ t('nav.pickProject') }}</div>
          <el-scrollbar class="picker-scroll">
            <button v-for="p in projects.list" :key="p.id" class="picker-item" @click="pickProject(p.id)">
              <span v-if="p.code" class="picker-code">{{ p.code }}</span>
              <span class="picker-name">{{ p.name }}</span>
            </button>
          </el-scrollbar>
          <div v-if="!projects.listLoading && !projects.list.length" class="picker-empty">
            <p>{{ t('nav.noProjectTip') }}</p>
            <RouterLink to="/projects">{{ t('nav.projectList') }}</RouterLink>
          </div>
        </div>
      </template>
      <el-scrollbar v-else class="menu-scroll">
        <el-menu :router="true" :default-active="activeIndex">
          <el-menu-item v-for="item in subnavItems" :key="item.path" :index="item.path">
            <el-icon><component :is="item.icon" /></el-icon>
            <template #title>{{ item.label }}</template>
          </el-menu-item>
        </el-menu>
      </el-scrollbar>
    </el-aside>

    <el-container class="layout-body">
      <el-header class="layout-header">
        <div class="header-title">
          <span v-if="inProject" class="crumb-project">{{ projectLabel }}</span>
          <span v-if="inProject" class="crumb-sep">/</span>
          <span class="crumb-page">{{ pageTitle || t('app.title') }}</span>
        </div>
        <span class="spacer" />
        <span class="user-name">{{ userName }}</span>
        <el-tag
          v-if="userJobRole"
          size="small"
          type="info"
          effect="plain"
          class="user-tag"
          disable-transitions
        >
          {{ userJobRole }}
        </el-tag>
        <el-tag
          v-if="auth.user?.is_admin"
          size="small"
          type="warning"
          effect="plain"
          class="user-tag"
          disable-transitions
        >
          {{ t('nav.adminTag') }}
        </el-tag>
        <el-button link @click="onLogout">{{ t('app.logout') }}</el-button>
      </el-header>
      <el-main class="layout-main">
        <RouterView />
      </el-main>
    </el-container>
  </el-container>
</template>

<style scoped>
.layout {
  --v21-rail-bg: #111827;
  height: 100vh;
  background: var(--bg);
}

/* ===== 一级 rail（56px 图标栏） ===== */
.rail {
  display: flex;
  flex-direction: column;
  align-items: center;
  width: 56px;
  padding: 8px 0;
  background: var(--v21-rail-bg);
  border-right: 1px solid #202B3C;
}

.rail-brand {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  margin-bottom: 8px;
  text-decoration: none;
}

.rail-brand-logo {
  display: block;
  width: 32px;
  height: auto;
  max-height: 32px;
  object-fit: contain;
}

.rail-nav {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.rail-item {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 40px;
  height: 40px;
  font-size: 18px;
  color: #94A3B8;
  cursor: pointer;
  background: none;
  border: none;
  border-radius: 8px;
}

.rail-item:hover,
.rail-item.active {
  color: #fff;
  background: var(--primary);
}

.rail-spacer {
  flex: 1;
}

/* ===== 二级菜单栏（200px） ===== */
.subnav {
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--el-bg-color);
  border-right: 1px solid var(--el-border-color);
}

.subnav-head {
  padding: 12px;
  border-bottom: 1px solid var(--el-border-color-light);
}

.project-switcher {
  width: 100%;
}

.menu-scroll {
  flex: 1;
}

/* el-menu 贴边去默认右边框并收窄菜单项左右留白 */
.menu-scroll :deep(.el-menu) {
  border-right: none;
}

.menu-scroll :deep(.el-menu-item) {
  padding: 0 16px;
}

/* 项目选择面板（测试管理/知识库模块未选项目时） */
.project-picker {
  position: relative;
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  padding: 12px 10px;
}

.picker-title {
  padding: 0 6px 8px;
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.picker-scroll {
  flex: 1;
}

.picker-item {
  display: flex;
  gap: 6px;
  align-items: center;
  width: 100%;
  padding: 8px 10px;
  overflow: hidden;
  font-size: 14px;
  color: var(--el-text-color-regular);
  text-align: left;
  white-space: nowrap;
  cursor: pointer;
  background: none;
  border: none;
  border-radius: 6px;
}

.picker-item:hover {
  color: var(--el-color-primary);
  background: var(--el-color-primary-light-9);
}

.picker-code {
  flex-shrink: 0;
  padding: 0 6px;
  overflow: hidden;
  font-size: 12px;
  line-height: 18px;
  color: var(--el-color-primary);
  background: var(--el-color-primary-light-9);
  border-radius: 3px;
}

.picker-name {
  overflow: hidden;
  text-overflow: ellipsis;
}

.picker-empty {
  padding: 12px 6px 0;
  font-size: 13px;
  color: var(--el-text-color-secondary);
}

.picker-empty p {
  margin: 0 0 4px;
}

.picker-empty a {
  color: var(--el-color-primary);
}

/* 窄屏隐藏二级菜单栏（rail 单层可达一级模块） */
@media (max-width: 767.98px) {
  .subnav {
    display: none;
  }
}

/* ===== 主体 / 顶栏 / 主区（原样） ===== */
.layout-body {
  min-width: 0;
  background: var(--bg);
}

.layout-header {
  display: flex;
  align-items: center;
  gap: 12px;
  height: 56px;
  padding: 0 24px;
  background: #fff;
  border-bottom: 1px solid #e5e6eb;
}

.header-title {
  overflow: hidden;
  font-size: 14px;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.crumb-project {
  color: #86909c;
}

.crumb-sep {
  margin: 0 8px;
  color: #c9cdd4;
}

.crumb-page {
  font-weight: 600;
  color: var(--primary);
}

.spacer {
  flex: 1;
}

.user-name {
  font-size: 13px;
}

.user-tag {
  margin-right: 4px;
}

.layout-main {
  min-width: 0;
  padding: 20px 24px;
  overflow-y: auto;
  background: var(--bg);
}
</style>

<style>
/* 项目切换器下拉选项（popper teleport 到 body，scoped 样式不生效）：短码小字 */
.project-switcher-popper .option-code {
  margin-right: 6px;
  padding: 0 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--el-color-primary);
  background: var(--el-color-primary-light-9);
  border-radius: 3px;
}
</style>
