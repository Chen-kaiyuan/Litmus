<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import type { UploadFile } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { createGeneration, errorMessage } from '@/api/litmus'
import type { GenerationSource } from '@/api/types'

// 生成向导：选 PRD 来源（粘贴文本 / 上传文件（前端读为文本）/ 飞书链接（后端拉取）），
// 提交 POST generations 后跳转会话审阅视图。飞书凭据未配置（400）/ 拉取失败（502）
// 的后端错误文案已友好，直接透出。
const props = defineProps<{ projectId: string }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const router = useRouter()

const sources: GenerationSource[] = ['text', 'upload', 'feishu']

const form = reactive({
  source: 'text' as GenerationSource,
  ref: '',
  fileName: '',
  content: '',
})
const submitting = ref(false)

watch(visible, (open) => {
  if (open) {
    form.source = 'text'
    form.ref = ''
    form.fileName = ''
    form.content = ''
  }
})

/** 上传来源：前端把文件读为文本填入内容框（文件名作为 ref 提交） */
async function onFileChange(file: UploadFile): Promise<void> {
  if (!file.raw) return
  try {
    form.fileName = file.name
    form.content = await file.raw.text()
  } catch {
    ElMessage.error(t('generations.wizard.readFailed'))
  }
}

function validate(): string | null {
  if (form.source === 'feishu') {
    if (!form.ref.trim()) return t('generations.wizard.refRequired')
    return null
  }
  if (!form.content.trim()) return t('generations.wizard.contentRequired')
  return null
}

async function submit(): Promise<void> {
  if (submitting.value) return
  const problem = validate()
  if (problem) {
    ElMessage.warning(problem)
    return
  }
  submitting.value = true
  try {
    const detail = await createGeneration(props.projectId, {
      source: form.source,
      ref: form.source === 'text' ? undefined : form.ref.trim() || undefined,
      content: form.source === 'feishu' ? undefined : form.content,
    })
    visible.value = false
    ElMessage.success(t('generations.wizard.submitted'))
    await router.push({
      name: 'generation-review',
      params: { projectId: props.projectId, sessionId: detail.id },
    })
  } catch (err) {
    // 飞书凭据未配置（400）/ 文档拉取失败（502）等：后端 message 直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog v-model="visible" :title="t('generations.wizard.title')" width="640px" :close-on-click-modal="false">
    <el-form label-width="92px">
      <el-form-item :label="t('generations.wizard.source')">
        <el-radio-group v-model="form.source">
          <el-radio-button v-for="s in sources" :key="s" :value="s">
            {{ t(`generations.source.${s}`) }}
          </el-radio-button>
        </el-radio-group>
      </el-form-item>

      <el-form-item v-if="form.source === 'feishu'" :label="t('generations.wizard.refLabel')" required>
        <el-input
          v-model="form.ref"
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
        <el-form-item :label="t('generations.wizard.contentLabel')" required>
          <el-input
            v-model="form.content"
            type="textarea"
            :rows="10"
            :placeholder="t('generations.wizard.contentPlaceholder')"
          />
        </el-form-item>
      </template>
    </el-form>
    <template #footer>
      <el-button @click="visible = false">{{ t('common.cancel') }}</el-button>
      <el-button type="primary" :loading="submitting" @click="submit">{{ t('generations.wizard.submit') }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}
</style>
