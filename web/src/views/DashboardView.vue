<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { errorMessage, getProjectDashboard } from '@/api/litmus'
import type {
  DashboardDefectDistribution,
  DashboardModuleCaseCount,
  DashboardPlanTrend,
  DashboardResponse,
} from '@/api/types'
import { useProjectsStore } from '@/stores/projects'
import {
  DEFECT_SEVERITIES,
  DEFECT_STATUSES,
  defectSeverityTagType,
  defectStatusTagType,
} from '@/utils/defects'

// 看板页：GET dashboard 单端点三 section 纯读聚合，Element Plus 组件组合（不引图表库）：
// 模块用例数（表格 + 占比条）/ 计划通过率（表格 + el-progress）/ 缺陷分布（三组 tag 统计卡片）。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))

const dashboard = ref<DashboardResponse | null>(null)
const loading = ref(false)

const modules = computed<DashboardModuleCaseCount[]>(() => dashboard.value?.module_case_counts ?? [])
const plans = computed<DashboardPlanTrend[]>(() => dashboard.value?.plan_trends ?? [])
const distribution = computed<DashboardDefectDistribution | null>(
  () => dashboard.value?.defect_distribution ?? null,
)

/** 占比条的满刻度（用例数最多的模块为 100%） */
const moduleMax = computed(() => Math.max(...modules.value.map((m) => m.case_count), 1))

const defectTotal = computed(() => {
  if (!distribution.value) return 0
  return Object.values(distribution.value.by_status).reduce((sum, n) => sum + n, 0)
})

const impactEndRows = computed(() =>
  distribution.value ? Object.entries(distribution.value.by_impact_end) : [],
)

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  dashboard.value = null
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  await fetchDashboard()
}

