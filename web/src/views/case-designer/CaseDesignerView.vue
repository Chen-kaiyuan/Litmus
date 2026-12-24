<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'

import {
  agentEventStreamUrl,
  cancelAgentRun,
  createAgentRun,
  getAgentSession,
  listAgentEvents,
  listCaseDrafts,
  listPendingActions,
  listSessionFiles,
} from '@/api/caseDesigner'
import type {
  AgentRun,
  AgentSession,
  CaseDraft,
  CreateAgentRunRequest,
  PendingAction,
} from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'
import type { components } from '@/api/schema'
import ApprovalCard from '@/components/case-designer/ApprovalCard.vue'
import CaseDraftReview from '@/components/case-designer/CaseDraftReview.vue'
import EventTimeline from '@/components/case-designer/EventTimeline.vue'
import RunComposer from '@/components/case-designer/RunComposer.vue'
import RunControls from '@/components/case-designer/RunControls.vue'
import SessionFilePanel from '@/components/case-designer/SessionFilePanel.vue'
import VersionPinPanel from '@/components/case-designer/VersionPinPanel.vue'
import { useCaseDesignerStore } from '@/stores/caseDesigner'
import { useCaseDesignerEventsStore } from '@/stores/caseDesignerEvents'
import { useProjectsStore } from '@/stores/projects'
import { caseDesignerEnabledForProject } from '@/utils/nav'

type AssistantDelta = components['schemas']['AssistantDeltaInfo']

const route = useRoute()
const designer = useCaseDesignerStore()
const eventStore = useCaseDesignerEventsStore()
const projects = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))
const sessionId = computed(() => String(route.params.sessionId ?? ''))
const drafts = ref<CaseDraft[]>([])
const loading = ref(false)
const error = ref('')
const submitting = ref(false)
const cancelling = ref(false)
const revisionActionId = ref('')
const latestDelta = ref<AssistantDelta | null>(null)
const composer = ref<InstanceType<typeof RunComposer> | null>(null)

let bootEpoch = 0
let refreshEpoch = 0
let createOperation = 0
let cancelOperation = 0
let ready = false
let deltaSource: EventSource | null = null

const canWrite = computed(() => caseDesignerEnabledForProject(projects.current, projectId.value)
  && projects.canWriteCases)
const planActions = computed(() => designer.actions.filter((action) => action.tool_name === 'propose_plan'))
const planApproved = computed(() => designer.actions.some((action) =>
  action.tool_name === 'propose_plan' && action.status === 'executed',
) || designer.events.some((event) => event.type === 'plan.approved'))
const revisionActions = computed(() => designer.actions.filter((action) =>
  action.status === 'pending' && (action.tool_name === 'propose_plan' || planApproved.value),
))
const canSubmitRun = computed(() => {
  if (!canWrite.value || !designer.session || loading.value) return false
  if (revisionActionId.value) {
    return ['queued', 'running', 'waiting_approval'].includes(designer.displayStatus)
      && revisionActions.value.some((action) => action.id === revisionActionId.value)
  }
  return !['queued', 'running', 'waiting_approval', 'cancelling'].includes(designer.displayStatus)
})
const canCancel = computed(() => canWrite.value
  && ['queued', 'running', 'waiting_approval'].includes(designer.displayStatus))

watch([projectId, sessionId], () => void boot(), { immediate: true })
watch(() => eventStore.lastSeq, (next, previous) => {
  if (ready && next > previous) {
    const latest = designer.events[designer.events.length - 1]
    if (latest?.type === 'assistant.message' && latest.run_id === latestDelta.value?.run_id) {
      latestDelta.value = null
    }
    void refreshCanonical()
  }
})

onUnmounted(() => {
  bootEpoch += 1
  createOperation += 1
  cancelOperation += 1
  submitting.value = false
  cancelling.value = false
  ready = false
  deltaSource?.close()
  deltaSource = null
  eventStore.close()
})

