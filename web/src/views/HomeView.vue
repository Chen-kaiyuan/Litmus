<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { errorMessage, getOverview } from '@/api/litmus'
import type { OverviewResponse, OverviewTodoItem } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useHealthStore } from '@/stores/health'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import { defectSeverityTagType, defectStatusTagType } from '@/utils/defects'

// 工作台首页：全局概览（GET /dashboard/overview 按可见项目聚合）+ 我的待办表格 +
// 快捷入口 + 最近项目卡片。不引图表库，Element Plus 组件组合（参考 DashboardView 风格）。
const { t } = useI18n()
const router = useRouter()
const auth = useAuthStore()
const health = useHealthStore()
const projects = useProjectsStore()

const overview = ref<OverviewResponse | null>(null)

const userName = computed(() => {
  const u = auth.user
  return u ? u.display_name || u.username : ''
})

const statusText = computed(() =>
  t(health.status === 'ok' ? 'home.ok' : health.status === 'error' ? 'home.error' : 'home.unknown'),
)

const healthTagType = computed(() =>
  health.status === 'ok' ? 'success' : health.status === 'error' ? 'danger' : 'info',
)

// 当前日期（长格式：2026年12月4日 星期五）
const today = new Date().toLocaleDateString('zh-CN', {
  year: 'numeric',
  month: 'long',
  day: 'numeric',
  weekday: 'long',
})

const todoItems = computed<OverviewTodoItem[]>(() => overview.value?.my_todo ?? [])

/** 最近项目：activeProjectId 对应项目排首位，最多 6 张 */
const recentProjects = computed(() => {
  const list = projects.list
  const activeId = projects.activeProjectId
  if (!activeId) return list.slice(0, 6)
  const first = list.find((p) => p.id === activeId)
  const rest = list.filter((p) => p.id !== activeId)
  return first ? [first, ...rest].slice(0, 6) : rest.slice(0, 6)
})

const hasActiveProject = computed(() => projects.activeProjectId !== null)

onMounted(() => {
  void health.check()
  void projects.fetchList() // 已有缓存则复用（store 内防抖）
  void fetchOverview()
})

