<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useRoute, useRouter } from 'vue-router'
import type { UploadFile } from 'element-plus'

import {
  createEvaluationSet, getEvaluationRun, getEvaluationSet, importEvaluationRuns,
  listEvaluationRuns, listEvaluationSets, listEvaluationSetVersions, previewEvaluation,
  publishEvaluationSet, runEvaluation, updateEvaluationSet,
  type EvalPreview, type EvalRun, type EvalRunView, type EvalSet, type EvalSetView, type EvalSetVersion,
} from '@/api/evaluations'
import { listAgentCatalog, type AgentCatalogItem } from '@/api/agents'
import { errorMessage } from '@/api/http'
import { useProjectsStore } from '@/stores/projects'
import ProtoIcon from '@/components/ProtoIcon.vue'

const route = useRoute()
const router = useRouter()
const projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? projects.current?.id ?? ''))
const canWrite = computed(() => projects.canWriteCases)
const loading = ref(false)
const sets = ref<EvalSet[]>([])
const agents = ref<AgentCatalogItem[]>([])
const search = ref('')
const sourceFilter = ref('')
const selected = ref<EvalSetView | null>(null)
const versions = ref<EvalSetVersion[]>([])
const runs = ref<EvalRun[]>([])
const allRuns = ref<EvalRun[]>([])
const activeRun = ref<EvalRunView | null>(null)
const detailDialogVisible = ref(false)
const runDialogVisible = ref(false)
const activeTab = ref('data')
const preview = ref<EvalPreview | null>(null)
const synthesisFile = ref<UploadFile | null>(null)
const submitting = ref(false)
const sourceDialogVisible = ref(false)
const sourceMode = ref<'jsonl' | 'json' | 'ai' | 'session'>('json')

const createForm = reactive({ name: '', description: '', text: '' })
const editForm = reactive({ name: '', description: '' })
const synth = reactive({ source: 'free_text' as 'free_text' | 'requirement' | 'file', name: '', text: '', max_items: 12 })
const sample = reactive({ name: '', agent_id: '', task: '', result: '', from: '', to: '', sample_rate: 1, sample_seed: 'litmus', limit: 20 })
const runForm = reactive({ agent_id: '', agent_version: 1, judge_model_id: '', next_agent_id: '', bindings: '{}', comparison_run_id: '', context_package: '' })

