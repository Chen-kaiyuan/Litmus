<script setup lang="ts">
import { computed } from 'vue'

import type { AgentEvent, AgentRun, AgentSessionStatus } from '@/api/caseDesigner'

const props = withDefaults(defineProps<{
  status: AgentSessionStatus
  statusLabel: string
  runs: AgentRun[]
  events: AgentEvent[]
  canCancel: boolean
  cancelling?: boolean
}>(), {
  cancelling: false,
})

const emit = defineEmits<{
  cancel: []
}>()

const latestRun = computed(() => props.runs[props.runs.length - 1] ?? null)
const dryRun = computed(() => {
  if (latestRun.value) return latestRun.value.dry_run
  const latestCreated = [...props.events].reverse().find((event) => event.type === 'run.created')
  return latestCreated?.payload.dry_run === true
})
const cancelRequested = computed(() => {
  const current = latestRun.value
  if (!current) return false
  return current.cancel_requested || props.events.some((event) =>
    event.type === 'run.cancel_requested' && event.run_id === current.id,
  )
})
const terminal = computed(() => ['completed', 'failed', 'cancelled'].includes(props.status))
</script>

<template>
  <section class="run-controls" aria-label="运行控制">
    <h2>运行控制</h2>
    <div class="run-state">
      <strong>{{ statusLabel }}</strong>
      <code>{{ status }}</code>
      <span v-if="dryRun" class="dry-run-badge">Dry-run · 仅模拟，不写正式用例或产物</span>
    </div>
    <p v-if="status === 'waiting_approval'">运行正在等待人工审批；可逐条批准、拒绝或发起追问。</p>
    <p v-else-if="status === 'cancelling'">正在打断，等待服务端确认终态。</p>
    <p v-else-if="terminal">当前 Run 已到终态，可以创建新的 Run。</p>
    <p v-else-if="status !== 'idle'">运行已排队或正在执行。</p>
    <p v-if="cancelRequested" class="cancel-persisted">取消意图已持久化，不以关闭页面或断开 SSE 代替。</p>
    <button
      type="button"
      class="cancel-run"
      :disabled="!canCancel || cancelling"
      @click="emit('cancel')"
    >{{ cancelling ? '正在提交打断' : '打断运行' }}</button>
  </section>
</template>

<style scoped>
.run-controls {
  display: grid;
  gap: 10px;
  padding: 14px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 6px;
}

.run-controls h2,
.run-controls p {
  margin: 0;
}

.run-state {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
}

.dry-run-badge {
  padding: 4px 10px;
  color: var(--el-color-warning-dark-2);
  background: var(--el-color-warning-light-8);
  border-radius: 4px;
  font-weight: 700;
}

.cancel-persisted {
  color: var(--el-color-warning);
}
</style>
