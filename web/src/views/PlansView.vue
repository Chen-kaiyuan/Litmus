<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { deleteTestPlan, errorMessage } from '@/api/litmus'
import type { TestPlanInfo, TestPlanStatus } from '@/api/types'
import PlanCreateDialog from '@/components/PlanCreateDialog.vue'
import { usePlansStore } from '@/stores/plans'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'

// 计划列表页：项目下测试计划（状态 + 执行进度）；新建弹窗勾选用例；行点击进入执行页。
// 写操作（新建/删除）按身份权限可见（资源域 plans：canWritePlans，管理员直过）。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()
const plansStore = usePlansStore()

const projectId = computed(() => String(route.params.projectId ?? ''))

const createVisible = ref(false)

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  try {
    await plansStore.init(projectId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

function statusTagType(status: TestPlanStatus): 'info' | 'primary' | 'success' {
  if (status === 'completed') return 'success'
  if (status === 'in_progress') return 'primary'
  return 'info'
}

function progressPercent(row: TestPlanInfo): number {
  if (row.items_total === 0) return 0
  return Math.round((row.items_done / row.items_total) * 100)
}

function openExecute(row: TestPlanInfo): void {
  void router.push({
    name: 'plan-execute',
    params: { projectId: projectId.value, planId: row.id },
  })
}

function openCreate(): void {
  createVisible.value = true
}

function onCreated(): void {
  void plansStore.fetchPlans()
}

function onDelete(row: TestPlanInfo): void {
  ElMessageBox.confirm(t('plans.list.deleteConfirm', { name: row.name }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteTestPlan(row.id)
        ElMessage.success(t('plans.list.deleted'))
        await plansStore.fetchPlans()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}

function goCases(): void {
  void router.push({ name: 'project-cases', params: { projectId: projectId.value } })
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="plans-page">
    <div class="project-head">
      <div>
        <h1>
          <el-tag size="small" disable-transitions>{{ projectsStore.current?.code }}</el-tag>
          {{ projectsStore.current?.name }}
        </h1>
        <p v-if="projectsStore.current?.description" class="subtitle">{{ projectsStore.current.description }}</p>
      </div>
    </div>

    <section class="plans-main">
      <div class="list-toolbar">
        <el-button plain @click="goCases">{{ t('plans.list.backToCases') }}</el-button>
        <span class="toolbar-spacer" />
        <el-button type="primary" :disabled="!projectsStore.canWritePlans" @click="openCreate">
          {{ t('plans.list.create') }}
        </el-button>
      </div>

      <el-table
        :data="plansStore.plans"
        v-loading="plansStore.plansLoading"
        :empty-text="t('plans.list.empty')"
        class="plans-table"
        @row-click="openExecute"
      >
        <el-table-column prop="name" :label="t('plans.fields.name')" min-width="180" show-overflow-tooltip />
        <el-table-column prop="description" :label="t('plans.fields.description')" min-width="180" show-overflow-tooltip>
          <template #default="{ row }">{{ row.description || '—' }}</template>
        </el-table-column>
        <el-table-column :label="t('plans.fields.status')" width="100">
          <template #default="{ row }">
            <el-tag size="small" :type="statusTagType(row.status)" disable-transitions>
              {{ t(`plans.status.${row.status}`) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('plans.fields.progress')" width="180">
          <template #default="{ row }">
            <el-progress
              :percentage="progressPercent(row as TestPlanInfo)"
              :stroke-width="10"
              :format="() => `${row.items_done}/${row.items_total}`"
            />
          </template>
        </el-table-column>
        <el-table-column :label="t('plans.fields.createdBy')" width="110">
          <template #default="{ row }">{{ plansStore.memberName(row.created_by) }}</template>
        </el-table-column>
        <el-table-column :label="t('plans.fields.updatedAt')" width="170">
          <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column width="170">
          <template #default="{ row }">
            <el-button size="small" text type="primary" @click.stop="openExecute(row as TestPlanInfo)">
              {{ t('plans.list.execute') }}
            </el-button>
            <el-button
              size="small"
              text
              type="danger"
              :disabled="!projectsStore.canWritePlans"
              @click.stop="onDelete(row as TestPlanInfo)"
            >
              {{ t('common.delete') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>

    <PlanCreateDialog v-model="createVisible" :project-id="projectId" @created="onCreated" />
  </div>
</template>

<style scoped>
.plans-page {
  min-height: 320px;
}

.project-head {
  margin-bottom: 16px;
}

.project-head h1 {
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

.plans-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.list-toolbar {
  display: flex;
  gap: 12px;
  margin-bottom: 12px;
}

.toolbar-spacer {
  flex: 1;
}

.plans-table {
  cursor: pointer;
}
</style>
