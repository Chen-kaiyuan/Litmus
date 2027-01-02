<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'

import { createAgent, listAgentCatalog, setAgentEnabled, type AgentCatalogItem, type AgentConfigInput } from '@/api/agents'
import ProtoIcon from '@/components/ProtoIcon.vue'
import { useProjectsStore } from '@/stores/projects'

const route = useRoute()
const router = useRouter()
const projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId))
const canWrite = computed(() => projects.canWriteCases)
const agents = ref<AgentCatalogItem[]>([])
const loading = ref(false)
const activeKind = ref('')
const dialogVisible = ref(false)
const saving = ref(false)
const createForm = reactive<AgentConfigInput>({
  name: '', kind: 'code_reviewer', description: '', system_prompt: '', model_id: '1',
  context_tokens: 16000, max_steps: 10, max_input_tokens: 12000,
  max_output_tokens: 4000, tool_policies: {}, skill_ids: [], rag: { top_k: 5, document_ids: [] }, mcp: [],
})
const kindOptions = [
  { value: '', label: '全部' }, { value: 'code_reviewer', label: '代码审查' },
  { value: 'test_designer', label: '测试设计' }, { value: 'security', label: '安全审计' },
  { value: 'general', label: '通用' },
]
const avatarClasses = ['a', 'b', 'c', 'd', 'e']
const kindLabels: Record<string, string> = { code_reviewer: '代码审查', test_designer: '测试设计', security: '安全审计', general: '通用' }
const filteredAgents = computed(() => activeKind.value ? agents.value.filter((agent) => agent.kind === activeKind.value) : agents.value)

function kindCount(kind: string): number { return kind ? agents.value.filter((agent) => agent.kind === kind).length : agents.value.length }
function avatarText(name: string): string { return name.trim().slice(0, 2).toUpperCase() || 'AG' }
function avatarClass(agentId: string): string {
  const index = agents.value.findIndex((agent) => agent.id === agentId)
  return avatarClasses[(index >= 0 ? index : 0) % avatarClasses.length]
}
function score(agent: AgentCatalogItem): string { return agent.score == null ? '—' : agent.score.toFixed(1) }
function openAgent(agentId: string): void {
  void router.push({ name: 'project-agent-detail', params: { projectId: projectId.value, agentId } })
}
function startSession(agent: AgentCatalogItem): void {
  if (!agent.enabled) { ElMessage.warning('Agent 已停用，请先启用'); return }
  void router.push({ name: 'agent-session-new', params: { projectId: projectId.value }, query: { agent_id: agent.id, create: '1' } })
}
async function toggleAgent(agent: AgentCatalogItem): Promise<void> {
  await setAgentEnabled(agent.id, { enabled: !agent.enabled })
  agent.enabled = !agent.enabled
  ElMessage.success(agent.enabled ? '已启用' : '已停用')
}
function openCreate(template = false): void {
  Object.assign(createForm, {
    name: template ? 'Case Designer' : '', kind: template ? 'test_designer' : 'code_reviewer',
    description: template ? '从需求生成评审就绪的测试用例' : '',
    system_prompt: template ? 'Analyze requirements and design review-ready test cases with preconditions, steps, data and expected results.' : '', model_id: '1',
    context_tokens: 16000, max_steps: 10, max_input_tokens: 12000,
    max_output_tokens: 4000, tool_policies: {}, skill_ids: [], rag: { top_k: 5, document_ids: [] }, mcp: [],
  })
  dialogVisible.value = true
}
async function submitCreate(): Promise<void> {
  saving.value = true
  try {
    await createAgent(projectId.value, createForm)
    dialogVisible.value = false
    ElMessage.success('Agent 已创建')
    await load()
  } finally { saving.value = false }
}
async function load(): Promise<void> {
  loading.value = true
  try { agents.value = await listAgentCatalog(projectId.value, '', true) } finally { loading.value = false }
}
onMounted(load)
</script>

