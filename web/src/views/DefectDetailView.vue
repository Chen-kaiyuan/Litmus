<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import {
  analyzeDefect,
  createDefectComment,
  deleteDefectCaseLink,
  errorMessage,
  fetchAllUsers,
  getDefect,
  listDefectAnalyses,
  updateDefect,
} from '@/api/litmus'
import type {
  DefectAIAnalysisInfo,
  DefectCaseLinkInfo,
  DefectDetail,
  DefectStatus,
  UserBrief,
} from '@/api/types'
import DefectCaseLinkDialog from '@/components/DefectCaseLinkDialog.vue'
import DefectEditDrawer from '@/components/DefectEditDrawer.vue'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import { defectPriorityTagType, defectSeverityTagType, defectStatusTagType, transitionTargets } from '@/utils/defects'
import { renderMarkdown } from '@/utils/markdown'

// 缺陷详情页：头部全字段展示 + 状态操作栏（静态迁移表=后端合法迁移）+ 描述 MD 渲染
//（marked+DOMPurify 消毒）+ 复制 + 评论时间线（web/gitlab/system 三源）+ 关联用例
//（discovered/regression 两组，添加/移除）+ AI 分析（最新全文 pre + 手动重新分析 + 历史抽屉）。
// 写权限：编辑/状态/关联/分析/评论均按身份权限 defects:write 收窄（全局管理员全放行）。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))
const defectId = computed(() => String(route.params.defectId ?? ''))

const detail = ref<DefectDetail | null>(null)
const loading = ref(false)

const users = ref<UserBrief[]>([])
const userNames = ref<Record<string, string>>({})

const editVisible = ref(false)
const linkVisible = ref(false)
const historyVisible = ref(false)
const analyses = ref<DefectAIAnalysisInfo[]>([])
const analysesLoading = ref(false)

const commentInput = ref('')
const commentSubmitting = ref(false)
const analyzing = ref(false)
const transitioning = ref('')

const canWrite = computed(() => projectsStore.canWriteDefects)
const canComment = computed(() => projectsStore.canCommentDefects)

const impactEnds = computed(() => projectsStore.current?.impact_ends ?? [])

/** 按当前状态显示的合法目标状态（与后端迁移表一致） */
const targets = computed<DefectStatus[]>(() => (detail.value ? transitionTargets(detail.value.status) : []))

const discoveredLinks = computed<DefectCaseLinkInfo[]>(() =>
  detail.value?.case_links.filter((l) => l.link_type === 'discovered') ?? [],
)
const regressionLinks = computed<DefectCaseLinkInfo[]>(() =>
  detail.value?.case_links.filter((l) => l.link_type === 'regression') ?? [],
)

watch([projectId, defectId], () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value || !defectId.value) return
  detail.value = null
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
    // 用户名仅用于展示，失败时回退显示用户 ID
    users.value = []
    userNames.value = {}
  }
  await fetchDetail()
}

async function fetchDetail(): Promise<void> {
  if (!defectId.value) return
  loading.value = true
  try {
    detail.value = await getDefect(defectId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'project-defects', params: { projectId: projectId.value } })
  } finally {
    loading.value = false
  }
}

function memberName(id: string | null): string {
  if (!id) return ''
  return userNames.value[id] ?? id
}

/** 流转按钮文案：目标 open（自 resolved 重开）显示「重新打开」，其余显示目标状态名 */
function targetLabel(target: DefectStatus): string {
  if (target === 'open') return t('defects.detail.reopen')
  return t(`defects.status.${target}`)
}

function targetButtonType(target: DefectStatus): 'primary' | 'danger' | 'success' | 'warning' | 'info' {
  if (target === 'open') return 'warning'
  if (target === 'rejected') return 'danger'
  if (target === 'verified') return 'success'
  if (target === 'closed') return 'info'
  return 'primary'
}

async function transition(target: DefectStatus): Promise<void> {
  if (!detail.value || transitioning.value) return
  transitioning.value = target
  try {
    await updateDefect(detail.value.id, { status: target })
    ElMessage.success(t('defects.detail.transitionDone', { status: t(`defects.status.${target}`) }))
    await fetchDetail()
  } catch (err) {
    // 非法状态迁移 409 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    transitioning.value = ''
  }
}

