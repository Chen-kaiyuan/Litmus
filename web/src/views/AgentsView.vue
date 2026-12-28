<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useRoute } from 'vue-router'

import {
  cloneAgent, createAgent, diffAgentVersions, getAgentCatalog, listAgentCatalog,
  listAgentCatalogVersions, publishAgentVersion, rollbackAgentVersion, setAgentEnabled,
  testAgentMCP, trialAgent,
  type AgentCatalogItem, type AgentConfigInput, type AgentDetail, type AgentDiff,
  type AgentKind, type AgentTrialResult, type AgentVersionInfo,
} from '@/api/agents'
import { errorMessage } from '@/api/http'
import { useProjectsStore } from '@/stores/projects'

// Agent 模板管理：所有写操作只追加 AgentVersion；页面不提供原地修改历史版本。
// ID 全链路使用字符串，避免 JavaScript 丢失后端 int64 精度。
const route = useRoute()
const projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? projects.current?.id ?? ''))
const canWrite = computed(() => projects.canWriteCases)

const loading = ref(false)
const agents = ref<AgentCatalogItem[]>([])
const query = ref('')
const selected = ref<AgentCatalogItem | null>(null)
const detail = ref<AgentDetail | null>(null)
const versions = ref<AgentVersionInfo[]>([])
const diff = ref<AgentDiff | null>(null)
const activeTab = ref('config')
const editorVisible = ref(false)
const editorMode = ref<'create' | 'version'>('create')
const submitting = ref(false)
const trial = ref<AgentTrialResult | null>(null)
const mcpResult = ref('')

const kinds: Array<{ value: AgentKind; label: string }> = [
  { value: 'requirement_analyst', label: '需求分析' },
  { value: 'test_designer', label: '测试设计' },
  { value: 'data_builder', label: '数据构造' },
  { value: 'code_reviewer', label: '代码审查' },
  { value: 'custom', label: '自定义' },
]
const form = reactive({
  name: '', kind: 'custom' as AgentKind, description: '', system_prompt: '', model_id: '',
  context_tokens: 32000, max_steps: 10, max_input_tokens: 12000, max_output_tokens: 2000,
  policies: 'get_case=allow', skill_ids: '', document_ids: '', top_k: 4, mcp: '',
})

function parseIDs(value: string): string[] {
  return value.split(/[\n,]/).map((item) => item.trim()).filter(Boolean)
}
function parsePolicies(value: string): Record<string, 'allow' | 'deny' | 'ask'> {
  const result: Record<string, 'allow' | 'deny' | 'ask'> = {}
  for (const line of value.split('\n')) {
    const [name, policy] = line.split('=').map((item) => item.trim())
    if (name && (policy === 'allow' || policy === 'deny' || policy === 'ask')) result[name] = policy
  }
  return result
}
function parseMCP(value: string) {
  return value.split('\n').map((line) => line.trim()).filter(Boolean).map((line) => {
    const [name, endpoint, transport = 'http', vault_ref = ''] = line.split('|').map((item) => item.trim())
    return { name, endpoint, transport, ...(vault_ref ? { vault_ref } : {}) }
  })
}
function configInput(): AgentConfigInput {
  return {
    name: form.name.trim(), kind: form.kind, description: form.description.trim(),
    system_prompt: form.system_prompt, model_id: form.model_id.trim(),
    context_tokens: form.context_tokens, max_steps: form.max_steps,
    max_input_tokens: form.max_input_tokens, max_output_tokens: form.max_output_tokens,
    tool_policies: parsePolicies(form.policies), skill_ids: parseIDs(form.skill_ids),
    rag: { top_k: form.top_k, document_ids: parseIDs(form.document_ids) }, mcp: parseMCP(form.mcp),
  }
}
function fillForm(value?: AgentDetail): void {
  const version = value?.version
  form.name = value?.agent.name ?? ''
  form.kind = value?.agent.kind ?? 'custom'
  form.description = value?.agent.description ?? ''
  form.system_prompt = version?.system_prompt ?? ''
  form.model_id = version?.model_id ?? ''
  form.context_tokens = version?.context_tokens ?? 32000
  form.max_steps = version?.max_steps ?? 10
  form.max_input_tokens = version?.max_input_tokens ?? 12000
  form.max_output_tokens = version?.max_output_tokens ?? 2000
  form.policies = Object.entries(version?.tool_policies ?? { get_case: 'allow' }).map(([key, policy]) => `${key}=${policy}`).join('\n')
  form.skill_ids = (version?.skill_ids ?? []).join(',')
  form.document_ids = (version?.rag.document_ids ?? []).join(',')
  form.top_k = version?.rag.top_k ?? 4
  form.mcp = (version?.mcp ?? []).map((item) => `${item.name}|${item.endpoint}|${item.transport ?? 'http'}|${item.vault_ref ?? ''}`).join('\n')
}

