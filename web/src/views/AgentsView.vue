<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useRoute, useRouter } from 'vue-router'

import {
  cloneAgent, createAgent, diffAgentVersions, getAgentCatalog, listAgentCatalog,
  listAgentCatalogVersions, publishAgentVersion, rollbackAgentVersion, setAgentEnabled,
  testAgentMCP, trialAgent,
  type AgentCatalogItem, type AgentConfigInput, type AgentDetail, type AgentDiff,
  type AgentKind, type AgentTrialResult, type AgentVersionInfo,
} from '@/api/agents'
import { listAgentSessions } from '@/api/caseDesigner'
import { listEvaluationRuns, listEvaluationSets, type EvalRun, type EvalSet } from '@/api/evaluations'
import { errorMessage } from '@/api/http'
import { useProjectsStore } from '@/stores/projects'

const route = useRoute()
const router = useRouter()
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
const activeTab = ref('overview')
const editorVisible = ref(false)
const editorMode = ref<'create' | 'version'>('create')
const submitting = ref(false)
const trial = ref<AgentTrialResult | null>(null)
const mcpResult = ref('')
const recentSessions = ref<Array<Record<string, unknown>>>([])
const evaluationSets = ref<EvalSet[]>([])
const evaluationRuns = ref<EvalRun[]>([])
const fromVersion = ref(1)
const toVersion = ref(1)

const kinds: Array<{ value: AgentKind; label: string }> = [
  { value: 'requirement_analyst', label: '需求分析' }, { value: 'test_designer', label: '测试设计' },
  { value: 'data_builder', label: '数据构造' }, { value: 'code_reviewer', label: '代码审查' }, { value: 'custom', label: '自定义' },
]
const form = reactive({
  name: '', kind: 'custom' as AgentKind, description: '', system_prompt: '', model_id: '',
  context_tokens: 32000, max_steps: 10, max_input_tokens: 12000, max_output_tokens: 2000,
  policies: 'get_case=allow', skill_ids: '', document_ids: '', top_k: 4, mcp: '',
})
const selectedMetrics = computed(() => agents.value.find((item) => item.id === selected.value?.id) ?? selected.value)
const agentEvalRuns = computed(() => evaluationRuns.value.filter((run) => String(run.agent_id ?? '') === selected.value?.id))
const toolPolicies = computed(() => Object.entries(detail.value?.version.tool_policies ?? {}))
const skillIDs = computed(() => detail.value?.version.skill_ids ?? [])
const knowledgeIDs = computed(() => detail.value?.version.rag.document_ids ?? [])
const trendPoints = computed(() => selectedMetrics.value?.trend ?? [])
const maxTrend = computed(() => Math.max(1, ...trendPoints.value.map((point) => point.runs)))
const rubric = [
  { name: '功能完成度', weight: 35 }, { name: '软件工程', weight: 25 },
  { name: '测试设计', weight: 25 }, { name: '上下文理解', weight: 15 },
]