async function copyText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    ElMessage.success(t('defects.detail.copied'))
  } catch {
    ElMessage.error(t('defects.detail.copyFailed'))
  }
}

async function submitComment(): Promise<void> {
  if (!detail.value || commentSubmitting.value) return
  const content = commentInput.value.trim()
  if (!content) {
    ElMessage.warning(t('defects.detail.commentRequired'))
    return
  }
  commentSubmitting.value = true
  try {
    await createDefectComment(detail.value.id, { content })
    commentInput.value = ''
    await fetchDetail()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    commentSubmitting.value = false
  }
}

async function removeLink(link: DefectCaseLinkInfo): Promise<void> {
  if (!detail.value) return
  try {
    await deleteDefectCaseLink(detail.value.id, link.id)
    ElMessage.success(t('defects.detail.linkRemoved'))
    await fetchDetail()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

async function reanalyze(): Promise<void> {
  if (!detail.value || analyzing.value) return
  analyzing.value = true
  try {
    await analyzeDefect(detail.value.id)
    ElMessage.success(t('defects.detail.aiAnalyzed'))
    await fetchDetail()
  } catch (err) {
    // 未配置 AI 400、生成失败 500 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    analyzing.value = false
  }
}

async function openHistory(): Promise<void> {
  historyVisible.value = true
  if (!detail.value) return
  analysesLoading.value = true
  try {
    analyses.value = await listDefectAnalyses(detail.value.id)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    analysesLoading.value = false
  }
}

function goBack(): void {
  void router.push({ name: 'project-defects', params: { projectId: projectId.value } })
}
</script>

<template>
  <div v-loading="loading" class="defect-detail-page">
    <div v-if="detail" class="detail-head">
      <div class="head-actions">
        <el-button plain size="small" @click="goBack">{{ t('defects.detail.backToList') }}</el-button>
        <span class="toolbar-spacer" />
        <el-button v-if="canWrite" type="primary" plain size="small" @click="editVisible = true">
          {{ t('defects.detail.edit') }}
        </el-button>
      </div>
      <h1>
        <el-tag size="small" :type="defectStatusTagType(detail.status)" disable-transitions>
          {{ t(`defects.status.${detail.status}`) }}
        </el-tag>
        {{ detail.title }}
        <el-tag v-if="detail.gitlab_issue_iid !== null" size="small" type="info" effect="plain" disable-transitions>
          GitLab #{{ detail.gitlab_issue_iid }}
        </el-tag>
      </h1>
      <div class="meta-row">
        <span class="meta-item">
          <span class="label">{{ t('defects.fields.severity') }}：</span>
          <el-tag size="small" :type="defectSeverityTagType(detail.severity)" disable-transitions>
            {{ detail.severity }}
          </el-tag>
        </span>
        <span class="meta-item">
          <span class="label">{{ t('defects.fields.priority') }}：</span>
          <el-tag size="small" :type="defectPriorityTagType(detail.priority)" effect="plain" disable-transitions>
            {{ detail.priority }}
          </el-tag>
        </span>
        <span class="meta-item">
          <span class="label">{{ t('defects.fields.impactEnds') }}：</span>
          <template v-if="detail.impact_ends.length > 0">
            <el-tag
              v-for="end in detail.impact_ends"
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
        </span>
        <span class="meta-item">
          <span class="label">{{ t('defects.fields.assignee') }}：</span>
          <span v-if="detail.assignee_id">{{ memberName(detail.assignee_id) }}</span>
          <span v-else class="none-text">{{ t('defects.detail.unassigned') }}</span>
        </span>
        <span v-if="detail.milestone" class="meta-item">
          <span class="label">{{ t('defects.fields.milestone') }}：</span>{{ detail.milestone }}
        </span>
        <span v-if="detail.tags.length > 0" class="meta-item">
          <span class="label">{{ t('defects.fields.tags') }}：</span>
          <el-tag v-for="tag in detail.tags" :key="tag" size="small" effect="plain" disable-transitions>
            {{ tag }}
          </el-tag>
        </span>
      </div>
      <p class="time-row">
        {{ t('defects.fields.createdAt') }}：{{ formatDateTime(detail.created_at) }} ·
        {{ t('defects.fields.updatedAt') }}：{{ formatDateTime(detail.updated_at) }}
      </p>

      <!-- 状态操作栏：按静态迁移表显示合法目标状态（closed 为终态无按钮） -->
      <div class="status-actions">
        <span class="label">{{ t('defects.detail.statusActions') }}：</span>
        <template v-if="targets.length > 0">
          <el-button
            v-for="target in targets"
            :key="target"
            size="small"
            plain
            :type="targetButtonType(target)"
            :disabled="!canWrite"
            :loading="transitioning === target"
            @click="transition(target)"
          >
            {{ targetLabel(target) }}
          </el-button>
        </template>
        <span v-else class="none-text">{{ t('defects.detail.noStatusActions') }}</span>
      </div>
    </div>

    <template v-if="detail">
      <!-- 描述（MD 渲染展示：marked+DOMPurify 消毒，防 XSS；复制按钮复制 MD 源文本） -->
      <section class="detail-section">
        <div class="section-head">
          <span class="section-title">{{ t('defects.fields.description') }}</span>
          <span class="toolbar-spacer" />
          <el-button
            v-if="detail.description"
            size="small"
            text
            type="primary"
            @click="copyText(detail.description)"
          >
            {{ t('defects.detail.copyDescription') }}
          </el-button>
        </div>
        <div v-if="detail.description" class="md-content" v-html="renderMarkdown(detail.description)" />
        <p v-else class="none-text">{{ t('defects.detail.descriptionEmpty') }}</p>
      </section>

      <!-- 评论时间线（三源：web/gitlab/system） -->
      <section class="detail-section">
        <div class="section-head">
          <span class="section-title">{{ t('defects.detail.comments', { count: detail.comments.length }) }}</span>
        </div>
        <p v-if="detail.comments.length === 0" class="none-text">{{ t('defects.detail.commentEmpty') }}</p>
        <div v-for="comment in detail.comments" :key="comment.id" class="comment-card">
          <div class="comment-meta">
            <span class="comment-author">{{ comment.author_name || t('defects.detail.systemAuthor') }}</span>
            <el-tag size="small" effect="plain" :type="comment.source === 'web' ? 'primary' : 'info'" disable-transitions>
              {{ t(`defects.commentSource.${comment.source}`) }}
            </el-tag>
            <span class="comment-time">{{ formatDateTime(comment.created_at) }}</span>
          </div>
          <pre class="comment-content">{{ comment.content }}</pre>
        </div>
        <div v-if="canComment" class="comment-form">
          <el-input
            v-model="commentInput"
            type="textarea"
            :rows="3"
            maxlength="2048"
            :placeholder="t('defects.detail.commentPlaceholder')"
          />
          <div class="comment-form-actions">
            <el-button type="primary" :loading="commentSubmitting" @click="submitComment">
              {{ t('defects.detail.commentSubmit') }}
            </el-button>
          </div>
        </div>
      </section>

      <!-- 关联用例（discovered 发现自 / regression 衍生回归） -->
      <section class="detail-section">
        <div class="section-head">
          <span class="section-title">{{ t('defects.detail.caseLinks') }}</span>
          <span class="toolbar-spacer" />
          <el-button v-if="canWrite" size="small" type="primary" plain @click="linkVisible = true">
            {{ t('defects.detail.addLink') }}
          </el-button>
        </div>
        <div class="link-group">
          <div class="link-group-title">{{ t('defects.link.type.discovered') }}</div>
          <p v-if="discoveredLinks.length === 0" class="none-text">{{ t('defects.detail.linkEmpty') }}</p>
          <div v-for="link in discoveredLinks" :key="link.id" class="link-row">
            <span class="link-case-no">{{ link.case_no }}</span>
            <span class="link-case-title" :title="link.case_title">{{ link.case_title }}</span>
            <el-button
              v-if="canWrite"
              size="small"
              text
              type="danger"
              @click="removeLink(link as DefectCaseLinkInfo)"
            >
              {{ t('defects.detail.removeLink') }}
            </el-button>
          </div>
        </div>
        <div class="link-group">
          <div class="link-group-title">{{ t('defects.link.type.regression') }}</div>
          <p v-if="regressionLinks.length === 0" class="none-text">{{ t('defects.detail.linkEmpty') }}</p>
          <div v-for="link in regressionLinks" :key="link.id" class="link-row">
            <span class="link-case-no">{{ link.case_no }}</span>
            <span class="link-case-title" :title="link.case_title">{{ link.case_title }}</span>
            <el-button
              v-if="canWrite"
              size="small"
              text
              type="danger"
              @click="removeLink(link as DefectCaseLinkInfo)"
            >
              {{ t('defects.detail.removeLink') }}
            </el-button>
          </div>
        </div>
      </section>

      <!-- AI 分析（最新全文 pre + 重新分析 + 历史） -->
      <section class="detail-section">
        <div class="section-head">
          <span class="section-title">{{ t('defects.detail.aiAnalysis') }}</span>
          <span class="toolbar-spacer" />
          <el-button size="small" plain @click="openHistory">{{ t('defects.detail.aiHistory') }}</el-button>
          <el-button
            v-if="canWrite"
            size="small"
            type="primary"
            plain
            :loading="analyzing"
            @click="reanalyze"
          >
            {{ t('defects.detail.reanalyze') }}
          </el-button>
        </div>
        <template v-if="detail.latest_analysis">
          <p class="ai-meta">
            {{ detail.latest_analysis.provider_type }} · {{ detail.latest_analysis.model }} ·
            {{ formatDateTime(detail.latest_analysis.created_at) }}
            <el-button
              size="small"
              text
              type="primary"
              class="ai-copy"
              @click="copyText(detail.latest_analysis!.content_md)"
            >
              {{ t('defects.detail.copyDescription') }}
            </el-button>
          </p>
          <pre class="md-pre">{{ detail.latest_analysis.content_md }}</pre>
        </template>
        <p v-else class="none-text">{{ t('defects.detail.aiEmpty') }}</p>
      </section>
    </template>

    <DefectEditDrawer
      v-if="detail"
      v-model="editVisible"
      :defect="detail"
      :project-id="projectId"
      :impact-ends="impactEnds"
      :members="users"
      @saved="(updated) => (detail = updated)"
    />

    <DefectCaseLinkDialog
      v-if="detail"
      v-model="linkVisible"
      :defect-id="detail.id"
      :project-id="projectId"
      @linked="fetchDetail()"
    />

    <!-- AI 分析历史抽屉（列表 + 每条全文） -->
    <el-drawer v-model="historyVisible" :title="t('defects.detail.aiHistoryTitle')" size="640px" append-to-body>
      <div v-loading="analysesLoading" class="history-body">
        <p v-if="analyses.length === 0" class="none-text">{{ t('defects.detail.aiEmpty') }}</p>
        <div v-for="item in analyses" :key="item.id" class="history-card">
          <p class="ai-meta">
            {{ item.provider_type }} · {{ item.model }} · {{ formatDateTime(item.created_at) }}
          </p>
          <pre class="md-pre">{{ item.content_md }}</pre>
        </div>
      </div>
    </el-drawer>
  </div>
</template>

<style scoped>
.defect-detail-page {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-height: 320px;
}

.detail-head {
  padding: 16px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.head-actions {
  display: flex;
  gap: 12px;
  margin-bottom: 8px;
}

.detail-head h1 {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
  margin: 0;
  font-size: 20px;
}

.meta-row {
  display: flex;
  flex-wrap: wrap;
  gap: 12px 20px;
  margin-top: 10px;
}

.meta-item {
  display: inline-flex;
  gap: 6px;
  align-items: center;
  font-size: 13px;
}

.label {
  color: #86909c;
}

.time-row {
  margin: 8px 0 0;
  font-size: 12px;
  color: #86909c;
}

.status-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
  margin-top: 12px;
  padding-top: 12px;
  border-top: 1px dashed #e5e6eb;
}

.detail-section {
  padding: 16px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.section-head {
  display: flex;
  gap: 12px;
  align-items: center;
  margin-bottom: 10px;
}

.section-title {
  font-weight: 600;
}

.toolbar-spacer {
  flex: 1;
}

.md-pre {
  max-height: 420px;
  padding: 12px;
  overflow: auto;
  margin: 0;
  font-size: 12px;
  line-height: 1.6;
  font-family: 'JetBrains Mono', Menlo, Consolas, monospace;
  white-space: pre-wrap;
  word-break: break-word;
  background: #f7f8fa;
  border-radius: 4px;
}

/* 描述 MD 渲染排版（v-html 生成内容不受 scoped 覆盖，需 :deep 穿透） */
.md-content {
  max-width: 72em;
  max-height: 420px;
  padding: 8px 12px;
  overflow: auto;
  font-size: 14px;
  line-height: 1.7;
  word-break: break-word;
}

.md-content :deep(p),
.md-content :deep(ul),
.md-content :deep(ol),
.md-content :deep(blockquote),
.md-content :deep(table),
.md-content :deep(pre) {
  margin: 0 0 8px;
}

.md-content :deep(h1),
.md-content :deep(h2),
.md-content :deep(h3),
.md-content :deep(h4),
.md-content :deep(h5),
.md-content :deep(h6) {
  margin: 16px 0 8px;
  font-weight: 600;
}

.md-content :deep(ul),
.md-content :deep(ol) {
  padding-left: 24px;
}

.md-content :deep(pre) {
  padding: 10px 12px;
  overflow: auto;
  font-family: 'JetBrains Mono', Menlo, Consolas, monospace;
  font-size: 12px;
  background: #f7f8fa;
  border-radius: 4px;
}

.md-content :deep(code) {
  font-family: 'JetBrains Mono', Menlo, Consolas, monospace;
  font-size: 12px;
}

.md-content :deep(:not(pre) > code) {
  padding: 1px 4px;
  background: #f2f3f5;
  border-radius: 3px;
}

.md-content :deep(blockquote) {
  padding: 4px 12px;
  border-left: 3px solid #e5e6eb;
  color: #4e5969;
}

.md-content :deep(table) {
  border-collapse: collapse;
}

.md-content :deep(th),
.md-content :deep(td) {
  padding: 6px 10px;
  border: 1px solid #e5e6eb;
}

.md-content :deep(img) {
  max-width: 100%;
}

.md-content :deep(a) {
  color: var(--el-color-primary);
}

.none-text {
  margin: 0;
  font-size: 13px;
  color: #86909c;
}

.comment-card {
  padding: 10px 12px;
  margin-bottom: 8px;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.comment-meta {
  display: flex;
  gap: 8px;
  align-items: center;
  margin-bottom: 6px;
}

.comment-author {
  font-weight: 600;
  font-size: 13px;
}

.comment-time {
  margin-left: auto;
  font-size: 12px;
  color: #86909c;
}

.comment-content {
  margin: 0;
  font-size: 13px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
}

.comment-form {
  margin-top: 4px;
}

.comment-form-actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 8px;
}

.link-group {
  margin-bottom: 8px;
}

.link-group-title {
  margin-bottom: 6px;
  font-size: 13px;
  font-weight: 600;
  color: #4e5969;
}

.link-row {
  display: flex;
  gap: 12px;
  align-items: center;
  padding: 6px 0;
  font-size: 13px;
  border-bottom: 1px solid #f2f3f5;
}

.link-case-no {
  flex-shrink: 0;
  color: #86909c;
}

.link-case-title {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ai-meta {
  display: flex;
  gap: 8px;
  align-items: center;
  margin: 0 0 8px;
  font-size: 12px;
  color: #86909c;
}

.ai-copy {
  margin-left: auto;
}

.history-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-height: 120px;
}
</style>
