<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { ArrowLeft, Loading } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import {
  createDefect,
  downloadCodeReport,
  errorMessage,
  getCodeAnalysis,
} from '@/api/litmus'
import type { CodeAnalysisInfo, CodeFinding } from '@/api/types'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import { renderMarkdown } from '@/utils/markdown'
import { analysisStatusTagType, buildDefectDraftFromFinding, dimensionLabel, findingSeverityTag } from '@/utils/code'

// 报告详情页（M7）双 Tab：Tab1 HTML 报告（iframe 内嵌后端 report 端点，同源会话
// cookie 直连；顶部下载按钮走 ?download=1 附件）；Tab2 问题清单（findings 折叠列表 +
// 每条「转缺陷」——复用缺陷创建端点建草稿，P0~P3→S0~S3 映射，转过置灰防重复）。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))
const analysisId = computed(() => String(route.params.analysisId ?? ''))

const detail = ref<CodeAnalysisInfo | null>(null)
const loading = ref(false)

/** 默认激活「HTML 报告」Tab（不设初值时两 Tab 初始均不渲染内容） */
const activeTab = ref('html')

/** 已转过缺陷的 finding 序号（防重复点击；组件级，离开页面重置） */
const convertedIndexes = ref<Set<number>>(new Set())

/** iframe 报告地址（同源 + 会话 cookie；任何状态可渲染：进行中/失败态有横幅） */
const reportSrc = computed(() => `/api/v1/projects/${projectId.value}/code/analyses/${analysisId.value}/report`)

const summaryHtml = computed(() => renderMarkdown(detail.value?.summary_md))

/** pending/running 时 10s 轮询详情（完成/失败停止；卸载清理） */
let pollTimer: number | undefined

function syncPolling(): void {
  const status = detail.value?.status
  const active = status === 'pending' || status === 'running'
  if (active && pollTimer === undefined) {
    pollTimer = window.setInterval(() => void fetchDetail(true), 10_000)
  } else if (!active && pollTimer !== undefined) {
    window.clearInterval(pollTimer)
    pollTimer = undefined
  }
}

onUnmounted(() => {
  if (pollTimer !== undefined) window.clearInterval(pollTimer)
})

watch(
  () => [projectId.value, analysisId.value],
  () => void boot(),
  { immediate: true },
)

async function boot(): Promise<void> {
  if (!projectId.value || !analysisId.value) return
  detail.value = null
  convertedIndexes.value = new Set()
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回报告列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  await fetchDetail()
}

async function fetchDetail(silent = false): Promise<void> {
  if (!projectId.value || !analysisId.value) return
  if (!silent) loading.value = true
  try {
    detail.value = await getCodeAnalysis(projectId.value, analysisId.value)
  } catch (err) {
    if (!silent) {
      ElMessage.error(errorMessage(err))
      await router.replace({ name: 'project-code-reports', params: { projectId: projectId.value } })
    }
  } finally {
    if (!silent) loading.value = false
    syncPolling()
  }
}

function back(): void {
  void router.push({ name: 'project-code-reports', params: { projectId: projectId.value } })
}

