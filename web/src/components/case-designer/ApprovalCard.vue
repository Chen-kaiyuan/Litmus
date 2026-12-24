<script setup lang="ts">
import { ref } from 'vue'

import { decidePendingAction } from '@/api/caseDesigner'
import type { PendingAction } from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'

const props = withDefaults(defineProps<{
  action: PendingAction
  canWrite?: boolean
}>(), {
  canWrite: true,
})

const emit = defineEmits<{
  decided: [action: PendingAction]
  revise: [action: PendingAction]
}>()

const deciding = ref(false)
const error = ref('')

const statusLabels: Record<PendingAction['status'], string> = {
  pending: '待审批',
  approved: '已批准',
  rejected: '已拒绝',
  executed: '已执行',
  failed: '执行失败',
  superseded: '已取代（superseded）',
  expired: '已超时（expired）',
}

async function decide(decision: 'approved' | 'rejected'): Promise<void> {
  if (props.action.status !== 'pending' || deciding.value || !props.canWrite) return
  deciding.value = true
  error.value = ''
  try {
    const updated = await decidePendingAction(props.action.id, {
      revision: props.action.revision,
      args_sha256: props.action.args_sha256,
      decision,
      reason: '',
    })
    emit('decided', updated)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deciding.value = false
  }
}
</script>

<template>
  <article
    class="approval-card"
    :class="`approval-card--${action.status}`"
    aria-label="计划审批卡片"
  >
    <header>
      <h3>用例设计计划 · Action {{ action.id }}</h3>
      <strong>{{ statusLabels[action.status] }}</strong>
    </header>
    <div>revision {{ action.revision }} · 原参数 SHA-256：{{ action.args_sha256 }}</div>
    <pre class="plan-content" aria-label="计划原参数快照（只读）">{{ JSON.stringify(action.args, null, 2) }}</pre>
    <p v-if="action.status === 'approved'">已批准，等待服务端执行；已审批参数不可编辑。</p>
    <p v-if="action.status === 'executed'">计划已由服务端执行，后续用例草稿可独立审批。</p>
    <p v-if="action.status === 'expired'" class="closed-hint">已超时，禁止执行。</p>
    <p v-if="action.status === 'superseded'" class="closed-hint">该计划 revision 已被追问取代，不可执行。</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <div v-if="action.status === 'pending'" class="approval-actions">
      <button type="button" class="approve-action" data-testid="approve-plan" :disabled="!canWrite || deciding" @click="decide('approved')">批准计划</button>
      <button type="button" class="reject-action" :disabled="!canWrite || deciding" @click="decide('rejected')">拒绝计划</button>
      <button type="button" class="revise-action" :disabled="!canWrite || deciding" @click="emit('revise', action)">追问修订计划</button>
    </div>
  </article>
</template>

<style scoped>
.approval-card {
  display: grid;
  gap: 10px;
  padding: 14px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 6px;
}

.approval-card header,
.approval-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
  justify-content: space-between;
}

.approval-card h3 {
  margin: 0;
}

.approval-card--expired,
.approval-card--superseded {
  background: var(--el-fill-color-light);
}

.plan-content {
  max-height: 320px;
  padding: 10px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  background: var(--el-fill-color-light);
}

.closed-hint {
  color: var(--el-color-danger);
}
</style>
