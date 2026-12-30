<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'

import {
  agentEventStreamUrl,
  cancelAgentRun,
  createAgentRun,
  decidePendingAction,
  downloadSessionFile,
  getAgentSession,
  listAgentEvents,
  listPendingActions,
  listSessionFiles,
  listSessionInstructions,
  queueSessionInstruction,
} from '@/api/caseDesigner'
import type {
  AgentEvent,
  AgentSession,
  AgentStreamEvent,
  PendingAction,
  SessionFile,
  SessionInstruction,
} from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'

const route = useRoute()
const sessionId = computed(() => String(route.params.sessionId ?? ''))
const session = ref<AgentSession | null>(null)
const events = ref<AgentEvent[]>([])
const pendingActions = ref<PendingAction[]>([])
const files = ref<SessionFile[]>([])
const instructions = ref<SessionInstruction[]>([])
const loading = ref(false)
const sending = ref(false)
const error = ref('')
const message = ref('')
const revisionActionId = ref('')
const sideTab = ref('task')
const lastSeq = ref(0)
let source: EventSource | null = null
let epoch = 0

const activeRunId = computed(() => session.value?.active_run_id ?? '')
const canInterrupt = computed(() => Boolean(activeRunId.value) && ['queued', 'running', 'requires_action', 'waiting_approval'].includes(session.value?.status ?? ''))
const orderedEvents = computed(() => [...events.value].sort((a, b) => a.seq - b.seq))
const eventStreamTypes = ['agent_event', 'user.input', 'message.user', 'assistant.message', 'tool.call', 'tool.result', 'action.pending', 'run.completed', 'usage']

function statusLabel(status?: string): string {
  return ({ idle: '空闲', queued: '排队中', running: '运行中', requires_action: '等待审批', waiting_approval: '等待审批', completed: '已完成', failed: '失败', cancelled: '已打断', interrupted: '已打断' } as Record<string, string>)[status ?? ''] ?? status ?? '未知'
}

function eventKind(event: AgentEvent): string {
  if (['user.input', 'message.user', 'user.message'].includes(event.type)) return 'user'
  if (['assistant.message', 'agent.message'].includes(event.type)) return 'agent'
  if (event.type.startsWith('tool.')) return 'tool'
  if (event.type.includes('pending') || event.type.includes('wait')) return 'wait'
  if (event.type.includes('usage') || event.type.includes('token')) return 'usage'
  return 'status'
}

function eventLabel(event: AgentEvent): string {
  return ({ user: '用户', agent: 'Agent', tool: '工具调用', wait: '等待审批', usage: '用量', status: '状态' } as Record<string, string>)[eventKind(event)]
}

function eventText(event: AgentEvent): string {
  const payload = event.payload as Record<string, unknown>
  if (typeof payload.input === 'string') return payload.input
  if (typeof payload.content === 'string') return payload.content
  if (Array.isArray(payload.content)) {
    const text = payload.content.map((part) => {
      if (part && typeof part === 'object' && 'text' in part) return String((part as { text?: unknown }).text ?? '')
      return ''
    }).join('')
    if (text) return text
  }
  if (payload.result && typeof payload.result === 'object') {
    const content = (payload.result as { content?: unknown }).content
    if (typeof content === 'string') return content
  }
  return JSON.stringify(payload, null, 2)
}

function toolName(event: AgentEvent): string {
  return String((event.payload as Record<string, unknown>).tool_name ?? event.type)
}

function objectLabel(action: PendingAction): string {
  const record = action as unknown as Record<string, unknown>
  return String(record.object ?? record.target ?? action.tool_name)
}

function closeStream(): void {
  source?.close()
  source = null
}

function receiveStream(data: string): void {
  const incoming = JSON.parse(data) as AgentStreamEvent
  if (incoming.kind !== 'agent_event' || incoming.seq <= lastSeq.value) return
  events.value = [...events.value.filter((event) => event.seq !== incoming.seq), incoming]
  lastSeq.value = incoming.seq
}

