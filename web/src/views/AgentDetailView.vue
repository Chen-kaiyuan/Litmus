<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'

import {
  cloneAgent, diffAgentVersions, getAgentCatalog, listAgentCatalog, listAgentCatalogVersions,
  publishAgentVersion, rollbackAgentVersion, setAgentEnabled, testAgentMCP,
  type AgentCatalogItem, type AgentConfigInput, type AgentDetail, type AgentDiff, type AgentVersionInfo,
} from '@/api/agents'
import { listAIModels } from '@/api/admin'
import { listAgentSessions } from '@/api/caseDesigner'
import { getEvaluationSet, listEvaluationRuns, listEvaluationSets, type EvalRun, type EvalRubricDimension, type EvalSet } from '@/api/evaluations'
import { listKnowledgeDocs } from '@/api/litmus'
import type { KnowledgeDocSummary } from '@/api/types'
import { listSkillMounts, listSkills, mountSkill, unmountSkill, type Skill, type SkillMount } from '@/api/skills'
import ProtoIcon from '@/components/ProtoIcon.vue'
import { useProjectsStore } from '@/stores/projects'

interface EditableAgentConfig extends AgentConfigInput { temperature: number }
interface SessionRow { id: string; agent_id?: string; title?: string; name?: string; status?: string; created_at?: string }
interface RubricRow extends EvalRubricDimension { setName: string }
interface EvaluationRow extends EvalRun { setName: string }

const route = useRoute()
const router = useRouter()
const projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId))
const agentId = computed(() => String(route.params.agentId))
const canWrite = computed(() => projects.canWriteCases)
const loading = ref(false)
const saving = ref(false)
const activeTab = ref<'ov' | 'cfg' | 'ver' | 'ev'>('ov')
const detail = ref<AgentDetail | null>(null)
const overview = ref<AgentCatalogItem | null>(null)
const versions = ref<AgentVersionInfo[]>([])
const skills = ref<Skill[]>([])
const mounts = ref<SkillMount[]>([])
const sessions = ref<SessionRow[]>([])
const models = ref<Array<{ id: string; name: string }>>([])
const documents = ref<KnowledgeDocSummary[]>([])
const evaluationSets = ref<EvalSet[]>([])
const rubricRows = ref<RubricRow[]>([])
const evaluationRuns = ref<EvaluationRow[]>([])
const skillPicker = ref(false)
const selectedSkillId = ref('')
const diffFrom = ref(1)
const diffTo = ref(2)
const diff = ref<AgentDiff | null>(null)
const mcpStatus = ref('')
const config = reactive<EditableAgentConfig>({
  name: '', kind: 'code_reviewer', description: '', system_prompt: '', model_id: '', temperature: 0.7,
  context_tokens: 16000, max_steps: 10, max_input_tokens: 12000, max_output_tokens: 4000,
  tool_policies: {}, skill_ids: [], rag: { top_k: 5, document_ids: [] }, mcp: [],
})

const kindLabels: Record<string, string> = { code_reviewer: '代码审查', test_designer: '测试设计', security: '安全审计', general: '通用', requirement_analyst: '需求分析', data_builder: '数据构建', custom: '自定义' }
const agent = computed(() => detail.value?.agent)
const mountedSkillIds = computed(() => mounts.value.filter((item) => item.agent_id === agentId.value).map((item) => item.skill_id))
const mountedSkills = computed(() => skills.value.filter((skill) => mountedSkillIds.value.includes(skill.id)))
const availableSkills = computed(() => skills.value.filter((skill) => !mountedSkillIds.value.includes(skill.id)))
const toolPolicies = computed(() => Object.entries(config.tool_policies))
const knowledge = computed(() => documents.value.filter((doc) => (config.rag.document_ids ?? []).map(String).includes(String(doc.id))))
const recentSessions = computed(() => sessions.value.filter((session) => session.agent_id === agentId.value).slice(0, 8))
const score = computed(() => overview.value?.score == null ? '—' : Number(overview.value.score).toFixed(1))
const scorePoints = computed(() => {
  const values = evaluationRuns.value.filter((run) => run.score != null).sort((a, b) => String(a.created_at).localeCompare(String(b.created_at))).map((run) => Number(run.score))
  if (!values.length) return ''
  const min = Math.min(...values)
  const range = (Math.max(...values) - min) || 1
  return values.map((value, index) => {
    const x = values.length === 1 ? 520 : (index / (values.length - 1)) * 520
    const y = 114 - ((value - min) / range) * 100
    return `${x.toFixed(1)},${y.toFixed(1)}`
  }).join(' ')
})
const diffLines = computed(() => (diff.value?.unified_diff ?? '').split('\n').filter((line) => line.length > 0))