function kindLabel(agent: AgentCatalogItem): string { return kinds.find((item) => item.value === agent.kind)?.label ?? '通用 Agent' }
function initials(name: string): string { return name.replace(/[^\w\u4e00-\u9fa5]/g, '').slice(0, 2).toUpperCase() || 'AG' }
function scoreText(score?: number | null): string { return score === null || score === undefined ? '—' : String(score) }
function parseIDs(value: string): string[] { return value.split(/[\n,]/).map((item) => item.trim()).filter(Boolean) }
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
    name: form.name.trim(), kind: form.kind, description: form.description.trim(), system_prompt: form.system_prompt, model_id: form.model_id.trim(),
    context_tokens: form.context_tokens, max_steps: form.max_steps, max_input_tokens: form.max_input_tokens, max_output_tokens: form.max_output_tokens,
    tool_policies: parsePolicies(form.policies), skill_ids: parseIDs(form.skill_ids),
    rag: { top_k: form.top_k, document_ids: parseIDs(form.document_ids) }, mcp: parseMCP(form.mcp),
  }
}
function fillForm(value?: AgentDetail): void {
  const version = value?.version
  form.name = value?.agent.name ?? ''; form.kind = value?.agent.kind ?? 'custom'; form.description = value?.agent.description ?? ''
  form.system_prompt = version?.system_prompt ?? ''; form.model_id = version?.model_id ?? ''
  form.context_tokens = version?.context_tokens ?? 32000; form.max_steps = version?.max_steps ?? 10
  form.max_input_tokens = version?.max_input_tokens ?? 12000; form.max_output_tokens = version?.max_output_tokens ?? 2000
  form.policies = Object.entries(version?.tool_policies ?? { get_case: 'allow' }).map(([key, policy]) => `${key}=${policy}`).join('\n')
  form.skill_ids = (version?.skill_ids ?? []).join(','); form.document_ids = (version?.rag.document_ids ?? []).join(',')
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
  detail.value = current; selected.value = current.agent; versions.value = history
  fromVersion.value = history.at(-1)?.version ?? current.version.version
  toVersion.value = history[0]?.version ?? current.version.version
  diff.value = history.length >= 2 ? await diffAgentVersions(agentId, fromVersion.value, toVersion.value) : null
  if (!projectId.value) return
  const [sessionResult, setsResult] = await Promise.allSettled([
    listAgentSessions(projectId.value, { limit: 30 }), listEvaluationSets(projectId.value),
  ])
  recentSessions.value = sessionResult.status === 'fulfilled'
    ? sessionResult.value.items.filter((item) => String((item as { agent_id?: unknown }).agent_id ?? '') === agentId).slice(0, 6) as Array<Record<string, unknown>> : []
  evaluationSets.value = setsResult.status === 'fulfilled' ? setsResult.value : []
  evaluationRuns.value = setsResult.status === 'fulfilled'
    ? (await Promise.all(evaluationSets.value.slice(0, 8).map(async (set) => listEvaluationRuns(set.id).catch(() => [])))).flat()
    : []
}
async function selectAgent(row: AgentCatalogItem): Promise<void> { try { await loadDetail(row.id) } catch (err) { ElMessage.error(errorMessage(err)) } }
async function loadDiff(): Promise<void> {
  if (!selected.value || fromVersion.value === toVersion.value) { diff.value = null; return }
  try { diff.value = await diffAgentVersions(selected.value.id, fromVersion.value, toVersion.value) } catch (err) { ElMessage.error(errorMessage(err)) }
}
function openCreate(): void { editorMode.value = 'create'; fillForm(); editorVisible.value = true; trial.value = null }
function openVersion(): void { if (!detail.value) return; editorMode.value = 'version'; fillForm(detail.value); editorVisible.value = true; trial.value = null }
async function submitEditor(): Promise<void> {
  if (submitting.value) return
  submitting.value = true
  try {
    const result = editorMode.value === 'create' ? await createAgent(projectId.value, configInput()) : await publishAgentVersion(selected.value!.id, configInput())
    ElMessage.success(editorMode.value === 'create' ? 'Agent 已创建（v1）' : `已发布 v${result.version.version}`)
    editorVisible.value = false; await loadAgents(result.agent.id)
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { submitting.value = false }
}
async function runTrial(): Promise<void> {
  try { trial.value = await trialAgent(projectId.value, configInput()); ElMessage.success('试运行完成，未写入数据库') } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function cloneSelected(): Promise<void> {
  if (!selected.value) return
  try { const result = await cloneAgent(selected.value.id, { name: `${selected.value.name} 副本` }); ElMessage.success('克隆成功，副本默认为启用'); await loadAgents(result.agent.id) } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function rollbackSelected(): Promise<void> {
  if (!selected.value || versions.value.length < 2) return
  const source = versions.value[1].version
  try { const result = await rollbackAgentVersion(selected.value.id, { version: source }); ElMessage.success(`已从 v${source} 追加回滚版本 v${result.version.version}`); await loadAgents(result.agent.id) } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function toggleSelected(): Promise<void> {
  if (!selected.value) return
  try { await setAgentEnabled(selected.value.id, { enabled: !selected.value.enabled }); await loadAgents(selected.value.id) } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function checkMCP(): Promise<void> {
  if (!selected.value || !detail.value?.version.mcp[0]) return
  try { const result = await testAgentMCP(selected.value.id, { endpoint: detail.value.version.mcp[0].endpoint }); mcpResult.value = `${result.endpoint}：${result.reachable ? '可达' : '不可达'}${result.status_code ? `（HTTP ${result.status_code}）` : ''}` } catch (err) { mcpResult.value = errorMessage(err) }
}
function showVersion(row: Record<string, unknown>): void { if (selected.value) void loadDetail(selected.value.id, Number(row.version)).catch((err: unknown) => ElMessage.error(errorMessage(err))) }
function startSession(agent: AgentCatalogItem): void {
  void router.push({ name: 'agent-session-new', params: { projectId: projectId.value }, query: { agent_id: agent.id, create: '1' } })
}
async function removeSkill(skillID: string | number): Promise<void> {
  if (!detail.value || !canWrite.value) return
  fillForm(detail.value)
  form.skill_ids = skillIDs.value.filter((id) => String(id) !== String(skillID)).join(',')
  await submitEditor()
}
async function togglePolicy(tool: string, policy: string): Promise<void> {
  if (!detail.value || !canWrite.value) return
  fillForm(detail.value)
  const policies = parsePolicies(form.policies); policies[tool] = policy === 'allow' ? 'ask' : 'allow'
  form.policies = Object.entries(policies).map(([name, value]) => `${name}=${value}`).join('\n')
  await submitEditor()
}
onMounted(() => void loadAgents())
</script>

<template>
  <div class="agents-page">
    <header class="page-head">
      <div><h1>测试 Agents</h1><p>专属测试能力 · 版本不可变 · 从卡片直接发起持久测试会话</p></div>
      <div class="actions"><el-input v-model="query" placeholder="搜索名称或描述" clearable @keyup.enter="loadAgents()" /><el-button @click="loadAgents()">搜索</el-button><el-button v-if="canWrite" type="primary" data-test="create-agent" @click="openCreate">新建 Agent</el-button></div>
    </header>
    <section v-loading="loading" class="agent-card-grid">
      <el-empty v-if="!agents.length && !loading" description="暂无 Agent 模板" />
      <article v-for="agent in agents" :key="agent.id" class="agent-card" :class="{ active: selected?.id === agent.id }" @click="selectAgent(agent)">
        <div class="agent-card__head"><span class="agent-avatar">{{ initials(agent.name) }}</span><div class="agent-card__title"><strong>{{ agent.name }}</strong><span>{{ kindLabel(agent) }} · {{ agent.model_name || '未配置模型' }}</span></div><el-tag size="small">v{{ agent.current_version }}</el-tag></div>
        <p class="agent-description">{{ agent.description || kindLabel(agent) }}</p><code :data-agent-id="agent.id">{{ agent.id }}</code>
        <div class="agent-metrics"><div><b>{{ scoreText(agent.score) }}</b><span>评测分</span></div><div><b>{{ agent.runs_total ?? 0 }}</b><span>累计运行</span></div><div><b>{{ agent.runs_7d ?? 0 }}</b><span>近 7 天</span></div></div>
        <div class="agent-card__foot"><span>{{ agent.tool_count ?? 0 }} 工具 · {{ agent.skill_count ?? 0 }} Skills</span><el-tag :type="agent.enabled ? 'success' : 'info'" size="small">{{ agent.enabled ? '启用' : '停用' }}</el-tag></div>
        <div class="agent-card__actions"><el-button size="small" type="primary" data-test="start-agent-session" @click.stop="startSession(agent)">发起会话</el-button><el-button size="small" @click.stop="selectAgent(agent)">详情</el-button></div>
      </article>
    </section>

    <section v-if="detail" class="agent-detail card">
      <div class="detail-head"><div class="agent-card__head"><span class="agent-avatar">{{ initials(detail.agent.name) }}</span><div><h2>{{ detail.agent.name }}</h2><code>{{ detail.agent.id }}</code><p>正在查看 v{{ detail.version.version }} · 历史版本只读</p></div></div><div class="actions"><el-button type="primary" @click="startSession(detail.agent)">发起会话</el-button><el-button data-test="clone-agent" @click="cloneSelected">克隆</el-button><el-button data-test="rollback-agent" @click="rollbackSelected">回滚为新版本</el-button><el-button data-test="toggle-agent" @click="toggleSelected">{{ detail.agent.enabled ? '停用' : '启用' }}</el-button><el-button v-if="canWrite" type="primary" @click="openVersion">编辑并发布新版本</el-button></div></div>
      <el-tabs v-model="activeTab" class="agent-tabs">
        <el-tab-pane label="概览" name="overview">
          <div class="detail-kpis"><div><span>评测分</span><strong>{{ scoreText(selectedMetrics?.score) }}</strong></div><div><span>累计运行</span><strong>{{ selectedMetrics?.runs_total ?? 0 }}</strong></div><div><span>近 7 天</span><strong>{{ selectedMetrics?.runs_7d ?? 0 }}</strong></div></div>
          <div class="overview-grid"><section><h3>评测分趋势</h3><div class="agent-trend"><div v-for="point in trendPoints" :key="point.date" class="trend-column"><span>{{ point.runs }}</span><i :style="{ height: `${Math.max(4, point.runs / maxTrend * 96)}px` }"></i><small>{{ point.date.slice(5) }}</small></div><el-empty v-if="!trendPoints.length" description="暂无运行趋势" /></div></section><section><h3>权限 / 知识</h3><p>{{ toolPolicies.length }} 项工具策略 · {{ skillIDs.length }} Skills · {{ knowledgeIDs.length }} 知识文档</p><div class="chip-row"><el-tag v-for="id in skillIDs" :key="id">Skill {{ id }}</el-tag></div></section></div>
          <section class="recent-sessions"><h3>最近会话</h3><a v-for="item in recentSessions" :key="String(item.id)" :href="`/projects/${projectId}/agent-sessions/${item.id}`"><span>{{ item.name || item.title || item.id }}</span><small>{{ item.status }} · {{ item.message_count ?? 0 }} 消息</small></a><el-empty v-if="!recentSessions.length" description="暂无会话" /></section>
        </el-tab-pane>
        <el-tab-pane label="配置" name="config">
          <el-descriptions :column="2" border><el-descriptions-item label="模型">{{ detail.version.model_id }}</el-descriptions-item><el-descriptions-item label="上下文 / 步数">{{ detail.version.context_tokens }} / {{ detail.version.max_steps }}</el-descriptions-item><el-descriptions-item label="System Prompt"><pre class="prompt-preview">{{ detail.version.system_prompt }}</pre></el-descriptions-item><el-descriptions-item label="RAG 知识库">top_k={{ detail.version.rag.top_k }}；文档 {{ knowledgeIDs.join(', ') || '未挂载' }}</el-descriptions-item><el-descriptions-item label="MCP">{{ detail.version.mcp.map((item) => item.name).join(', ') || '未配置' }}</el-descriptions-item></el-descriptions>
          <h3>工具权限 <small>allow 自动执行 / ask 需要审批</small></h3><table class="permission-table"><tbody><tr v-for="[tool, policy] in toolPolicies" :key="tool"><td><code>{{ tool }}</code></td><td>{{ policy }}</td><td><el-switch :model-value="policy === 'allow'" inline-prompt active-text="allow" inactive-text="ask" @change="togglePolicy(tool, policy)" /></td></tr></tbody></table>
          <h3>Skills <small>在编辑表单中挂载新 ID，移除会发布新版本</small></h3><div class="chip-row"><el-tag v-for="id in skillIDs" :key="id" closable @close="removeSkill(id)">Skill {{ id }}</el-tag></div>
          <el-button size="small" @click="checkMCP">测试首个 MCP</el-button><span v-if="mcpResult" class="mcp-result">{{ mcpResult }}</span>
        </el-tab-pane>
        <el-tab-pane label="版本" name="versions">
          <el-table :data="versions"><el-table-column prop="version" label="版本"><template #default="{ row }"><button class="link" @click="showVersion(row)">v{{ row.version }}</button></template></el-table-column><el-table-column prop="model_id" label="模型" /><el-table-column prop="note" label="说明" /><el-table-column prop="created_at" label="创建时间" /></el-table>
          <div class="diff-toolbar"><el-select v-model="fromVersion" @change="loadDiff"><el-option v-for="item in versions" :key="item.version" :label="`v${item.version}`" :value="item.version" /></el-select><span>对比</span><el-select v-model="toVersion" @change="loadDiff"><el-option v-for="item in versions" :key="item.version" :label="`v${item.version}`" :value="item.version" /></el-select></div>
          <p class="diff-fields">{{ diff?.changed_fields?.join('、') || '无字段变化' }}</p><pre class="prompt-diff">{{ diff?.unified_diff || '请选择两个版本查看 prompt diff' }}</pre>
        </el-tab-pane>
        <el-tab-pane label="评测" name="evaluation">
          <div class="evaluation-layout"><section><h3>四维 Rubric</h3><div v-for="item in rubric" :key="item.name" class="rubric-row"><span>{{ item.name }}</span><b>{{ item.weight }}</b></div><p class="muted">合计 100 · 真实分数只来自评测运行</p></section><section><h3>评测任务</h3><div v-for="run in agentEvalRuns" :key="run.id" class="eval-run"><span>{{ evaluationSets.find((set) => String(set.id) === String(run.eval_set_id))?.name || run.eval_set_id }}</span><code>{{ run.id }}</code><b>{{ scoreText(run.score) }}</b><el-tag size="small">{{ run.status }}</el-tag></div><el-empty v-if="!agentEvalRuns.length" description="暂无评测运行" /></section></div>
        </el-tab-pane>
      </el-tabs>
    </section>

    <el-dialog v-model="editorVisible" :title="editorMode === 'create' ? '新建 Agent（生成不可变 v1）' : '编辑配置（保存为新版本）'" width="780px">
      <el-form label-position="top"><div class="form-grid"><el-form-item label="名称"><el-input v-model="form.name" /></el-form-item><el-form-item label="类型"><el-select v-model="form.kind"><el-option v-for="item in kinds" :key="item.value" :label="item.label" :value="item.value" /></el-select></el-form-item></div><el-form-item label="描述"><el-input v-model="form.description" /></el-form-item><el-form-item label="System Prompt"><el-input v-model="form.system_prompt" type="textarea" :rows="7" /></el-form-item><div class="form-grid"><el-form-item label="模型 ID"><el-input v-model="form.model_id" /></el-form-item><el-form-item label="上下文 tokens"><el-input-number v-model="form.context_tokens" :min="1" /></el-form-item><el-form-item label="最大步数"><el-input-number v-model="form.max_steps" :min="1" /></el-form-item><el-form-item label="最大输入 tokens"><el-input-number v-model="form.max_input_tokens" :min="1" /></el-form-item><el-form-item label="最大输出 tokens"><el-input-number v-model="form.max_output_tokens" :min="1" /></el-form-item><el-form-item label="RAG top_k"><el-input-number v-model="form.top_k" :min="1" /></el-form-item></div><el-form-item label="工具权限（每行 tool=allow/ask/deny）"><el-input v-model="form.policies" type="textarea" :rows="4" /></el-form-item><el-form-item label="Skills（稳定 ID，逗号分隔）"><el-input v-model="form.skill_ids" /></el-form-item><el-form-item label="知识文档 ID（逗号分隔）"><el-input v-model="form.document_ids" /></el-form-item><el-form-item label="MCP（name|endpoint|transport|vault_ref）"><el-input v-model="form.mcp" type="textarea" :rows="3" /></el-form-item></el-form>
      <el-alert v-if="trial" type="info" :closable="false" title="试运行（不写库）" :description="`预计输入 ${trial.usage.estimated_input_tokens} / 输出上限 ${trial.usage.estimated_output_tokens} tokens；预算 ${trial.budget}；${trial.warnings.join('；') || '无告警'}`" />
      <template #footer><el-button data-test="run-trial" @click="runTrial">试运行（不写库）</el-button><el-button @click="editorVisible = false">取消</el-button><el-button type="primary" :loading="submitting" @click="submitEditor">{{ editorMode === 'create' ? '创建 v1' : '发布新版本' }}</el-button></template>
    </el-dialog>
  </div>
</template>

<style scoped>
.agents-page{display:grid;gap:20px;color:#202436}.page-head,.detail-head,.actions,.agent-card__head,.agent-card__foot,.agent-card__actions,.diff-toolbar{display:flex;align-items:center;gap:10px}.page-head,.detail-head{justify-content:space-between;align-items:flex-start}.page-head h1{font-size:22px;margin:0 0 6px}.page-head p,.detail-head p{margin:0;color:#7a8199;font-size:13px}.agent-card-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:16px}.agent-card,.card{background:#fff;border:1px solid #e8eaf3;border-radius:14px;padding:18px;box-shadow:0 2px 8px rgba(32,36,54,.03)}.agent-card{cursor:pointer;transition:border-color .18s,transform .18s}.agent-card:hover,.agent-card.active{border-color:#5566e5;transform:translateY(-1px)}.agent-card__head{align-items:flex-start}.agent-avatar{display:grid;place-items:center;flex:0 0 42px;height:42px;border-radius:12px;background:#eef0ff;color:#5566e5;font-weight:700}.agent-card__title{display:grid;gap:3px;flex:1;min-width:0}.agent-card__title strong{font-size:16px}.agent-card__title span{font-size:12px;color:#7a8199}.agent-description{height:38px;overflow:hidden;color:#646b80;font-size:13px}.agent-card code{font-size:11px;color:#9298aa}.agent-metrics,.detail-kpis{display:grid;grid-template-columns:repeat(3,1fr);gap:8px;margin:16px 0}.agent-metrics div,.detail-kpis div{display:grid;gap:4px;padding:10px;border-radius:10px;background:#f7f8fc}.agent-metrics b{font-size:18px}.agent-metrics span,.detail-kpis span{font-size:11px;color:#8a90a3}.agent-card__foot,.agent-card__actions{justify-content:space-between;font-size:12px;color:#7a8199}.agent-card__actions{justify-content:flex-end;margin-top:14px}.agent-detail{padding:22px}.agent-detail h2{margin:0;font-size:20px}.agent-tabs{margin-top:18px}.detail-kpis strong{font-size:24px;color:#5566e5}.overview-grid,.evaluation-layout{display:grid;grid-template-columns:1.2fr 1fr;gap:20px}.agent-trend{display:flex;align-items:flex-end;gap:12px;height:140px;padding:12px;background:#f7f8fc;border-radius:12px}.trend-column{display:flex;flex:1;flex-direction:column;align-items:center;justify-content:flex-end;gap:4px;height:100%}.trend-column i{display:block;width:20px;border-radius:5px 5px 0 0;background:#5566e5}.trend-column span,.trend-column small{font-size:11px;color:#7a8199}.recent-sessions{display:grid;gap:8px;margin-top:20px}.recent-sessions a{display:flex;justify-content:space-between;padding:10px 12px;border-radius:9px;background:#f7f8fc;color:#343a50;text-decoration:none}.recent-sessions small{color:#8a90a3}.prompt-preview,.prompt-diff{white-space:pre-wrap;max-height:360px;overflow:auto}.permission-table{width:100%;border-collapse:collapse}.permission-table td{padding:10px;border-bottom:1px solid #edf0f6}.chip-row{display:flex;flex-wrap:wrap;gap:8px;margin:10px 0 16px}.mcp-result{margin-left:10px;color:#646b80}.diff-toolbar{margin:16px 0}.diff-fields{color:#5566e5}.prompt-diff{padding:16px;border-radius:10px;background:#171b2e;color:#dce2f5;font-size:12px}.rubric-row,.eval-run{display:grid;grid-template-columns:1fr auto;gap:10px;padding:10px 0;border-bottom:1px solid #edf0f6}.eval-run{grid-template-columns:1fr auto auto auto;align-items:center}.muted,.agent-detail h3 small{font-size:12px;color:#8a90a3}.form-grid{display:grid;grid-template-columns:1fr 1fr;gap:12px}.link{border:0;background:none;color:#5566e5;cursor:pointer}@media(max-width:1100px){.agent-card-grid{grid-template-columns:repeat(2,minmax(0,1fr))}.detail-head{display:grid}}@media(max-width:720px){.agent-card-grid,.overview-grid,.evaluation-layout{grid-template-columns:1fr}.page-head{display:grid}}
</style>
