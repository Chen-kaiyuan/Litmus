<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import type { AgentVersionInput } from '@/api/caseDesigner'
import type { AIModelOption } from '@/api/types'

interface Draft {
  name: string
  description: string
  version: AgentVersionInput
}

const props = withDefaults(defineProps<{
  mode: 'create' | 'publish'
  models: AIModelOption[]
  initial?: Partial<Draft>
  submitLabel: string
  loading?: boolean
  error?: string
}>(), {
  initial: undefined,
  loading: false,
  error: '',
})

const emit = defineEmits<{
  submit: [draft: Draft]
  cancel: []
}>()

const draft = ref<Draft>(emptyDraft())
const error = ref('')
const visibleError = computed(() => error.value || props.error)

function emptyDraft(): Draft {
  return {
    name: '',
    description: '',
    version: {
      model_id: '',
      system_prompt: '',
      max_steps: 20,
      max_input_tokens: 4000,
      max_output_tokens: 2000,
      approval_timeout_seconds: 900,
    },
  }
}

watch(
  () => [props.initial, props.models] as const,
  ([initial, models]) => {
    const fallback = emptyDraft()
    const defaultModel = models.find((model) => model.is_default) ?? models[0]
    draft.value = {
      name: initial?.name ?? '',
      description: initial?.description ?? '',
      version: {
        ...fallback.version,
        ...initial?.version,
        model_id: initial?.version?.model_id || defaultModel?.id || '',
      },
    }
    error.value = ''
  },
  { immediate: true },
)

function submit(): void {
  if (props.loading) return
  const current = draft.value
  if (props.mode === 'create' && !current.name.trim()) {
    error.value = '请填写 Agent 名称'
    return
  }
  if (!current.version.model_id) {
    error.value = '请选择模型'
    return
  }
  if (!current.version.system_prompt.trim()) {
    error.value = '请填写 System Prompt'
    return
  }
  emit('submit', {
    name: current.name.trim(),
    description: current.description.trim(),
    version: {
      model_id: current.version.model_id,
      system_prompt: current.version.system_prompt.trim(),
      tool_policies: current.version.tool_policies,
      max_steps: Number(current.version.max_steps),
      max_input_tokens: Number(current.version.max_input_tokens),
      max_output_tokens: Number(current.version.max_output_tokens),
      approval_timeout_seconds: Number(current.version.approval_timeout_seconds),
    },
  })
}
</script>

<template>
  <el-form class="agent-editor" @submit.prevent="submit">
    <el-alert v-if="visibleError" :title="visibleError" type="error" :closable="false" />
    <template v-if="mode === 'create'">
      <el-form-item label="Agent 名称" required>
        <el-input v-model="draft.name" :disabled="loading" />
      </el-form-item>
      <el-form-item label="Agent 描述">
        <el-input v-model="draft.description" type="textarea" :rows="2" :disabled="loading" />
      </el-form-item>
    </template>
    <el-form-item label="模型" required>
      <el-select v-model="draft.version.model_id" :disabled="loading">
        <el-option
          v-for="model in models"
          :key="model.id"
          :value="model.id"
          :label="`${model.display_name}（${model.model_id}）`"
        />
      </el-select>
    </el-form-item>
    <el-form-item label="System Prompt" required>
      <el-input v-model="draft.version.system_prompt" type="textarea" :rows="7" :disabled="loading" />
    </el-form-item>
    <div class="budget-grid">
      <el-form-item label="最大步数" required>
        <el-input-number v-model="draft.version.max_steps" :min="1" :disabled="loading" />
      </el-form-item>
      <el-form-item label="输入 Token 预算" required>
        <el-input-number v-model="draft.version.max_input_tokens" :min="1" :disabled="loading" />
      </el-form-item>
      <el-form-item label="输出 Token 预算" required>
        <el-input-number v-model="draft.version.max_output_tokens" :min="1" :disabled="loading" />
      </el-form-item>
      <el-form-item label="审批超时（秒）" required>
        <el-input-number v-model="draft.version.approval_timeout_seconds" :min="1" :disabled="loading" />
      </el-form-item>
    </div>
    <div class="editor-actions">
      <el-button :disabled="loading" @click="emit('cancel')">取消</el-button>
      <el-button type="primary" :loading="loading" @click="submit">{{ submitLabel }}</el-button>
    </div>
  </el-form>
</template>

<style scoped>
.agent-editor {
  display: grid;
  gap: 14px;
}

.budget-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.editor-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

@media (max-width: 700px) {
  .budget-grid {
    grid-template-columns: 1fr;
  }
}
</style>
