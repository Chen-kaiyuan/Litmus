<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'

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
import ProtoIcon from '@/components/ProtoIcon.vue'

const route = useRoute()
const router = useRouter()
const projectId = computed(() => String(route.params.projectId ?? ''))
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
const streamConnected = ref(false)
let source: EventSource | null = null
let epoch = 0

const activeRunId = computed(() => session.value?.active_run_id ?? '')
const canInterrupt = computed(() => Boolean(activeRunId.value) && ['queued', 'running', 'requires_action', 'waiting_approval'].includes(session.value?.status ?? ''))
const orderedEvents = computed(() => {
  const list = events.value.filter((event) => event.type !== 'action.pending').sort((a, b) => a.seq - b.seq)
  return list.filter((event) => !(event.type === 'tool.result' && list.some((call) => call.type === 'tool.call' && toolName(call) === toolName(event))))
})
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
  return 'sys'
}

function eventLabel(event: AgentEvent): string {
  return ({ user: '用户', agent: 'Agent', tool: '工具调用', wait: '等待审批', usage: '用量', sys: '系统' } as Record<string, string>)[eventKind(event)]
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
  return String(record.object ?? record.target ?? action.args.title ?? action.args.path ?? action.tool_name)
}

function eventPayload(event: AgentEvent): Record<string, unknown> {
  return event.payload && typeof event.payload === 'object' ? event.payload as Record<string, unknown> : {}
}

function toolBody(event: AgentEvent): string {
  const payload = eventPayload(event)
  const value = event.type === 'tool.result' ? (payload.result ?? payload.content ?? payload) : (payload.args ?? payload)
  return typeof value === 'string' ? value : JSON.stringify(value, null, 2)
}

function toolResult(event: AgentEvent): AgentEvent | undefined {
  return events.value.find((candidate) => candidate.type === 'tool.result' && toolName(candidate) === toolName(event) && candidate.seq >= event.seq)
}

function usageValue(event: AgentEvent, key: string): string {
  const value = eventPayload(event)[key]
  return typeof value === 'number' ? value.toLocaleString() : String(value ?? '—')
}

function pendingDiff(action: PendingAction): string {
  const diff = action.args.diff ?? action.args.diff_summary ?? action.args.summary
  return typeof diff === 'string' ? `${diff}\n${JSON.stringify(action.args, null, 2)}` : JSON.stringify(action.args, null, 2)
}

function statusClass(status?: string): string {
  if (['queued', 'running'].includes(status ?? '')) return 'run'
  if (['requires_action', 'waiting_approval'].includes(status ?? '')) return 'wait'
  if (status === 'completed') return 'ok'
  if (['failed', 'cancelled', 'interrupted'].includes(status ?? '')) return 'stop'
  return 'idle'
}

function formatDate(value?: string): string {
  if (!value) return '—'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString('zh-CN', { hour12: false })
}

function sessionDuration(): string {
  if (!session.value) return '—'
  const seconds = Math.max(0, Math.round((new Date(session.value.updated_at).getTime() - new Date(session.value.created_at).getTime()) / 1000))
  return Number.isFinite(seconds) ? (seconds >= 60 ? `${Math.floor(seconds / 60)}m ${seconds % 60}s` : `${seconds}s`) : '—'
}