function avatarText(name: string): string { return name.trim().slice(0, 2).toUpperCase() || 'AG' }
function formatDate(value?: string | null): string { return value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '—' }
function sessionTitle(session: SessionRow): string { return session.title || session.name || session.id }
function statusLabel(status?: string): string {
  return ({ succeeded: '已完成', running: '运行中', queued: '排队中', completed: '已完成', failed: '失败', requires_action: '待审批', waiting_approval: '待审批' } as Record<string, string>)[status ?? ''] ?? status ?? '—'
}
function statusClass(status?: string): string {
  if (status === 'succeeded' || status === 'completed') return 'g'
  if (status === 'failed') return 'r'
  if (status === 'running' || status === 'queued') return 'b'
  return 'o'
}
function weightPercent(weight: number): number { return Math.max(0, Math.min(100, weight <= 1 ? weight * 100 : weight)) }
function openSession(sessionId: string): void { void router.push(`/projects/${projectId.value}/agent-sessions/${sessionId}`) }
function startSession(): void {
  if (!agent.value?.enabled) { ElMessage.warning('Agent 已停用，请先启用'); return }
  void router.push({ name: 'agent-session-new', params: { projectId: projectId.value }, query: { agent_id: agentId.value, create: '1' } })
}
function resetConfig(value: AgentDetail): void {
  Object.assign(config, {
    name: value.agent.name, kind: value.agent.kind, description: value.agent.description ?? '',
    system_prompt: value.version.system_prompt, model_id: value.version.model_id,
    temperature: value.version.temperature ?? 0.7, context_tokens: value.version.context_tokens,
    max_steps: value.version.max_steps, max_input_tokens: value.version.max_input_tokens,
    max_output_tokens: value.version.max_output_tokens,
    tool_policies: { ...value.version.tool_policies }, skill_ids: [...value.version.skill_ids],
    rag: { ...value.version.rag, document_ids: [...(value.version.rag.document_ids ?? [])] },
    mcp: value.version.mcp.map((item) => ({ ...item })),
  })
}
async function load(): Promise<void> {
  loading.value = true
  try {
    const [agentDetail, catalog, versionList, skillList, mountList, sessionPage, modelList, docList, setList] = await Promise.all([
      getAgentCatalog(agentId.value), listAgentCatalog(projectId.value, '', true), listAgentCatalogVersions(agentId.value),
      listSkills(projectId.value), listSkillMounts(projectId.value), listAgentSessions(projectId.value, { limit: 100 }),
      listAIModels(), listKnowledgeDocs(projectId.value), listEvaluationSets(projectId.value),
    ])
    detail.value = agentDetail
    overview.value = catalog.find((item) => item.id === agentId.value) ?? agentDetail.agent
    versions.value = versionList
    skills.value = skillList
    mounts.value = mountList
    sessions.value = sessionPage.items as SessionRow[]
    models.value = modelList.map((model) => ({ id: String(model.id), name: model.display_name || model.model_id }))
    documents.value = docList
    resetConfig(agentDetail)
    const sortedVersions = [...versionList].sort((a, b) => a.version - b.version)
    diffFrom.value = sortedVersions.length > 1 ? sortedVersions[sortedVersions.length - 2].version : sortedVersions[0]?.version ?? 1
    diffTo.value = sortedVersions[sortedVersions.length - 1]?.version ?? 1
    evaluationSets.value = setList.filter((set) => set.agent_id === agentId.value)
    const evaluationData = await Promise.all(evaluationSets.value.map(async (set) => {
      const [setView, runs] = await Promise.all([getEvaluationSet(set.id), listEvaluationRuns(set.id)])
      return { set, dimensions: setView.rubric.dimensions ?? [], runs: runs.filter((run) => run.agent_id === agentId.value) }
    }))
    rubricRows.value = evaluationData.flatMap((item) => item.dimensions.map((dimension) => ({ ...dimension, setName: item.set.name })))
    evaluationRuns.value = evaluationData.flatMap((item) => item.runs.map((run) => ({ ...run, setName: item.set.name }))).sort((a, b) => String(b.created_at).localeCompare(String(a.created_at)))
    selectedSkillId.value = availableSkills.value[0]?.id ?? ''
  } finally { loading.value = false }
}
async function saveVersion(): Promise<void> {
  saving.value = true
  try {
    await publishAgentVersion(agentId.value, { ...config, skill_ids: mountedSkillIds.value, rag: { ...config.rag, document_ids: [...(config.rag.document_ids ?? [])] } })
    ElMessage.success('已保存为新版本')
    await load()
  } finally { saving.value = false }
}
function setToolPolicy(tool: string, event: Event): void { config.tool_policies[tool] = (event.target as HTMLInputElement).checked ? 'allow' : 'ask' }
function toggleDocument(documentId: string | number, event: Event): void {
  const checked = (event.target as HTMLInputElement).checked
  const ids = (config.rag.document_ids ?? []).map(String)
  config.rag.document_ids = checked ? Array.from(new Set([...ids, String(documentId)])) : ids.filter((id) => id !== String(documentId))
}
async function addSkill(): Promise<void> {
  if (!selectedSkillId.value) return
  await mountSkill(projectId.value, { agent_id: agentId.value, skill_id: selectedSkillId.value })
  skillPicker.value = false
  ElMessage.success('Skill 已挂载')
  await load()
}
async function removeSkill(skillId: string): Promise<void> {
  await unmountSkill(projectId.value, agentId.value, skillId)
  ElMessage.success('Skill 已移除')
  await load()
}
async function rollback(version: number): Promise<void> {
  await rollbackAgentVersion(agentId.value, { version })
  ElMessage.success(`已将 v${version} 配置追加为新版本`)
  await load()
}
async function compareVersions(): Promise<void> { diff.value = await diffAgentVersions(agentId.value, diffFrom.value, diffTo.value) }
function diffClass(line: string): string { return line.startsWith('+') ? 'add' : line.startsWith('-') ? 'del' : 'ctx' }
async function toggleEnabled(): Promise<void> {
  if (!agent.value) return
  await setAgentEnabled(agentId.value, { enabled: !agent.value.enabled })
  await load()
}
async function duplicateAgent(): Promise<void> {
  if (!agent.value) return
  const created = await cloneAgent(agentId.value, { name: `${agent.value.name} Copy` })
  if (created.agent?.id) await router.push({ name: 'project-agent-detail', params: { projectId: projectId.value, agentId: created.agent.id } })
}
async function checkMCP(endpoint: string): Promise<void> {
  const result = await testAgentMCP(agentId.value, { endpoint })
  mcpStatus.value = result.reachable ? `连接成功${result.status_code ? ` · HTTP ${result.status_code}` : ''}` : '连接失败'
}
onMounted(load)
</script>