<template>
  <section class="view" v-loading="loading" data-test="agents-view">
    <div class="page-h">
      <div>
        <h1>测试 Agents <span class="c">{{ agents.length }} 个</span></h1>
        <p class="sub">专业化 AI Agent：配置模型、提示词、工具权限与知识挂载，可被会话与评测任务引用。</p>
      </div>
      <div class="acts">
        <button class="btn" type="button" @click="openCreate(true)"><ProtoIcon name="download" :size="14" /> 导入模板</button>
        <button class="btn p" type="button" data-test="new-agent" :disabled="!canWrite" @click="openCreate()"><ProtoIcon name="plus" :size="14" /> 新建 Agent</button>
      </div>
    </div>

    <div style="display:flex;gap:8px;margin-bottom:16px">
      <button
        v-for="kind in kindOptions" :key="kind.value" class="chip" :class="{ on: activeKind === kind.value }"
        type="button" data-test="agent-kind-filter" @click="activeKind = kind.value"
      >{{ kind.label }} <span class="dim">{{ kindCount(kind.value) }}</span></button>
    </div>

    <div class="grid g3">
      <div v-for="agent in filteredAgents" :key="agent.id" class="acard" :class="{ off: !agent.enabled }" data-test="agent-card">
        <div class="hd">
          <div class="av" :class="avatarClass(agent.id)">{{ avatarText(agent.name) }}</div>
          <div style="flex:1;min-width:0">
            <div class="nm" @click="openAgent(agent.id)"><b>{{ kindLabels[agent.kind] ?? agent.kind }} · {{ agent.model_name }}</b><span>{{ agent.name }}</span></div>
          </div>
          <span class="chip b">v{{ agent.current_version }}</span>
        </div>
        <div class="desc">{{ agent.description || '暂无描述' }}</div>
        <div class="stats">
          <div><span>评测分</span><b>{{ score(agent) }}</b></div>
          <div><span>累计运行</span><b>{{ agent.runs_total }}</b></div>
          <div><span>近 7 天</span><b>{{ agent.runs_7d }}</b></div>
          <div><span>工具</span><b>{{ agent.tool_count }}</b></div>
          <div><span>Skills</span><b>{{ agent.skill_count }}</b></div>
        </div>
        <div class="acts">
          <button class="ic-btn p" type="button" title="发起会话" data-test="start-agent-session" @click="startSession(agent)"><ProtoIcon name="send" :size="13" /></button>
          <button class="ic-btn" type="button" title="详情" data-test="open-agent" @click="openAgent(agent.id)"><ProtoIcon name="eye" :size="13" /></button>
          <button class="chip" :class="agent.enabled ? 'g' : ''" type="button" data-test="toggle-agent" :disabled="!canWrite" @click="toggleAgent(agent)">{{ agent.enabled ? '启用' : '停用' }}</button>
          <span class="sp" /><span class="dim" style="font-size:11px">by platform</span>
        </div>
      </div>
    </div>

    <el-dialog v-model="dialogVisible" title="新建 Agent" width="640px">
      <el-form label-position="top">
        <el-form-item label="名称" required><el-input v-model="createForm.name" /></el-form-item>
        <el-form-item label="类型" required>
          <el-select v-model="createForm.kind" style="width:100%"><el-option v-for="kind in kindOptions.slice(1)" :key="kind.value" :label="kind.label" :value="kind.value" /></el-select>
        </el-form-item>
        <el-form-item label="描述"><el-input v-model="createForm.description" type="textarea" /></el-form-item>
        <el-form-item label="System Prompt" required><el-input v-model="createForm.system_prompt" type="textarea" :rows="8" /></el-form-item>
        <el-form-item label="模型 ID" required><input v-model="createForm.model_id" class="tx" type="number" min="1"></el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" data-test="create-agent" :loading="saving" :disabled="!createForm.name || !createForm.system_prompt" @click="submitCreate">创建 v1</el-button>
      </template>
    </el-dialog>
  </section>
</template>