function openStream(): void {
  closeStream()
  if (!sessionId.value) return
  const current = new EventSource(agentEventStreamUrl(sessionId.value, lastSeq.value || undefined))
  source = current
  const receive = (event: Event): void => {
    if (source === current) receiveStream((event as MessageEvent<string>).data)
  }
  current.onmessage = receive
  for (const type of eventStreamTypes) current.addEventListener(type, receive)
  current.onerror = () => {
    // 断线后由显式刷新或下一次操作恢复；持久事件流仍是唯一真相源。
    if (source === current) closeStream()
  }
}

async function load(): Promise<void> {
  const currentEpoch = ++epoch
  const id = sessionId.value
  if (!id) return
  loading.value = true
  error.value = ''
  try {
    const [sessionResult, eventResult, actionResult, fileResult, instructionResult] = await Promise.all([
      getAgentSession(id), listAgentEvents(id, 0, 200), listPendingActions(id), listSessionFiles(id), listSessionInstructions(id),
    ])
    if (currentEpoch !== epoch) return
    session.value = sessionResult
    events.value = eventResult.items
    lastSeq.value = eventResult.items.at(-1)?.seq ?? 0
    pendingActions.value = actionResult
    files.value = fileResult
    instructions.value = instructionResult.items
    openStream()
  } catch (err) {
    if (currentEpoch === epoch) error.value = errorMessage(err)
  } finally {
    if (currentEpoch === epoch) loading.value = false
  }
}

