<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import type { UploadFile } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { getGenerationOptions } from '@/api/admin'
import { createGeneration, errorMessage } from '@/api/litmus'
import type { CreateGenerationRequest, GenerationOptions, GenerationSource } from '@/api/types'

// 生成向导：PRD 与 Figma 设计稿可独立或同时提供；提交后跳转会话审阅视图。
const props = defineProps<{ projectId: string }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const router = useRouter()

type PRDSource = Exclude<GenerationSource, 'none'>
const sources: PRDSource[] = ['text', 'upload', 'feishu']

const form = reactive({
  source: 'text' as PRDSource,
  ref: '',
  fileName: '',
  content: '',
  designRef: '',
  modelId: '',
})
const submitting = ref(false)
const fileReading = ref(false)
const validationError = ref('')
const fileError = ref('')
const options = ref<GenerationOptions | null>(null)
const optionsLoading = ref(false)
const optionsError = ref('')
const maxPRDBytes = 200 * 1024
const acceptedExtensions = '.md,.markdown,.txt,.text'
const textEncoder = new TextEncoder()
let fileReadVersion = 0
let dialogEpoch = 0
let requestEpoch = 0
let optionsEpoch = 0

const hasPRD = computed(() => form.source === 'feishu' ? Boolean(form.ref.trim()) : Boolean(form.content.trim()))
const hasDesign = computed(() => Boolean(options.value?.figma_mcp_enabled && form.designRef.trim()))
const availableModels = computed(() => {
  const models = options.value?.models ?? []
  return hasDesign.value ? models.filter((model) => model.vision_enabled) : models
})

function defaultModelId(): string {
  return options.value?.models.find((model) => model.is_default)?.id ?? ''
}

function resetForm(): void {
  fileReadVersion += 1
  fileReading.value = false
  form.source = 'text'
  form.ref = ''
  form.fileName = ''
  form.content = ''
  form.designRef = ''
  form.modelId = ''
  validationError.value = ''
  fileError.value = ''
}

async function loadOptions(force = false): Promise<void> {
  if (optionsLoading.value && !force) return
  const request = ++optionsEpoch
  optionsLoading.value = true
  options.value = null
  form.modelId = ''
  optionsError.value = ''
  try {
    const loaded = await getGenerationOptions()
    if (request !== optionsEpoch) return
    options.value = loaded
    form.modelId = defaultModelId()
  } catch (err) {
    if (request !== optionsEpoch) return
    optionsError.value = `${t('generations.wizard.optionsLoadFailed')}：${errorMessage(err)}`
  } finally {
    if (request === optionsEpoch) optionsLoading.value = false
  }
}

watch(visible, (open) => {
  dialogEpoch += 1
  if (open) {
    options.value = null
    optionsError.value = ''
    resetForm()
    void loadOptions(true)
    return
  }
  optionsEpoch += 1
  options.value = null
  optionsLoading.value = false
  optionsError.value = ''
  fileReadVersion += 1
  fileReading.value = false
  submitting.value = false
}, { immediate: true })

watch(availableModels, (models) => {
  if (!hasDesign.value || models.length === 0 || models.some((model) => model.id === form.modelId)) return
  form.modelId = models.find((model) => model.is_default)?.id ?? models[0]?.id ?? ''
})

watch(() => form.source, () => {
  fileReadVersion += 1
  fileReading.value = false
  fileError.value = ''
  form.fileName = ''
  validationError.value = ''
})

watch(() => form.content, () => {
  validationError.value = ''
  if (fileReading.value && form.content) {
    fileReadVersion += 1
    fileReading.value = false
    form.fileName = ''
  }
})

watch(() => [form.ref, form.designRef, form.modelId], () => {
  validationError.value = ''
})

function beforeClose(done: () => void): void {
  if (!submitting.value) done()
}

function rejectFile(message: string): void {
  fileReading.value = false
  fileError.value = message
  ElMessage.error(message)
}