async function loadSets(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try {
    const [setRows, agentRows] = await Promise.all([
      listEvaluationSets(projectId.value, search.value, sourceFilter.value),
      listAgentCatalog(projectId.value),
    ])
    sets.value = setRows
    agents.value = agentRows
    allRuns.value = (await Promise.all(setRows.map(async (set) => {
      try { return await listEvaluationRuns(String(set.id)) } catch { return [] }
    }))).flat()
    if (selected.value && !setRows.some((row) => row.id === selected.value?.set.id)) {
      selected.value = null
    }
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { loading.value = false }
}

async function openSet(row: EvalSet | EvalSetView, tab = 'data'): Promise<void> {
  try {
    const summary = 'set' in row ? row.set : row
    selected.value = await getEvaluationSet(summary.id)
    detailDialogVisible.value = true
    activeTab.value = tab
    activeRun.value = null
    preview.value = null
    editForm.name = selected.value.set.name
    editForm.description = selected.value.set.description ?? ''
    const [versionRows, runRows] = await Promise.all([
      listEvaluationSetVersions(summary.id), listEvaluationRuns(summary.id),
    ])
    versions.value = versionRows
    runs.value = runRows
  } catch (err) { ElMessage.error(errorMessage(err)) }
}

// 粘贴 JSON / 文件 / AI 均进入统一预览确认流程，不再绕过分析直接入库。
function openSource(mode: 'jsonl' | 'json' | 'ai' | 'session'): void {
  sourceMode.value = mode
  sourceDialogVisible.value = true
  if (createForm.name.trim()) { synth.name = createForm.name; sample.name = createForm.name }
  if (mode === 'jsonl') synth.source = 'file'
  if (mode === 'ai') synth.source = 'requirement'
}

async function createJSONSet(): Promise<void> {
  if (!createForm.name.trim()) { ElMessage.warning('请输入评测集名称'); return }
  try {
    const raw = createForm.text.trim()
    const parsed: unknown = raw.startsWith('[') ? JSON.parse(raw) : raw.split(/\r?\n/).filter(Boolean).map((line) => JSON.parse(line))
    if (!Array.isArray(parsed) || !parsed.length) throw new Error('至少提供一条 JSON/JSONL 条目')
    const items = parsed.map((entry, index) => {
      if (!entry || typeof entry !== 'object') throw new Error(`第 ${index + 1} 条不是对象`)
      const row = entry as Record<string, unknown>
      return { ...row, query: String(row.query ?? row.input ?? ''), expected: String(row.expected ?? ''), source_type: 'free_text' }
    })
    const created = await createEvaluationSet(projectId.value, { name: createForm.name.trim(), description: createForm.description, source: 'free_text', items })
    sourceDialogVisible.value = false
    await loadSets(); await openSet(created)
  } catch (err) { ElMessage.error(errorMessage(err)) }
}

async function saveEdit(): Promise<void> {
  if (!selected.value) return
  try {
    selected.value = await updateEvaluationSet(String(selected.value.set.id), {
      name: editForm.name, description: editForm.description, items: selected.value.items ?? [], rubric: selected.value.rubric,
    })
    await loadSets(); ElMessage.success('评测集已保存')
  } catch (err) { ElMessage.error(errorMessage(err)) }
}

async function saveRubric(): Promise<void> {
  if (!selected.value) return
  try {
    selected.value = await updateEvaluationSet(String(selected.value.set.id), {
      items: selected.value.items ?? [], rubric: selected.value.rubric,
    })
    ElMessage.success('Rubric 与断言已保存')
  } catch (err) { ElMessage.error(errorMessage(err)) }
}

async function publish(): Promise<void> {
  if (!selected.value) return
  try {
    await publishEvaluationSet(String(selected.value.set.id))
    await openSet(selected.value, 'versions'); await loadSets()
    ElMessage.success('不可变评测版本已发布')
  } catch (err) { ElMessage.error(errorMessage(err)) }
}

async function showVersion(version: number): Promise<void> {
  if (!selected.value) return
  try { selected.value = await getEvaluationSet(String(selected.value.set.id), version); activeTab.value = 'data' }
  catch (err) { ElMessage.error(errorMessage(err)) }
}

async function synthesize(): Promise<void> {
  submitting.value = true
  try {
    const body: Record<string, unknown> = { source: synth.source, max_items: synth.max_items }
    if (synth.source === 'free_text') body.text = synth.text
    if (synth.source === 'requirement') body.requirement = synth.text
    if (synth.source === 'file') {
      const raw = synthesisFile.value?.raw
      if (!raw) throw new Error('请选择文件')
      const bytes = new Uint8Array(await raw.arrayBuffer())
      let binary = ''
      for (const byte of bytes) binary += String.fromCharCode(byte)
      body.file_name = raw.name
      body.data = btoa(binary)
    }
    preview.value = await previewEvaluation(body)
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { submitting.value = false }
}

async function confirmSynthesis(): Promise<void> {
  if (!preview.value || !synth.name.trim()) { ElMessage.warning('请输入合成评测集名称'); return }
  try {
    const created = await createEvaluationSet(projectId.value, {
      name: synth.name.trim(), source: synth.source,
      analysis: preview.value.analysis, items: preview.value.items,
    })
    preview.value = null; synth.text = ''; synthesisFile.value = null
    sourceDialogVisible.value = false
    await loadSets(); await openSet(created)
  } catch (err) { ElMessage.error(errorMessage(err)) }
}

async function importOnlineRuns(): Promise<void> {
  if (!sample.name.trim()) { ElMessage.warning('请输入采样评测集名称'); return }
  try {
    const created = await importEvaluationRuns({
      project_id: projectId.value, name: sample.name.trim(), source: 'online_sampling',
      filter: {
        project_id: projectId.value, agent_id: sample.agent_id || undefined,
        task: sample.task || undefined, result: sample.result || undefined,
        from: sample.from || undefined, to: sample.to || undefined,
        sample_rate: sample.sample_rate, sample_seed: sample.sample_seed, limit: sample.limit,
      },
    })
    sourceDialogVisible.value = false
    await loadSets(); await openSet(created)
  } catch (err) { ElMessage.error(errorMessage(err)) }
}

function selectedAgent(): AgentCatalogItem | undefined {
  return agents.value.find((agent) => String(agent.id) === runForm.agent_id)
}

async function executeRun(): Promise<void> {
  if (!selected.value || !runForm.agent_id) { ElMessage.warning('请选择被评 Agent'); return }
  submitting.value = true
  try {
    let bindings: Record<string, string> = {}
    try {
      const parsed = JSON.parse(runForm.bindings || '{}') as Record<string, string | number>
      bindings = Object.fromEntries(Object.entries(parsed).map(([key, value]) => [key, String(value)]))
    }
    catch { throw new Error('Bindings 必须是 {评测条目ID: AgentRun ID} JSON') }
    activeRun.value = await runEvaluation(String(selected.value.set.id), {
      agent_id: runForm.agent_id, agent_version: runForm.agent_version,
      ...(runForm.judge_model_id ? { judge_model_id: runForm.judge_model_id } : {}),
      ...(runForm.next_agent_id ? { next_agent_id: runForm.next_agent_id } : {}),
      ...(runForm.comparison_run_id ? { comparison_of_run_id: runForm.comparison_run_id } : {}),
      ...(runForm.context_package ? { context_package: JSON.parse(runForm.context_package) as Record<string, unknown> } : {}),
      bindings,
    })
    runs.value = await listEvaluationRuns(String(selected.value.set.id))
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { submitting.value = false }
}

async function showRun(runId: string): Promise<void> {
  try { activeRun.value = await getEvaluationRun(runId); runDialogVisible.value = true } catch (err) { ElMessage.error(errorMessage(err)) }
}

function agentName(id?: string): string { return agents.value.find((agent) => String(agent.id) === String(id))?.name ?? id ?? '未绑定' }
function setName(id?: string): string { return sets.value.find((set) => String(set.id) === String(id))?.name ?? id ?? '—' }
function setAgentName(setId: string): string { return agentName(allRuns.value.find((run) => String(run.eval_set_id) === setId)?.agent_id ?? agents.value[0]?.id) }
function sourceParts(set: EvalSet): [string, string] {
  const parts = (set.description || set.source || '历史运行 · 人工标注').split('·')
  return [parts[0]?.trim() || '历史运行', parts.slice(1).join('·').trim() || '人工标注']
}
function openIterationCreate(): void { void router.push({ name: 'project-iterations', params: { projectId: projectId.value }, query: { create: '1' } }) }
function dimensionNames(result: { dimensions?: Array<{ name: string; score?: number | null }> }): string {
  return (result.dimensions ?? []).map((dimension) => `${dimension.name} ${dimension.score ?? '—'}`).join(' / ') || '—'
}

function anchorEvidence(runId: string, start: number, end: number): void {
  const element = document.getElementById(`eval-output-${runId}`)
  element?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  element?.setAttribute('data-evidence-range', `${start}:${end}`)
  ElMessage.info(`证据字符 ${start}–${end}；原文见运行输出`)
}

watch(projectId, () => { selected.value = null; void loadSets() })
onMounted(() => { void loadSets() })
</script>

<template>
  <div class="evaluation-page">
    <div class="page-h"><h1>评测中心</h1><span class="sub">评测集 + Rubric + 自迭代：用测试方法论打磨测试 Agent</span><span class="sp"></span><button class="btn" data-test="new-dataset" :disabled="!canWrite" @click="openSource('jsonl')"><ProtoIcon name="plus" :size="15" />新建评测集</button><button class="btn p" @click="openIterationCreate"><ProtoIcon name="spark" :size="15" />新建迭代任务</button></div>
    <div class="grid g3 eval-set-grid" v-loading="loading">
      <div v-for="set in sets" :key="set.id" class="card dataset-card" @click="openSet(set)">
        <div class="dataset-title"><ProtoIcon name="file" :size="16" /><b>{{ set.name }}</b><span class="sp"></span><span class="chip b">{{ set.item_count ?? 0 }} 条</span></div>
        <div class="mut sm dataset-source">输入：{{ sourceParts(set)[0] }}<br>期望：{{ sourceParts(set)[1] }}</div>
        <div class="dataset-meta"><span class="chip">{{ setAgentName(String(set.id)) }}</span><span class="chip">四维 Rubric</span><span class="mut">更新 {{ set.updated_at || '—' }}</span></div>
      </div>
      <div v-if="!sets.length && !loading" class="card empty">暂无评测集，点击“新建评测集”创建</div>
    </div>
    <div class="grid g2">
      <div class="card"><div class="ch">评分标准（Rubric · 版本化）</div><table class="tb rubric-table"><thead><tr><th>Rubric</th><th>维度</th><th>用于</th><th>judge</th><th>版本</th></tr></thead><tbody><tr v-for="set in sets" :key="set.id" class="row" @click="openSet(set, 'rules')"><td><b>{{ set.name }}</b></td><td class="sm">功能完成度 / 软件工程 / 测试设计 / 上下文理解</td><td><span class="chip">{{ setAgentName(String(set.id)) }}</span></td><td class="mono sm">独立 Judge</td><td><span class="chip b">v{{ set.current_version }}</span></td></tr></tbody></table><div class="cb mut sm"><ProtoIcon name="shield" :size="13" /> judge 与被测模型分离；规则校验先行；系统异常单列不计分；改规则即新版本。点击行查看维度规则。</div></div>
      <div class="card"><div class="ch">评测任务<span class="sp"></span><span class="chip">每条用例 = 一个只读会话</span></div><table class="tb evaluation-tasks"><thead><tr><th>任务</th><th>Agent / 版本</th><th>评测集</th><th>得分</th><th>通过</th><th>状态</th></tr></thead><tbody><tr v-for="run in allRuns" :key="run.id" class="row" @click="showRun(run.id)"><td><b>{{ run.id }}</b><span v-if="run.status === 'running'" class="chip o">进行中</span></td><td class="sm">{{ agentName(run.agent_id) }} · v{{ run.agent_version }}</td><td class="sm">{{ setName(run.eval_set_id) }} · v{{ run.eval_set_version }}</td><td class="mono"><b>{{ run.score ?? '—' }}</b></td><td class="mono">{{ run.passed_count ?? 0 }}/{{ run.scored_count ?? 0 }}</td><td class="sm">{{ run.status }}</td></tr><tr v-if="!allRuns.length"><td colspan="6" class="empty">暂无评测任务</td></tr></tbody></table></div>
    </div>

    <el-dialog v-model="detailDialogVisible" :title="selected ? `评测集 · ${selected.set.name}` : '评测集'" width="1080px" top="4vh">
      <template v-if="selected">
        <div class="chips detail-chips"><span class="chip b">v{{ selected.set.current_version }}</span><span class="chip">{{ selected.items?.length ?? 0 }} 条用例</span><span class="chip">来源：{{ selected.set.source }}</span><span class="chip">Rubric 四维评分</span></div>
        <el-tabs v-model="activeTab">
          <el-tab-pane label="数据" name="data"><table class="tb"><thead><tr><th>#</th><th>输入</th><th>期望输出</th><th>来源</th></tr></thead><tbody><tr v-for="item in selected.items" :key="item.id"><td class="mono">{{ item.id }}</td><td class="sm">{{ item.query }}</td><td class="sm">{{ item.expected }}</td><td class="mono sm mut">{{ item.source_run_id || item.source_type }}</td></tr></tbody></table></el-tab-pane>
          <el-tab-pane label="版本" name="versions"><button class="btn p field" :disabled="!canWrite" @click="publish">发布不可变版本</button><table class="tb field"><thead><tr><th>版本</th><th>条目数</th><th>发布时间</th><th>操作</th></tr></thead><tbody><tr v-for="version in versions" :key="version.version"><td>v{{ version.version }}</td><td>{{ version.item_count }}</td><td>{{ version.created_at }}</td><td><button class="btn sm" @click="showVersion(version.version)">查看</button></td></tr></tbody></table></el-tab-pane>
          <el-tab-pane label="编辑" name="edit"><el-form label-position="top"><el-form-item label="名称"><el-input v-model="editForm.name" /></el-form-item><el-form-item label="描述"><el-input v-model="editForm.description" type="textarea" /></el-form-item><el-form-item v-for="item in selected.items" :key="item.id" :label="`条目 ${item.id}`"><el-input v-model="item.query" type="textarea" placeholder="输入" /><el-input v-model="item.expected" type="textarea" placeholder="期望" class="field" /></el-form-item></el-form><button class="btn p" :disabled="!canWrite" @click="saveEdit">保存编辑</button></el-tab-pane>
          <el-tab-pane label="规则" name="rules"><div class="mut sm field">规则校验、确定性 LLM/代码断言与四维 Rubric 同时执行；Judge 独立于被评 Agent。</div><div v-for="dimension in selected.rubric.dimensions" :key="dimension.key" class="rubric-rule"><span class="chip b">{{ dimension.weight }}%</span><div><b>{{ dimension.name }}（{{ dimension.key }}）</b><el-input v-model="dimension.description" placeholder="评分说明" class="field" /><el-input v-model="dimension.prompt" type="textarea" :rows="2" placeholder="评估 prompt" class="field" /></div></div><button class="btn p field" :disabled="!canWrite" @click="saveRubric">保存规则</button></el-tab-pane>
          <el-tab-pane label="合成" name="synthesis"><el-form label-position="top"><el-input v-model="synth.name" placeholder="确认入库后的评测集名称" class="field" /><el-input v-if="synth.source !== 'file'" v-model="synth.text" type="textarea" :rows="6" placeholder="输入需求或每行一个条目" class="field" /><el-upload v-else v-model:file-list="synthesisFileList" :auto-upload="false" :limit="1" :on-change="(file: UploadFile) => synthesisFile = file" class="field"><el-button>选择来源文件</el-button></el-upload><el-button type="primary" :loading="submitting" @click="synthesize">生成预览与覆盖率分析</el-button></el-form><template v-if="preview"><el-alert class="field" type="success" :closable="false" :title="`边界 ${preview.analysis?.boundary_cases ?? 0} · 异常 ${preview.analysis?.exception_cases ?? 0} · 重复 ${preview.analysis?.duplicates ?? 0}`" /><el-button type="success" class="field" @click="confirmSynthesis">预览确认入库</el-button></template></el-tab-pane>
          <el-tab-pane label="运行" name="runs"><el-form label-position="top" class="run-form"><el-select v-model="runForm.agent_id" placeholder="被评 Agent" @change="runForm.agent_version = selectedAgent()?.current_version ?? 1"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="String(agent.id)" /></el-select><el-input-number v-model="runForm.agent_version" :min="1" /><el-input v-model="runForm.judge_model_id" placeholder="Judge 模型 ID（留空默认）" /><el-input v-model="runForm.bindings" type="textarea" :rows="2" placeholder='{"评测条目ID":"AgentRun ID"}' /><el-input v-model="runForm.comparison_run_id" placeholder="对比运行 ID（可选）" /><el-input v-model="runForm.context_package" type="textarea" :rows="2" placeholder="上下文包 JSON（可选）" /><el-button type="primary" :loading="submitting" :disabled="!canWrite" @click="executeRun">运行真实评分</el-button></el-form><table class="tb field"><tbody><tr v-for="run in runs" :key="run.id" class="row" @click="showRun(run.id)"><td>{{ run.id }}</td><td>{{ run.status }}</td><td>{{ run.score ?? '—' }}</td><td><span class="chip">{{ run.next_agent_unlocked ? '已解锁' : '未解锁' }}</span></td></tr></tbody></table></el-tab-pane>
        </el-tabs>
      </template>
      <template #footer><button class="btn" @click="openSource('session')">从会话导入</button><button class="btn p" @click="detailDialogVisible = false">关闭</button></template>
    </el-dialog>

    <el-dialog v-model="runDialogVisible" title="逐条评测结果" width="1100px" top="4vh">
      <template v-if="activeRun"><div class="chips"><span class="chip b">总分 {{ activeRun.run.score ?? '—' }}</span><span class="chip g">通过 {{ activeRun.run.passed_count ?? 0 }}/{{ activeRun.run.scored_count ?? 0 }}</span><span class="chip">系统异常 {{ activeRun.run.system_error_count ?? 0 }}</span></div><div class="run-session-links field"><el-button v-for="binding in activeRun.bindings.filter((item) => item.session_id)" :key="binding.session_id" size="small" tag="a" :href="`/projects/${projectId}/agent-sessions/${binding.session_id}`">会话回放 · {{ binding.eval_item_id }}</el-button></div><table class="tb field"><thead><tr><th>#</th><th>得分</th><th>通过</th><th>评分理由</th><th>维度</th></tr></thead><tbody><template v-for="entry in activeRun.results" :key="entry.result.id"><tr><td class="mono">{{ entry.result.eval_item_id }}</td><td class="mono"><b>{{ entry.result.score ?? '—' }}</b></td><td><span class="chip" :class="entry.result.passed ? 'g' : 'r'">{{ entry.result.passed == null ? '未评分' : entry.result.passed ? '通过' : '未通过' }}</span></td><td class="sm mut">{{ entry.result.reason || entry.result.revision_feedback || '—' }}</td><td class="mono sm">{{ dimensionNames(entry) }}</td></tr><tr v-if="entry.result.output_text"><td colspan="5"><pre class="output" :id="`eval-output-${entry.result.agent_run_id ?? entry.result.eval_run_id}`">{{ entry.result.output_text }}</pre></td></tr></template></tbody></table></template>
    </el-dialog>

    <el-dialog v-model="sourceDialogVisible" title="新建评测集" width="720px">
      <div class="mut sm">名称</div><el-input v-model="createForm.name" placeholder="评测集名称" class="field" />
      <div class="tpl dataset-sources field"><div v-for="source in ([['jsonl','上传文件','JSON / CSV / XLSX'],['json','粘贴 JSON','每条必含 query'],['ai','AI 生成','选 Agent · 1–50 条'],['session','从 Session 导入','筛选真实 Session']] as const)" :key="source[0]" class="t" :class="{ on: sourceMode === source[0] }" @click="openSource(source[0])"><b>{{ source[1] }}</b><span>{{ source[2] }}</span></div></div>
      <template v-if="sourceMode === 'json'"><el-input v-model="createForm.description" placeholder="描述，例如：历史会话 · 人工标注" class="field" /><el-input v-model="createForm.text" type="textarea" :rows="8" placeholder='[{"query":"输入","expected":"期望"}]，或每行一个 JSON 对象' class="field" /><el-button type="primary" @click="createJSONSet">校验并创建</el-button></template>
      <template v-else-if="sourceMode === 'jsonl' || sourceMode === 'ai'"><el-input v-model="synth.name" placeholder="确认入库后的评测集名称（默认同上方名称）" class="field" /><el-input v-if="sourceMode === 'ai'" v-model="synth.text" type="textarea" :rows="7" placeholder="输入需求，生成边界与异常条目" class="field" /><el-upload v-else v-model:file-list="synthesisFileList" :auto-upload="false" :limit="1" :on-change="(file: UploadFile) => synthesisFile = file" class="field"><el-button>选择 JSONL / JSON / Office / Markdown 文件</el-button></el-upload><el-button type="primary" :loading="submitting" @click="synthesize">生成预览与覆盖率分析</el-button><template v-if="preview"><el-alert class="field" type="success" :closable="false" :title="`边界 ${preview.analysis?.boundary_cases ?? 0} · 异常 ${preview.analysis?.exception_cases ?? 0} · 重复 ${preview.analysis?.duplicates ?? 0}`" /><el-button type="success" class="field" @click="confirmSynthesis">预览确认入库</el-button></template></template>
      <template v-else><el-input v-model="sample.name" placeholder="采样评测集名称" class="field" /><el-select v-model="sample.agent_id" clearable placeholder="Agent" class="field"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="String(agent.id)" /></el-select><el-input v-model="sample.task" placeholder="任务关键词" class="field" /><el-select v-model="sample.result" clearable placeholder="运行结果" class="field"><el-option label="成功" value="succeeded" /><el-option label="失败" value="failed" /></el-select><div class="field"><span>采样率 </span><el-input-number v-model="sample.sample_rate" :min="0" :max="1" :step="0.1" /><span> 最大条目 </span><el-input-number v-model="sample.limit" :min="1" :max="50" /></div><el-button type="primary" @click="importOnlineRuns">筛选并采样真实 Session</el-button></template>
    </el-dialog>
  </div>
</template>

<script lang="ts">
export default {
  data() {
    return { synthesisFileList: [] }
  },
}
</script>

<style scoped>
.evaluation-page{display:grid;gap:14px}.dataset-card{padding:14px;cursor:pointer}.dataset-title{display:flex;align-items:center;gap:8px}.dataset-title b{font-size:14px}.dataset-title .sp{flex:1}.dataset-source{margin:6px 0;line-height:1.7}.dataset-meta{display:flex;gap:6px;align-items:center;font-size:12px;flex-wrap:wrap}.field{margin-top:12px}.detail-chips{margin-bottom:12px}.rubric-rule{display:flex;gap:10px;align-items:flex-start;padding:12px 0;border-bottom:1px solid var(--bdl)}.rubric-rule>div{flex:1}.output{max-height:220px;overflow:auto;white-space:pre-wrap;background:var(--bg);padding:12px;border-radius:6px}.run-session-links{display:flex;gap:8px;flex-wrap:wrap}.dataset-sources{grid-template-columns:repeat(4,1fr);margin-bottom:12px}.dataset-sources .t{justify-content:center;flex-direction:column;gap:2px;text-align:center}.dataset-sources .t b{font-size:12.5px}.dataset-sources .t span{font-size:11px}.run-form{display:grid;grid-template-columns:1fr 160px;gap:10px}.empty{text-align:center;color:var(--mut);padding:20px}@media(max-width:800px){.dataset-sources{grid-template-columns:1fr 1fr}.run-form{grid-template-columns:1fr}}
</style>
