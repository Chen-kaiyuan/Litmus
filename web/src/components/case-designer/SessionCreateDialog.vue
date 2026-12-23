<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'

import type {
  Agent,
  AgentVersion,
  CreateAgentSessionRequest,
} from '@/api/caseDesigner'
import type { EnvInfo } from '@/api/types'

import VersionPinPanel from '@/components/case-designer/VersionPinPanel.vue'

const props = withDefaults(defineProps<{
  modelValue: boolean
  agents: Agent[]
  envs: EnvInfo[]
  versionsByAgent: Record<string, AgentVersion[]>
  submitting?: boolean
  error?: string
}>(), {
  submitting: false,
  error: '',
})

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  submit: [request: CreateAgentSessionRequest]
}>()

const form = reactive({
  agent_id: '',
  env_id: '',
  prd_source: 'none' as CreateAgentSessionRequest['prd_source'],
  prd_ref: '',
  prd_content: '',
  design_ref: '',
})
const localError = ref('')
const clientRequestId = ref('')
const confirmedVersionKey = ref('')

const selectedAgent = computed(() => props.agents.find((agent) => agent.id === form.agent_id) ?? null)
const currentVersion = computed(() => {
  const agent = selectedAgent.value
  if (!agent) return null
  const versions = props.versionsByAgent[agent.id] ?? []
  return versions.find((version) => version.id === agent.latest_version_id)
    ?? versions.find((version) => version.version === agent.latest_version)
    ?? null
})
const visibleError = computed(() => localError.value || props.error)
const currentVersionKey = computed(() => selectedAgent.value && currentVersion.value
  ? `${selectedAgent.value.id}:${currentVersion.value.id}`
  : '',
)
const confirmed = computed({
  get: () => confirmedVersionKey.value !== '' && confirmedVersionKey.value === currentVersionKey.value,
  set: (value: boolean) => {
    confirmedVersionKey.value = value ? currentVersionKey.value : ''
  },
})

watch(() => props.modelValue, (open) => {
  if (!open) return
  form.agent_id = ''
  form.env_id = ''
  form.prd_source = 'none'
  form.prd_ref = ''
  form.prd_content = ''
  form.design_ref = ''
  confirmedVersionKey.value = ''
  localError.value = ''
  clientRequestId.value = newClientRequestId()
}, { immediate: true })

function newClientRequestId(): string {
  if (typeof globalThis.crypto?.randomUUID === 'function') return globalThis.crypto.randomUUID()
  return `session-${Date.now()}-${Math.random().toString(36).slice(2)}`
}

function close(): void {
  if (!props.submitting) emit('update:modelValue', false)
}

function submit(): void {
  if (props.submitting) return
  localError.value = ''
  if (!selectedAgent.value || !currentVersion.value) {
    localError.value = '请选择具有当前版本的 Agent'
    return
  }
  if (!confirmed.value) {
    localError.value = '请确认当前版本后再创建 Session'
    return
  }

  const prdContent = form.prd_content.trim()
  const prdRef = form.prd_ref.trim()
  const designRef = form.design_ref.trim()
  if (form.prd_source === 'text' && !prdContent) {
    localError.value = 'PRDSource 为 text 时 PRDContent 必填'
    return
  }
  if ((form.prd_source === 'url' || form.prd_source === 'feishu') && !prdRef) {
    localError.value = 'PRDSource 为 url 或 feishu 时 PRDRef 必填'
    return
  }
  if (designRef && currentVersion.value.model_snapshot.vision_enabled !== true) {
    localError.value = '当前版本模型未启用视觉能力，不能使用 Figma DesignRef'
    return
  }

  const request: CreateAgentSessionRequest = {
    agent_id: form.agent_id,
    client_request_id: clientRequestId.value || newClientRequestId(),
    prd_source: form.prd_source,
  }
  if (form.env_id) request.env_id = form.env_id
  if (form.prd_source === 'text') request.prd_content = prdContent
  if (form.prd_source === 'url' || form.prd_source === 'feishu') request.prd_ref = prdRef
  if (designRef) request.design_ref = designRef
  emit('submit', request)
}
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    title="新建 Session"
    width="720px"
    :close-on-click-modal="false"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <el-form class="session-create-form" @submit.prevent="submit">
      <el-alert v-if="visibleError" :title="visibleError" type="error" :closable="false" />
      <div class="form-grid">
        <el-form-item label="Agent" required>
          <el-select v-model="form.agent_id" :disabled="submitting">
            <el-option
              v-for="agent in agents"
              :key="agent.id"
              :value="agent.id"
              :label="agent.name"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="环境">
          <el-select v-model="form.env_id" :disabled="submitting">
            <el-option value="" label="不选择环境" />
            <el-option
              v-for="env in envs"
              :key="env.id"
              :value="env.id"
              :label="env.name.trim()"
            />
          </el-select>
        </el-form-item>
      </div>

      <div v-if="selectedAgent" class="current-version">
        当前版本 v{{ selectedAgent.latest_version }}（创建后固定，不随后续发布变化）
      </div>
      <VersionPinPanel v-if="currentVersion" :version="currentVersion" />

      <el-form-item label="PRDSource" required>
        <el-select v-model="form.prd_source" :disabled="submitting">
          <el-option value="none" label="none" />
          <el-option value="text" label="text" />
          <el-option value="url" label="url" />
          <el-option value="feishu" label="feishu" />
        </el-select>
      </el-form-item>
      <el-form-item v-if="form.prd_source === 'text'" label="PRDContent" required>
        <el-input v-model="form.prd_content" type="textarea" :rows="5" :disabled="submitting" />
      </el-form-item>
      <el-form-item
        v-if="form.prd_source === 'url' || form.prd_source === 'feishu'"
        label="PRDRef"
        required
      >
        <el-input v-model="form.prd_ref" :disabled="submitting" />
      </el-form-item>
      <el-form-item label="DesignRef">
        <el-input
          v-model="form.design_ref"
          placeholder="可选，Figma Design 引用要求当前版本模型启用视觉能力"
          :disabled="submitting"
        />
      </el-form-item>
      <el-form-item label="确认当前版本" required>
        <el-checkbox v-model="confirmed" :disabled="submitting">
          确认使用当前钉版模型与环境创建
        </el-checkbox>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button :disabled="submitting" @click="close">取消</el-button>
      <el-button type="primary" :loading="submitting" @click="submit">创建 Session</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.session-create-form {
  display: grid;
  gap: 14px;
}

.form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.current-version {
  font-weight: 600;
}

@media (max-width: 700px) {
  .form-grid {
    grid-template-columns: 1fr;
  }
}
</style>
