<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { Search } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { errorMessage, fetchAllUsers, listDefects } from '@/api/litmus'
import type { DefectInfo, DefectSeverity, DefectStatus, UserBrief } from '@/api/types'
import DefectCreateDialog from '@/components/DefectCreateDialog.vue'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import {
  DEFECT_SEVERITIES,
  DEFECT_STATUSES,
  defectPriorityTagType,
  defectSeverityTagType,
  defectStatusTagType,
} from '@/utils/defects'

const PAGE_SIZE = 20

// 缺陷列表页：状态/严重级/关键词/指派人过滤 + 分页；行点击进入详情。
// 用户名映射在组件内维护（指派人列显示与过滤下拉共用，数据源=全量用户简表）。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))

const defects = ref<DefectInfo[]>([])
const total = ref(0)
const page = ref(1)
const loading = ref(false)

const keyword = ref('')
const statusFilter = ref<DefectStatus | ''>('')
const severityFilter = ref<DefectSeverity | ''>('')
const assigneeFilter = ref('')

const users = ref<UserBrief[]>([])
const userNames = ref<Record<string, string>>({})

const createVisible = ref(false)

/** 新建缺陷入口显隐：复用缺陷创建/评论权限（身份权限 defects:write 收窄；全局管理员全放行） */
const canCreateDefect = computed(() => projectsStore.canCommentDefects)

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  page.value = 1
  keyword.value = ''
  statusFilter.value = ''
  severityFilter.value = ''
  assigneeFilter.value = ''
  defects.value = []
  total.value = 0
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  try {
    const list = await fetchAllUsers()
    users.value = list
    const names: Record<string, string> = {}
    for (const u of list) names[u.id] = u.display_name || u.username
    userNames.value = names
  } catch {
    // 用户名仅用于展示与过滤，失败时回退显示用户 ID
    users.value = []
    userNames.value = {}
  }
  await fetchDefects()
}

