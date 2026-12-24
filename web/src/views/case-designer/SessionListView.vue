<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'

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
  AgentVersion,
  CreateAgentSessionRequest,
} from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'
import { getEnv } from '@/api/litmus'
import type { EnvInfo } from '@/api/types'
import { useEnvsStore } from '@/stores/envs'
import { useProjectsStore } from '@/stores/projects'
import { caseDesignerEnabledForProject } from '@/utils/nav'

import SessionCreateDialog from '@/components/case-designer/SessionCreateDialog.vue'
import VersionPinPanel from '@/components/case-designer/VersionPinPanel.vue'

interface SessionRow {
  id: string
  kind: 'agent' | 'legacy'
  name: string
  status: string
  agentVersion: number | null
  version: AgentVersion | null
  envSnapshot: AgentSession['env_snapshot']
  envSnapshotSha256: string | null
  legacyHref: string
}

const route = useRoute()
const projects = useProjectsStore()
const envsStore = useEnvsStore()
const projectId = computed(() => String(route.params.projectId ?? ''))
const caseDesignerEnabled = computed(() =>
  caseDesignerEnabledForProject(projects.current, projectId.value),
)
const canWrite = computed(() => caseDesignerEnabled.value && projects.canWriteCases)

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

let bootEpoch = 0

watch(projectId, () => void boot(), { immediate: true })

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
      listAgentSessions(requestedProjectId, { include_legacy: true, limit: 100 }),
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
    name: agents.value.find((agent) => agent.id === item.agent_id)?.name ?? item.agent_id,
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
        <p>新建 Session 固定当前 Agent 版本；Legacy 记录仅提供原页面只读入口。</p>
      </div>
      <el-button v-if="canWrite" type="primary" data-testid="new-agent-session" @click="openCreate">新建 Session</el-button>
    </header>

    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <el-alert
      v-else-if="!caseDesignerEnabled"
      title="当前项目未启用 Case Designer，会话历史仅供只读查看"
      type="info"
      :closable="false"
    />

    <div v-loading="loading" class="session-list">
      <article
        v-for="row in rows"
        :key="row.id"
        class="session-row"
        :class="`session-row--${row.kind}`"
        :data-testid="row.kind === 'legacy' ? 'legacy-session' : `agent-session-${row.id}`"
      >
        <template v-if="row.kind === 'agent'">
          <header class="session-row-header">
            <div>
              <h2>{{ row.name }}</h2>
              <div class="session-id">{{ row.id }}</div>
            </div>
            <el-tag>v{{ row.agentVersion }}</el-tag>
            <el-tag type="info">{{ row.status }}</el-tag>
          </header>
          <details class="session-pin-details">
            <summary>
              钉版 v{{ row.agentVersion }} · 环境 SHA {{ row.envSnapshotSha256 || '无' }}
            </summary>
            <VersionPinPanel
              :version="row.version"
              :env-snapshot="row.envSnapshot"
              :env-snapshot-sha256="row.envSnapshotSha256"
            />
          </details>
        </template>
        <template v-else>
          <div class="legacy-row-content">
            <a :href="row.legacyHref">{{ row.name }}</a>
            <span class="session-id">{{ row.id }}</span>
            <el-tag type="info">{{ row.status }}</el-tag>
            <span>Legacy 只读</span>
          </div>
        </template>
      </article>
      <p v-if="!loading && rows.length === 0" class="empty">暂无会话</p>
    </div>
    <div class="total">共 {{ total }} 条</div>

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

.session-row {
  padding: 16px;
  background: var(--el-bg-color);
  border: 1px solid var(--el-border-color-light);
  border-radius: 8px;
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
