<script setup lang="ts">
import { ref, watch } from 'vue'

import type { PendingAction } from '@/api/caseDesigner'

const props = withDefaults(defineProps<{
  revisionActions: PendingAction[]
  revisionActionId?: string
  canSubmit: boolean
  submitting?: boolean
}>(), {
  revisionActionId: '',
  submitting: false,
})

const emit = defineEmits<{
  'update:revisionActionId': [actionId: string]
  submit: [request: { input: string; dryRun: boolean; revisionOfActionId?: string }]
}>()

const message = ref('')
const dryRun = ref(false)
const dryRunConfirmed = ref(false)
const error = ref('')

watch(dryRun, () => {
  dryRunConfirmed.value = false
})

watch(() => props.revisionActions, (actions) => {
  if (props.revisionActionId && !actions.some((action) => action.id === props.revisionActionId)) {
    emit('update:revisionActionId', '')
  }
}, { deep: true })

function submit(): void {
  if (!props.canSubmit || props.submitting) return
  error.value = ''
  const input = message.value.trim()
  if (!input) {
    error.value = '请输入消息或追问内容'
    return
  }
  if (dryRun.value && !dryRunConfirmed.value) {
    error.value = '请确认 Dry-run 不会创建正式用例或产物后再创建 Run'
    return
  }
  emit('submit', {
    input,
    dryRun: dryRun.value,
    revisionOfActionId: props.revisionActionId || undefined,
  })
}

function reset(): void {
  message.value = ''
  dryRun.value = false
  dryRunConfirmed.value = false
  error.value = ''
  emit('update:revisionActionId', '')
}

defineExpose({ reset })
</script>

<template>
  <section class="run-composer" aria-label="创建运行或追问">
    <h2>消息与追问</h2>
    <label>
      <span>消息或追问</span>
      <textarea v-model="message" rows="4" data-testid="clarification-input" :disabled="submitting" placeholder="描述要设计的用例，或针对所选 Action 追问修订" />
    </label>
    <label>
      <span>追问来源 Action</span>
      <select
        :value="revisionActionId"
        :disabled="submitting"
        @change="emit('update:revisionActionId', ($event.target as HTMLSelectElement).value)"
      >
        <option value="">不追问，创建新 Run</option>
        <option v-for="action in revisionActions" :key="action.id" :value="action.id">
          Action {{ action.id }} · {{ action.tool_name }} · revision {{ action.revision }}
        </option>
      </select>
    </label>
    <p v-if="revisionActionId" class="revision-hint">
      仅发送追问消息并携带 revision_of_action_id={{ revisionActionId }}；新参数由后续模型 tool call 形成，前端不会修改 PendingAction。
    </p>
    <label class="dry-run-toggle">
      <input v-model="dryRun" type="checkbox" data-testid="dry-run" :disabled="submitting">
      <span>Dry-run（仅模拟，不写用例）</span>
    </label>
    <div v-if="dryRun" class="dry-run-confirmation">
      <strong>Dry-run 仅模拟工具调用，不创建正式用例或产物。</strong>
      <label>
        <input v-model="dryRunConfirmed" type="checkbox" data-testid="dry-run-confirm" :disabled="submitting">
        <span>确认 Dry-run 不会创建正式用例或产物</span>
      </label>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <button type="button" data-testid="clarification-submit" :disabled="!canSubmit || submitting" @click="submit">
      {{ submitting ? '正在创建 Run' : '创建 Run' }}
    </button>
  </section>
</template>

<style scoped>
.run-composer {
  display: grid;
  gap: 12px;
  padding: 14px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 6px;
}

.run-composer h2,
.run-composer p {
  margin: 0;
}

.run-composer label:not(.dry-run-toggle) {
  display: grid;
  gap: 6px;
}

.run-composer textarea,
.run-composer select {
  width: 100%;
  box-sizing: border-box;
}

.dry-run-toggle,
.dry-run-confirmation label {
  display: flex;
  gap: 8px;
  align-items: center;
}

.dry-run-confirmation {
  display: grid;
  gap: 8px;
  padding: 10px;
  color: var(--el-color-warning-dark-2);
  background: var(--el-color-warning-light-8);
  border-radius: 6px;
}

.revision-hint {
  color: var(--el-text-color-secondary);
}
</style>