function closeStream(): void {
  source?.close()
  source = null
  streamConnected.value = false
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
  current.onopen = () => { if (source === current) streamConnected.value = true }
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
  <section v-loading="loading">
    <div class="sess-h">
      <button type="button" class="btn sm" @click="router.push(`/projects/${projectId}/agent-sessions`)"><ProtoIcon name="back" :size="14" />返回</button>
      <span class="av a" style="width:44px;height:44px;font-size:16px;border-radius:11px">{{ session?.agent_name?.slice(0, 2).toUpperCase() }}</span>
      <div class="info"><h2>{{ session?.title ?? '加载会话' }}</h2><div class="mut sm">{{ session?.agent_name }} · v{{ session?.agent_version }} · <span class="mono">{{ session?.model }}</span></div></div>
      <span class="pill" :class="statusClass(session?.status)"><i></i>{{ statusLabel(session?.status) }}</span>
      <button v-if="canInterrupt" type="button" class="btn danger" data-testid="interrupt-session" @click="interrupt"><ProtoIcon name="stop" :size="14" />打断</button>
    </div>
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <div class="sess-b" style="margin-top:12px">
      <div class="stream-card">
        <div class="stream-tools"><span class="sse" :class="{ live: streamConnected }"><i></i>{{ streamConnected ? 'SSE 已连接' : 'SSE 连接中' }}</span><span class="mono mut sm">seq {{ lastSeq }}</span><span class="sp"></span><span class="chip">钉版 v{{ session?.agent_version }}</span><span v-if="session?.env_snapshot_sha256" class="chip g">环境已固定</span></div>
        <div class="stream" aria-live="polite">
          <template v-for="event in orderedEvents" :key="event.id || event.seq">
            <div v-if="eventKind(event) === 'usage'" class="usage">
              <div><div class="n">{{ usageValue(event, 'input_tokens') }}</div><div class="l">输入 tokens</div></div>
              <div><div class="n">{{ usageValue(event, 'output_tokens') }}</div><div class="l">输出 tokens</div></div>
              <div><div class="n">{{ usageValue(event, 'cost') }}</div><div class="l">费用</div></div>
              <div><div class="n">{{ lastSeq }}</div><div class="l">事件</div></div>
            </div>
            <div v-else-if="eventKind(event) === 'tool'" class="tcard">
              <div class="th"><ProtoIcon name="tool" :size="14" /><span class="mono">{{ toolName(event) }}</span><span class="chip" :class="{ g: toolResult(event) }">{{ toolResult(event) ? '已完成' : '调用' }}</span><span class="sp"></span><span class="mono mut sm">#{{ event.seq }}</span></div>
              <div class="tb2"><b>参数</b><pre>{{ toolBody(event) }}</pre><template v-if="toolResult(event)"><b>结果</b><pre>{{ toolBody(toolResult(event)!) }}</pre></template></div>
            </div>
            <div v-else class="ev" :class="eventKind(event)"><div class="h"><b>{{ eventLabel(event) }}</b><span>{{ formatDate(event.created_at) }} · #{{ event.seq }}</span></div><div class="b"><p>{{ eventText(event) }}</p></div></div>
          </template>
          <div v-for="action in pendingActions.filter((item) => item.status === 'pending')" :key="action.id" class="waitcard">
            <div class="h"><ProtoIcon name="shield" :size="16" /><b>需要审批</b><span class="chip r">HITL</span></div>
            <p>{{ action.tool_name }} 将执行写操作，请确认参数与差异。</p>
            <div class="kv" style="border:0;padding:4px 0"><span class="k">工具</span><span class="mono">{{ action.tool_name }}</span></div>
            <div class="kv" style="border:0;padding:4px 0"><span class="k">动作</span><span>执行</span></div>
            <div class="kv" style="border:0;padding:4px 0"><span class="k">对象</span><span>{{ objectLabel(action) }}</span></div>
            <div class="kv" style="border:0;padding:4px 0"><span class="k">差异摘要</span><span class="mono sm">{{ pendingDiff(action) }}</span></div>
            <div class="acts"><button type="button" class="btn" data-testid="reject-tool" @click="decide(action, 'rejected')">拒绝</button><button type="button" class="btn" data-testid="adjust-tool" @click="adjust(action)">调整参数</button><button type="button" class="btn p" data-testid="approve-tool" @click="decide(action, 'approved')">批准并执行</button></div>
          </div>
          <div v-if="!loading && orderedEvents.length === 0" class="ev sys"><div class="b"><p>尚无事件，发送第一条指令开始任务。</p></div></div>
        </div>
        <div class="composer"><p v-if="revisionActionId" class="mut sm">正在调整 Action {{ revisionActionId }}，将创建带 revision 的新 Run。</p><p v-else-if="activeRunId" class="mut sm">消息会排队，并在工具返回后注入上下文。</p><textarea v-model="message" class="tx" data-testid="session-composer" placeholder="补充指令或开始新任务…" @keydown.meta.enter="send" @keydown.ctrl.enter="send"></textarea><button type="button" class="btn p" data-testid="send-session-message" :disabled="!message.trim() || sending" @click="send"><ProtoIcon name="send" :size="16" />发送</button></div>
      </div>
      <div class="side">
        <div class="chips" style="padding:0 0 8px"><button type="button" class="chip" :class="{ b: sideTab === 'task' }" @click="sideTab = 'task'">任务信息</button><button type="button" class="chip" :class="{ b: sideTab === 'outputs' }" @click="sideTab = 'outputs'">产物 {{ files.length }}</button><button type="button" class="chip" :class="{ b: sideTab === 'threads' }" @click="sideTab = 'threads'">线程</button></div>
        <div v-show="sideTab === 'task'" class="card"><div class="ch"><b>任务信息</b></div><div class="bd" style="padding:0 10px 10px">
          <div class="kv"><span class="k">会话 ID</span><span class="mono sm">{{ session?.id }}</span></div>
          <div class="kv"><span class="k">项目</span><span class="mono">{{ projectId }}</span></div>
          <div class="kv"><span class="k">Agent</span><span>{{ session?.agent_name }} · v{{ session?.agent_version }}</span></div>
          <div class="kv"><span class="k">模型</span><span class="mono sm">{{ session?.model }}</span></div>
          <div class="kv"><span class="k">消息数</span><span class="mono">{{ session?.message_count ?? 0 }}</span></div>
          <div class="kv"><span class="k">当前 Run</span><span class="mono sm">{{ activeRunId || '—' }}</span></div>
          <div class="kv"><span class="k">事件数</span><span class="mono">{{ orderedEvents.length }}</span></div>
          <div class="kv"><span class="k">用时</span><span class="mono">{{ sessionDuration() }}</span></div>
          <div class="kv"><span class="k">环境 SHA</span><span class="mono sm">{{ session?.env_snapshot_sha256 || '无' }}</span></div>
        </div></div>
        <div v-show="sideTab === 'outputs'" class="card session-files"><div class="ch"><b>产物</b><span class="sm mut">{{ files.length }} 个文件</span></div>
          <div v-for="file in files" :key="file.id" class="file"><ProtoIcon name="file" :size="17" /><div style="flex:1"><b>{{ file.file_name }}</b><div class="sm mut">{{ file.kind }} · {{ file.size }} B</div></div><button type="button" class="btn sm" :data-testid="`download-file-${file.id}`" @click="download(file)"><ProtoIcon name="download" :size="12" /></button></div>
          <div v-if="files.length === 0" class="bd mut sm">暂无会话产物</div>
        </div>
        <div v-show="sideTab === 'threads'" class="card"><div class="ch"><b>补充指令线程</b></div>
          <div class="thread"><span class="chip">最近 Run</span><p class="mono">{{ session?.last_run_id ?? '无' }}</p></div>
          <div v-for="item in instructions" :key="item.id" class="thread"><div style="display:flex;gap:6px;align-items:center"><span class="chip">{{ item.status }}</span><span class="mono mut sm">{{ formatDate(item.created_at) }}</span></div><p>{{ item.input }}</p></div>
          <div v-if="instructions.length === 0" class="bd mut sm">暂无补充指令</div>
        </div>
      </div>
    </div>
  </section>
</template>
