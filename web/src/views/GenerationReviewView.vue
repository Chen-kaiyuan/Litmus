<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import {
  errorMessage,
  generateCases,
  getGeneration,
  regenerateGeneration,
  updateCaseDraft,
  updatePlanItem,
} from '@/api/litmus'
import type { CaseDraftInfo, GenerationDetail, GenerationStatus, PlanItemInfo } from '@/api/types'
import { useCasesStore, type ModuleTreeNode } from '@/stores/cases'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import { generationStatusTagType } from '@/utils/generation'

// 生成会话审阅：计划审阅（勾选采纳/拒绝）→ 生成草稿 → 草稿审阅（逐条采纳选模块/拒绝）→
// 归档汇总；失败态重试。同步生成无轮询，操作后整刷会话详情。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()
const casesStore = useCasesStore()

const projectId = computed(() => String(route.params.projectId ?? ''))
const sessionId = computed(() => String(route.params.sessionId ?? ''))

const detail = ref<GenerationDetail | null>(null)
const loading = ref(false)
const busy = ref(false)

// 草稿归属模块选择（draftId → module_id；缺省按计划行 module_name 匹配）
const draftModuleIds = reactive<Record<string, string | null>>({})

watch(() => [projectId.value, sessionId.value], () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value || !sessionId.value) return
  Object.keys(draftModuleIds).forEach((key) => delete draftModuleIds[key])
  detail.value = null
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  // 模块树（草稿归属选择）+ 用户名（创建人展示）
  try {
    await casesStore.init(projectId.value)
  } catch {
    // 模块/用户加载失败不阻断审阅，仅选择器为空
  }
  await fetchDetail()
}

async function fetchDetail(): Promise<void> {
  if (!sessionId.value) return
  loading.value = true
  try {
    detail.value = await getGeneration(sessionId.value)
    applyDraftDefaults()
  } catch (err) {
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'project-cases', params: { projectId: projectId.value } })
  } finally {
    loading.value = false
  }
}

/** 未决策草稿的模块下拉默认值：按关联计划行的 module_name 精确匹配 */
function applyDraftDefaults(): void {
  if (!detail.value) return
  const planModuleNames = new Map<string, string>()
  for (const item of detail.value.plan_items) planModuleNames.set(item.id, item.module_name)
  const byName = new Map(casesStore.modules.map((m) => [m.name, m.id]))
  for (const draft of detail.value.case_drafts) {
    if (draft.adopted !== null) continue
    if (draftModuleIds[draft.id] !== undefined) continue // 保留用户已选（含清空）
    const moduleName = planModuleNames.get(draft.plan_item_id)
    draftModuleIds[draft.id] = moduleName ? (byName.get(moduleName) ?? null) : null
  }
}

// ---- 派生态 ----

const status = computed<GenerationStatus | null>(() => detail.value?.status ?? null)
const planAdoptedCount = computed(() => detail.value?.plan_items.filter((p) => p.adopted === true).length ?? 0)
const adoptedCount = computed(() => detail.value?.case_drafts.filter((d) => d.adopted === true).length ?? 0)
const rejectedCount = computed(() => detail.value?.case_drafts.filter((d) => d.adopted === false).length ?? 0)

interface TreeSelectNode {
  value: string
  label: string
  children?: TreeSelectNode[]
}

const moduleTreeData = computed<TreeSelectNode[]>(() => {
  const build = (nodes: ModuleTreeNode[]): TreeSelectNode[] =>
    nodes.map((n) => {
      const children = build(n.children)
      return { value: n.id, label: n.name, children: children.length > 0 ? children : undefined }
    })
  return build(casesStore.moduleTree)
})

function priorityTagType(priority: string): 'danger' | 'warning' | 'primary' | 'info' {
  if (priority === 'P0') return 'danger'
  if (priority === 'P1') return 'warning'
  if (priority === 'P2') return 'primary'
  return 'info'
}

function planItemOf(draft: CaseDraftInfo): PlanItemInfo | undefined {
  return detail.value?.plan_items.find((p) => p.id === draft.plan_item_id)
}

// ---- 计划审阅操作 ----

async function togglePlanItem(item: PlanItemInfo, adopted: boolean): Promise<void> {
  if (busy.value) return
  if (item.adopted === adopted) return
  busy.value = true
  try {
    await updatePlanItem(sessionId.value, item.id, { adopted })
    ElMessage.success(t(adopted ? 'generations.review.planAdoptedToast' : 'generations.review.planRejectedToast'))
    await fetchDetail()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    busy.value = false
  }
}

