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
const validationError = ref('')
const options = ref<GenerationOptions | null>(null)
const optionsLoading = ref(false)
const optionsError = ref('')
let optionsRequested = false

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
  form.source = 'text'
  form.ref = ''
  form.fileName = ''
  form.content = ''
  form.designRef = ''
  form.modelId = defaultModelId()
  validationError.value = ''
}

async function loadOptions(): Promise<void> {
  if (optionsRequested) return
  optionsRequested = true
  optionsLoading.value = true
  optionsError.value = ''
  try {
    options.value = await getGenerationOptions()
    form.modelId = defaultModelId()
  } catch (err) {
    options.value = null
    optionsError.value = `${t('generations.wizard.optionsLoadFailed')}：${errorMessage(err)}`
  } finally {
    optionsLoading.value = false
  }
}

watch(visible, (open) => {
  if (!open) return
  resetForm()
  void loadOptions()
}, { immediate: true })

watch(availableModels, (models) => {
  if (!hasDesign.value || models.some((model) => model.id === form.modelId)) return
  form.modelId = models.find((model) => model.is_default)?.id ?? models[0]?.id ?? ''
})

watch(() => [form.source, form.ref, form.content, form.designRef, form.modelId], () => {
  validationError.value = ''
})

/** 上传来源：前端把文件读为文本填入内容框（文件名作为 ref 提交） */
async function onFileChange(file: UploadFile): Promise<void> {
  if (!file.raw) return
  if (file.raw.size > 10 * 1024 * 1024) {
    validationError.value = t('generations.wizard.fileTooLarge')
    ElMessage.error(validationError.value)
    return
  }
  try {
    form.fileName = file.name
    form.content = await file.raw.text()
  } catch {
    ElMessage.error(t('generations.wizard.readFailed'))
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
  if (!hasPRD.value && !hasDesign.value) return t('generations.wizard.inputRequired')
  if (hasDesign.value && !isDesignURL(form.designRef.trim())) return t('generations.wizard.designInvalid')
  if (hasDesign.value && availableModels.value.length === 0) return t('generations.wizard.noVisionModel')
  if (hasDesign.value && !availableModels.value.some((model) => model.id === form.modelId)) {
    return t('generations.wizard.modelRequired')
  }
  return null
}

async function submit(): Promise<void> {
  if (submitting.value || optionsLoading.value || optionsError.value || !options.value) return
  const problem = validate()
  if (problem) {
    validationError.value = problem
    ElMessage.warning(problem)
    return
  }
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
    visible.value = false
    ElMessage.success(t('generations.wizard.submitted'))
    await router.push({
      name: 'generation-review',
      params: { projectId: props.projectId, sessionId: detail.id },
    })
  } catch (err) {
    // 飞书/MCP/模型上游错误：后端 message 直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="t('generations.wizard.title')" width="640px" :close-on-click-modal="false">
    <el-form label-width="110px">
      <p v-if="optionsError" data-test="options-error" class="form-error" role="alert">{{ optionsError }}</p>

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
        <el-radio-group v-model="form.source">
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
          maxlength="512"
          :placeholder="t('generations.wizard.refPlaceholder')"
          @keyup.enter="submit"
        />
        <div class="field-hint">{{ t('generations.wizard.feishuHint') }}</div>
      </el-form-item>

      <template v-else>
        <el-form-item v-if="form.source === 'upload'" :label="t('generations.wizard.pickFile')">
          <el-upload :auto-upload="false" :show-file-list="false" :on-change="onFileChange">
            <el-button plain>{{ form.fileName || t('generations.wizard.pickFile') }}</el-button>
          </el-upload>
          <div class="field-hint">{{ t('generations.wizard.fileHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('generations.wizard.contentLabel')" :required="!hasDesign">
          <el-input
            v-model="form.content"
            data-test="prd-content"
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
          maxlength="2048"
          :placeholder="t('generations.wizard.designPlaceholder')"
          @keyup.enter="submit"
        />
        <div class="field-hint">{{ t('generations.wizard.designHint') }}</div>
        <div v-if="hasDesign && availableModels.length === 0" class="form-error">
          {{ t('generations.wizard.noVisionModel') }}
        </div>
      </el-form-item>

      <p v-if="validationError" data-test="wizard-error" class="form-error" role="alert">{{ validationError }}</p>
    </el-form>
    <template #footer>
      <el-button @click="visible = false">{{ t('common.cancel') }}</el-button>
      <el-button
        type="primary"
        data-test="submit-generation"
        :loading="submitting"
        :disabled="optionsLoading || Boolean(optionsError)"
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