<template>
  <section class="view" v-loading="loading" data-test="agent-detail-view">
    <button class="back" type="button" @click="router.push({ name: 'project-agents', params: { projectId } })"><ProtoIcon name="back" :size="14" /> 返回 Agents</button>
    <div v-if="agent" class="sess-h">
      <div class="av">{{ avatarText(agent.name) }}</div>
      <div style="flex:1;min-width:0">
        <div class="ti">{{ agent.name }}<span class="chip b">{{ kindLabels[agent.kind] ?? agent.kind }}</span><span class="chip">v{{ agent.current_version }}</span><span class="chip" :class="agent.enabled ? 'g' : ''">{{ agent.enabled ? '启用' : '停用' }}</span></div>
        <div class="meta"><span>{{ agent.description || '暂无描述' }}</span><span>模型 {{ overview?.model_name || config.model_id }}</span><span>更新于 {{ formatDate(agent.updated_at) }}</span></div>
      </div>
      <button class="btn p" type="button" data-test="start-agent-session" @click="startSession"><ProtoIcon name="send" :size="14" /> 发起会话</button>
      <button class="btn" type="button" :disabled="!canWrite" @click="duplicateAgent"><ProtoIcon name="copy" :size="14" /> 克隆</button>
      <button class="btn" type="button" :disabled="!canWrite" @click="toggleEnabled">{{ agent.enabled ? '停用' : '启用' }}</button>
    </div>

    <div class="tabs">
      <button class="tab" :class="{ on: activeTab === 'ov' }" type="button" data-test="tab-ov" @click="activeTab = 'ov'">概览</button>
      <button class="tab" :class="{ on: activeTab === 'cfg' }" type="button" data-test="tab-cfg" @click="activeTab = 'cfg'">配置</button>
      <button class="tab" :class="{ on: activeTab === 'ver' }" type="button" data-test="tab-ver" @click="activeTab = 'ver'">版本 <span class="num">{{ versions.length }}</span></button>
      <button class="tab" :class="{ on: activeTab === 'ev' }" type="button" data-test="tab-ev" @click="activeTab = 'ev'">评测</button>
    </div>

    <div v-show="activeTab === 'ov'">
      <div class="grid g3" style="margin-bottom:16px">
        <div class="kpi" data-test="agent-kpi"><div class="l">评测分</div><div class="v">{{ score }}<small>/ 100</small></div><div class="d up">{{ evaluationRuns.length }} 次真实评测</div><ProtoIcon class="ic" name="target" /></div>
        <div class="kpi" data-test="agent-kpi"><div class="l">累计运行</div><div class="v">{{ overview?.runs_total ?? 0 }}</div><div class="d">Agent Catalog 真实统计</div><ProtoIcon class="ic" name="zap" /></div>
        <div class="kpi" data-test="agent-kpi"><div class="l">近 7 天运行</div><div class="v">{{ overview?.runs_7d ?? 0 }}</div><div class="d">滚动 7 天</div><ProtoIcon class="ic" name="pulse" /></div>
      </div>
      <div class="grid g2" style="margin-bottom:16px">
        <div class="card"><div class="ch">评分趋势<span class="sp" /><span class="mut sm">{{ evaluationRuns.length }} 个评分点</span></div><div class="cb" data-test="score-trend">
          <svg v-if="scorePoints" viewBox="0 0 520 120" style="width:100%;height:170px" preserveAspectRatio="none"><polyline :points="scorePoints" fill="none" stroke="var(--p)" stroke-width="2" /></svg>
          <div v-else class="empty">完成评测后展示真实评分趋势</div>
        </div></div>
        <div class="card"><div class="ch">权限与知识</div><div class="cb">
          <div class="kvs" data-test="agent-permissions"><div v-for="[tool, policy] in toolPolicies" :key="tool" class="kvr"><span class="k mono">{{ tool }}</span><span class="chip" :class="policy === 'allow' ? 'g' : 'o'">{{ policy }}</span></div></div>
          <div class="kvs" data-test="agent-knowledge"><div v-for="doc in knowledge" :key="doc.id" class="kvr"><span class="k">{{ doc.title }}</span><span class="v">文档 #{{ doc.id }}</span></div><div v-if="!knowledge.length" class="empty">未挂载知识文档</div></div>
        </div></div>
      </div>
      <div class="card"><div class="ch">最近会话<span class="sp" /><span class="mut sm">{{ recentSessions.length }} 个</span></div><div class="cb" style="padding:0">
        <table class="tbl"><thead><tr><th>会话</th><th>状态</th><th>创建时间</th><th /></tr></thead><tbody>
          <tr v-for="session in recentSessions" :key="session.id" data-test="recent-session"><td>{{ sessionTitle(session) }}</td><td><span class="chip" :class="statusClass(session.status)">{{ statusLabel(session.status) }}</span></td><td>{{ formatDate(session.created_at) }}</td><td><button class="btn sm ghost" @click="openSession(session.id)">打开</button></td></tr>
          <tr v-if="!recentSessions.length"><td colspan="4" class="empty">暂无会话</td></tr>
        </tbody></table>
      </div></div>
    </div>

    <div v-show="activeTab === 'cfg'">
      <div class="cfg">
        <div>
          <div class="card" style="margin-bottom:16px"><div class="ch">模型与提示词</div><div class="cb">
            <label class="sm mut">模型</label><select v-model="config.model_id" class="tx" style="margin:6px 0 12px"><option v-for="model in models" :key="model.id" :value="String(model.id)">{{ model.name }}</option></select>
            <label class="sm mut">Temperature</label><input v-model.number="config.temperature" class="tx" type="number" min="0" max="2" step="0.1" style="margin:6px 0 12px">
            <label class="sm mut">System Prompt</label><textarea v-model="config.system_prompt" class="tx mono" rows="12" data-test="agent-prompt" style="margin-top:6px" />
            <button class="btn p" type="button" data-test="save-agent-version" :disabled="!canWrite || saving" style="margin-top:12px" @click="saveVersion"><ProtoIcon name="check" :size="14" /> 保存为新版本</button>
          </div></div>
          <div class="card"><div class="ch">Skills<span class="sp" /><button class="btn sm" data-test="open-skill-picker" :disabled="!canWrite" @click="skillPicker = true"><ProtoIcon name="plus" :size="12" /> 挂载</button></div><div class="cb">
            <div style="display:flex;gap:8px;flex-wrap:wrap"><span v-for="skill in mountedSkills" :key="skill.id" class="sk">{{ skill.name }} <span class="dim">v{{ skill.current_version }}</span><button class="x" data-test="unmount-skill" :disabled="!canWrite" @click="removeSkill(skill.id)">×</button></span></div>
            <div v-if="!mountedSkills.length" class="empty">尚未挂载 Skill</div>
          </div></div>
        </div>
        <div>
          <div class="card" style="margin-bottom:16px"><div class="ch">工具权限</div><div class="cb">
            <div v-for="[tool, policy] in toolPolicies" :key="tool" class="perm"><div class="ic"><ProtoIcon name="tool" :size="14" /><span class="mono">{{ tool }}</span><span class="chip" :class="policy === 'allow' ? 'g' : 'o'">{{ policy }}</span></div><label class="sw"><input type="checkbox" :checked="policy === 'allow'" :disabled="!canWrite" @change="setToolPolicy(tool, $event)"><span class="tr" /></label></div>
          </div></div>
          <div class="card" style="margin-bottom:16px"><div class="ch">知识库挂载</div><div class="cb">
            <label v-for="doc in documents" :key="doc.id" class="perm"><span>{{ doc.title }} <span class="dim mono">#{{ doc.id }}</span></span><input type="checkbox" :checked="(config.rag.document_ids ?? []).map(String).includes(String(doc.id))" :disabled="!canWrite" @change="toggleDocument(doc.id, $event)"></label>
            <label class="sm mut">Top K</label><input v-model.number="config.rag.top_k" class="tx" type="number" min="1" max="20" style="margin-top:6px">
          </div></div>
          <div class="card"><div class="ch">外部 MCP</div><div class="cb"><div v-for="server in config.mcp" :key="server.endpoint" class="perm"><div><b>{{ server.name }}</b><div class="dim mono">{{ server.endpoint }}</div></div><button class="btn sm" @click="checkMCP(server.endpoint)">测试</button></div><div v-if="mcpStatus" class="sm mut">{{ mcpStatus }}</div></div></div>
        </div>
      </div>
    </div>

    <div v-show="activeTab === 'ver'">
      <div class="card" style="margin-bottom:16px"><div class="ch">不可变版本历史</div><div class="cb" style="padding:0"><table class="tbl"><thead><tr><th>版本</th><th>创建人</th><th>创建时间</th><th>操作</th></tr></thead><tbody>
        <tr v-for="version in versions" :key="version.id" data-test="agent-version-row"><td><span class="chip" :class="version.version === agent?.current_version ? 'b' : ''">v{{ version.version }}</span><span v-if="version.version === agent?.current_version" class="chip g" style="margin-left:6px">当前</span></td><td>{{ version.created_by || '—' }}</td><td>{{ formatDate(version.created_at) }}</td><td><button class="btn sm" data-test="version-rollback" :disabled="!canWrite || version.version === agent?.current_version" @click="rollback(version.version)">另存为新版本</button></td></tr>
      </tbody></table></div></div>
      <div class="card"><div class="ch">双版本 Prompt / 配置 Diff</div><div class="cb">
        <div style="display:flex;gap:10px;align-items:center;margin-bottom:12px"><select v-model.number="diffFrom" class="tx" style="max-width:140px"><option v-for="version in versions" :key="version.id" :value="version.version">v{{ version.version }}</option></select><span>→</span><select v-model.number="diffTo" class="tx" style="max-width:140px"><option v-for="version in versions" :key="version.id" :value="version.version">v{{ version.version }}</option></select><button class="btn" data-test="compare-versions" @click="compareVersions">对比</button></div>
        <div v-if="diff" class="diff"><div v-for="(line, index) in diffLines" :key="index" class="l" :class="diffClass(line)"><span class="ln">{{ index + 1 }}</span><span>{{ line }}</span></div></div><div v-else class="empty">选择两个版本后点击对比</div>
      </div></div>
    </div>

    <div v-show="activeTab === 'ev'">
      <div class="grid g2">
        <div class="card"><div class="ch">Rubric 评分维度</div><div class="cb">
          <div v-for="row in rubricRows" :key="`${row.setName}-${row.key}`" data-test="rubric-item" style="margin-bottom:16px"><div style="display:flex;justify-content:space-between;margin-bottom:6px"><b>{{ row.name }}</b><span class="mono">{{ weightPercent(row.weight) }}%</span></div><div class="bar"><div class="f" :style="{ width: `${weightPercent(row.weight)}%` }" /></div><div class="dim sm">{{ row.setName }} · {{ row.description || row.key }}</div></div>
          <div v-if="!rubricRows.length" class="empty">该 Agent 尚未绑定评测集</div>
        </div></div>
        <div class="card"><div class="ch">评测任务<span class="sp" /><span class="mut sm">{{ evaluationRuns.length }} 次</span></div><div class="cb" style="padding:0"><table class="tbl"><thead><tr><th>任务 / 评测集</th><th>版本</th><th>得分</th><th>状态</th></tr></thead><tbody>
          <tr v-for="run in evaluationRuns" :key="run.id" data-test="evaluation-run"><td><b>{{ run.id }}</b><div class="dim">{{ run.setName }}</div></td><td>{{ run.agent_version_id }}</td><td>{{ run.score == null ? '—' : Number(run.score).toFixed(1) }}</td><td><span class="chip" :class="statusClass(run.status)">{{ statusLabel(run.status) }}</span></td></tr>
          <tr v-if="!evaluationRuns.length"><td colspan="4" class="empty">暂无评测任务</td></tr>
        </tbody></table></div></div>
      </div>
    </div>

    <el-dialog v-model="skillPicker" title="挂载 Skill" width="480px">
      <select v-model="selectedSkillId" class="tx" data-test="skill-choice"><option v-for="skill in availableSkills" :key="skill.id" :value="skill.id">{{ skill.name }} · v{{ skill.current_version }}</option></select>
      <div v-if="!availableSkills.length" class="empty">所有 Skill 均已挂载</div>
      <template #footer><el-button @click="skillPicker = false">取消</el-button><el-button type="primary" data-test="confirm-mount-skill" :disabled="!selectedSkillId" @click="addSkill">挂载</el-button></template>
    </el-dialog>
  </section>
</template>