async function onGenerateCases(): Promise<void> {
  if (busy.value || planAdoptedCount.value === 0) return
  busy.value = true
  try {
    await generateCases(sessionId.value)
    ElMessage.success(t('generations.review.casesGenerated'))
    await fetchDetail()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    busy.value = false
  }
}

// ---- 草稿审阅操作 ----

async function adoptDraft(draft: CaseDraftInfo): Promise<void> {
  if (busy.value) return
  const moduleId = draftModuleIds[draft.id]
  if (!moduleId) {
    ElMessage.warning(t('generations.review.moduleRequired'))
    return
  }
  busy.value = true
  try {
    const result = await updateCaseDraft(sessionId.value, draft.id, { adopted: true, module_id: moduleId })
    ElMessage.success(t('generations.review.draftAdoptedToast', { caseNo: result.case_no || '—' }))
    await fetchDetail()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    busy.value = false
  }
}

async function rejectDraft(draft: CaseDraftInfo): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    await updateCaseDraft(sessionId.value, draft.id, { adopted: false })
    ElMessage.success(t('generations.review.draftRejectedToast'))
    await fetchDetail()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    busy.value = false
  }
}

// ---- 重生成 / 重试 ----

function regenerate(target: 'plan' | 'cases'): void {
  const confirmKey =
    target === 'plan' ? 'generations.review.regeneratePlanConfirm' : 'generations.review.regenerateCasesConfirm'
  ElMessageBox.confirm(t(confirmKey), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.confirm'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      if (busy.value) return
      busy.value = true
      try {
        await regenerateGeneration(sessionId.value, { target })
        ElMessage.success(t('generations.review.regenerated'))
        await fetchDetail()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      } finally {
        busy.value = false
      }
    })
    .catch(() => {})
}

/** 失败态重试目标：有已采纳计划行 → 重试用例生成；否则重新生成计划 */
const retryTarget = computed<'plan' | 'cases'>(() => (planAdoptedCount.value > 0 ? 'cases' : 'plan'))
</script>