async function onDownload(): Promise<void> {
  try {
    await downloadCodeReport(projectId.value, analysisId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

/** finding 位置（line=0 时只显示文件路径） */
function findingLocation(f: CodeFinding): string {
  return f.line > 0 ? `${f.file}:${f.line}` : f.file
}

/** 一键转缺陷：预填标题/严重级/优先级/描述（MD 含建议与报告链接），建草稿后按钮置灰 */
async function onConvertToDefect(f: CodeFinding, index: number): Promise<void> {
  if (convertedIndexes.value.has(index) || !detail.value) return
  convertedIndexes.value.add(index) // 请求期间即置灰防连点
  try {
    const draft = buildDefectDraftFromFinding({
      finding: f,
      projectId: projectId.value,
      analysisId: analysisId.value,
      mrIid: detail.value.gitlab_mr_iid,
      mrTitle: detail.value.mr_title,
    })
    await createDefect(projectId.value, draft)
    ElMessage.success(t('codeAnalysis.report.toDefectDone'))
  } catch (err) {
    // 失败解除置灰允许重试
    convertedIndexes.value.delete(index)
    ElMessage.error(errorMessage(err))
  }
}
</script>

<template>
  <div v-loading="loading" class="report-detail-page">
    <!-- 头部：返回 + MR 标题 + 状态 + 元信息 + 下载 -->
    <div class="detail-head">
      <div class="head-row">
        <el-button :icon="ArrowLeft" text @click="back">{{ t('codeAnalysis.report.back') }}</el-button>
        <h1 class="report-title">{{ detail?.mr_title || `MR !${detail?.gitlab_mr_iid ?? ''}` }}</h1>
        <el-tag v-if="detail" size="small" :type="analysisStatusTagType(detail.status)" disable-transitions>
          <el-icon v-if="detail.status === 'running'" class="is-loading status-icon"><Loading /></el-icon>
          {{ t(`codeAnalysis.status.${detail.status}`) }}
        </el-tag>
        <span class="spacer" />
        <el-button type="primary" plain @click="onDownload">{{ t('codeAnalysis.report.download') }}</el-button>
      </div>
      <div v-if="detail" class="head-meta">
        <span v-if="detail.dimensions.length > 0" class="meta-item">
          <template v-for="d in detail.dimensions" :key="d.key + ':' + d.value">
            <el-tag size="small" type="info" effect="plain" disable-transitions class="dim-tag">
              {{ dimensionLabel(d) }}
            </el-tag>
          </template>
        </span>
        <span class="meta-item">
          {{ t('codeAnalysis.report.meta.diff') }}：{{ detail.diff_files }} 文件 / {{ detail.diff_lines }} 行
        </span>
        <span v-if="detail.provider_type" class="meta-item">
          {{ t('codeAnalysis.report.meta.provider') }}：{{ detail.provider_type }} · {{ detail.model }}
        </span>
        <span v-if="detail.truncated" class="meta-item truncated-flag">{{ t('codeAnalysis.report.meta.truncated') }}</span>
        <span class="meta-item">{{ formatDateTime(detail.created_at) }}</span>
      </div>
    </div>

    <div v-if="!detail" class="loading-block">
      <el-skeleton :rows="6" animated />
    </div>

    <el-tabs v-else v-model="activeTab" class="report-tabs">
      <!-- Tab1 HTML 报告：iframe 内嵌后端自包含报告（同源 cookie 直连） -->
      <el-tab-pane :label="t('codeAnalysis.report.tabHtml')" name="html">
        <iframe :src="reportSrc" :title="t('codeAnalysis.report.iframeTitle')" class="report-frame" />
      </el-tab-pane>

      <!-- Tab2 问题清单：findings 折叠列表 + 一键转缺陷 -->
      <el-tab-pane :label="t('codeAnalysis.report.tabFindings')" name="findings">
        <div v-if="detail.status !== 'done'" class="findings-pending">
          <el-alert
            :title="t(`codeAnalysis.status.${detail.status}`)"
            :description="detail.error ?? ''"
            :type="detail.status === 'failed' ? 'error' : 'info'"
            :closable="false"
            show-icon
          />
        </div>
        <template v-else>
          <div v-if="detail.summary_md" class="summary-block">
            <h3 class="block-title">{{ t('codeAnalysis.report.summary') }}</h3>
            <div class="md-content" v-html="summaryHtml" />
          </div>
          <el-empty v-if="detail.findings.length === 0" :description="t('codeAnalysis.report.findingsEmpty')" />
          <el-collapse v-else class="findings-collapse">
            <el-collapse-item v-for="(f, index) in detail.findings" :key="index">
              <template #title>
                <div class="finding-title">
                  <el-tag
                    size="small"
                    :type="findingSeverityTag(f.severity).type"
                    :effect="findingSeverityTag(f.severity).effect"
                    disable-transitions
                    class="sev-tag"
                  >
                    {{ f.severity }}
                  </el-tag>
                  <span class="finding-location">{{ findingLocation(f) }}</span>
                  <span class="finding-name">{{ f.title }}</span>
                  <el-tag size="small" type="info" effect="plain" disable-transitions class="cat-tag">
                    {{ f.category }}
                  </el-tag>
                </div>
              </template>
              <div class="finding-body">
                <div class="finding-field">
                  <span class="field-name">{{ t('codeAnalysis.report.finding.description') }}</span>
                  <p class="field-text">{{ f.description }}</p>
                </div>
                <div v-if="f.suggestion" class="finding-field">
                  <span class="field-name">{{ t('codeAnalysis.report.finding.suggestion') }}</span>
                  <p class="field-text suggestion">{{ f.suggestion }}</p>
                </div>
                <div class="finding-actions">
                  <el-button
                    size="small"
                    type="primary"
                    :disabled="convertedIndexes.has(index)"
                    @click="onConvertToDefect(f, index)"
                  >
                    {{ t('codeAnalysis.report.toDefect') }}
                  </el-button>
                </div>
              </div>
            </el-collapse-item>
          </el-collapse>
        </template>
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<style scoped>
.report-detail-page {
  min-height: 320px;
}

.detail-head {
  margin-bottom: 16px;
}

.head-row {
  display: flex;
  gap: 10px;
  align-items: center;
}

.report-title {
  overflow: hidden;
  margin: 0;
  font-size: 18px;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.spacer {
  flex: 1;
}

.head-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  align-items: center;
  margin: 8px 0 0 12px;
  font-size: 12px;
  color: #86909c;
}

.dim-tag {
  margin-right: 4px;
}

.truncated-flag {
  color: #e6a23c;
}

.status-icon {
  margin-right: 2px;
  vertical-align: -2px;
}

.loading-block {
  padding: 20px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.report-tabs {
  padding: 0 16px 16px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.report-frame {
  display: block;
  width: 100%;
  height: calc(100vh - 300px);
  min-height: 480px;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.findings-pending {
  padding-top: 12px;
}

.summary-block {
  padding: 12px 4px 0;
}

.block-title {
  margin: 0 0 8px;
  font-size: 15px;
}

/* 总体评估 MD 渲染排版（v-html 生成内容不受 scoped 覆盖，需 :deep 穿透） */
.md-content {
  max-width: 72em;
  padding: 8px 12px;
  margin-bottom: 12px;
  font-size: 14px;
  line-height: 1.7;
  word-break: break-word;
  background: #f7f8fa;
  border-radius: 4px;
}

.md-content :deep(p),
.md-content :deep(ul),
.md-content :deep(ol),
.md-content :deep(blockquote) {
  margin: 0 0 8px;
}

.md-content :deep(blockquote) {
  padding: 4px 12px;
  border-left: 3px solid #e5e6eb;
  color: #4e5969;
}

.findings-collapse {
  margin-top: 4px;
}

.finding-title {
  display: flex;
  gap: 8px;
  align-items: center;
  min-width: 0;
  padding-right: 8px;
}

.sev-tag {
  flex-shrink: 0;
  font-weight: 600;
}

.finding-location {
  flex-shrink: 0;
  font-family: 'JetBrains Mono', Menlo, Consolas, monospace;
  font-size: 12px;
  color: #86909c;
}

.finding-name {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.cat-tag {
  flex-shrink: 0;
}

.finding-body {
  padding: 4px 8px 8px 12px;
}

.finding-field {
  margin-bottom: 10px;
}

.field-name {
  display: block;
  margin-bottom: 4px;
  font-size: 12px;
  font-weight: 600;
  color: #86909c;
}

.field-text {
  margin: 0;
  font-size: 13px;
  line-height: 1.7;
  white-space: pre-wrap;
}

.suggestion {
  padding: 8px 10px;
  background: #f0f9eb;
  border-radius: 4px;
}

.finding-actions {
  display: flex;
  justify-content: flex-end;
}
</style>
