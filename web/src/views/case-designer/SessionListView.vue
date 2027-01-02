<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import {
  createAgentSession,
  listAgents,
  listAgentSessions,
  listAgentVersions,
} from '@/api/caseDesigner'
import type {
  Agent,
  AgentSession,
  AgentSessionListItem,
  AgentSessionStatus,
  AgentVersion,
  CreateAgentSessionRequest,
} from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'
import { getEnv } from '@/api/litmus'
import type { EnvInfo } from '@/api/types'
import { useEnvsStore } from '@/stores/envs'
import { useProjectsStore } from '@/stores/projects'
import ProtoIcon from '@/components/ProtoIcon.vue'

import SessionCreateDialog from '@/components/case-designer/SessionCreateDialog.vue'
import VersionPinPanel from '@/components/case-designer/VersionPinPanel.vue'

interface SessionRow {
  id: string
  kind: 'agent' | 'legacy'
  name: string
  agentName: string
  model: string
  messageCount: number | null
  status: string
  agentVersion: number | null
  version: AgentVersion | null
  envSnapshot: AgentSession['env_snapshot']
  envSnapshotSha256: string | null
  legacyHref: string
  sourceLabel: string
  eventCount: number
  duration: string
  createdBy: string
  createdAt: string
}

const route = useRoute()
const router = useRouter()
const projects = useProjectsStore()
const envsStore = useEnvsStore()
const projectId = computed(() => String(route.params.projectId ?? ''))
const canWrite = computed(() => projects.canWriteCases)

const items = ref<AgentSessionListItem[]>([])
const total = ref(0)
const agents = ref<Agent[]>([])
const versionsByAgent = ref<Record<string, AgentVersion[]>>({})
const availableEnvs = ref<EnvInfo[]>([])
const loading = ref(false)
const error = ref('')
const createVisible = ref(false)
const creating = ref(false)
const createError = ref('')
type SessionStatusFilter = AgentSessionStatus | 'requires_action' | ''
const statusFilter = ref<SessionStatusFilter>('')
const search = ref('')
const statusOptions: Array<{ value: SessionStatusFilter; label: string }> = [
  { value: '', label: '全部' }, { value: 'running', label: '运行中' },
  { value: 'requires_action', label: '待审批' }, { value: 'completed', label: '已完成' },
  { value: 'failed', label: '失败' }, { value: 'cancelled', label: '已打断' },
]

let bootEpoch = 0

watch(projectId, () => void boot(), { immediate: true })
watch(statusFilter, () => void boot())

async function boot(): Promise<void> {
  const epoch = ++bootEpoch
  const requestedProjectId = projectId.value
  loading.value = requestedProjectId !== ''
  error.value = ''
  items.value = []
  total.value = 0
  agents.value = []
  versionsByAgent.value = {}
  availableEnvs.value = []
  if (!requestedProjectId) return
  const isCurrent = () => epoch === bootEpoch && projectId.value === requestedProjectId

  try {
    const [sessionResponse, agentList] = await Promise.all([
      listAgentSessions(requestedProjectId, { include_legacy: true, status: statusFilter.value === 'requires_action' ? 'waiting_approval' : statusFilter.value || undefined, limit: 100 }),
      listAgents(requestedProjectId),
      envsStore.fetchEnvs(),
    ])
    if (!isCurrent()) return
    const envCandidates = [...envsStore.envs]
    const envDetails = await Promise.all(envCandidates.map((env) => getEnv(env.id)))
    if (!isCurrent()) return
    const versionEntries = await Promise.all(agentList.map(async (agent) => {
      const versions = await listAgentVersions(agent.id)
      return [agent.id, versions] as const
    }))
    if (!isCurrent()) return
    items.value = sessionResponse.items
    total.value = sessionResponse.total
    agents.value = agentList
    availableEnvs.value = envDetails.filter((env) =>
      env.status === 'enabled'
      && env.projects.some((project) => project.project_id === requestedProjectId),
    )
    versionsByAgent.value = Object.fromEntries(versionEntries)
    if (route.query.create === '1') openCreate()
  } catch (err) {
    if (isCurrent()) error.value = errorMessage(err)
  } finally {
    if (isCurrent()) loading.value = false
  }
}

function isAgentSession(item: AgentSessionListItem): item is AgentSession {
  return (item as { source?: string }).source === 'agent'
}

function legacyId(item: AgentSessionListItem): string {
  const legacy = item as unknown as { legacy_id?: unknown; legacy_session_id?: unknown }
  return String(legacy.legacy_session_id ?? legacy.legacy_id ?? '')
}