<template>
  <div v-loading="loading" class="review-page">
    <!-- 会话头：返回 + 状态 + PRD 来源 -->
    <div class="review-head">
      <el-button size="small" text @click="router.push({ name: 'project-cases', params: { projectId } })">
        ← {{ t('generations.review.backToCases') }}
      </el-button>
      <template v-if="detail">
        <el-tag size="small" :type="generationStatusTagType(detail.status)" disable-transitions>
          {{ t(`generations.status.${detail.status}`) }}
        </el-tag>
        <span class="head-meta">
          {{ t('generations.fields.prdSource') }}：{{ t(`generations.source.${detail.prd_source}`) }}
          <template v-if="detail.prd_ref">（{{ detail.prd_ref }}）</template>
        </span>
        <span class="head-meta">
          {{ casesStore.memberName(detail.created_by) }} · {{ formatDateTime(detail.created_at) }}
          <template v-if="detail.model"> · {{ detail.model }}</template>
        </span>
      </template>
    </div>

    <!-- Figma 设计快照：仅展示持久化文本与元数据，不读取或渲染截图 -->
    <section v-if="detail?.design" class="review-section design-section" data-test="generation-design">
      <div class="section-bar">
        <h2>{{ t('generations.review.designTitle') }}</h2>
      </div>
      <dl class="design-meta">
        <div>
          <dt>{{ t('generations.review.designRef') }}</dt>
          <dd>
            <a :href="detail.design.design_ref" target="_blank" rel="noopener noreferrer">
              {{ detail.design.design_ref }}
            </a>
          </dd>
        </div>
        <div><dt>{{ t('generations.review.fileKey') }}</dt><dd>{{ detail.design.file_key }}</dd></div>
        <div><dt>{{ t('generations.review.nodeId') }}</dt><dd>{{ detail.design.node_id }}</dd></div>
        <div><dt>{{ t('generations.review.mime') }}</dt><dd>{{ detail.design.mime }}</dd></div>
      </dl>
      <h3 class="design-content-title">{{ t('generations.review.designContent') }}</h3>
      <pre class="design-content" data-test="design-content">{{ detail.design.content }}</pre>
    </section>

    <!-- 计划审阅 -->
    <section v-if="status === 'plan_review'" class="review-section">
      <div class="section-bar">
        <h2>{{ t('generations.review.planTitle') }}</h2>
        <p class="section-hint">{{ t('generations.review.planHint') }}</p>
        <span class="section-spacer" />
        <el-button
          plain
          :disabled="busy || !projectsStore.canWriteGenerations"
          @click="regenerate('plan')"
        >
          {{ t('generations.review.regeneratePlan') }}
        </el-button>
        <el-button
          type="primary"
          :loading="busy"
          :disabled="!projectsStore.canWriteGenerations || planAdoptedCount === 0"
          @click="onGenerateCases"
        >
          {{ t('generations.review.generateCases') }}
        </el-button>
      </div>
      <p v-if="planAdoptedCount === 0" class="generate-hint">{{ t('generations.review.generateCasesHint') }}</p>
      <el-table :data="detail?.plan_items ?? []" class="plan-table">
        <el-table-column prop="module_name" :label="t('generations.fields.moduleName')" width="140" />
        <el-table-column prop="scope" :label="t('generations.fields.scope')" show-overflow-tooltip />
        <el-table-column :label="t('cases.fields.priority')" width="90">
          <template #default="{ row }">
            <el-tag size="small" :type="priorityTagType(row.priority)" disable-transitions>{{ row.priority }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="notes" :label="t('generations.fields.notes')" show-overflow-tooltip />
        <el-table-column :label="t('generations.fields.status')" width="100">
          <template #default="{ row }">
            <el-tag v-if="row.adopted === true" size="small" type="success" disable-transitions>
              {{ t('generations.review.planAdopted') }}
            </el-tag>
            <el-tag v-else-if="row.adopted === false" size="small" type="info" disable-transitions>
              {{ t('generations.review.planRejected') }}
            </el-tag>
            <span v-else class="undecided">{{ t('generations.review.undecided') }}</span>
          </template>
        </el-table-column>
        <el-table-column width="170">
          <template #default="{ row }">
            <el-button
              size="small"
              type="primary"
              plain
              :disabled="busy || !projectsStore.canWriteGenerations || row.adopted === true"
              @click="togglePlanItem(row as PlanItemInfo, true)"
            >
              {{ t('generations.review.adopt') }}
            </el-button>
            <el-button
              size="small"
              type="danger"
              plain
              :disabled="busy || !projectsStore.canWriteGenerations || row.adopted === false"
              @click="togglePlanItem(row as PlanItemInfo, false)"
            >
              {{ t('generations.review.reject') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>

    <!-- 草稿审阅 -->
    <section v-else-if="status === 'cases_review'" class="review-section">
      <div class="section-bar">
        <h2>{{ t('generations.review.casesTitle') }}</h2>
        <p class="section-hint">{{ t('generations.review.casesHint') }}</p>
        <span class="section-spacer" />
        <el-button
          plain
          :disabled="busy || !projectsStore.canWriteGenerations"
          @click="regenerate('cases')"
        >
          {{ t('generations.review.regenerateCases') }}
        </el-button>
      </div>
      <div v-for="draft in detail?.case_drafts ?? []" :key="draft.id" class="draft-card">
        <div class="draft-head">
          <span class="draft-title">{{ draft.title }}</span>
          <el-tag size="small" :type="priorityTagType(draft.priority)" disable-transitions>{{ draft.priority }}</el-tag>
          <el-tag
            v-for="tag in draft.tags"
            :key="tag"
            size="small"
            type="info"
            effect="plain"
            disable-transitions
            class="draft-tag"
          >
            {{ tag }}
          </el-tag>
          <span class="draft-plan">{{ planItemOf(draft)?.module_name }}</span>
          <span v-if="draft.adopted === true" class="draft-result">
            <el-tag size="small" type="success" disable-transitions>{{ t('generations.review.draftAdopted') }}</el-tag>
            <el-tag v-if="draft.case_no" size="small" type="success" effect="plain" disable-transitions>
              {{ t('generations.review.adoptedCase') }} {{ draft.case_no }}
            </el-tag>
          </span>
          <el-tag v-else-if="draft.adopted === false" size="small" type="info" disable-transitions>
            {{ t('generations.review.draftRejected') }}
          </el-tag>
        </div>
        <p class="draft-precondition">{{ t('cases.fields.precondition') }}：{{ draft.precondition || '—' }}</p>
        <el-table :data="draft.steps" size="small" border class="draft-steps">
          <el-table-column :label="t('cases.fields.no')" width="56">
            <template #default="{ $index }">{{ $index + 1 }}</template>
          </el-table-column>
          <el-table-column prop="step" :label="t('cases.fields.step')" />
          <el-table-column prop="expected" :label="t('cases.fields.expected')" />
        </el-table>
        <div v-if="draft.adopted === null" class="draft-actions">
          <el-tree-select
            v-model="draftModuleIds[draft.id]"
            :data="moduleTreeData"
            check-strictly
            clearable
            filterable
            :placeholder="t('generations.review.modulePlaceholder')"
            class="module-select"
          />
          <span class="module-hint">{{ t('generations.review.moduleMatched') }}</span>
          <el-button
            type="primary"
            :disabled="busy || !projectsStore.canWriteGenerations"
            @click="adoptDraft(draft)"
          >
            {{ t('generations.review.adopt') }}
          </el-button>
          <el-button
            type="danger"
            plain
            :disabled="busy || !projectsStore.canWriteGenerations"
            @click="rejectDraft(draft)"
          >
            {{ t('generations.review.reject') }}
          </el-button>
        </div>
      </div>
    </section>

    <!-- 失败态 -->
    <section v-else-if="status === 'failed'" class="review-section">
      <el-alert :title="t('generations.review.failedTitle')" type="error" :closable="false" show-icon>
        <p class="error-text">{{ detail?.error || '—' }}</p>
        <el-button
          type="primary"
          :loading="busy"
          :disabled="!projectsStore.canWriteGenerations"
          @click="regenerate(retryTarget)"
        >
          {{ t('generations.review.retry') }}
        </el-button>
      </el-alert>
    </section>

    <!-- 完成态 -->
    <section v-else-if="status === 'adopted'" class="review-section">
      <el-result :title="t('generations.review.doneTitle')">
        <template #sub-title>
          <p>{{ t('generations.review.doneSummary', { adopted: adoptedCount, rejected: rejectedCount }) }}</p>
        </template>
        <template #extra>
          <el-button
            type="primary"
            @click="router.push({ name: 'project-cases', params: { projectId } })"
          >
            {{ t('generations.review.goCases') }}
          </el-button>
        </template>
      </el-result>
    </section>

    <!-- 瞬时态（generating / draft） -->
    <section v-else-if="status === 'generating' || status === 'draft'" class="review-section">
      <el-alert :title="t('generations.review.generatingTitle')" type="info" :closable="false" show-icon />
      <el-button class="refresh-button" plain :loading="loading" @click="fetchDetail">
        {{ t('generations.review.refresh') }}
      </el-button>
    </section>
  </div>
</template>

<style scoped>
.review-page {
  min-height: 320px;
}

.review-head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
  margin-bottom: 16px;
}

.head-meta {
  font-size: 13px;
  color: #86909c;
}

.review-section {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.design-section {
  margin-bottom: 16px;
}

.design-meta {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 8px 20px;
  margin: 0;
}

.design-meta div {
  min-width: 0;
}

.design-meta dt {
  margin-bottom: 2px;
  font-size: 12px;
  color: #86909c;
}

.design-meta dd {
  margin: 0;
  overflow-wrap: anywhere;
  font-size: 13px;
  color: #4e5969;
}

.design-content-title {
  margin: 16px 0 8px;
  font-size: 13px;
}

.design-content {
  margin: 0;
  padding: 12px;
  border-radius: 4px;
  background: #f7f8fa;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-family: inherit;
  font-size: 13px;
  line-height: 1.6;
  color: #1d2129;
}

.section-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
  margin-bottom: 12px;
}

.section-bar h2 {
  margin: 0;
  font-size: 16px;
}

.section-hint {
  margin: 0;
  font-size: 12px;
  color: #86909c;
}

.section-spacer {
  flex: 1;
}

.generate-hint {
  margin: 0 0 8px;
  font-size: 12px;
  color: #86909c;
}

.undecided {
  font-size: 13px;
  color: #86909c;
}

.draft-card {
  padding: 12px;
  margin-bottom: 12px;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.draft-head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.draft-title {
  font-size: 14px;
  font-weight: 600;
}

.draft-tag {
  margin-right: 0;
}

.draft-plan {
  flex: 1;
  min-width: 60px;
  font-size: 12px;
  text-align: right;
  color: #86909c;
}

.draft-result {
  display: inline-flex;
  gap: 8px;
}

.draft-precondition {
  margin: 8px 0;
  font-size: 13px;
  color: #4e5969;
}

.draft-steps {
  margin-bottom: 12px;
}

.draft-actions {
  display: flex;
  align-items: center;
  gap: 12px;
}

.module-select {
  width: 280px;
}

.module-hint {
  font-size: 12px;
  color: #86909c;
}

.error-text {
  margin: 8px 0 12px;
  font-size: 13px;
  color: #4e5969;
  word-break: break-all;
}

.refresh-button {
  margin-top: 12px;
}
</style>
