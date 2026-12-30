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
const statusFilter = ref<AgentSessionStatus | ''>('')
const search = ref('')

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
      listAgentSessions(requestedProjectId, { include_legacy: true, status: statusFilter.value || undefined, limit: 100 }),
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
  }
}))

const filteredRows = computed<SessionRow[]>(() => {
  const keyword = search.value.trim().toLowerCase()
  if (!keyword) return rows.value
  return rows.value.filter((row) => [row.name, row.agentName, row.model, row.status, row.id]
    .some((value) => String(value).toLowerCase().includes(keyword)))
})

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
  <section class="session-page">
    <header class="page-header">
      <div>
        <h1>Agent 会话</h1>
        <p>一次测试任务 = 一个会话；事件流是唯一真相源</p>
      </div>
      <el-button v-if="canWrite" type="primary" data-testid="new-agent-session" @click="openCreate">新建 Session</el-button>
    </header>

    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <div class="session-toolbar">
      <div class="status-filters" aria-label="会话状态筛选">
        <button
          v-for="item in [{ value: '', label: '全部' }, { value: 'running', label: '运行中' }, { value: 'requires_action', label: '待审批' }, { value: 'completed', label: '已完成' }, { value: 'failed', label: '失败' }, { value: 'cancelled', label: '已打断' }]"
          :key="item.value"
          type="button"
          class="status-filter"
          :class="{ active: statusFilter === item.value }"
          :data-testid="`status-${item.value || 'all'}`"
          @click="statusFilter = item.value as AgentSessionStatus | ''"
        >{{ item.label }}</button>
      </div>
      <el-input v-model="search" clearable data-testid="session-search" placeholder="搜索标题、Agent、模型或会话 ID" />
    </div>

    <div v-loading="loading" class="session-list">
      <table class="session-table">
        <thead><tr><th>标题</th><th>Agent</th><th>模型</th><th>消息数</th><th>状态</th><th>操作</th></tr></thead>
        <tbody>
          <tr
            v-for="row in filteredRows"
            :key="row.id"
            class="session-row"
            :class="`session-row--${row.kind}`"
            :data-testid="row.kind === 'legacy' ? 'legacy-session' : `agent-session-${row.id}`"
          >
            <td>
              <a v-if="row.kind === 'legacy'" :href="row.legacyHref" class="session-title">{{ row.name }}</a>
              <a v-else :href="`/projects/${projectId}/agent-sessions/${row.id}`" class="session-title">{{ row.name }}</a>
              <div class="session-id">{{ row.id }}</div>
              <details v-if="row.kind === 'agent'" class="session-pin-details">
                <summary>钉版 v{{ row.agentVersion }} · 环境 SHA {{ row.envSnapshotSha256 || '无' }}</summary>
                <VersionPinPanel :version="row.version" :env-snapshot="row.envSnapshot" :env-snapshot-sha256="row.envSnapshotSha256" />
              </details>
            </td>
            <td>{{ row.agentName }}</td>
            <td>{{ row.model }}</td>
            <td>{{ row.messageCount ?? '—' }}</td>
            <td><el-tag type="info">{{ row.status }}</el-tag></td>
            <td>
              <a v-if="row.kind === 'legacy'" :href="row.legacyHref">查看</a>
              <a v-else :href="`/projects/${projectId}/agent-sessions/${row.id}`">进入会话</a>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-if="!loading && filteredRows.length === 0" class="empty">暂无匹配会话</p>
    </div>
    <div class="total">显示 {{ filteredRows.length }} 条 / 共 {{ total }} 条</div>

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
.session-page {
  display: grid;
  gap: 16px;
}

.page-header,
.session-row-header,
.legacy-row-content {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}

.page-header {
  justify-content: space-between;
}

.page-header h1,
.session-row h2 {
  margin: 0;
}

.page-header p {
  margin: 6px 0 0;
  color: var(--el-text-color-secondary);
}

.session-list {
  display: grid;
  gap: 12px;
  min-height: 80px;
}

.session-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
}

.status-filters { display: flex; flex-wrap: wrap; gap: 6px; }
.status-filter { padding: 6px 12px; border: 1px solid var(--border); border-radius: 999px; color: var(--text-muted); background: var(--panel); cursor: pointer; }
.status-filter.active { color: #fff; border-color: var(--primary); background: var(--primary); }
.session-toolbar :deep(.el-input) { width: min(340px, 100%); }
.session-table { width: 100%; border-collapse: collapse; border: 1px solid var(--border); border-radius: 10px; background: var(--panel); }
.session-table th, .session-table td { padding: 13px 14px; border-bottom: 1px solid var(--border); text-align: left; vertical-align: top; }
.session-table th { color: var(--text-muted); background: var(--bg); font-size: 12px; font-weight: 600; }
.session-table tbody tr:last-child td { border-bottom: 0; }
.session-title { color: var(--text); font-weight: 600; text-decoration: none; }
.session-title:hover { color: var(--primary); }

.session-row {
  background: var(--el-bg-color);
}

.session-row-header > div {
  flex: 1;
}

.session-id {
  margin-top: 4px;
  font-family: monospace;
  font-size: 12px;
  color: var(--el-text-color-secondary);
  overflow-wrap: anywhere;
}

.session-pin-details {
  margin-top: 12px;
}

.session-pin-details summary {
  cursor: pointer;
  overflow-wrap: anywhere;
}

.session-pin-details .version-pin-panel {
  margin-top: 10px;
}

.session-row--legacy {
  background: var(--el-fill-color-light);
}

.legacy-row-content {
  align-items: center;
}

.legacy-row-content a {
  color: var(--el-color-primary);
  text-decoration: none;
}

.legacy-row-content .session-id {
  flex: 1;
  margin-top: 0;
}

.total,
.empty {
  color: var(--el-text-color-secondary);
}
</style>