async function fetchDashboard(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try {
    dashboard.value = await getProjectDashboard(projectId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function modulePercent(count: number): number {
  return Math.round((count / moduleMax.value) * 100)
}

function ratePercent(rate: number): number {
  return Math.round(rate * 100)
}

function rateStatus(rate: number | null): 'success' | undefined {
  return rate !== null && rate >= 0.8 ? 'success' : undefined
}

function goCases(): void {
  void router.push({ name: 'project-cases', params: { projectId: projectId.value } })
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="dashboard-page">
    <div class="page-head">
      <div>
        <h1>
          <el-tag size="small" disable-transitions>{{ projectsStore.current?.code }}</el-tag>
          {{ t('dashboard.title') }}
        </h1>
        <p class="subtitle">{{ t('dashboard.subtitle') }}</p>
      </div>
      <el-button plain @click="goCases">{{ t('dashboard.backToCases') }}</el-button>
    </div>

    <div v-loading="loading" class="dashboard-body">
      <!-- Section 1：模块用例数（含零用例模块，按 path 排序） -->
      <el-card shadow="never" class="section-card">
        <template #header>{{ t('dashboard.modules.title') }}</template>
        <el-table
          :data="modules"
          size="small"
          :empty-text="t('dashboard.modules.empty')"
          class="section-table"
        >
          <el-table-column prop="path" :label="t('dashboard.modules.path')" min-width="220" show-overflow-tooltip />
          <el-table-column :label="t('dashboard.modules.count')" width="90" align="right">
            <template #default="{ row }">{{ row.case_count }}</template>
          </el-table-column>
          <el-table-column :label="t('dashboard.modules.share')" min-width="180">
            <template #default="{ row }">
              <el-progress
                :percentage="modulePercent(row.case_count)"
                :stroke-width="10"
                :show-text="false"
                class="share-bar"
              />
            </template>
          </el-table-column>
        </el-table>
      </el-card>

      <!-- Section 2：计划通过率（项目全部计划，按创建倒序） -->
      <el-card shadow="never" class="section-card">
        <template #header>{{ t('dashboard.plans.title') }}</template>
        <el-table
          :data="plans"
          size="small"
          :empty-text="t('dashboard.plans.empty')"
          class="section-table"
        >
          <el-table-column prop="name" :label="t('dashboard.plans.name')" min-width="180" show-overflow-tooltip />
          <el-table-column :label="t('dashboard.plans.status')" width="90">
            <template #default="{ row }">
              <el-tag size="small" disable-transitions>{{ t(`plans.status.${row.status}`) }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column :label="t('dashboard.plans.total')" width="80" align="right">
            <template #default="{ row }">{{ row.total }}</template>
          </el-table-column>
          <el-table-column :label="t('dashboard.plans.passed')" width="80" align="right">
            <template #default="{ row }">{{ row.passed }}</template>
          </el-table-column>
          <el-table-column :label="t('dashboard.plans.failed')" width="80" align="right">
            <template #default="{ row }">{{ row.failed }}</template>
          </el-table-column>
          <el-table-column :label="t('dashboard.plans.blocked')" width="80" align="right">
            <template #default="{ row }">{{ row.blocked }}</template>
          </el-table-column>
          <el-table-column :label="t('dashboard.plans.skipped')" width="80" align="right">
            <template #default="{ row }">{{ row.skipped }}</template>
          </el-table-column>
          <el-table-column :label="t('dashboard.plans.rate')" width="180">
            <template #default="{ row }">
              <el-progress
                v-if="row.pass_rate !== null"
                :percentage="ratePercent(row.pass_rate)"
                :status="rateStatus(row.pass_rate)"
                :stroke-width="12"
                class="rate-bar"
              />
              <span v-else class="none-text">{{ t('dashboard.plans.rateNone') }}</span>
            </template>
          </el-table-column>
        </el-table>
      </el-card>

      <!-- Section 3：缺陷分布（状态/严重级/影响端三组 tag 统计卡片） -->
      <el-card shadow="never" class="section-card">
        <template #header>
          {{ t('dashboard.defects.title') }}
          <span class="section-extra">（{{ t('dashboard.defects.total', { count: defectTotal }) }}）</span>
        </template>
        <el-empty
          v-if="distribution && defectTotal === 0"
          :description="t('dashboard.defects.empty')"
          :image-size="60"
        />
        <el-row v-else-if="distribution" :gutter="16">
          <el-col :xs="24" :sm="8">
            <div class="stat-block">
              <div class="stat-title">{{ t('dashboard.defects.byStatus') }}</div>
              <div v-for="s in DEFECT_STATUSES" :key="s" class="stat-row">
                <el-tag size="small" :type="defectStatusTagType(s)" disable-transitions>
                  {{ t(`defects.status.${s}`) }}
                </el-tag>
                <span class="stat-count">{{ distribution.by_status[s] }}</span>
              </div>
            </div>
          </el-col>
          <el-col :xs="24" :sm="8">
            <div class="stat-block">
              <div class="stat-title">{{ t('dashboard.defects.bySeverity') }}</div>
              <div v-for="s in DEFECT_SEVERITIES" :key="s" class="stat-row">
                <el-tag size="small" :type="defectSeverityTagType(s)" disable-transitions>
                  {{ s }}
                </el-tag>
                <span class="stat-count">{{ distribution.by_severity[s] }}</span>
              </div>
            </div>
          </el-col>
          <el-col :xs="24" :sm="8">
            <div class="stat-block">
              <div class="stat-title">{{ t('dashboard.defects.byImpactEnd') }}</div>
              <div v-for="[end, count] in impactEndRows" :key="end" class="stat-row">
                <el-tag size="small" type="info" effect="plain" disable-transitions>{{ end }}</el-tag>
                <span class="stat-count">{{ count }}</span>
              </div>
              <div v-if="impactEndRows.length === 0" class="none-text">
                {{ t('dashboard.defects.noImpactEnd') }}
              </div>
            </div>
          </el-col>
        </el-row>
      </el-card>
    </div>
  </div>
</template>

<style scoped>
.dashboard-page {
  min-height: 320px;
}

.page-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  margin-bottom: 16px;
}

.page-head h1 {
  display: flex;
  gap: 8px;
  align-items: center;
  margin: 0;
  font-size: 20px;
}

.subtitle {
  margin: 4px 0 0;
  font-size: 13px;
  color: #86909c;
}

.dashboard-body {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.section-card {
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.section-extra {
  font-size: 13px;
  font-weight: normal;
  color: #86909c;
}

.section-table {
  width: 100%;
}

.share-bar {
  max-width: 260px;
}

.rate-bar {
  max-width: 150px;
}

.stat-block {
  min-height: 120px;
  padding: 12px;
  background: #f7f8fa;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.stat-title {
  margin-bottom: 8px;
  font-size: 13px;
  font-weight: 600;
}

.stat-row {
  display: flex;
  gap: 8px;
  align-items: center;
  justify-content: space-between;
  padding: 3px 0;
}

.stat-row :deep(.el-tag) {
  justify-self: flex-start;
}

.stat-count {
  font-size: 14px;
  font-weight: 600;
}

.none-text {
  font-size: 13px;
  color: #86909c;
}
</style>