async function decide(action: PendingAction, decision: 'approved' | 'rejected'): Promise<void> {
  if (action.status !== 'pending') return
  error.value = ''
  try {
    await decidePendingAction(action.id, { decision, revision: action.revision, args_sha256: action.args_sha256, reason: '' })
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

function adjust(action: PendingAction): void {
  revisionActionId.value = action.id
  message.value = `请调整 ${action.tool_name}：`
}

async function send(): Promise<void> {
  const input = message.value.trim()
  if (!input || sending.value) return
  sending.value = true
  error.value = ''
  try {
    if (revisionActionId.value) {
      await createAgentRun(sessionId.value, {
        input, dry_run: false, revision_of_action_id: revisionActionId.value,
        client_request_id: `workspace-${Date.now()}-${Math.random().toString(16).slice(2)}`,
      })
    } else if (activeRunId.value) {
      await queueSessionInstruction(sessionId.value, {
        input,
        client_request_id: `instruction-${Date.now()}-${Math.random().toString(16).slice(2)}`,
      })
    } else {
      await createAgentRun(sessionId.value, {
        input, dry_run: false,
        client_request_id: `workspace-${Date.now()}-${Math.random().toString(16).slice(2)}`,
      })
    }
    message.value = ''
    revisionActionId.value = ''
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    sending.value = false
  }
}

async function interrupt(): Promise<void> {
  try {
    await cancelAgentRun(sessionId.value)
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function download(file: SessionFile): Promise<void> {
  const blob = await downloadSessionFile(file.id)
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = file.file_name
  anchor.click()
  URL.revokeObjectURL(url)
}

watch(sessionId, () => void load(), { immediate: true })
onUnmounted(() => { epoch += 1; closeStream() })
</script>

<template>
  <section class="session-workspace" v-loading="loading">
    <header class="sess-h">
      <div class="agent-avatar" aria-hidden="true">{{ session?.agent_name?.slice(0, 1) ?? 'A' }}</div>
      <div class="session-heading">
        <div class="session-title-row">
          <h1>{{ session?.title ?? 'Agent 会话' }}</h1>
          <span class="status-chip" :class="`status-${session?.status}`">{{ statusLabel(session?.status) }}</span>
        </div>
        <p>{{ session?.agent_name }} · {{ session?.model }} · 钉版 v{{ session?.agent_version }}</p>
      </div>
      <el-button v-if="canInterrupt" type="danger" plain data-testid="interrupt-session" @click="interrupt">打断</el-button>
    </header>

    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <div class="session-grid">
      <main class="session-main">
        <section class="stream" aria-label="持久事件流">
          <article
            v-for="event in orderedEvents"
            :key="event.seq"
            class="event-bubble"
            :class="`event-${eventKind(event)}`"
          >
            <header><strong>{{ eventLabel(event) }}</strong><span>#{{ event.seq }} · {{ event.type }}</span></header>
            <div v-if="eventKind(event) === 'tool'" class="tool-card">
              <strong>{{ toolName(event) }}</strong>
              <pre>{{ eventText(event) }}</pre>
            </div>
            <pre v-else>{{ eventText(event) }}</pre>
          </article>
          <el-empty v-if="orderedEvents.length === 0" description="发送第一条消息，开始真实 Agent 会话" />
        </section>

        <section v-for="action in pendingActions" :key="action.id" class="waitcard" :class="`waitcard-${action.status}`">
          <header><strong>{{ action.tool_name }}</strong><el-tag>{{ statusLabel(action.status) === '未知' ? action.status : action.status }}</el-tag></header>
          <p>动作：{{ action.status === 'pending' ? '等待人工决议' : action.status }} · 对象：{{ objectLabel(action) }}</p>
          <pre aria-label="审批差异摘要">{{ JSON.stringify(action.args, null, 2) }}</pre>
          <div v-if="action.status === 'pending'" class="approval-actions">
            <el-button type="primary" data-testid="approve-tool" @click="decide(action, 'approved')">批准</el-button>
            <el-button type="danger" plain data-testid="reject-tool" @click="decide(action, 'rejected')">拒绝</el-button>
            <el-button data-testid="adjust-tool" @click="adjust(action)">调整</el-button>
          </div>
        </section>

        <section class="composer" aria-label="会话输入">
          <p v-if="revisionActionId">正在调整 Action {{ revisionActionId }}，将创建带 revision 的新 Run。</p>
          <p v-else-if="activeRunId">当前有运行中的工作线程；消息会排队，并在工具返回后注入上下文。</p>
          <el-input
            v-model="message"
            type="textarea"
            :rows="3"
            data-testid="session-composer"
            placeholder="发送消息；运行中发送将追加补充指令"
            @keydown.meta.enter="send"
            @keydown.ctrl.enter="send"
          />
          <div class="composer-actions">
            <span>⌘/Ctrl + Enter 发送</span>
            <el-button type="primary" :loading="sending" :disabled="!message.trim()" data-testid="send-session-message" @click="send">发送</el-button>
          </div>
        </section>
      </main>

      <aside class="session-sidebar">
        <el-tabs v-model="sideTab">
          <el-tab-pane label="任务信息" name="task">
            <dl class="task-info">
              <dt>会话 ID</dt><dd>{{ session?.id }}</dd>
              <dt>Agent</dt><dd>{{ session?.agent_name }}</dd>
              <dt>模型</dt><dd>{{ session?.model }}</dd>
              <dt>消息数</dt><dd>{{ session?.message_count ?? 0 }}</dd>
              <dt>当前工作线程</dt><dd>{{ activeRunId || '无' }}</dd>
            </dl>
          </el-tab-pane>
          <el-tab-pane label="产物" name="outputs">
            <div class="session-files">
              <article v-for="file in files" :key="file.id" class="file-row">
                <div><strong>{{ file.file_name }}</strong><span>{{ file.size }} bytes</span></div>
                <el-button text type="primary" :data-testid="`download-file-${file.id}`" @click="download(file)">下载</el-button>
              </article>
              <el-empty v-if="files.length === 0" description="暂无产物" :image-size="64" />
            </div>
          </el-tab-pane>
          <el-tab-pane label="线程" name="threads">
            <div class="thread-list">
              <p><strong>最近 Run</strong><span>{{ session?.last_run_id ?? '无' }}</span></p>
              <p><strong>补充指令</strong><span>{{ instructions.length }}</span></p>
              <article v-for="item in instructions" :key="item.id">
                <span>{{ item.status }}</span><p>{{ item.input }}</p>
              </article>
            </div>
          </el-tab-pane>
        </el-tabs>
      </aside>
    </div>
  </section>
</template>

<style scoped>
.session-workspace { display: grid; gap: 16px; min-height: calc(100vh - 120px); }
.sess-h { display: flex; align-items: center; gap: 14px; padding: 18px 20px; border: 1px solid var(--border); border-radius: 12px; background: var(--panel); }
.agent-avatar { display: grid; place-items: center; width: 44px; height: 44px; flex: 0 0 44px; border-radius: 12px; color: #fff; background: var(--primary); font-size: 20px; font-weight: 700; }
.session-heading { flex: 1; min-width: 0; }
.session-title-row { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.session-title-row h1 { margin: 0; font-size: 20px; }
.session-heading p { margin: 4px 0 0; color: var(--text-muted); }
.status-chip { padding: 3px 9px; border-radius: 999px; color: var(--primary); background: var(--primary-soft); font-size: 12px; }
.status-running, .status-requires_action { color: #9a6700; background: #fff4ce; }
.session-grid { display: grid; grid-template-columns: minmax(0, 1fr) 300px; gap: 16px; align-items: start; }
.session-main, .stream, .composer { display: grid; gap: 12px; }
.stream { max-height: calc(100vh - 330px); min-height: 360px; padding: 18px; overflow: auto; border: 1px solid var(--border); border-radius: 12px; background: var(--bg); }
.event-bubble { max-width: 88%; padding: 12px 14px; border: 1px solid var(--border); border-radius: 12px; background: var(--panel); }
.event-bubble header, .waitcard header, .composer-actions, .file-row { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.event-bubble header span { color: var(--text-muted); font-size: 11px; }
.event-bubble pre, .tool-card pre, .waitcard pre { margin: 8px 0 0; white-space: pre-wrap; overflow-wrap: anywhere; font-family: inherit; }
.event-user { margin-left: auto; background: var(--primary-soft); border-color: transparent; }
.event-agent { border-left: 3px solid var(--primary); }
.event-tool { max-width: 100%; }
.tool-card { padding: 10px; border-radius: 8px; background: var(--bg); }
.event-wait { border-color: #e6a23c; }
.event-usage, .event-status { color: var(--text-muted); font-size: 12px; }
.waitcard { display: grid; gap: 8px; padding: 16px; border: 1px solid #e6a23c; border-radius: 12px; background: #fffaf0; }
.waitcard p { margin: 0; }
.waitcard pre { max-height: 260px; padding: 10px; overflow: auto; border-radius: 8px; background: rgb(255 255 255 / 70%); }
.approval-actions { display: flex; gap: 8px; }
.composer { padding: 16px; border: 1px solid var(--border); border-radius: 12px; background: var(--panel); }
.composer p { margin: 0; color: var(--text-muted); font-size: 12px; }
.composer-actions span { color: var(--text-muted); font-size: 12px; }
.session-sidebar { padding: 8px 16px; border: 1px solid var(--border); border-radius: 12px; background: var(--panel); }
.task-info { display: grid; grid-template-columns: 92px minmax(0, 1fr); gap: 10px; font-size: 13px; }
.task-info dt { color: var(--text-muted); }
.task-info dd { margin: 0; overflow-wrap: anywhere; }
.file-row { padding: 10px 0; border-bottom: 1px solid var(--border); }
.file-row div { display: grid; gap: 3px; }
.file-row span { color: var(--text-muted); font-size: 12px; }
.thread-list article { padding: 10px 0; border-top: 1px solid var(--border); }
.thread-list article p { margin: 4px 0 0; }
@media (max-width: 1000px) { .session-grid { grid-template-columns: 1fr; } .stream { max-height: none; } }
</style>
