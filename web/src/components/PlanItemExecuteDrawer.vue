<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import type { UploadRawFile, UploadRequestOptions } from 'element-plus'
import { UploadFilled } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'

import {
  createDefectDraft,
  downloadAttachment,
  errorMessage,
  listPlanItemAttachments,
  submitPlanItemResult,
  uploadAttachment,
} from '@/api/litmus'
import type { AttachmentInfo, DefectDraftInfo, PlanItemDetail, StepResultValue, TestPlanDetail } from '@/api/types'
import { usePlansStore } from '@/stores/plans'
import { formatDateTime } from '@/utils/format'

// 计划项执行抽屉：读快照（前置/步骤/标签）→ 逐步骤标记结果 + 实际结果 + note → 提交（覆盖重算汇总）。
// 失败/受阻项可上传附件（multipart ≤10MB 白名单，登录态流式下载）；失败项一键生成缺陷草稿（预填标题/复现步骤）。
// 打开抽屉即回填已提交结果（步骤/实际结果/备注，数据源=计划详情 items[].steps）并回显已挂附件（按上传序）。
const props = defineProps<{
  planId: string
  item: PlanItemDetail
  canWrite: boolean
}>()
const emit = defineEmits<{ submitted: [TestPlanDetail] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const plansStore = usePlansStore()

const RESULT_VALUES: StepResultValue[] = ['passed', 'failed', 'blocked', 'skipped']

const ATTACHMENT_EXTS = ['png', 'jpg', 'jpeg', 'webp', 'gif', 'txt', 'log', 'json']
const ATTACHMENT_MAX_SIZE = 10 * 1024 * 1024

const submitting = ref(false)
const uploading = ref(false)
const draftBusy = ref(false)

// 表单态：步骤序号 → 结果/实际结果（打开抽屉时按已提交的步骤结果回填，重复提交覆盖重算）
const stepResults = reactive<Record<number, StepResultValue | ''>>({})
const stepActuals = reactive<Record<number, string>>({})
const note = ref('')

// 挂载在本计划项上的附件（打开抽屉时从后端回显，上传成功后本地追加）
const attachments = ref<AttachmentInfo[]>([])
const draftPreview = ref<DefectDraftInfo | null>(null)
const draftPreviewVisible = ref(false)

const snapshotSteps = computed(() => props.item.snapshot.steps)

/** 提交前完整校验：所有快照步骤均须标记结果 */
const missingStepNo = computed(() => snapshotSteps.value.find((s) => !stepResults[s.no])?.no ?? null)

const canUpload = computed(() => props.item.result === 'failed' || props.item.result === 'blocked')
const canGenerateDraft = computed(() => props.item.result === 'failed')

watch(
  visible,
  (open) => {
    if (open) applyItem()
  },
  // immediate 兜底首次打开：抽屉随 activeItem 挂载时 visible 初始即 true，仅靠变更触发会漏回填
  { immediate: true },
)
// 提交成功后父组件刷新 detail，item 引用更新 → 重新回填（保留表单现场感，结果区随新数据展示）
watch(
  () => props.item,
  () => {
    if (visible.value) applyItem()
  },
)

// 当前已回填的计划项 ID：切换 item 时清空草稿预览
let appliedItemId = ''

function applyItem(): void {
  const sameItem = appliedItemId === props.item.id
  appliedItemId = props.item.id
  Object.keys(stepResults).forEach((key) => delete stepResults[Number(key)])
  Object.keys(stepActuals).forEach((key) => delete stepActuals[Number(key)])
  note.value = props.item.note ?? ''
  for (const st of props.item.steps) {
    stepResults[st.no] = st.result
    stepActuals[st.no] = st.actual ?? ''
  }
  if (!sameItem) {
    draftPreview.value = null
  }
  void loadAttachments()
}

/** 回显已挂附件（按上传序；加载失败静默降级，不阻断执行区，上传/下载仍可用） */
async function loadAttachments(): Promise<void> {
  const itemId = props.item.id
  try {
    const list = await listPlanItemAttachments(props.planId, itemId)
    if (itemId === props.item.id) attachments.value = list
  } catch {
    // 附件清单加载失败不影响执行与提交
  }
}

function priorityTagType(priority: string): 'danger' | 'warning' | 'primary' | 'info' {
  if (priority === 'P0') return 'danger'
  if (priority === 'P1') return 'warning'
  if (priority === 'P2') return 'primary'
  return 'info'
}

function resultTagType(result: StepResultValue): 'success' | 'danger' | 'warning' | 'info' {
  if (result === 'passed') return 'success'
  if (result === 'failed') return 'danger'
  if (result === 'blocked') return 'warning'
  return 'info'
}

async function submitResult(): Promise<void> {
  if (submitting.value) return
  if (snapshotSteps.value.length === 0) return
  if (missingStepNo.value !== null) {
    ElMessage.warning(t('plans.execute.markRequired', { no: missingStepNo.value }))
    return
  }
  submitting.value = true
  try {
    const detail = await submitPlanItemResult(props.planId, props.item.id, {
      steps: snapshotSteps.value.map((s) => ({
        no: s.no,
        result: stepResults[s.no] as StepResultValue,
        actual: stepActuals[s.no]?.trim() || undefined,
      })),
      note: note.value.trim() || undefined,
    })
    ElMessage.success(t('plans.execute.submitted'))
    emit('submitted', detail)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}

// ---- 附件（multipart 上传 + 登录态流式下载） ----

function beforeUpload(file: UploadRawFile): boolean {
  const ext = file.name.split('.').pop()?.toLowerCase() ?? ''
  if (!ATTACHMENT_EXTS.includes(ext)) {
    ElMessage.error(t('attachments.extInvalid'))
    return false
  }
  if (file.size > ATTACHMENT_MAX_SIZE) {
    ElMessage.error(t('attachments.sizeInvalid'))
    return false
  }
  return true
}

async function doUpload(options: UploadRequestOptions): Promise<void> {
  if (uploading.value) return
  uploading.value = true
  try {
    const att = await uploadAttachment(options.file, props.item.id)
    attachments.value.push(att)
    ElMessage.success(t('attachments.uploaded'))
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    uploading.value = false
  }
}

async function onDownload(att: AttachmentInfo): Promise<void> {
  try {
    await downloadAttachment(att.id, att.file_name)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

// ---- 一键缺陷草稿（失败项；预填标题=用例标题、复现步骤） ----

async function generateDraft(): Promise<void> {
  if (draftBusy.value) return
  draftBusy.value = true
  try {
    // 附件清单即该项全部挂载附件；列表为空（加载失败/未上传）时不指定，后端自动取
    const ids = attachments.value.map((a) => a.id)
    draftPreview.value = await createDefectDraft(
      props.planId,
      props.item.id,
      ids.length > 0 ? { attachment_ids: ids } : {},
    )
    draftPreviewVisible.value = true
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    draftBusy.value = false
  }
}

async function copyReproSteps(): Promise<void> {
  if (!draftPreview.value) return
  try {
    await navigator.clipboard.writeText(draftPreview.value.repro_steps)
    ElMessage.success(t('plans.execute.draftCopied'))
  } catch {
    ElMessage.error(t('plans.execute.draftCopyFailed'))
  }
}
</script>

<template>
  <el-drawer
    v-model="visible"
    :title="`${item.snapshot.case_no} · ${item.snapshot.title}`"
    size="720px"
    append-to-body
  >
    <div v-loading="submitting" class="exec-body">
      <!-- 快照信息（执行全程读快照，用例后续修改不影响本计划） -->
      <div class="snapshot-head">
        <el-tag size="small" :type="priorityTagType(item.snapshot.priority)" disable-transitions>
          {{ item.snapshot.priority }}
        </el-tag>
        <el-tag
          v-if="item.result"
          size="small"
          :type="resultTagType(item.result)"
          disable-transitions
        >
          {{ t(`plans.result.${item.result}`) }}
        </el-tag>
        <el-tag
          v-for="tag in item.snapshot.tags"
          :key="tag"
          size="small"
          type="info"
          effect="plain"
          disable-transitions
        >
          {{ tag }}
        </el-tag>
      </div>
      <p v-if="item.snapshot.precondition" class="precondition">
        <span class="label">{{ t('cases.fields.precondition') }}：</span>{{ item.snapshot.precondition }}
      </p>
      <p v-if="item.executed_at" class="executed-meta">
        {{ t('plans.fields.executedBy') }}：{{ plansStore.memberName(item.executed_by) }} ·
        {{ formatDateTime(item.executed_at) }}
      </p>

      <!-- 逐步骤标记 -->
      <div v-for="step in snapshotSteps" :key="step.no" class="step-card">
        <div class="step-head">
          <span class="step-no">{{ t('cases.fields.no') }} {{ step.no }}</span>
          <el-radio-group v-model="stepResults[step.no]" size="small" :disabled="!canWrite">
            <el-radio-button v-for="v in RESULT_VALUES" :key="v" :value="v">
              {{ t(`plans.result.${v}`) }}
            </el-radio-button>
          </el-radio-group>
        </div>
        <div class="step-content">
          <p><span class="label">{{ t('cases.fields.step') }}：</span>{{ step.step }}</p>
          <p><span class="label">{{ t('cases.fields.expected') }}：</span>{{ step.expected }}</p>
          <el-input
            v-model="stepActuals[step.no]"
            type="textarea"
            :rows="2"
            maxlength="2048"
            :placeholder="t('plans.execute.actualPlaceholder')"
            :disabled="!canWrite"
            class="actual-input"
          />
        </div>
      </div>

      <el-input
        v-model="note"
        type="textarea"
        :rows="2"
        maxlength="2048"
        :placeholder="t('plans.execute.notePlaceholder')"
        :disabled="!canWrite"
      />

      <div v-if="canWrite" class="submit-row">
        <el-button type="primary" :loading="submitting" @click="submitResult">
          {{ t('plans.execute.submit') }}
        </el-button>
        <span v-if="item.result" class="resubmit-hint">{{ t('plans.execute.resubmitHint') }}</span>
      </div>

      <!-- 附件与缺陷草稿：失败/受阻项 -->
      <template v-if="canUpload && canWrite">
        <el-divider />
        <div class="section-title">{{ t('plans.execute.attachmentTitle') }}</div>
        <el-upload
          drag
          multiple
          :show-file-list="false"
          :before-upload="beforeUpload"
          :http-request="doUpload"
          class="attachment-upload"
        >
          <el-icon class="el-icon--upload"><UploadFilled /></el-icon>
          <div class="el-upload__text">{{ t('plans.execute.uploadHint') }}</div>
          <template #tip>
            <div class="upload-tip">{{ t('attachments.hint') }}</div>
          </template>
        </el-upload>

        <div v-for="att in attachments" :key="att.id" class="attachment-row">
          <span class="attachment-name" :title="att.file_name">{{ att.file_name }}</span>
          <span class="attachment-size">{{ (att.size / 1024).toFixed(1) }} KB</span>
          <el-button size="small" text type="primary" @click="onDownload(att)">
            {{ t('plans.execute.download') }}
          </el-button>
        </div>

        <template v-if="canGenerateDraft">
          <el-divider />
          <div class="section-title">{{ t('plans.execute.draftTitle') }}</div>
          <el-button type="danger" plain :loading="draftBusy" @click="generateDraft">
            {{ t('plans.execute.generateDraft') }}
          </el-button>
        </template>
      </template>
    </div>

    <!-- 缺陷草稿预览（标题/复现步骤为后端预填，M4 转正式缺陷） -->
    <el-dialog
      v-model="draftPreviewVisible"
      :title="t('plans.execute.draftPreviewTitle')"
      width="640px"
      append-to-body
    >
      <template v-if="draftPreview">
        <p class="draft-title-line">
          <span class="label">{{ t('plans.fields.name') }}：</span>{{ draftPreview.title }}
        </p>
        <p class="draft-title-line">
          <span class="label">{{ t('plans.execute.draftRepro') }}</span>
        </p>
        <pre class="draft-repro">{{ draftPreview.repro_steps }}</pre>
        <p class="draft-atts">
          {{ t('plans.execute.draftAttachmentCount', { count: draftPreview.attachment_ids.length }) }}
        </p>
      </template>
      <template #footer>
        <el-button @click="copyReproSteps">{{ t('plans.execute.draftCopy') }}</el-button>
        <el-button type="primary" @click="draftPreviewVisible = false">{{ t('common.close') }}</el-button>
      </template>
    </el-dialog>
  </el-drawer>
</template>

<style scoped>
.exec-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.snapshot-head {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.precondition,
.executed-meta {
  margin: 0;
  font-size: 13px;
  color: #4e5969;
}

.label {
  color: #86909c;
}

.step-card {
  padding: 12px;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.step-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}

.step-no {
  font-weight: 600;
}

.step-content p {
  margin: 0 0 8px;
  font-size: 13px;
  color: #1f2329;
}

.actual-input {
  margin-top: 4px;
}

.submit-row {
  display: flex;
  gap: 12px;
  align-items: center;
}

.resubmit-hint {
  font-size: 12px;
  color: #86909c;
}

.section-title {
  font-weight: 600;
}

.attachment-upload {
  width: 100%;
}

.upload-tip {
  margin-top: 6px;
  font-size: 12px;
  color: #86909c;
}

.attachment-row {
  display: flex;
  gap: 12px;
  align-items: center;
  padding: 4px 0;
  font-size: 13px;
}

.attachment-name {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.attachment-size {
  flex-shrink: 0;
  color: #86909c;
}

.draft-title-line {
  margin: 0 0 8px;
  font-size: 14px;
}

.draft-repro {
  max-height: 380px;
  padding: 12px;
  overflow: auto;
  margin: 0 0 8px;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
  background: #f7f8fa;
  border-radius: 4px;
}

.draft-atts {
  margin: 0;
  font-size: 13px;
  color: #86909c;
}
</style>
