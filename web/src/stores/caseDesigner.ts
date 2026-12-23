import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

import type {
  AgentEvent,
  AgentRun,
  AgentSession,
  AgentSessionListItem,
  AgentSessionStatus,
  PendingAction,
  SessionFile,
} from '@/api/caseDesigner'

const STATUS_LABELS: Record<AgentSessionStatus, string> = {
  idle: '空闲',
  queued: '排队中',
  running: '运行中',
  waiting_approval: '等待审批',
  cancelling: '正在打断',
  completed: '已完成',
  failed: '失败',
  cancelled: '已取消',
}

export const useCaseDesignerStore = defineStore('caseDesigner', () => {
  const sessions = ref<AgentSessionListItem[]>([])
  const session = ref<AgentSession | null>(null)
  const runs = ref<AgentRun[]>([])
  const actions = ref<PendingAction[]>([])
  const files = ref<SessionFile[]>([])
  const events = ref<AgentEvent[]>([])

  const displayStatus = computed<AgentSessionStatus>(() => {
    if (runs.value.some((run) => run.status === 'cancelling')) return 'cancelling'
    if (actions.value.some((action) => action.status === 'pending')) return 'waiting_approval'
    if (runs.value.some((run) => ['queued', 'running', 'waiting_approval'].includes(run.status))) {
      return 'running'
    }
    return session.value?.status ?? 'idle'
  })

  const statusLabel = computed(() => STATUS_LABELS[displayStatus.value])

  return { sessions, session, runs, actions, files, events, displayStatus, statusLabel }
})