/** 上传来源：仅读取受支持的纯文本；版本号避免旧读取覆盖新选择或新会话。 */
async function onFileChange(file: UploadFile): Promise<void> {
  const version = ++fileReadVersion
  form.fileName = ''
  form.content = ''
  fileError.value = ''
  validationError.value = ''
  fileReading.value = false
  if (!file.raw) return
  if (!/\.(md|markdown|txt|text)$/i.test(file.name)) {
    rejectFile(t('generations.wizard.unsupportedFileType'))
    return
  }
  if (file.raw.size > 10 * 1024 * 1024) {
    rejectFile(t('generations.wizard.fileTooLarge'))
    return
  }
  fileReading.value = true
  try {
    const content = await file.raw.text()
    if (version !== fileReadVersion) return
    if (textEncoder.encode(content).length > maxPRDBytes) {
      rejectFile(t('generations.wizard.contentTooLarge'))
      return
    }
    fileReading.value = false
    form.fileName = file.name
    form.content = content
  } catch {
    if (version === fileReadVersion) rejectFile(t('generations.wizard.readFailed'))
  } finally {
    if (version === fileReadVersion) fileReading.value = false
  }
}

function isDesignURL(raw: string): boolean {
  try {
    const url = new URL(raw)
    const segments = url.pathname.replace(/^\/+|\/+$/g, '').split('/')
    const nodeIds = url.searchParams.getAll('node-id')
    return url.protocol === 'https:'
      && !url.username
      && !url.password
      && (url.host === 'figma.com' || url.host === 'www.figma.com')
      && segments.length >= 2
      && segments.length <= 3
      && segments[0] === 'design'
      && /^[A-Za-z0-9]+$/.test(segments[1]!)
      && nodeIds.length === 1
      && /^\d+[:-]\d+$/.test(nodeIds[0]!)
  } catch {
    return false
  }
}

function validate(): string | null {
  if (form.source === 'upload' && fileError.value && (!hasDesign.value || hasPRD.value)) {
    return fileError.value
  }
  if (form.source !== 'feishu' && textEncoder.encode(form.content).length > maxPRDBytes) {
    return t('generations.wizard.contentTooLarge')
  }
  if (!hasPRD.value && !hasDesign.value) return t('generations.wizard.inputRequired')
  if (hasDesign.value && !isDesignURL(form.designRef.trim())) return t('generations.wizard.designInvalid')
  if (hasDesign.value && availableModels.value.length === 0) return t('generations.wizard.noVisionModel')
  if (hasDesign.value && !availableModels.value.some((model) => model.id === form.modelId)) {
    return t('generations.wizard.modelRequired')
  }
  return null
}