async function fetchOverview(): Promise<void> {
  try {
    overview.value = await getOverview()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

/** 待办行点击直达缺陷详情 */
function goDefect(row: OverviewTodoItem): void {
  void router.push({ name: 'defect-detail', params: { projectId: row.project_id, defectId: row.id } })
}

/** 进入当前项目用例库；未选项目时跳项目列表（先选项目） */
function goActiveCases(): void {
  const id = projects.activeProjectId
  if (id) void router.push({ name: 'project-cases', params: { projectId: id } })
  else void router.push({ name: 'projects' })
}

/** AI 生成用例：生成向导入口在用例库页，跳当前项目用例库 */
function goAiCases(): void {
  const id = projects.activeProjectId
  if (id) void router.push({ name: 'project-cases', params: { projectId: id } })
}

function goNewDefect(): void {
  const id = projects.activeProjectId
  if (id) void router.push({ name: 'project-defects', params: { projectId: id } })
}

function goNewPlan(): void {
  const id = projects.activeProjectId
  if (id) void router.push({ name: 'project-plans', params: { projectId: id } })
}

function goProjects(): void {
  void router.push({ name: 'projects' })
}

function goCases(projectId: string): void {
  void router.push({ name: 'project-cases', params: { projectId } })
}

async function onLogout(): Promise<void> {
  await auth.logout()
  await router.push({ name: 'login' })
}
</script>

<template>
  <div class="workbench-page">
    <!-- 顶部条：欢迎 + 身份 + 日期；右侧后端健康 + 退出登录 -->
    <div class="workbench-head">
      <div class="head-left">
        <h1>{{ t('home.welcome', { name: userName }) }}</h1>
        <el-tag v-if="auth.user?.job_role" size="small" type="info" effect="plain" disable-transitions>
          {{ auth.user.job_role }}
        </el-tag>
        <span class="head-date">{{ today }}</span>
      </div>
      <div class="head-right">
        <el-tooltip :content="t('home.endpoint')" placement="bottom">
          <el-tag :type="healthTagType" size="small" disable-transitions>{{ statusText }}</el-tag>
        </el-tooltip>
        <el-button text @click="onLogout">{{ t('home.logout') }}</el-button>
      </div>
    </div>

    <!-- 统计卡行：项目 / 用例 / 缺陷（未关闭）/ 测试计划 / 我的待办 -->
    <div v-loading="!overview" class="stats-grid">
      <el-card shadow="never" class="stat-card">
        <div class="stat-value">{{ overview?.projects_count ?? '—' }}</div>
        <div class="stat-label">{{ t('home.stats.projects') }}</div>
      </el-card>
      <el-card shadow="never" class="stat-card">
        <div class="stat-value">{{ overview?.cases_count ?? '—' }}</div>
        <div class="stat-label">{{ t('home.stats.cases') }}</div>
      </el-card>
      <el-card shadow="never" class="stat-card">
        <div class="stat-value">{{ overview?.defects_count ?? '—' }}</div>
        <div class="stat-label">{{ t('home.stats.defects') }}</div>
        <div class="stat-sub">{{ t('home.stats.defectsOpen', { n: overview?.defects_open_count ?? 0 }) }}</div>
      </el-card>
      <el-card shadow="never" class="stat-card">
        <div class="stat-value">{{ overview?.plans_count ?? '—' }}</div>
        <div class="stat-label">{{ t('home.stats.plans') }}</div>
      </el-card>
      <el-card shadow="never" class="stat-card">
        <div class="stat-value">{{ todoItems.length }}</div>
        <div class="stat-label">{{ t('home.stats.todo') }}</div>
      </el-card>
    </div>

    <!-- 中部两栏：我的待办表格 + 快捷入口 -->
    <el-row :gutter="16" class="panel-row">
      <el-col :xs="24" :md="16">
        <el-card shadow="never" class="panel-card">
          <template #header>
            <div class="card-head">
              <span>{{ t('home.todo.cardTitle') }}</span>
              <span class="card-head-extra">{{ t('home.todo.total', { n: todoItems.length }) }}</span>
            </div>
          </template>
          <el-table
            :data="todoItems"
            size="small"
            class="todo-table"
            row-class-name="todo-row"
            @row-click="goDefect"
          >
            <template #empty>
              <el-empty :description="t('home.todo.empty')" :image-size="60" />
            </template>
            <el-table-column :label="t('home.todo.severity')" width="80">
              <template #default="{ row }">
                <el-tag size="small" :type="defectSeverityTagType(row.severity)" disable-transitions>
                  {{ row.severity }}
                </el-tag>
              </template>
            </el-table-column>
            <el-table-column :label="t('home.todo.status')" width="100">
              <template #default="{ row }">
                <el-tag size="small" :type="defectStatusTagType(row.status)" disable-transitions>
                  {{ t(`defects.status.${row.status}`) }}
                </el-tag>
              </template>
            </el-table-column>
            <el-table-column :label="t('home.todo.project')" width="180">
              <template #default="{ row }">
                <el-tag size="small" disable-transitions>{{ row.project_code }}</el-tag>
                <span class="todo-project-name">{{ row.project_name }}</span>
              </template>
            </el-table-column>
            <el-table-column :label="t('home.todo.title')" min-width="200" show-overflow-tooltip>
              <template #default="{ row }">{{ row.title }}</template>
            </el-table-column>
            <el-table-column :label="t('home.todo.updatedAt')" width="160">
              <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
            </el-table-column>
          </el-table>
        </el-card>
      </el-col>
      <el-col :xs="24" :md="8">
        <el-card shadow="never" class="panel-card">
          <template #header>{{ t('home.quick.title') }}</template>
          <div class="quick-list">
            <el-button type="primary" plain @click="goActiveCases">
              {{ t('home.quick.cases') }}
            </el-button>
            <el-tooltip :disabled="hasActiveProject" :content="t('home.needProject')" placement="top">
              <span class="quick-item-wrap">
                <el-button :disabled="!hasActiveProject" @click="goAiCases">
                  {{ t('home.quick.aiCases') }}
                </el-button>
              </span>
            </el-tooltip>
            <el-tooltip :disabled="hasActiveProject" :content="t('home.needProject')" placement="top">
              <span class="quick-item-wrap">
                <el-button :disabled="!hasActiveProject" @click="goNewDefect">
                  {{ t('home.quick.newDefect') }}
                </el-button>
              </span>
            </el-tooltip>
            <el-tooltip :disabled="hasActiveProject" :content="t('home.needProject')" placement="top">
              <span class="quick-item-wrap">
                <el-button :disabled="!hasActiveProject" @click="goNewPlan">
                  {{ t('home.quick.newPlan') }}
                </el-button>
              </span>
            </el-tooltip>
            <el-button plain @click="goProjects">{{ t('home.quick.projects') }}</el-button>
          </div>
        </el-card>
      </el-col>
    </el-row>

    <!-- 底部：最近项目卡片网格 -->
    <el-card shadow="never" class="section-card">
      <template #header>{{ t('home.recent.title') }}</template>
      <el-empty
        v-if="!projects.listLoading && recentProjects.length === 0"
        :description="t('home.recent.empty')"
        :image-size="60"
      />
      <el-row v-else :gutter="16">
        <el-col v-for="p in recentProjects" :key="p.id" :xs="12" :sm="8" :md="4">
          <div class="recent-card">
            <div class="recent-head">
              <el-tag size="small" disable-transitions>{{ p.code }}</el-tag>
            </div>
            <div class="recent-name">{{ p.name }}</div>
            <p class="recent-desc">{{ p.description || '—' }}</p>
            <el-link type="primary" :underline="false" @click="goCases(p.id)">
              {{ t('home.recent.enter') }} →
            </el-link>
          </div>
        </el-col>
      </el-row>
    </el-card>
  </div>
</template>

<style scoped>
.workbench-page {
  max-width: 1200px;
  margin: 0 auto;
}

/* ===== 顶部条 ===== */
.workbench-head {
  display: flex;
  gap: 12px;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 16px;
}

.head-left {
  display: flex;
  gap: 10px;
  align-items: center;
  min-width: 0;
}

.head-left h1 {
  margin: 0;
  font-size: 20px;
  white-space: nowrap;
}

.head-date {
  font-size: 13px;
  color: #86909c;
  white-space: nowrap;
}

.head-right {
  display: flex;
  gap: 8px;
  align-items: center;
  white-space: nowrap;
}

/* ===== 统计卡行（grid 自适应 5 列） ===== */
.stats-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
  gap: 16px;
  margin-bottom: 16px;
  min-height: 100px;
}

.stat-card {
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.stat-card :deep(.el-card__body) {
  padding: 16px;
}

.stat-value {
  font-size: 28px;
  font-weight: 700;
  line-height: 1.2;
}

.stat-label {
  margin-top: 6px;
  font-size: 13px;
  color: #4e5969;
}

.stat-sub {
  margin-top: 2px;
  font-size: 12px;
  color: #86909c;
}

/* ===== 中部两栏 ===== */
.panel-row {
  margin-bottom: 16px;
}

.panel-card {
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.card-head-extra {
  font-size: 13px;
  font-weight: normal;
  color: #86909c;
}

.todo-table {
  width: 100%;
}

.todo-table :deep(.todo-row) {
  cursor: pointer;
}

.todo-project-name {
  margin-left: 6px;
  font-size: 13px;
  color: #4e5969;
}

/* ===== 快捷入口（纵向按钮组） ===== */
.quick-list {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.quick-list :deep(.el-button) {
  width: 100%;
  margin: 0;
}

.quick-item-wrap {
  display: block;
  width: 100%;
}

/* ===== 最近项目卡片 ===== */
.section-card {
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.recent-card {
  padding: 12px;
  margin-bottom: 16px;
  background: #f7f8fa;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.recent-head {
  margin-bottom: 8px;
}

.recent-name {
  overflow: hidden;
  font-size: 15px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.recent-desc {
  height: 20px;
  margin: 6px 0 10px;
  overflow: hidden;
  font-size: 13px;
  color: #86909c;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