function legacyHref(item: AgentSessionListItem): string {
  const id = encodeURIComponent(legacyId(item))
  const source = (item as { source?: string }).source
  if (source === 'code_analysis') return `/projects/${projectId.value}/code/reports/${id}`
  return `/projects/${projectId.value}/generations/${id}`
}

function legacyName(item: AgentSessionListItem): string {
  const source = (item as { source?: string }).source
  const name = (item as unknown as { name?: unknown }).name
  if (typeof name === 'string' && name.trim()) return name
  return source === 'code_analysis' ? `代码分析报告 ${legacyId(item)}` : `旧生成 ${legacyId(item)}`
}

const rows = computed<SessionRow[]>(() => items.value.map((item) => {
  if (!isAgentSession(item)) {
    return {
      id: item.id,
      kind: 'legacy',
      name: legacyName(item),
      agentName: 'Legacy',
      model: '—',
      messageCount: null,
      status: item.status,
      agentVersion: null,
      version: null,
      envSnapshot: [],
      envSnapshotSha256: null,
      legacyHref: legacyHref(item),
      sourceLabel: 'Legacy', eventCount: item.last_seq,
      duration: durationLabel(item.created_at, item.updated_at),
      createdBy: item.created_by, createdAt: formatDate(item.created_at),
    }
  }
  const versions = versionsByAgent.value[item.agent_id] ?? []
  const version = versions.find((candidate) => candidate.id === item.agent_version_id)
    ?? versions.find((candidate) => candidate.version === item.agent_version)
    ?? null
  return {
    id: item.id,
    kind: 'agent',
    name: item.title,
    agentName: item.agent_name,
    model: item.model,
    messageCount: item.message_count,
    status: item.status,
    agentVersion: item.agent_version,
    version,
    envSnapshot: item.env_snapshot.map((entry) => ({
      key: entry.key,
      is_sensitive: entry.is_sensitive,
      remark: entry.remark,
    })),
    envSnapshotSha256: item.env_snapshot_sha256,
    legacyHref: '',
    sourceLabel: 'Agent', eventCount: item.last_seq,
    duration: durationLabel(item.created_at, item.updated_at),
    createdBy: item.created_by, createdAt: formatDate(item.created_at),
  }
}))

const filteredRows = computed<SessionRow[]>(() => {
  const keyword = search.value.trim().toLowerCase()
  if (!keyword) return rows.value
  return rows.value.filter((row) => [row.name, row.agentName, row.model, row.status, row.id, row.createdBy]
    .some((value) => String(value).toLowerCase().includes(keyword)))
})

function statusLabel(status: string): string {
  return ({ idle: '空闲', queued: '运行中', running: '运行中', requires_action: '待审批', waiting_approval: '待审批', completed: '已完成', failed: '失败', cancelled: '已打断', interrupted: '已打断' } as Record<string, string>)[status] ?? status
}

function statusClass(status: string): string {
  if (['queued', 'running'].includes(status)) return 'run'
  if (['requires_action', 'waiting_approval'].includes(status)) return 'wait'
  if (status === 'completed') return 'ok'
  if (['failed', 'cancelled', 'interrupted'].includes(status)) return 'stop'
  return 'idle'
}

function statusCount(value: SessionStatusFilter): number {
  if (!value) return total.value
  if (value === 'requires_action') return items.value.filter((item) => ['requires_action', 'waiting_approval'].includes(item.status)).length
  if (value === 'cancelled') return items.value.filter((item) => ['cancelled', 'interrupted'].includes(item.status)).length
  return items.value.filter((item) => item.status === value).length
}

function formatDate(value: string): string {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString('zh-CN', { hour12: false })
}

function durationLabel(start: string, end: string): string {
  const seconds = Math.max(0, Math.round((new Date(end).getTime() - new Date(start).getTime()) / 1000))
  if (!Number.isFinite(seconds)) return '—'
  return seconds >= 60 ? `${Math.floor(seconds / 60)}m ${seconds % 60}s` : `${seconds}s`
}

function openRow(row: SessionRow): void {
  const href = row.kind === 'legacy' ? row.legacyHref : `/projects/${projectId.value}/agent-sessions/${row.id}`
  void router.push(href)
}

function openCreate(): void {
  if (!canWrite.value) return
  createError.value = ''
  createVisible.value = true
}

async function submitCreate(request: CreateAgentSessionRequest): Promise<void> {
  if (creating.value || !canWrite.value || !projectId.value) return
  creating.value = true
  createError.value = ''
  try {
    const created = await createAgentSession(projectId.value, request)
    items.value = [created, ...items.value]
    total.value += 1
    createVisible.value = false
    await router.push(`/projects/${projectId.value}/agent-sessions/${created.id}`)
  } catch (err) {
    createError.value = errorMessage(err)
  } finally {
    creating.value = false
  }
}
</script>

