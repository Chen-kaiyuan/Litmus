<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'

import { getGenerationOptions } from '@/api/admin'
import {
  createAgent,
  listAgents,
  listAgentVersions,
  publishAgentVersion,
} from '@/api/caseDesigner'
import type { Agent, AgentVersion, AgentVersionInput } from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'
import type { AIModelOption, ProjectInfo } from '@/api/types'
import { useProjectsStore } from '@/stores/projects'

import AgentEditor from '@/components/case-designer/AgentEditor.vue'
import VersionPinPanel from '@/components/case-designer/VersionPinPanel.vue'

interface AgentDraft {
  name: string
  description: string
  version: AgentVersionInput
}

type ProjectWithCaseDesigner = ProjectInfo & { case_designer_enabled?: boolean }

const route = useRoute()
const projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? ''))
const caseDesignerEnabled = computed(() =>
  (projects.current as ProjectWithCaseDesigner | null)?.case_designer_enabled === true,
)
const canWrite = computed(() => caseDesignerEnabled.value && projects.canWriteCases)

const agents = ref<Agent[]>([])
const versionsByAgent = ref<Record<string, AgentVersion[]>>({})
const models = ref<AIModelOption[]>([])
const loading = ref(false)
const saving = ref(false)
const error = ref('')

const editorVisible = ref(false)
const editorMode = ref<'create' | 'publish'>('create')
const editorInitial = ref<Partial<AgentDraft>>({})
const activeAgent = ref<Agent | null>(null)

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  error.value = ''
  agents.value = []
  versionsByAgent.value = {}
  try {
    const [agentList, options] = await Promise.all([
      listAgents(projectId.value),
      getGenerationOptions(),
    ])
    agents.value = agentList
    models.value = options.models
    await Promise.all(agentList.map((agent) => loadVersions(agent.id)))
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

async function loadVersions(agentId: string): Promise<void> {
  const versions = await listAgentVersions(agentId)
  versionsByAgent.value = { ...versionsByAgent.value, [agentId]: versions }
}

function versionsFor(agentId: string): AgentVersion[] {
  return [...(versionsByAgent.value[agentId] ?? [])].sort((a, b) => b.version - a.version)
}

function openCreate(): void {
  if (!canWrite.value) return
  activeAgent.value = null
  editorMode.value = 'create'
  editorInitial.value = {}
  error.value = ''
  editorVisible.value = true
}

function versionInput(version: AgentVersion): AgentVersionInput {
  return {
    model_id: version.model_id,
    system_prompt: version.system_prompt,
    tool_policies: version.tool_policies,
    max_steps: version.max_steps,
    max_input_tokens: version.max_input_tokens,
    max_output_tokens: version.max_output_tokens,
    approval_timeout_seconds: version.approval_timeout_seconds,
  }
}

async function openPublish(agent: Agent): Promise<void> {
  if (!canWrite.value) return
  error.value = ''
  try {
    await loadVersions(agent.id)
    const current = versionsByAgent.value[agent.id]?.find((version) =>
      version.id === agent.latest_version_id || version.version === agent.latest_version,
    )
    if (!current) {
      error.value = '当前 Agent 版本不可用'
      return
    }
    activeAgent.value = agent
    editorMode.value = 'publish'
    editorInitial.value = { version: versionInput(current) }
    editorVisible.value = true
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function submitEditor(draft: AgentDraft): Promise<void> {
  if (saving.value || !canWrite.value || !projectId.value) return
  saving.value = true
  error.value = ''
  try {
    if (editorMode.value === 'create') {
      const created = await createAgent(projectId.value, {
        name: draft.name,
        description: draft.description,
        version: draft.version,
      })
      agents.value = [created, ...agents.value.filter((agent) => agent.id !== created.id)]
      await loadVersions(created.id)
    } else {
      const target = activeAgent.value
      if (!target) return
      const published = await publishAgentVersion(target.id, draft.version)
      versionsByAgent.value = {
        ...versionsByAgent.value,
        [target.id]: [...(versionsByAgent.value[target.id] ?? []), published],
      }
      agents.value = agents.value.map((agent) => agent.id === target.id
        ? {
            ...agent,
            latest_version_id: published.id,
            latest_version: published.version,
            updated_at: published.created_at,
          }
        : agent,
      )
    }
    editorVisible.value = false
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <section class="agent-page">
    <header class="page-header">
      <div>
        <h1>Agent 管理</h1>
        <p>通过草稿创建 Agent；每次发布生成新的不可变版本，旧版本保持不变。</p>
      </div>
      <el-button v-if="canWrite" type="primary" @click="openCreate">新建 Agent</el-button>
    </header>

    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <el-alert
      v-else-if="!caseDesignerEnabled"
      title="当前项目未启用 Case Designer，Agent 与版本仅供只读查看"
      type="info"
      :closable="false"
    />

    <div v-loading="loading" class="agent-list">
      <article v-for="agent in agents" :key="agent.id" class="agent-row">
        <header class="agent-row-header">
          <div>
            <h2>{{ agent.name }}</h2>
            <p>{{ agent.description }}</p>
          </div>
          <el-tag type="success">v{{ agent.latest_version }}</el-tag>
          <el-button v-if="canWrite" @click="openPublish(agent)">发布新版本</el-button>
        </header>
        <details class="agent-versions">
          <summary>不可变版本（{{ versionsFor(agent.id).length }}）</summary>
          <VersionPinPanel
            v-for="version in versionsFor(agent.id)"
            :key="version.id"
            :version="version"
          />
        </details>
      </article>
      <p v-if="!loading && agents.length === 0" class="empty">暂无 Agent</p>
    </div>

    <el-dialog
      v-model="editorVisible"
      :title="editorMode === 'create' ? '新建 Agent' : '发布新版本'"
      width="760px"
      :close-on-click-modal="false"
    >
      <AgentEditor
        :mode="editorMode"
        :models="models"
        :initial="editorInitial"
        :submit-label="editorMode === 'create' ? '创建 Agent' : '确认发布'"
        :loading="saving"
        @submit="submitEditor"
        @cancel="editorVisible = false"
      />
    </el-dialog>
  </section>
</template>

<style scoped>
.agent-page {
  display: grid;
  gap: 16px;
}

.page-header,
.agent-row-header {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  justify-content: space-between;
}

.page-header h1,
.agent-row h2 {
  margin: 0;
}

.page-header p,
.agent-row p {
  margin: 6px 0 0;
  color: var(--el-text-color-secondary);
}

.agent-list {
  display: grid;
  gap: 12px;
  min-height: 80px;
}

.agent-row {
  padding: 16px;
  background: var(--el-bg-color);
  border: 1px solid var(--el-border-color-light);
  border-radius: 8px;
}

.agent-row-header > div {
  flex: 1;
}

.agent-versions {
  margin-top: 14px;
}

.agent-versions summary {
  cursor: pointer;
}

.agent-versions .version-pin-panel {
  margin-top: 10px;
}

.empty {
  color: var(--el-text-color-secondary);
}
</style>