async function fetchDefects(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try {
    const res = await listDefects(projectId.value, {
      status: statusFilter.value || undefined,
      severity: severityFilter.value || undefined,
      keyword: keyword.value.trim() || undefined,
      assignee_id: assigneeFilter.value || undefined,
      limit: PAGE_SIZE,
      offset: (page.value - 1) * PAGE_SIZE,
    })
    defects.value = res.items
    total.value = res.total
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function onFilterChange(): void {
  page.value = 1
  void fetchDefects()
}

function onKeywordSearch(): void {
  onFilterChange()
}

function onPageChange(): void {
  void fetchDefects()
}

function memberName(id: string | null): string {
  if (!id) return ''
  return userNames.value[id] ?? id
}

function openDetail(row: DefectInfo): void {
  void router.push({
    name: 'defect-detail',
    params: { projectId: projectId.value, defectId: row.id },
  })
}

function goCases(): void {
  void router.push({ name: 'project-cases', params: { projectId: projectId.value } })
}

function goDrafts(): void {
  void router.push({ name: 'project-defect-drafts', params: { projectId: projectId.value } })
}

function openCreate(): void {
  createVisible.value = true
}

/** 新建成功：回第一页重拉（列表按创建倒序，新缺陷在顶部） */
function onDefectCreated(): void {
  page.value = 1
  void fetchDefects()
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="defects-page">
    <div class="project-head">
      <div>
        <h1>
          <el-tag size="small" disable-transitions>{{ projectsStore.current?.code }}</el-tag>
          {{ projectsStore.current?.name }}
        </h1>
        <p v-if="projectsStore.current?.description" class="subtitle">{{ projectsStore.current.description }}</p>
      </div>
    </div>

    <section class="defects-main">
      <div class="list-toolbar">
        <el-input
          v-model="keyword"
          :prefix-icon="Search"
          :placeholder="t('defects.list.searchPlaceholder')"
          clearable
          class="keyword-input"
          @keyup.enter="onKeywordSearch"
          @clear="onKeywordSearch"
        />
        <el-select
          v-model="statusFilter"
          :placeholder="t('defects.list.statusPlaceholder')"
          clearable
          class="status-select"
          @change="onFilterChange"
        >
          <el-option v-for="s in DEFECT_STATUSES" :key="s" :label="t(`defects.status.${s}`)" :value="s" />
        </el-select>
        <el-select
          v-model="severityFilter"
          :placeholder="t('defects.list.severityPlaceholder')"
          clearable
          class="severity-select"
          @change="onFilterChange"
        >
          <el-option v-for="s in DEFECT_SEVERITIES" :key="s" :label="s" :value="s" />
        </el-select>
        <el-select
          v-model="assigneeFilter"
          :placeholder="t('defects.list.assigneePlaceholder')"
          clearable
          filterable
          class="assignee-select"
          @change="onFilterChange"
        >
          <el-option
            v-for="u in users"
            :key="u.id"
            :label="u.display_name || u.username"
            :value="u.id"
          />
        </el-select>
        <span class="toolbar-spacer" />
        <el-button v-if="canCreateDefect" type="primary" @click="openCreate">
          {{ t('defects.list.create') }}
        </el-button>
        <el-button plain @click="goCases">{{ t('defects.list.backToCases') }}</el-button>
        <el-button plain @click="goDrafts">{{ t('defects.list.goDrafts') }}</el-button>
      </div>

      <el-table
        :data="defects"
        v-loading="loading"
        :empty-text="t('defects.list.empty')"
        class="defects-table"
        @row-click="openDetail"
      >
        <el-table-column prop="title" :label="t('defects.fields.title')" min-width="240" show-overflow-tooltip />
        <el-table-column :label="t('defects.fields.severity')" width="90">
          <template #default="{ row }">
            <el-tag size="small" :type="defectSeverityTagType(row.severity)" disable-transitions>
              {{ row.severity }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('defects.fields.status')" width="100">
          <template #default="{ row }">
            <el-tag size="small" :type="defectStatusTagType(row.status)" disable-transitions>
              {{ t(`defects.status.${row.status}`) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('defects.fields.priority')" width="90">
          <template #default="{ row }">
            <el-tag size="small" :type="defectPriorityTagType(row.priority)" effect="plain" disable-transitions>
              {{ row.priority }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('defects.fields.impactEnds')" min-width="160">
          <template #default="{ row }">
            <template v-if="row.impact_ends.length > 0">
              <el-tag
                v-for="end in row.impact_ends"
                :key="end"
                size="small"
                type="info"
                effect="plain"
                disable-transitions
              >
                {{ end }}
              </el-tag>
            </template>
            <span v-else class="none-text">—</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('defects.fields.assignee')" width="110">
          <template #default="{ row }">
            <span v-if="row.assignee_id">{{ memberName(row.assignee_id) }}</span>
            <span v-else class="none-text">{{ t('defects.detail.unassigned') }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('defects.fields.updatedAt')" width="170">
          <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column width="90">
          <template #default>
            <el-button size="small" text type="primary">{{ t('defects.list.view') }}</el-button>
          </template>
        </el-table-column>
      </el-table>

      <el-pagination
        v-model:current-page="page"
        class="defects-pagination"
        layout="total, prev, pager, next"
        :page-size="PAGE_SIZE"
        :total="total"
        @current-change="onPageChange"
      />
    </section>

    <DefectCreateDialog
      v-model="createVisible"
      :project-id="projectId"
      :impact-ends="projectsStore.current?.impact_ends ?? []"
      :members="users"
      @created="onDefectCreated"
    />
  </div>
</template>

<style scoped>
.defects-page {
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

.defects-main {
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

.keyword-input {
  width: 220px;
}

.status-select {
  width: 130px;
}

.severity-select {
  width: 110px;
}

.assignee-select {
  width: 150px;
}

.toolbar-spacer {
  flex: 1;
}

.defects-table {
  cursor: pointer;
}

.defects-pagination {
  justify-content: flex-end;
  margin-top: 12px;
}

.none-text {
  font-size: 13px;
  color: #86909c;
}
</style>