<template>
  <section>
    <div class="page-h"><h1>测试会话</h1><span class="sub">一次测试任务 = 一个会话；事件流是唯一真相源</span><span class="sp"></span><button class="btn" @click="router.push(`/projects/${projectId}/watch-plans`)"><ProtoIcon name="cal" :size="15" />值守任务</button><button v-if="canWrite" class="btn p" data-testid="new-agent-session" @click="openCreate"><ProtoIcon name="plus" :size="15" />新建会话</button></div>
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <div v-loading="loading" class="card session-list"><div class="ch" style="gap:8px">
      <button v-for="item in statusOptions" :key="item.value" type="button" class="chip" :class="{ b: statusFilter === item.value }" :data-testid="`status-${item.value || 'all'}`" @click="statusFilter = item.value">{{ item.label }} {{ statusCount(item.value) }}</button>
      <span class="sp"></span><input id="sess-q" v-model="search" class="tx" data-testid="session-search" style="width:220px;height:30px" placeholder="搜索会话 / Agent / 发起人">
    </div>
      <table class="tb" id="sess-tb">
        <thead><tr><th>会话</th><th>Agent</th><th>模型</th><th>来源</th><th>状态</th><th>事件</th><th>用时</th><th>发起人</th><th>创建</th><th>操作</th></tr></thead>
        <tbody>
          <tr
            v-for="row in filteredRows"
            :key="row.id"
            class="row session-row"
            :class="`session-row--${row.kind}`"
            :data-testid="row.kind === 'legacy' ? 'legacy-session' : `agent-session-${row.id}`"
            @click="openRow(row)"
          >
            <td>
              <a v-if="row.kind === 'legacy'" :href="row.legacyHref" @click.stop><b>{{ row.name }}</b></a>
              <a v-else :href="`/projects/${projectId}/agent-sessions/${row.id}`" @click.stop><b>{{ row.name }}</b></a>
              <div class="mono sm mut">{{ row.id }} · 项目 {{ projects.current?.code ?? projectId }}</div>
              <details v-if="row.kind === 'agent'" class="session-pin-details">
                <summary>钉版 v{{ row.agentVersion }} · 环境 SHA {{ row.envSnapshotSha256 || '无' }}</summary>
                <VersionPinPanel :version="row.version" :env-snapshot="row.envSnapshot" :env-snapshot-sha256="row.envSnapshotSha256" />
              </details>
            </td>
            <td><span style="display:inline-flex;gap:6px;align-items:center"><span class="av sm a">{{ row.agentName.slice(0, 2).toUpperCase() }}</span>{{ row.agentName }} <span v-if="row.agentVersion" class="chip">v{{ row.agentVersion }}</span></span></td>
            <td class="mono sm">{{ row.model }}</td>
            <td><span class="chip">{{ row.sourceLabel }}</span></td>
            <td><span class="pill" :class="statusClass(row.status)"><i></i>{{ statusLabel(row.status) }}</span></td>
            <td class="mono">{{ row.eventCount }}<span v-if="row.messageCount !== null" class="mut sm"> / {{ row.messageCount }} 消息</span></td>
            <td class="mono">{{ row.duration }}</td><td>{{ row.createdBy }}</td><td class="mono sm mut">{{ row.createdAt }}</td>
            <td><a v-if="row.kind === 'legacy'" :href="row.legacyHref" class="btn sm" @click.stop>查看</a><a v-else :href="`/projects/${projectId}/agent-sessions/${row.id}`" class="btn sm" @click.stop>进入会话</a></td>
          </tr>
          <tr v-if="!loading && filteredRows.length === 0"><td colspan="10" class="empty">没有符合条件的会话</td></tr>
        </tbody>
      </table>
    </div>
    <div class="mut sm" style="margin-top:8px">显示 {{ filteredRows.length }} 条 / 共 {{ total }} 条</div>

    <SessionCreateDialog
      v-model="createVisible"
      :agents="agents"
      :envs="availableEnvs"
      :versions-by-agent="versionsByAgent"
      :submitting="creating"
      :error="createError"
      @submit="submitCreate"
    />
  </section>
</template>

<style scoped>
.session-list { overflow-x: auto; }
.row { cursor: pointer; }
.session-pin-details {
  margin-top: 6px;
}

.session-pin-details summary {
  cursor: pointer;
  overflow-wrap: anywhere;
}

.session-pin-details .version-pin-panel {
  margin-top: 10px;
}

</style>
