<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Loading, Search } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import {
  createCodeAnalysis,
  deleteCodeAnalysis,
  downloadCodeReport,
  errorMessage,
  fetchAllUsers,
  listCodeDimensions,
  listCodeAnalyses,
  reanalyzeCodeAnalysis,
} from '@/api/litmus'
import type {
  CodeAnalysisInfo,
  CodeAnalysisStatus,
  CodeDimensionInfo,
  UserBrief,
} from '@/api/types'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import {
  CODE_ANALYSIS_STATUSES,
  analysisStatusTagType,
  dimensionLabel,
  findingSeverityTag,
  severityCountTags,
} from '@/utils/code'

const PAGE_SIZE = 20
const POLL_INTERVAL_MS = 10_000

// AI 代码分析页（M7）：发起卡（MR 引用 + 维度下拉[字典] + 静态敏感提示）+ 结果表
// （MR 元信息/维度快照/状态/问题计数徽标/操作）。发起建 pending 记录异步执行，
// 存在 pending/running 时 10s 轮询列表，全部终态自动停止（组件卸载清理）。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))

// ---- 发起卡 ----

const mrRef = ref('')
/** 分支 URL 输入时的可选对比基线分支（空=仓库默认分支；版本线仓库建议指定） */
const baseBranch = ref('')
/** 维度选择（维度 key → 枚举值；空串=未选，组装请求时跳过） */
const dimChoices = ref<Record<string, string>>({})
const dims = ref<CodeDimensionInfo[]>([])
/** 维度字典拉取失败（网络等）时降级提示，不阻塞发起 */
const dimsUnavailable = ref(false)
const submitting = ref(false)

// ---- 结果列表 ----

const items = ref<CodeAnalysisInfo[]>([])
const total = ref(0)
const page = ref(1)
const loading = ref(false)
const keyword = ref('')
const statusFilter = ref<CodeAnalysisStatus | ''>('')

const users = ref<UserBrief[]>([])
const userNames = ref<Record<string, string>>({})

/** 发起/重新分析按钮显隐（后端 codes:write 身份门，管理员直过） */
const canWriteCodes = computed(() => projectsStore.canWriteCodes)
/** 删除按钮显隐（后端 codes:delete 身份门，管理员直过） */
const canDeleteCodes = computed(() => projectsStore.canDeleteCodes)

// ---- 轮询（存在 pending/running 时 10s 刷新列表，全部终态停止） ----

let pollTimer: number | undefined

function syncPolling(): void {
  const active = items.value.some((a) => a.status === 'pending' || a.status === 'running')
  if (active && pollTimer === undefined) {
    pollTimer = window.setInterval(() => void fetchList(true), POLL_INTERVAL_MS)
  } else if (!active && pollTimer !== undefined) {
    window.clearInterval(pollTimer)
    pollTimer = undefined
  }
}

onUnmounted(() => {
  if (pollTimer !== undefined) window.clearInterval(pollTimer)
})

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  page.value = 1
  keyword.value = ''
  statusFilter.value = ''
  items.value = []
  total.value = 0
  mrRef.value = ''
  baseBranch.value = ''
  dimChoices.value = {}
  dims.value = []
  dimsUnavailable.value = false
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
    // 发起人列仅用于展示，失败时回退显示用户 ID
    users.value = []
    userNames.value = {}
  }
  if (canWriteCodes.value) await fetchDims()
  await fetchList()
}

/** 拉维度字典（登录用户可读；失败降级提示不阻塞发起） */
async function fetchDims(): Promise<void> {
  try {
    dims.value = await listCodeDimensions()
  } catch (err) {
    dims.value = []
    dimsUnavailable.value = true
    ElMessage.error(errorMessage(err))
  }
}

/** silent=true 轮询调用（不转表格 loading，避免周期性闪烁） */
async function fetchList(silent = false): Promise<void> {
  if (!projectId.value) return
  if (!silent) loading.value = true
  try {
    const res = await listCodeAnalyses(projectId.value, {
      status: statusFilter.value || undefined,
      keyword: keyword.value.trim() || undefined,
      limit: PAGE_SIZE,
      offset: (page.value - 1) * PAGE_SIZE,
    })
    items.value = res.items
    total.value = res.total
  } catch (err) {
    if (!silent) ElMessage.error(errorMessage(err))
  } finally {
    if (!silent) loading.value = false
    syncPolling()
  }
}

function onFilterChange(): void {
  page.value = 1
  void fetchList()
}

function onPageChange(): void {
  void fetchList()
}

function memberName(id: string): string {
  return userNames.value[id] ?? id
}