async function boot(): Promise<void> {
  const epoch = ++bootEpoch
  refreshEpoch += 1
  createOperation += 1
  cancelOperation += 1
  submitting.value = false
  cancelling.value = false
  ready = false
  deltaSource?.close()
  deltaSource = null
  eventStore.close()
  latestDelta.value = null
  revisionActionId.value = ''
  designer.session = null
  designer.runs = []
  designer.actions = []
  designer.files = []
  designer.events = []
  drafts.value = []
  error.value = ''
  const requestedProjectId = projectId.value
  const requestedSessionId = sessionId.value
  loading.value = requestedProjectId !== '' && requestedSessionId !== ''
  if (!requestedProjectId || !requestedSessionId) return

  try {
    const restored = await getAgentSession(requestedSessionId)
    if (epoch !== bootEpoch) return
    if (restored.project_id !== requestedProjectId) {
      error.value = '会话不属于当前项目，已拒绝加载'
      return
    }
    designer.session = restored
    const [snapshot, actions, caseDrafts, files] = await Promise.all([
      listAgentEvents(requestedSessionId),
      listPendingActions(requestedSessionId),
      listCaseDrafts(requestedSessionId),
      listSessionFiles(requestedSessionId),
    ])
    if (epoch !== bootEpoch) return

    designer.actions = actions
    designer.files = files
    drafts.value = caseDrafts
    eventStore.start(requestedSessionId)
    const bySeq = new Map<number, (typeof snapshot.items)[number]>()
    for (const item of snapshot.items) {
      if (!bySeq.has(item.seq)) bySeq.set(item.seq, item)
    }
    designer.events = [...bySeq.values()].sort((left, right) => left.seq - right.seq)
    openDeltaStream(requestedSessionId, eventStore.lastSeq, epoch)
    ready = true
  } catch (err) {
    if (epoch === bootEpoch) error.value = errorMessage(err)
  } finally {
    if (epoch === bootEpoch) loading.value = false
  }
}

function openDeltaStream(id: string, afterSeq: number, epoch: number): void {
  const source = new EventSource(agentEventStreamUrl(id, afterSeq > 0 ? afterSeq : undefined))
  deltaSource = source
  source.addEventListener('assistant.delta', (message: Event) => {
    if (deltaSource !== source || epoch !== bootEpoch) return
    const delta = JSON.parse((message as MessageEvent<string>).data) as AssistantDelta
    if (delta.kind === 'assistant_delta' && delta.session_id === sessionId.value) {
      const current = latestDelta.value
      latestDelta.value = current?.run_id === delta.run_id
        ? { ...delta, delta: current.delta + delta.delta }
        : delta
    }
  })
}

function reconcileRuns(restored: AgentSession): void {
  const currentRunId = restored.active_run_id ?? restored.last_run_id
  const canonicalStatus: AgentRun['status'] | null = restored.status === 'completed'
    ? 'succeeded'
    : restored.status === 'idle' ? null : restored.status
  designer.runs = designer.runs.flatMap((run) => {
    if (run.id !== currentRunId) {
      return ['succeeded', 'completed', 'failed', 'cancelled', 'superseded'].includes(run.status) ? [run] : []
    }
    return canonicalStatus ? [{ ...run, status: canonicalStatus }] : [run]
  }).sort((left, right) => left.attempt - right.attempt)
}

async function refreshCanonical(): Promise<void> {
  const id = sessionId.value
  const requestedProjectId = projectId.value
  const epoch = bootEpoch
  const request = ++refreshEpoch
  if (!id || !designer.session) return
  try {
    const [restored, actions, caseDrafts, files] = await Promise.all([
      getAgentSession(id),
      listPendingActions(id),
      listCaseDrafts(id),
      listSessionFiles(id),
    ])
    if (epoch !== bootEpoch || request !== refreshEpoch) return
    if (restored.project_id !== requestedProjectId) {
      error.value = '会话不属于当前项目，已拒绝加载'
      return
    }
    designer.session = restored
    reconcileRuns(restored)
    designer.actions = actions
    drafts.value = caseDrafts
    designer.files = files
  } catch (err) {
    if (epoch === bootEpoch && request === refreshEpoch) error.value = errorMessage(err)
  }
}

function handleDecided(): void {
  void refreshCanonical()
}

function handleRevise(action: PendingAction): void {
  if (action.status === 'pending' && revisionActions.value.some((candidate) => candidate.id === action.id)) {
    revisionActionId.value = action.id
  }
}

function newClientRequestId(): string {
  if (typeof globalThis.crypto?.randomUUID === 'function') return globalThis.crypto.randomUUID()
  return `run-${Date.now()}-${Math.random().toString(36).slice(2)}`
}

function upsertRun(run: AgentRun): void {
  const index = designer.runs.findIndex((candidate) => candidate.id === run.id)
  if (index >= 0) designer.runs.splice(index, 1, run)
  else designer.runs.push(run)
}

