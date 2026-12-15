<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { errorMessage, getTestPlan } from '@/api/litmus'
import type { PlanItemDetail, TestPlanDetail, TestPlanStatus } from '@/api/types'
import PlanItemExecuteDrawer from '@/components/PlanItemExecuteDrawer.vue'
import { usePlansStore } from '@/stores/plans'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'

// 执行页：打开计划 → items 列表（快照 case_no/title/priority + 当前汇总结果）→ 行点击进入执行抽屉
// （逐步骤标记 + 实际结果 + note → 提交；失败/受阻项附件与一键缺陷草稿）。提交后整刷计划详情。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()
const plansStore = usePlansStore()

const projectId = computed(() => String(route.params.projectId ?? ''))
const planId = computed(() => String(route.params.planId ?? ''))

const detail = ref<TestPlanDetail | null>(null)
const loading = ref(false)

const drawerVisible = ref(false)
const activeItem = ref<PlanItemDetail | null>(null)

watch([projectId, planId], () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value || !planId.value) return
  detail.value = null
  activeItem.value = null
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  // 用户名（执行人展示）；计划列表一并拉取（返回列表页时数据已新）
  try {
    await plansStore.init(projectId.value)
  } catch {
    // 用户名加载失败不阻断执行，仅回退显示用户 ID
  }
  await fetchDetail()
}

async function fetchDetail(): Promise<void> {
  if (!planId.value) return
  loading.value = true
  try {
    detail.value = await getTestPlan(planId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'project-plans', params: { projectId: projectId.value } })
  } finally {
    loading.value = false
  }
}

function statusTagType(status: TestPlanStatus): 'info' | 'primary' | 'success' {
  if (status === 'completed') return 'success'
  if (status === 'in_progress') return 'primary'
  return 'info'
}

function priorityTagType(priority: string): 'danger' | 'warning' | 'primary' | 'info' {
  if (priority === 'P0') return 'danger'
  if (priority === 'P1') return 'warning'
  if (priority === 'P2') return 'primary'
  return 'info'
}

function resultTagType(result: PlanItemDetail['result']): 'success' | 'danger' | 'warning' | 'info' {
  if (result === 'passed') return 'success'
  if (result === 'failed') return 'danger'
  if (result === 'blocked') return 'warning'
  return 'info'
}

function progressPercent(): number {
  const d = detail.value
  if (!d || d.items_total === 0) return 0
  return Math.round((d.items_done / d.items_total) * 100)
}

function openItem(row: PlanItemDetail): void {
  activeItem.value = row
  drawerVisible.value = true
}

/** 提交/覆盖执行结果后：更新详情（items 与计划状态流转随之刷新，抽屉保持打开） */
function onSubmitted(newDetail: TestPlanDetail): void {
  detail.value = newDetail
  const item = newDetail.items.find((it) => it.id === activeItem.value?.id)
  if (item) activeItem.value = item
}

function goPlans(): void {
  void router.push({ name: 'project-plans', params: { projectId: projectId.value } })
}
</script>

<template>
  <div v-loading="loading" class="execute-page">
    <div class="plan-head">
      <div>
        <h1>
          <el-tag
            v-if="detail"
            size="small"
            :type="statusTagType(detail.status)"
            disable-transitions
          >
            {{ t(`plans.status.${detail.status}`) }}
          </el-tag>
          {{ detail?.name ?? '…' }}
        </h1>
        <p v-if="detail?.description" class="subtitle">{{ detail.description }}</p>
        <div v-if="detail" class="progress-row">
          <el-progress
            :percentage="progressPercent()"
            :stroke-width="10"
            class="progress-bar"
            :format="() => `${detail!.items_done}/${detail!.items_total}`"
          />
          <el-button plain size="small" @click="goPlans">{{ t('plans.execute.backToPlans') }}</el-button>
        </div>
      </div>
    </div>

    <section class="items-main">
      <el-table
        :data="detail?.items ?? []"
        :empty-text="t('plans.execute.empty')"
        class="items-table"
        @row-click="openItem"
      >
        <el-table-column width="140">
          <template #default="{ row }">
            <el-tag size="small" :type="priorityTagType(row.snapshot.priority)" disable-transitions>
              {{ row.snapshot.priority }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column width="150">
          <template #default="{ row }">{{ row.snapshot.case_no }}</template>
        </el-table-column>
        <el-table-column :label="t('cases.fields.title')" min-width="220" show-overflow-tooltip>
          <template #default="{ row }">{{ row.snapshot.title }}</template>
        </el-table-column>
        <el-table-column :label="t('plans.fields.result')" width="100">
          <template #default="{ row }">
            <el-tag v-if="row.result" size="small" :type="resultTagType(row.result)" disable-transitions>
              {{ t(`plans.result.${row.result}`) }}
            </el-tag>
            <span v-else class="result-none">{{ t('plans.result.none') }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('plans.fields.executedBy')" width="110">
          <template #default="{ row }">{{ plansStore.memberName(row.executed_by) || '—' }}</template>
        </el-table-column>
        <el-table-column :label="t('plans.fields.executedAt')" width="170">
          <template #default="{ row }">{{ formatDateTime(row.executed_at) || '—' }}</template>
        </el-table-column>
        <el-table-column width="90">
          <template #default>
            <el-button size="small" text type="primary">{{ t('plans.execute.openItem') }}</el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>

    <PlanItemExecuteDrawer
      v-if="activeItem"
      v-model="drawerVisible"
      :plan-id="planId"
      :item="activeItem"
      :can-write="projectsStore.canWriteExecutions"
      @submitted="onSubmitted"
    />
  </div>
</template>

<style scoped>
.execute-page {
  min-height: 320px;
}

.plan-head {
  margin-bottom: 16px;
}

.plan-head h1 {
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

.progress-row {
  display: flex;
  gap: 16px;
  align-items: center;
  margin-top: 8px;
}

.progress-bar {
  width: 320px;
}

.items-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.items-table {
  cursor: pointer;
}

.result-none {
  font-size: 13px;
  color: #86909c;
}
</style>
