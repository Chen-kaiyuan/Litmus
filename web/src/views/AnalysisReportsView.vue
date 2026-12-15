<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { downloadCodeReport, errorMessage, listCodeAnalyses } from '@/api/litmus'
import type { CodeAnalysisInfo } from '@/api/types'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import { dimensionLabel, findingSeverityTag, severityCountTags } from '@/utils/code'

const PAGE_SIZE = 20

// 分析报告页（M7）：done 状态的分析列表（复用列表接口 status=done）——MR 标题/时间/
// 维度/级别统计（P0~P3 计数 tag）；行点击或「打开报告」进报告详情路由（双 Tab）。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))

const items = ref<CodeAnalysisInfo[]>([])
const total = ref(0)
const page = ref(1)
const loading = ref(false)

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  page.value = 1
  items.value = []
  total.value = 0
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  await fetchList()
}

async function fetchList(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try {
    const res = await listCodeAnalyses(projectId.value, {
      status: 'done',
      limit: PAGE_SIZE,
      offset: (page.value - 1) * PAGE_SIZE,
    })
    items.value = res.items
    total.value = res.total
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function onPageChange(): void {
  void fetchList()
}

function openDetail(row: CodeAnalysisInfo): void {
  void router.push({
    name: 'code-report-detail',
    params: { projectId: projectId.value, analysisId: row.id },
  })
}

async function onExport(row: CodeAnalysisInfo): Promise<void> {
  try {
    await downloadCodeReport(projectId.value, row.id)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="reports-page">
    <div class="project-head">
      <div>
        <h1>
          <el-tag size="small" disable-transitions>{{ projectsStore.current?.code }}</el-tag>
          {{ projectsStore.current?.name }}
        </h1>
        <p v-if="projectsStore.current?.description" class="subtitle">{{ projectsStore.current.description }}</p>
      </div>
    </div>

    <section class="list-main">
      <el-table
        :data="items"
        v-loading="loading"
        :empty-text="t('codeAnalysis.reports.empty')"
        class="reports-table"
        @row-click="openDetail"
      >
        <el-table-column :label="t('codeAnalysis.fields.mrTitle')" min-width="240" show-overflow-tooltip>
          <template #default="{ row }">
            <span v-if="(row as CodeAnalysisInfo).mr_title">{{ (row as CodeAnalysisInfo).mr_title }}</span>
            <span v-else class="none-text">MR !{{ (row as CodeAnalysisInfo).gitlab_mr_iid }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.fields.createdAt')" width="170">
          <template #default="{ row }">{{ formatDateTime((row as CodeAnalysisInfo).created_at) }}</template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.fields.dimensions')" min-width="150">
          <template #default="{ row }">
            <template v-if="(row as CodeAnalysisInfo).dimensions.length > 0">
              <el-tag
                v-for="d in (row as CodeAnalysisInfo).dimensions"
                :key="d.key + ':' + d.value"
                size="small"
                type="info"
                effect="plain"
                disable-transitions
                class="dim-tag"
              >
                {{ dimensionLabel(d) }}
              </el-tag>
            </template>
            <span v-else class="none-text">—</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.reports.counts')" width="170">
          <template #default="{ row }">
            <el-tag
              v-for="tag in severityCountTags((row as CodeAnalysisInfo).findings)"
              :key="tag.severity"
              size="small"
              :type="findingSeverityTag(tag.severity).type"
              :effect="findingSeverityTag(tag.severity).effect"
              disable-transitions
              class="count-tag"
            >
              {{ tag.severity }} {{ tag.count }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column width="170">
          <template #default="{ row }">
            <el-button size="small" text type="primary" @click.stop="openDetail(row as CodeAnalysisInfo)">
              {{ t('codeAnalysis.reports.open') }}
            </el-button>
            <el-button size="small" text type="primary" @click.stop="onExport(row as CodeAnalysisInfo)">
              {{ t('codeAnalysis.actions.export') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>

      <el-pagination
        v-model:current-page="page"
        class="list-pagination"
        layout="total, prev, pager, next"
        :page-size="PAGE_SIZE"
        :total="total"
        @current-change="onPageChange"
      />
    </section>
  </div>
</template>

<style scoped>
.reports-page {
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

.list-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.reports-table {
  cursor: pointer;
}

.dim-tag {
  margin-right: 4px;
}

.count-tag {
  margin-right: 4px;
  font-weight: 600;
}

.list-pagination {
  justify-content: flex-end;
  margin-top: 12px;
}

.none-text {
  font-size: 13px;
  color: #86909c;
}
</style>