async function submit(): Promise<void> {
  if (submitting.value || fileReading.value || optionsLoading.value || optionsError.value || !options.value) return
  validationError.value = ''
  const problem = validate()
  if (problem) {
    validationError.value = problem
    ElMessage.warning(problem)
    return
  }
  const epoch = dialogEpoch
  const request = ++requestEpoch
  submitting.value = true
  try {
    const source: GenerationSource = hasPRD.value ? form.source : 'none'
    const payload: CreateGenerationRequest = { source }
    if (source !== 'none') {
      payload.ref = form.source === 'feishu'
        ? form.ref.trim() || undefined
        : form.source === 'upload' ? form.fileName : undefined
      payload.content = form.source === 'feishu' ? undefined : form.content
    }
    if (hasDesign.value) payload.design_ref = form.designRef.trim()
    if (form.modelId) payload.model_id = form.modelId
    const detail = await createGeneration(props.projectId, payload)
    if (epoch !== dialogEpoch || request !== requestEpoch) return
    visible.value = false
    ElMessage.success(t('generations.wizard.submitted'))
    await router.push({
      name: 'generation-review',
      params: { projectId: props.projectId, sessionId: detail.id },
    })
  } catch (err) {
    if (epoch !== dialogEpoch || request !== requestEpoch) return
    // 飞书/MCP/模型上游错误：后端 message 直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    if (epoch === dialogEpoch && request === requestEpoch) submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="t('generations.wizard.title')"
    width="640px"
    :close-on-click-modal="false"
    :show-close="!submitting"
    :close-on-press-escape="!submitting"
    :before-close="beforeClose"
  >
    <el-form label-width="110px" :disabled="submitting">
      <p v-if="optionsError" data-test="options-error" class="form-error" role="alert">{{ optionsError }}</p>
      <el-button
        v-if="optionsError"
        data-test="retry-options"
        size="small"
        :loading="optionsLoading"
        :disabled="optionsLoading"
        @click="loadOptions()"
      >
        {{ t('generations.wizard.retryOptions') }}
      </el-button>

      <el-form-item v-if="options" :label="t('generations.wizard.modelLabel')">
        <el-select
          v-model="form.modelId"
          data-test="model-selector"
          class="model-select"
          :disabled="submitting"
          :placeholder="t('generations.wizard.modelPlaceholder')"
        >
          <el-option
            v-for="model in availableModels"
            :key="model.id"
            :value="model.id"
            :label="model.display_name || model.model_id"
          />
        </el-select>
      </el-form-item>

      <el-form-item :label="t('generations.wizard.source')">
        <el-radio-group v-model="form.source" :disabled="submitting">
          <el-radio-button v-for="s in sources" :key="s" :value="s">
            {{ t(`generations.source.${s}`) }}
          </el-radio-button>
        </el-radio-group>
      </el-form-item>

      <el-form-item
        v-if="form.source === 'feishu'"
        :label="t('generations.wizard.refLabel')"
        :required="!hasDesign"
      >
        <el-input
          v-model="form.ref"
          data-test="prd-ref"
          :disabled="submitting"
          maxlength="512"
          :placeholder="t('generations.wizard.refPlaceholder')"
          @keyup.enter="submit"
        />
        <div class="field-hint">{{ t('generations.wizard.feishuHint') }}</div>
      </el-form-item>

      <template v-else>
        <el-form-item v-if="form.source === 'upload'" :label="t('generations.wizard.pickFile')">
          <el-upload
            :auto-upload="false"
            :show-file-list="false"
            :on-change="onFileChange"
            :accept="acceptedExtensions"
            :disabled="submitting"
          >
            <el-button plain>{{ form.fileName || t('generations.wizard.pickFile') }}</el-button>
          </el-upload>
          <div class="field-hint">{{ t('generations.wizard.fileHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('generations.wizard.contentLabel')" :required="!hasDesign">
          <el-input
            v-model="form.content"
            data-test="prd-content"
            :disabled="submitting || fileReading"
            type="textarea"
            :rows="10"
            :placeholder="t('generations.wizard.contentPlaceholder')"
          />
        </el-form-item>
      </template>

      <el-form-item
        v-if="options?.figma_mcp_enabled"
        :label="t('generations.wizard.designLabel')"
        data-test="design-section"
      >
        <el-input
          v-model="form.designRef"
          data-test="design-ref"
          :disabled="submitting"
          maxlength="2048"
          :placeholder="t('generations.wizard.designPlaceholder')"
          @keyup.enter="submit"
        />
        <div class="field-hint">{{ t('generations.wizard.designHint') }}</div>
        <div v-if="hasDesign && availableModels.length === 0" class="form-error">
          {{ t('generations.wizard.noVisionModel') }}
        </div>
      </el-form-item>

      <p v-if="fileError || validationError" data-test="wizard-error" class="form-error" role="alert">
        {{ fileError || validationError }}
      </p>
    </el-form>
    <template #footer>
      <el-button data-test="cancel-generation" :disabled="submitting" @click="visible = false">
        {{ t('common.cancel') }}
      </el-button>
      <el-button
        type="primary"
        data-test="submit-generation"
        :loading="submitting"
        :disabled="fileReading || optionsLoading || Boolean(optionsError)"
        @click="submit"
      >
        {{ t('generations.wizard.submit') }}
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.model-select {
  width: 100%;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}

.form-error {
  margin: 4px 0 12px;
  font-size: 13px;
  line-height: 1.5;
  color: #f53f3f;
}
</style>
