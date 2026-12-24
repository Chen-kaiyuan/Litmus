<script setup lang="ts">
import { ref } from 'vue'

import { decideCaseDraft } from '@/api/caseDesigner'
import type { CaseDraft, PendingAction } from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'

const props = withDefaults(defineProps<{
  drafts: CaseDraft[]
  planApproved: boolean
  canWrite?: boolean
}>(), {
  canWrite: true,
})

const emit = defineEmits<{
  decided: [draft: CaseDraft]
  revise: [action: PendingAction]
}>()

const deciding = ref<string[]>([])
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

function isDeciding(actionId: string): boolean {
  return deciding.value.includes(actionId)
}

async function decide(draft: CaseDraft, decision: 'approved' | 'rejected'): Promise<void> {
  const action = draft.action
  if (action.status !== 'pending' || !props.planApproved || !props.canWrite || isDeciding(action.id)) return
  error.value = ''
  deciding.value.push(action.id)
  try {
    const updated = await decideCaseDraft(action.id, {
      revision: action.revision,
      args_sha256: action.args_sha256,
      decision,
      reason: '',
    })
    emit('decided', updated)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deciding.value = deciding.value.filter((id) => id !== action.id)
  }
}
</script>

<template>
  <section class="case-draft-review" aria-label="用例草稿审批">
    <h2>用例草稿</h2>
    <p v-if="!planApproved" class="plan-required">计划批准后且由服务端执行，才能进行用例写操作。</p>
    <p v-if="error" class="approval-error" role="alert">{{ error }}</p>
    <article
      v-for="item in drafts"
      :key="item.action.id"
      class="case-draft"
      :class="`case-draft--${item.action.status}`"
      :data-testid="`case-draft-${item.action.id}`"
    >
      <header class="draft-header">
        <div>
          <h3>{{ item.draft.title }}</h3>
          <span>Action {{ item.action.id }} · revision <span :data-testid="`revision-${item.action.id}`">{{ item.action.revision }}</span></span>
        </div>
        <strong class="draft-status">{{ statusLabels[item.action.status] }}</strong>
      </header>
      <dl class="draft-summary">
        <div><dt>模块</dt><dd>{{ item.draft.module_id }}</dd></div>
        <div><dt>优先级</dt><dd>{{ item.draft.priority }}</dd></div>
        <div><dt>步骤摘要</dt><dd>{{ item.draft.steps.length }} 个步骤</dd></div>
        <div><dt>前置条件</dt><dd>{{ item.draft.precondition || '无' }}</dd></div>
      </dl>
      <pre class="draft-parameters" aria-label="原规范化参数快照">{{ JSON.stringify(item.action.args, null, 2) }}</pre>
      <div class="draft-sha">原参数 SHA-256：{{ item.action.args_sha256 }}</div>
      <p v-if="item.case_no">已创建用例：{{ item.case_no }}（{{ item.case_id }}）</p>
      <p v-if="item.action.status === 'superseded'" class="closed-hint">该 revision 已被追问取代，不可执行。</p>
      <p v-if="item.action.status === 'expired'" class="closed-hint">审批已超时，禁止执行。</p>
      <div v-if="planApproved && item.action.status === 'pending'" class="draft-actions">
        <button
          type="button"
          class="approve-action"
          :data-testid="`approve-${item.action.id}`"
          :disabled="!canWrite || isDeciding(item.action.id)"
          @click="decide(item, 'approved')"
        >批准用例</button>
        <button
          type="button"
          class="reject-action"
          :disabled="!canWrite || isDeciding(item.action.id)"
          @click="decide(item, 'rejected')"
        >拒绝用例</button>
        <button
          type="button"
          class="revise-action"
          :data-testid="`clarify-action-${item.action.id}`"
          :disabled="!canWrite || isDeciding(item.action.id)"
          @click="emit('revise', item.action)"
        >追问修订</button>
      </div>
    </article>
    <p v-if="drafts.length === 0" class="empty">暂无用例草稿</p>
  </section>
</template>

<style scoped>
.case-draft-review,
.case-draft {
  display: grid;
  gap: 12px;
}

.case-draft-review h2,
.case-draft h3 {
  margin: 0;
}

.case-draft {
  padding: 14px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 6px;
}

.case-draft--superseded,
.case-draft--expired {
  background: var(--el-fill-color-light);
}

.draft-header,
.draft-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: flex-start;
  justify-content: space-between;
}

.draft-summary {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  margin: 0;
}

.draft-summary dt {
  color: var(--el-text-color-secondary);
}

.draft-summary dd {
  margin: 0;
}

.draft-parameters {
  max-height: 300px;
  padding: 10px;
  overflow: auto;
  background: var(--el-fill-color-light);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.draft-sha {
  font-family: monospace;
  overflow-wrap: anywhere;
}

.plan-required,
.closed-hint,
.empty {
  color: var(--el-text-color-secondary);
}

.approval-error {
  color: var(--el-color-danger);
}
</style>