async function handleCreate(request: { input: string; dryRun: boolean; revisionOfActionId?: string }): Promise<void> {
  if (!canSubmitRun.value || submitting.value) return
  const epoch = bootEpoch
  const id = sessionId.value
  const operation = ++createOperation
  const isCurrent = () => epoch === bootEpoch && id === sessionId.value && operation === createOperation
  submitting.value = true
  error.value = ''
  try {
    const body: CreateAgentRunRequest = {
      client_request_id: newClientRequestId(),
      input: request.input,
      dry_run: request.dryRun,
    }
    if (request.revisionOfActionId) body.revision_of_action_id = request.revisionOfActionId
    const created = await createAgentRun(id, body)
    if (!isCurrent()) return
    upsertRun(created)
    composer.value?.reset()
    await refreshCanonical()
  } catch (err) {
    if (isCurrent()) error.value = errorMessage(err)
  } finally {
    if (isCurrent()) submitting.value = false
  }
}

async function handleCancel(): Promise<void> {
  if (!canCancel.value || cancelling.value) return
  const epoch = bootEpoch
  const id = sessionId.value
  const operation = ++cancelOperation
  const isCurrent = () => epoch === bootEpoch && id === sessionId.value && operation === cancelOperation
  cancelling.value = true
  error.value = ''
  try {
    const cancelled = await cancelAgentRun(id)
    if (!isCurrent()) return
    upsertRun(cancelled)
    await refreshCanonical()
  } catch (err) {
    if (isCurrent()) error.value = errorMessage(err)
  } finally {
    if (isCurrent()) cancelling.value = false
  }
}

function handleUploaded(): void {
  void refreshCanonical()
}
</script>

<template>
  <section class="case-designer-page" data-testid="case-designer">
    <header class="page-header">
      <div>
        <h1>Agent Session 设计审批</h1>
        <p v-if="designer.session">
          Session {{ designer.session.id }} · Agent 钉版 v{{ designer.session.agent_version }}
        </p>
      </div>
      <span v-if="designer.session" class="session-status">{{ designer.statusLabel }}</span>
    </header>

    <p v-if="error" class="page-error" role="alert">{{ error }}</p>
    <p v-if="loading" class="loading">正在恢复 Session 与事件快照…</p>

    <template v-if="designer.session">
      <details class="session-pin" data-testid="context-snapshot">
        <summary>钉版与环境快照</summary>
        <VersionPinPanel
          :env-snapshot="designer.session.env_snapshot"
          :env-snapshot-sha256="designer.session.env_snapshot_sha256"
        />
      </details>

      <div class="designer-grid">
        <div class="workflow-column">
          <RunControls
            :status="designer.displayStatus"
            :status-label="designer.statusLabel"
            :runs="designer.runs"
            :events="designer.events"
            :can-cancel="canCancel"
            :cancelling="cancelling"
            @cancel="handleCancel"
          />
          <RunComposer
            ref="composer"
            v-model:revision-action-id="revisionActionId"
            :revision-actions="revisionActions"
            :can-submit="canSubmitRun"
            :submitting="submitting"
            @submit="handleCreate"
          />
          <section class="plan-review" aria-label="计划审批">
            <h2>计划审批</h2>
            <ApprovalCard
              v-for="action in planActions"
              :key="action.id"
              :action="action"
              :can-write="canWrite"
              @decided="handleDecided"
              @revise="handleRevise"
            />
            <p v-if="planActions.length === 0" class="empty">暂无计划审批</p>
          </section>
          <CaseDraftReview
            :drafts="drafts"
            :plan-approved="planApproved"
            :can-write="canWrite"
            @decided="handleDecided"
            @revise="handleRevise"
          />
        </div>
        <div class="context-column">
          <EventTimeline :events="designer.events" :delta="latestDelta" />
          <SessionFilePanel
            :session-id="sessionId"
            :files="designer.files"
            :can-write="canWrite"
            @uploaded="handleUploaded"
          />
        </div>
      </div>
    </template>
  </section>
</template>

<style scoped>
.case-designer-page,
.workflow-column,
.context-column,
.plan-review {
  display: grid;
  gap: 16px;
}

.page-header {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  align-items: flex-start;
  justify-content: space-between;
}

.page-header h1,
.page-header p,
.plan-review h2 {
  margin: 0;
}

.page-header p,
.empty,
.loading {
  color: var(--el-text-color-secondary);
}

.session-status {
  padding: 4px 10px;
  border-radius: 4px;
  background: var(--el-fill-color-light);
  font-weight: 600;
}

.session-pin {
  padding: 12px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 6px;
}

.session-pin summary {
  cursor: pointer;
}

.session-pin .version-pin-panel {
  margin-top: 12px;
}

.designer-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.25fr) minmax(320px, 0.75fr);
  gap: 16px;
  align-items: start;
}

.page-error {
  padding: 10px;
  color: var(--el-color-danger);
  background: var(--el-color-danger-light-9);
  border-radius: 6px;
}

@media (max-width: 1000px) {
  .designer-grid {
    grid-template-columns: 1fr;
  }
}
</style>