async function loadAgents(selectID?: string): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try {
    agents.value = await listAgentCatalog(projectId.value, query.value)
    const target = agents.value.find((item) => item.id === (selectID ?? selected.value?.id)) ?? agents.value[0] ?? null
    selected.value = target
    if (target) await loadDetail(target.id)
    else { detail.value = null; versions.value = []; diff.value = null }
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { loading.value = false }
}
async function loadDetail(agentId: string, version?: number): Promise<void> {
  const [current, history] = await Promise.all([getAgentCatalog(agentId, version), listAgentCatalogVersions(agentId)])
  detail.value = current
  selected.value = current.agent
  versions.value = history
  if (history.length >= 2) diff.value = await diffAgentVersions(agentId, history[history.length - 1].version, history[0].version)
  else diff.value = null
}
async function selectAgent(row: AgentCatalogItem): Promise<void> {
  try { await loadDetail(row.id) } catch (err) { ElMessage.error(errorMessage(err)) }
}
function openCreate(): void { editorMode.value = 'create'; fillForm(); editorVisible.value = true; trial.value = null }
function openVersion(): void { if (!detail.value) return; editorMode.value = 'version'; fillForm(detail.value); editorVisible.value = true; trial.value = null }
async function submitEditor(): Promise<void> {
  if (submitting.value) return
  submitting.value = true
  try {
    const result = editorMode.value === 'create'
      ? await createAgent(projectId.value, configInput())
      : await publishAgentVersion(selected.value!.id, configInput())
    ElMessage.success(editorMode.value === 'create' ? 'Agent 已创建（v1）' : `已发布 v${result.version.version}`)
    editorVisible.value = false
    await loadAgents(result.agent.id)
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { submitting.value = false }
}
async function runTrial(): Promise<void> {
  try { trial.value = await trialAgent(projectId.value, configInput()); ElMessage.success('试运行完成，未写入数据库') }
  catch (err) { ElMessage.error(errorMessage(err)) }
}
async function cloneSelected(): Promise<void> {
  if (!selected.value) return
  try {
    const result = await cloneAgent(selected.value.id, { name: `${selected.value.name} 副本` })
    ElMessage.success('克隆成功，副本默认为启用')
    await loadAgents(result.agent.id)
  } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function rollbackSelected(): Promise<void> {
  if (!selected.value || versions.value.length < 2) return
  const source = versions.value[1].version
  try {
    const result = await rollbackAgentVersion(selected.value.id, { version: source })
    ElMessage.success(`已从 v${source} 追加回滚版本 v${result.version.version}`)
    await loadAgents(result.agent.id)
  } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function toggleSelected(): Promise<void> {
  if (!selected.value) return
  try { await setAgentEnabled(selected.value.id, { enabled: !selected.value.enabled }); await loadAgents(selected.value.id) }
  catch (err) { ElMessage.error(errorMessage(err)) }
}
async function checkMCP(): Promise<void> {
  if (!selected.value || !detail.value?.version.mcp[0]) return
  try {
    const result = await testAgentMCP(selected.value.id, { endpoint: detail.value.version.mcp[0].endpoint })
    mcpResult.value = `${result.endpoint}：${result.reachable ? '可达' : '不可达'}${result.status_code ? `（HTTP ${result.status_code}）` : ''}`
  } catch (err) { mcpResult.value = errorMessage(err) }
}
function showVersion(row: Record<string, unknown>): void {
  if (!selected.value) return
  void loadDetail(selected.value.id, Number(row.version)).catch((err: unknown) => ElMessage.error(errorMessage(err)))
}
onMounted(() => void loadAgents())
</script>

<template>
  <div class="agents-page">
    <el-card>
      <div class="page-head">
        <div><h2>Agent 管理</h2><p>五类 Agent 模板 · 版本不可变 · 新会话使用当前版本与 Skill 挂载快照</p></div>
        <div class="actions">
          <el-input v-model="query" placeholder="搜索名称或描述" clearable @keyup.enter="loadAgents()" />
          <el-button @click="loadAgents()">搜索</el-button>
          <el-button v-if="canWrite" type="primary" data-test="create-agent" @click="openCreate">新建 Agent</el-button>
        </div>
      </div>
      <div class="catalog-layout" v-loading="loading">
        <section class="catalog-list">
          <el-empty v-if="!agents.length && !loading" description="暂无 Agent 模板" />
          <article v-for="agent in agents" :key="agent.id" class="agent-card" :class="{ active: selected?.id === agent.id }" @click="selectAgent(agent)">
            <div class="agent-title"><strong>{{ agent.name }}</strong><el-tag :type="agent.enabled ? 'success' : 'info'">{{ agent.enabled ? '启用' : '停用' }}</el-tag></div>
            <p>{{ agent.description || kinds.find((item) => item.value === agent.kind)?.label }}</p>
            <code :data-agent-id="agent.id">{{ agent.id }}</code><span> · 当前 v{{ agent.current_version }}</span>
          </article>
        </section>
        <section v-if="detail" class="agent-detail">
          <div class="detail-head">
            <div><h3>{{ detail.agent.name }}</h3><code>{{ detail.agent.id }}</code><p>正在查看 v{{ detail.version.version }}；历史版本只读</p></div>
            <div v-if="canWrite" class="actions">
              <el-button data-test="clone-agent" @click="cloneSelected">克隆</el-button>
              <el-button data-test="rollback-agent" :disabled="versions.length < 2" @click="rollbackSelected">回滚为新版本</el-button>
              <el-button @click="openVersion">编辑并发布 v{{ detail.agent.current_version + 1 }}</el-button>
              <el-button @click="toggleSelected">{{ detail.agent.enabled ? '停用' : '启用' }}</el-button>
            </div>
          </div>
          <el-tabs v-model="activeTab">
            <el-tab-pane label="结构化配置" name="config">
              <el-descriptions :column="2" border>
                <el-descriptions-item label="模型">{{ detail.version.model_id }}</el-descriptions-item>
                <el-descriptions-item label="上下文">{{ detail.version.context_tokens }} tokens</el-descriptions-item>
                <el-descriptions-item label="步数">{{ detail.version.max_steps }}</el-descriptions-item>
                <el-descriptions-item label="输入/输出上限">{{ detail.version.max_input_tokens }} / {{ detail.version.max_output_tokens }}</el-descriptions-item>
              </el-descriptions>
              <h4>System Prompt</h4><pre class="prompt">{{ detail.version.system_prompt }}</pre>
              <h4>tool_policies（allow / deny / ask）</h4><pre>{{ JSON.stringify(detail.version.tool_policies, null, 2) }}</pre>
              <h4>Skill IDs</h4><p>{{ detail.version.skill_ids.join('、') || '未绑定 Skill' }}</p>
              <h4>RAG</h4><p>Top K={{ detail.version.rag.top_k }}；文档：{{ detail.version.rag.document_ids?.join('、') || '项目全部知识库' }}</p>
              <h4>MCP</h4>
              <div v-for="item in detail.version.mcp" :key="item.endpoint" class="mcp-row"><code>{{ item.name }}</code> {{ item.endpoint }} <span>凭证引用：{{ item.vault_ref || '无' }}</span></div>
              <el-button v-if="detail.version.mcp.length" @click="checkMCP">测试 MCP 连通性</el-button><span v-if="mcpResult">{{ mcpResult }}</span>
            </el-tab-pane>
            <el-tab-pane label="版本历史 / Diff" name="versions">
              <el-table :data="versions">
                <el-table-column prop="version" label="版本" />
                <el-table-column prop="created_at" label="创建时间" />
                <el-table-column label="操作"><template #default="{ row }"><el-button @click="showVersion(row)">查看 v{{ row.version }}</el-button></template></el-table-column>
              </el-table>
              <template v-if="diff"><h4>v{{ diff.from_version }} → v{{ diff.to_version }}：{{ diff.changed_fields.join('、') }}</h4><pre class="diff">{{ diff.unified_diff }}</pre></template>
            </el-tab-pane>
          </el-tabs>
        </section>
      </div>
    </el-card>

    <el-dialog v-model="editorVisible" :title="editorMode === 'create' ? '新建 Agent' : '发布不可变新版本'" width="760px" top="4vh">
      <el-form label-position="top">
        <div class="form-grid"><el-form-item label="名称"><el-input v-model="form.name" /></el-form-item><el-form-item label="类型"><el-select v-model="form.kind"><el-option v-for="kind in kinds" :key="kind.value" :value="kind.value" :label="kind.label" /></el-select></el-form-item></div>
        <el-form-item label="简述"><el-input v-model="form.description" /></el-form-item>
        <el-form-item label="System Prompt"><el-input v-model="form.system_prompt" type="textarea" :rows="6" /></el-form-item>
        <el-form-item label="模型 ID"><el-input v-model="form.model_id" placeholder="模型集成中的稳定 ID" /></el-form-item>
        <div class="form-grid four"><el-form-item label="上下文 tokens"><el-input-number v-model="form.context_tokens" :min="1" /></el-form-item><el-form-item label="最大步数"><el-input-number v-model="form.max_steps" :min="1" /></el-form-item><el-form-item label="最大输入 tokens"><el-input-number v-model="form.max_input_tokens" :min="1" /></el-form-item><el-form-item label="最大输出 tokens"><el-input-number v-model="form.max_output_tokens" :min="1" /></el-form-item></div>
        <el-form-item label="Tool Policies（每行 tool=allow/deny/ask）"><el-input v-model="form.policies" type="textarea" :rows="3" /></el-form-item>
        <div class="form-grid"><el-form-item label="Skill IDs（逗号分隔）"><el-input v-model="form.skill_ids" /></el-form-item><el-form-item label="RAG 文档 IDs（空=项目全部）"><el-input v-model="form.document_ids" /></el-form-item></div>
        <el-form-item label="RAG Top K"><el-input-number v-model="form.top_k" :min="1" :max="20" /></el-form-item>
        <el-form-item label="MCP（每行 name|endpoint|transport|vault_ref，禁止填写秘密）"><el-input v-model="form.mcp" type="textarea" :rows="3" /></el-form-item>
      </el-form>
      <el-alert v-if="trial" :type="trial.budget === 'insufficient' ? 'warning' : 'success'" :closable="false" title="试运行（不写库）" :description="`预计输入 ${trial.usage.estimated_input_tokens} / 输出上限 ${trial.usage.estimated_output_tokens} tokens；预算 ${trial.budget}；${trial.warnings.join('；')}`" />
      <template #footer><el-button data-test="run-trial" @click="runTrial">试运行（不写库）</el-button><el-button @click="editorVisible = false">取消</el-button><el-button type="primary" :loading="submitting" @click="submitEditor">{{ editorMode === 'create' ? '创建 v1' : '发布新版本' }}</el-button></template>
    </el-dialog>
  </div>
</template>

<style scoped>
.agents-page { padding: 20px; }.page-head,.detail-head,.actions,.agent-title { display:flex; gap:10px; align-items:center; justify-content:space-between; }.page-head h2,.detail-head h3 { margin:0 0 6px; }.page-head p,.detail-head p { margin:0;color:var(--el-text-color-secondary); }.catalog-layout { display:grid;grid-template-columns:minmax(260px,34%) 1fr;gap:20px;margin-top:20px; }.catalog-list { border-right:1px solid var(--el-border-color);padding-right:16px; }.agent-card { padding:14px;border:1px solid var(--el-border-color);border-radius:8px;margin-bottom:10px;cursor:pointer; }.agent-card.active { border-color:var(--el-color-primary);background:var(--el-color-primary-light-9); }.agent-card p { color:var(--el-text-color-secondary); }.agent-detail { min-width:0; }.prompt,.diff,pre { white-space:pre-wrap;word-break:break-word;background:var(--el-fill-color-light);padding:12px;border-radius:6px; }.mcp-row { margin:8px 0; }.form-grid { display:grid;grid-template-columns:1fr 1fr;gap:12px; }.form-grid.four { grid-template-columns:repeat(4,1fr); }code { word-break:break-all; }@media(max-width:1000px){.catalog-layout{grid-template-columns:1fr}.catalog-list{border-right:0}.form-grid.four{grid-template-columns:1fr 1fr}}
</style>
