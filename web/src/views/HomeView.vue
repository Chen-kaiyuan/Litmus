<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import { listAgentCatalog, type AgentCatalogItem } from '@/api/agents'
import { decidePendingAction, listAgentEvents, listAgentSessions, listPendingActions, type PendingAction } from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'
import { getIterationRound, listIterationTasks } from '@/api/iterations'
import ProtoIcon from '@/components/ProtoIcon.vue'
import ProtoIconSprite from '@/components/ProtoIconSprite.vue'
import { useAuthStore } from '@/stores/auth'
import { useProjectsStore } from '@/stores/projects'

interface SessionRow { id: string; title: string; agent_id: string; agent_name: string; agent_version: number | null; status: string; last_seq: number; created_at: string; updated_at: string }
interface ApprovalRow extends PendingAction { session_title: string; agent_name: string }
interface DayPoint { label: string; key: string; value: number }

const route = useRoute()
const router = useRouter()
const projects = useProjectsStore()
const auth = useAuthStore()
const projectId = computed(() => String(route.params.projectId ?? projects.current?.id ?? ''))
const loading = ref(false)
const error = ref('')
const agents = ref<AgentCatalogItem[]>([])
const sessions = ref<SessionRow[]>([])
const approvals = ref<ApprovalRow[]>([])
const events = ref<Array<{ type: string; created_at: string }>>([])
const iterationLift = ref<number | null>(null)
const averageApprovalWait = ref('—')
const busy = ref(new Set<string>())
const avatarClasses = ['a', 'b', 'c', 'd', 'e']
const activeSessions = computed(() => sessions.value.filter((item) => ['queued', 'running', 'requires_action', 'waiting_approval'].includes(item.status)))
const quality = computed(() => agents.value.filter((item) => item.score !== null && item.score !== undefined).sort((a, b) => Number(b.score) - Number(a.score)).slice(0, 5))
const enabledAgents = computed(() => agents.value.filter((item) => item.enabled).length)
const weeklyRuns = computed(() => agents.value.reduce((sum, agent) => sum + Number(agent.runs_7d ?? 0), 0))
const interruptCount = computed(() => events.value.filter((item) => item.type === 'run.cancelled' || item.type === 'run.cancel_requested').length)
const totalEvents = computed(() => dayPoints.value.reduce((sum, item) => sum + item.value, 0))
const trendChange = computed(() => {
  const previous = dayPoints.value.slice(0, 3).reduce((sum, item) => sum + item.value, 0)
  const recent = dayPoints.value.slice(4).reduce((sum, item) => sum + item.value, 0)
  return previous ? Math.round((recent - previous) * 100 / previous) : null
})
const dayPoints = computed<DayPoint[]>(() => {
  const points: DayPoint[] = []
  const now = new Date()
  for (let offset = 6; offset >= 0; offset -= 1) {
    const day = new Date(now.getFullYear(), now.getMonth(), now.getDate() - offset)
    const key = `${day.getFullYear()}-${String(day.getMonth() + 1).padStart(2, '0')}-${String(day.getDate()).padStart(2, '0')}`
    points.push({ key, label: ['周一', '周二', '周三', '周四', '周五', '周六', '周日'][6 - offset], value: 0 })
  }
  const index = new Map(points.map((item, position) => [item.key, position]))
  for (const event of events.value) {
    const date = new Date(event.created_at)
    const key = `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
    const position = index.get(key)
    if (position !== undefined) points[position].value += 1
  }
  return points
})
const sparkPolyline = computed(() => {
  const values = dayPoints.value.map((item) => item.value)
  const min = Math.min(...values)
  const range = (Math.max(...values) - min) || 1
  return values.map((value, index) => `${index / (values.length - 1) * 520},${120 - 6 - ((value - min) / range) * (120 - 14)}`).join(' ')
})
const sparkPoints = computed(() => {
  const values = dayPoints.value.map((item) => item.value)
  const min = Math.min(...values)
  const range = (Math.max(...values) - min) || 1
  const last = values.length - 1
  return [{ x: 520, y: 120 - 6 - ((values[last] - min) / range) * (120 - 14) }]
})

function sessionTitle(raw: Record<string, unknown>): string {
  return String(raw.title ?? raw.name ?? raw.id ?? '未命名会话')
}
function agentName(agentId: string): string {
  return agents.value.find((item) => item.id === agentId)?.name ?? '未命名 Agent'
}
function avatarText(name: string): string { return name.trim().slice(0, 2).toUpperCase() || 'AG' }
function avatarClass(agentId: string): string {
  const index = agents.value.findIndex((item) => item.id === agentId)
  return avatarClasses[(index >= 0 ? index : [...agentId].reduce((sum, char) => sum + char.charCodeAt(0), 0)) % avatarClasses.length]
}
function formatDuration(milliseconds: number): string {
  const minutes = Math.max(0, Math.round(milliseconds / 60000))
  if (minutes < 60) return `${minutes}m`
  const hours = Math.floor(minutes / 60)
  return `${hours}h ${minutes % 60}m`
}
function sessionDuration(session: SessionRow): string {
  return formatDuration(new Date(session.updated_at || session.created_at).getTime() - new Date(session.created_at).getTime())
}
function pill(session: SessionRow): { className: string; label: string } {
  if (session.status === 'requires_action' || session.status === 'waiting_approval') return { className: 'wait', label: '待审批' }
  if (session.status === 'running' || session.status === 'queued') return { className: 'run', label: '运行中' }
  if (session.status === 'succeeded') return { className: 'ok', label: '已完成' }
  return { className: 'idle', label: session.status || '空闲' }
}
function sessionProgress(session: SessionRow): number {
  if (session.status === 'requires_action' || session.status === 'waiting_approval') return 45
  if (session.status === 'running' || session.status === 'queued') return 64
  return 100
}
function scoreWidth(score: number): number { return Math.max(0, Math.min(100, score)) }
function argsSummary(action: PendingAction): string {
  const value = JSON.stringify(action.args)
  return value.length > 120 ? `${value.slice(0, 117)}...` : value
}
function go(target: string): void {
  const paths: Record<string, string> = { sessions: `/projects/${projectId.value}/agent-sessions`, approvals: `/projects/${projectId.value}/agent-sessions`, agents: `/projects/${projectId.value}/agents`, iterations: `/projects/${projectId.value}/iteration`, evaluations: `/projects/${projectId.value}/evaluations` }
  void router.push(paths[target] ?? paths.agents)
}
function openSession(sessionId: string): void { void router.push(`/projects/${projectId.value}/agent-sessions/${sessionId}`) }
function openAgent(agentId: string): void { void router.push(`/projects/${projectId.value}/agents/${agentId}`) }
function openApproval(action: ApprovalRow): void { void router.push(`/projects/${projectId.value}/agent-sessions/${action.session_id}`) }

async function load(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  error.value = ''
  try {
    const [agentList, sessionPage, iterationTasks] = await Promise.all([listAgentCatalog(projectId.value), listAgentSessions(projectId.value, { limit: 50 }), listIterationTasks(projectId.value)])
    agents.value = agentList
    sessions.value = sessionPage.items.map((item) => {
      const raw = item as unknown as Record<string, unknown>
      const agentId = String(raw.agent_id ?? '')
      return { id: String(raw.id), title: sessionTitle(raw), agent_id: agentId, agent_name: String(raw.agent_name ?? agentName(agentId)), agent_version: typeof raw.agent_version === 'number' ? raw.agent_version : null, status: String(raw.status ?? 'idle'), last_seq: Number(raw.last_seq ?? raw.message_count ?? 0), created_at: String(raw.created_at ?? ''), updated_at: String(raw.updated_at ?? raw.created_at ?? '') }
    })
    const actionLists = await Promise.all(sessionPage.items.slice(0, 20).map((item) => listPendingActions(String(item.id)).catch(() => [] as PendingAction[])))
    approvals.value = actionLists.flatMap((actions) => actions.filter((action) => action.status === 'pending').map((action) => ({ ...action, session_title: sessions.value.find((item) => item.id === action.session_id)?.title ?? action.session_id, agent_name: sessions.value.find((item) => item.id === action.session_id)?.agent_name ?? 'Agent' })))
    const decisionWaits = actionLists.flat().flatMap((action) => action.decided_at ? [Math.max(0, new Date(action.decided_at).getTime() - new Date(action.created_at).getTime())] : [])
    averageApprovalWait.value = decisionWaits.length ? formatDuration(decisionWaits.reduce((sum, value) => sum + value, 0) / decisionWaits.length) : '—'
    const eventLists = await Promise.all(sessionPage.items.map((item) => listAgentEvents(String(item.id), 0, 1000).catch(() => ({ items: [] }))))
    events.value = eventLists.flatMap((result) => result.items.map((item) => ({ type: item.type, created_at: item.created_at })))
    const month = new Date().toISOString().slice(0, 7)
    const completed = iterationTasks.filter((task) => task.status === 'applied' && task.created_at.startsWith(month) && task.best_round_id)
    const rounds = await Promise.all(completed.map((task) => getIterationRound(task.id, task.best_round_id!).catch(() => null)))
    const deltas = rounds.flatMap((result) => {
      const round = result?.round
      return round && typeof round.candidate_score === 'number' && typeof round.baseline_score === 'number' ? [round.candidate_score - round.baseline_score] : []
    })
    iterationLift.value = deltas.length ? deltas.reduce((sum, value) => sum + value, 0) / deltas.length : null
  } catch (err) { error.value = errorMessage(err) } finally { loading.value = false }
}
async function decide(action: ApprovalRow, decision: 'approved' | 'rejected'): Promise<void> {
  if (busy.value.has(action.id)) return
  busy.value.add(action.id)
  busy.value = new Set(busy.value)
  try {
    await decidePendingAction(action.id, { decision, revision: action.revision, args_sha256: action.args_sha256 })
    await load()
  } catch (err) { error.value = errorMessage(err) } finally { busy.value.delete(action.id); busy.value = new Set(busy.value) }
}
onMounted(() => void load())
</script>

<template>
  <div :aria-busy="loading">
    <ProtoIconSprite />
    <div class="page-h">
      <h1>工作台</h1>
      <span class="sub">早上好，{{ auth.user?.display_name || projects.current?.name }} · 今天有 {{ activeSessions.length }} 个会话在运行，{{ approvals.length }} 项等你审批</span>
      <span class="sp"></span>
      <button class="btn" data-act="new-agent" @click="void router.push(`/projects/${projectId}/agents?create=1`)"><ProtoIcon name="plus" :size="15" />新建 Agent</button>
      <button class="btn p" data-act="new-session" @click="void router.push(`/projects/${projectId}/agent-sessions?create=1`)"><ProtoIcon name="plus" :size="15" />新建会话</button>
    </div>
    <div v-if="error" class="card" style="margin-bottom:14px"><div class="empty">{{ error }}</div></div>
    <div class="grid g4" style="margin-bottom:14px">
      <div class="kpi" data-act="kpi" data-go="sessions" @click="go('sessions')"><span class="ic"><ProtoIcon name="msg" :size="20" /></span><div class="l">活跃会话</div><div class="v">{{ activeSessions.length }}</div><div class="d">个运行中 / 等待审批</div></div>
      <div class="kpi" data-act="kpi" data-go="approvals" @click="go('approvals')"><span class="ic"><ProtoIcon name="clock" :size="20" /></span><div class="l">待我审批</div><div class="v">{{ approvals.length }}</div><div class="d">项 · 点击展开审批列表</div></div>
      <div class="kpi" data-act="kpi" data-go="agents" @click="go('agents')"><span class="ic"><ProtoIcon name="bot" :size="20" /></span><div class="l">测试 Agents</div><div class="v">{{ enabledAgents }}</div><div class="d">个启用 · 本周 {{ weeklyRuns }} 次运行</div></div>
      <div class="kpi" data-act="kpi" data-go="iterations" @click="go('iterations')"><span class="ic"><ProtoIcon name="spark" :size="20" /></span><div class="l">本月自迭代提升</div><div class="v">{{ iterationLift === null ? '—' : `${iterationLift >= 0 ? '+' : ''}${iterationLift.toFixed(1)}` }}</div><div class="d">分 · 最佳轮次优化前后均值</div></div>
    </div>
    <div class="dash">
      <div class="card">
        <div class="ch"><ProtoIcon name="msg" :size="16" />活跃会话<span class="sp"></span><a :href="`/projects/${projectId}/agent-sessions`">全部会话</a></div>
        <div class="cb sess">
          <div v-for="session in activeSessions.slice(0, 6)" :key="session.id" class="si" data-go="session" @click="openSession(session.id)">
            <span class="av" :class="avatarClass(session.agent_id)">{{ avatarText(session.agent_name) }}</span>
            <div class="tt"><b>{{ session.title }}</b><span>{{ session.agent_name }} v{{ session.agent_version ?? '—' }} · {{ session.last_seq }} 事件 · {{ sessionDuration(session) }}</span><div class="prog"><i :style="{ width: `${sessionProgress(session)}%`, background: pill(session).className === 'wait' ? '#D97706' : '' }"></i></div></div>
            <span class="pill" :class="pill(session).className"><i v-if="['run', 'wait'].includes(pill(session).className)"></i>{{ pill(session).label }}</span>
          </div>
          <div v-if="!activeSessions.length && !loading" class="empty">当前没有运行中的会话</div>
        </div>
      </div>
      <div class="card">
        <div class="ch"><ProtoIcon name="zap" :size="16" />近 7 天事件量<span class="sp"></span><span class="chip">{{ totalEvents }} 事件</span><span v-if="trendChange !== null" class="chip g">↑ {{ trendChange }}%</span></div>
        <div class="cb">
          <svg class="spark" viewBox="0 0 520 120" preserveAspectRatio="none"><polyline :points="sparkPolyline" fill="none" stroke="#2F6FED" stroke-width="2" stroke-linejoin="round"/><circle :cx="sparkPoints[0].x" :cy="sparkPoints[0].y" r="3.5" fill="#2F6FED"/></svg>
          <div style="display:flex;justify-content:space-between;font-size:11px;color:var(--mut2);margin-top:4px"><span v-for="point in dayPoints" :key="point.key">{{ point.label }}</span></div>
          <div class="grid g3" style="margin-top:12px"><div><div class="mut sm">审批等待</div><b>平均 {{ averageApprovalWait }}</b></div><div><div class="mut sm">打断次数</div><b>{{ interruptCount }}</b></div><div><div class="mut sm">SSE 重连</div><b>未采集</b></div></div>
        </div>
      </div>
      <div>
        <div class="card" style="margin-bottom:14px">
          <div class="ch"><ProtoIcon name="alert" :size="16" />待我审批<span class="sp"></span><span class="chip o">{{ approvals.length }}</span></div>
          <div class="cb" style="padding-top:8px">
            <div v-for="action in approvals.slice(0, 6)" :key="action.id" class="ap">
              <div class="h"><ProtoIcon name="clock" :size="14" />{{ action.tool_name }}<span class="sp"></span><span class="chip o">requires_action</span></div>
              <p>{{ action.session_title }} · {{ argsSummary(action) }}</p>
              <div class="acts"><button class="btn sm p" data-act="ap-ok" :disabled="busy.has(action.id)" @click="void decide(action, 'approved')"><ProtoIcon name="check" :size="13" />批准</button><button class="btn sm" data-act="ap-rej" :disabled="busy.has(action.id)" @click="void decide(action, 'rejected')">拒绝</button><button class="btn sm ghost" data-go="session" @click="openApproval(action)">查看会话</button></div>
            </div>
            <div v-if="!approvals.length && !loading" class="empty">全部处理完毕</div>
          </div>
        </div>
        <div class="card">
          <div class="ch"><ProtoIcon name="target" :size="16" />Agent 质量榜<span class="sp"></span><a :href="`/projects/${projectId}/evaluations`">评测中心</a></div>
          <div class="cb rank">
            <div v-for="(agent, index) in quality" :key="agent.id" class="rk" data-act="open-agent" :data-id="agent.id" title="点击查看 Agent" @click="openAgent(agent.id)">
              <span class="av sm" :class="avatarClass(agent.id)">{{ index + 1 }}</span>
              <div><div style="display:flex;justify-content:space-between;margin-bottom:3px"><span>{{ agent.name }}</span></div><div class="tr"><i :style="{ width: `${scoreWidth(Number(agent.score))}%` }"></i></div></div>
              <span class="n">{{ Number(agent.score).toFixed(1) }}</span>
            </div>
            <div v-if="!quality.length && !loading" class="empty">暂无真实评分</div>
            <div class="mut sm" style="margin-top:4px">评分来自评测中心最近一次基线 / 候选回测</div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