/** 组装发起请求：选了枚举值的维度传 {key,value}，未选的跳过（不限定该维度取值） */
async function onSubmit(): Promise<void> {
  if (submitting.value || !projectId.value) return
  const ref = mrRef.value.trim()
  if (!ref) {
    ElMessage.warning(t('codeAnalysis.start.mrRefRequired'))
    return
  }
  submitting.value = true
  try {
    const dimensions = dims.value
      .filter((d) => (dimChoices.value[d.key] ?? '').trim() !== '')
      .map((d) => ({ key: d.key, value: dimChoices.value[d.key] }))
    await createCodeAnalysis(projectId.value, {
      mr_ref: ref,
      base_branch: baseBranch.value.trim() || undefined,
      dimensions: dimensions.length > 0 ? dimensions : undefined,
    })
    ElMessage.success(t('codeAnalysis.start.submitted'))
    mrRef.value = ''
    baseBranch.value = ''
    dimChoices.value = {}
    page.value = 1
    await fetchList()
  } catch (err) {
    // 维度非法/Provider 未配置等 400 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}

function viewReport(row: CodeAnalysisInfo): void {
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

function onReanalyze(row: CodeAnalysisInfo): void {
  ElMessageBox.confirm(t('codeAnalysis.reanalyze.confirm'), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('codeAnalysis.actions.reanalyze'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await reanalyzeCodeAnalysis(projectId.value, row.id)
        ElMessage.success(t('codeAnalysis.reanalyze.done'))
        await fetchList()
      } catch (err) {
        // 原分析未解析出 GitLab 仓库等 400 文案直接透出
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}

function onDelete(row: CodeAnalysisInfo): void {
  ElMessageBox.confirm(t('codeAnalysis.delete.confirm'), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteCodeAnalysis(projectId.value, row.id)
        ElMessage.success(t('codeAnalysis.delete.done'))
        await fetchList()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="code-page">
    <div class="project-head">
      <div>
        <h1>
          <el-tag size="small" disable-transitions>{{ projectsStore.current?.code }}</el-tag>
          {{ projectsStore.current?.name }}
        </h1>
        <p v-if="projectsStore.current?.description" class="subtitle">{{ projectsStore.current.description }}</p>
      </div>
    </div>

    <!-- 发起卡：MR 引用 + 维度下拉 + 敏感提示（viewer 只读不渲染） -->
    <section v-if="canWriteCodes" class="start-card">
      <h2 class="card-title">{{ t('codeAnalysis.start.title') }}</h2>
      <el-alert
        :title="t('codeAnalysis.safetyAlert')"
        type="info"
        :closable="false"
        show-icon
        class="safety-alert"
      />
      <div class="start-form">
        <div class="start-field">
          <label class="field-label">{{ t('codeAnalysis.start.mrRefLabel') }}</label>
          <el-input
            v-model="mrRef"
            :placeholder="t('codeAnalysis.start.mrRefPlaceholder')"
            maxlength="2048"
            clearable
            class="mr-ref-input"
            @keyup.enter="onSubmit"
          />
        </div>
        <div class="start-field">
          <label class="field-label">
            {{ t('codeAnalysis.start.baseBranchLabel') }}
            <span class="label-hint">{{ t('codeAnalysis.start.baseBranchHint') }}</span>
          </label>
          <el-input
            v-model="baseBranch"
            :placeholder="t('codeAnalysis.start.baseBranchPlaceholder')"
            maxlength="256"
            clearable
            class="base-branch-input"
          />
        </div>
        <div v-if="dims.length > 0" class="start-field">
          <label class="field-label">
            {{ t('codeAnalysis.start.dimensionsLabel') }}
            <span class="label-hint">{{ t('codeAnalysis.start.dimensionsHint') }}</span>
          </label>
          <div class="dim-selects">
            <el-select
              v-for="dim in dims"
              :key="dim.key"
              v-model="dimChoices[dim.key]"
              :placeholder="dim.label"
              clearable
              size="default"
              class="dim-select"
            >
              <el-option v-for="opt in dim.options" :key="opt.value" :label="opt.value" :value="opt.value" />
            </el-select>
          </div>
        </div>
        <div v-else-if="dimsUnavailable" class="dims-unavailable">
          {{ t('codeAnalysis.start.dimensionsUnavailable') }}
        </div>
      </div>
      <div class="start-actions">
        <el-button type="primary" :loading="submitting" @click="onSubmit">
          {{ t('codeAnalysis.start.submit') }}
        </el-button>
      </div>
    </section>

    <section class="list-main">
      <div class="list-toolbar">
        <el-input
          v-model="keyword"
          :prefix-icon="Search"
          :placeholder="t('codeAnalysis.list.searchPlaceholder')"
          clearable
          class="keyword-input"
          @keyup.enter="onFilterChange"
          @clear="onFilterChange"
        />
        <el-select
          v-model="statusFilter"
          :placeholder="t('codeAnalysis.list.statusPlaceholder')"
          clearable
          class="status-select"
          @change="onFilterChange"
        >
          <el-option v-for="s in CODE_ANALYSIS_STATUSES" :key="s" :label="t(`codeAnalysis.status.${s}`)" :value="s" />
        </el-select>
      </div>

      <el-table :data="items" v-loading="loading" :empty-text="t('codeAnalysis.list.empty')">
        <el-table-column :label="t('codeAnalysis.fields.mrTitle')" min-width="220" show-overflow-tooltip>
          <template #default="{ row }">
            <span v-if="(row as CodeAnalysisInfo).mr_title">{{ (row as CodeAnalysisInfo).mr_title }}</span>
            <span v-else-if="(row as CodeAnalysisInfo).gitlab_mr_iid > 0" class="pending-text">
              MR !{{ (row as CodeAnalysisInfo).gitlab_mr_iid }}
            </span>
            <!-- 分支模式（iid=0）：元信息未回填时展示分支名 -->
            <span v-else class="pending-text">{{ (row as CodeAnalysisInfo).branch }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.fields.mrAuthor')" width="110">
          <template #default="{ row }">
            <span v-if="(row as CodeAnalysisInfo).mr_author">{{ (row as CodeAnalysisInfo).mr_author }}</span>
            <span v-else class="none-text">—</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.fields.branches')" min-width="180" show-overflow-tooltip>
          <template #default="{ row }">
            <span v-if="(row as CodeAnalysisInfo).source_branch" class="branch-text">
              {{ (row as CodeAnalysisInfo).source_branch }} → {{ (row as CodeAnalysisInfo).target_branch }}
            </span>
            <span v-else class="none-text">—</span>
          </template>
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
        <el-table-column :label="t('codeAnalysis.fields.status')" width="110">
          <template #default="{ row }">
            <el-tooltip
              :disabled="(row as CodeAnalysisInfo).status !== 'failed' || !(row as CodeAnalysisInfo).error"
              :content="(row as CodeAnalysisInfo).error ?? ''"
              placement="top"
            >
              <el-tag size="small" :type="analysisStatusTagType((row as CodeAnalysisInfo).status)" disable-transitions>
                <el-icon v-if="(row as CodeAnalysisInfo).status === 'running'" class="is-loading status-icon">
                  <Loading />
                </el-icon>
                {{ t(`codeAnalysis.status.${(row as CodeAnalysisInfo).status}`) }}
              </el-tag>
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.fields.findings')" width="170">
          <template #default="{ row }">
            <template v-if="(row as CodeAnalysisInfo).status === 'done'">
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
            <span v-else class="none-text">—</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.fields.createdBy')" width="110">
          <template #default="{ row }">{{ memberName((row as CodeAnalysisInfo).created_by) }}</template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.fields.createdAt')" width="170">
          <template #default="{ row }">{{ formatDateTime((row as CodeAnalysisInfo).created_at) }}</template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.list.actions')" width="240" fixed="right">
          <template #default="{ row }">
            <el-tooltip
              :disabled="(row as CodeAnalysisInfo).status === 'done'"
              :content="t('codeAnalysis.list.viewPendingHint')"
              placement="top"
            >
              <span class="action-wrap">
                <el-button
                  size="small"
                  text
                  type="primary"
                  :disabled="(row as CodeAnalysisInfo).status !== 'done'"
                  @click="viewReport(row as CodeAnalysisInfo)"
                >
                  {{ t('codeAnalysis.actions.viewReport') }}
                </el-button>
              </span>
            </el-tooltip>
            <el-button size="small" text type="primary" @click="onExport(row as CodeAnalysisInfo)">
              {{ t('codeAnalysis.actions.export') }}
            </el-button>
            <el-button
              v-if="canWriteCodes"
              size="small"
              text
              type="primary"
              @click="onReanalyze(row as CodeAnalysisInfo)"
            >
              {{ t('codeAnalysis.actions.reanalyze') }}
            </el-button>
            <el-button
              v-if="canDeleteCodes"
              size="small"
              text
              type="danger"
              @click="onDelete(row as CodeAnalysisInfo)"
            >
              {{ t('codeAnalysis.actions.delete') }}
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
.code-page {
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

/* ===== 发起卡 ===== */
.start-card {
  padding: 16px;
  margin-bottom: 16px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.safety-alert {
  margin-bottom: 16px;
}

.card-title {
  margin: 0 0 12px;
  font-size: 16px;
}

.start-field {
  margin-bottom: 12px;
}

.field-label {
  display: block;
  margin-bottom: 6px;
  font-size: 13px;
  color: #4e5969;
}

.label-hint {
  margin-left: 6px;
  font-size: 12px;
  font-weight: 400;
  color: #86909c;
}

.mr-ref-input {
  max-width: 560px;
}

.base-branch-input {
  max-width: 360px;
}

.dim-selects {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
}

.dim-select {
  width: 150px;
}

.dims-unavailable {
  font-size: 12px;
  color: #86909c;
}

.start-actions {
  display: flex;
}

/* ===== 结果表 ===== */
.list-main {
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

.dim-tag {
  margin-right: 4px;
}

.count-tag {
  margin-right: 4px;
  font-weight: 600;
}

.pending-text {
  font-size: 13px;
  color: #86909c;
}

.branch-text {
  font-size: 12px;
}

.status-icon {
  margin-right: 2px;
  vertical-align: -2px;
}

/* disabled 按钮包一层 span 让 tooltip 生效 */
.action-wrap {
  margin-right: 8px;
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
