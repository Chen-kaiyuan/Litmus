<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useRoute } from 'vue-router'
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

const route = useRoute()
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
const activeRun = ref<EvalRunView | null>(null)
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
    if (selected.value && !setRows.some((row) => row.id === selected.value?.set.id)) {
      selected.value = null
    }
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { loading.value = false }
}

async function openSet(row: EvalSet | EvalSetView, tab = 'data'): Promise<void> {
  try {
    const summary = 'set' in row ? row.set : row
    selected.value = await getEvaluationSet(summary.id)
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
  try { activeRun.value = await getEvaluationRun(runId) } catch (err) { ElMessage.error(errorMessage(err)) }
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
  <div class="page-container evaluation-page">
    <div class="page-header"><div><h1>评测中心</h1><p>评测集 + Rubric + 自迭代：用测试方法论打磨测试 Agent</p></div><div class="page-actions"><el-button :disabled="!canWrite" @click="openSource('jsonl')">上传 JSONL</el-button><el-button :disabled="!canWrite" @click="openSource('json')">粘贴 JSON</el-button><el-button :disabled="!canWrite" type="primary" @click="openSource('ai')">AI 生成</el-button><el-button :disabled="!canWrite" @click="openSource('session')">从 Session 导入</el-button></div></div>
    <div class="eval-set-grid" v-loading="loading">
      <el-card v-for="set in sets" :key="set.id" class="eval-set-card" shadow="hover" @click="openSet(set)"><div class="card-header"><h3>{{ set.name }}</h3><el-tag>{{ set.item_count }} 条</el-tag></div><p>{{ set.description || '暂无描述' }}</p><dl><div><dt>输入 / 期望</dt><dd>Query / Expected</dd></div><div><dt>Agent / Rubric</dt><dd>独立 Judge · 四维评分</dd></div><div><dt>更新时间</dt><dd>{{ set.updated_at }}</dd></div></dl><el-button text type="primary">查看条目</el-button></el-card>
      <el-empty v-if="!sets.length && !loading" description="暂无评测集" />
    </div>
    <div class="eval-overview-grid"><el-card><template #header><strong>Rubric 规则</strong></template><el-table :data="sets" size="small" @row-click="openSet($event, 'rules')"><el-table-column prop="name" label="评测集" min-width="160" /><el-table-column label="维度"><template #default>功能完成度 / 软件工程 / 测试设计 / 上下文理解</template></el-table-column><el-table-column label="Judge"><template #default>独立模型</template></el-table-column><el-table-column prop="current_version" label="版本" width="70" /></el-table></el-card><el-card><template #header><strong>评测任务</strong></template><el-table :data="runs" size="small"><el-table-column label="Agent"><template #default="scope">{{ agents.find((agent) => String(agent.id) === String(scope.row.agent_id))?.name ?? scope.row.agent_id }}</template></el-table-column><el-table-column prop="agent_version" label="版本" width="60" /><el-table-column prop="eval_set_version" label="评测集" width="70" /><el-table-column prop="score" label="得分" width="70" /><el-table-column label="通过" width="90"><template #default="scope">{{ scope.row.passed_count ?? 0 }}/{{ scope.row.scored_count ?? 0 }}</template></el-table-column><el-table-column prop="status" label="状态" width="100" /></el-table><el-empty v-if="!runs.length" description="选择评测集查看任务" /></el-card></div>
    <el-row :gutter="16">
      <el-col :span="24">
        <el-empty v-if="!selected" description="选择评测集，或从左侧创建" />
        <el-card v-else shadow="never" class="detail-card">
          <template #header><div class="card-header"><strong>{{ selected.set.name }}</strong><span>v{{ selected.set.current_version }} · {{ selected.set.source }}</span></div></template>
          <el-tabs v-model="activeTab">
            <el-tab-pane label="数据" name="data">
              <el-table :data="selected.items ?? []" size="small" max-height="560">
                <el-table-column prop="id" label="ID" width="90" /><el-table-column prop="query" label="Query" min-width="220" />
                <el-table-column prop="expected" label="Expected" min-width="180" /><el-table-column prop="source_run_id" label="来源运行" width="110" />
              </el-table>
            </el-tab-pane>
            <el-tab-pane label="版本" name="versions">
              <el-button type="primary" :disabled="!canWrite" @click="publish">发布不可变版本</el-button>
              <el-table :data="versions" size="small" class="field">
                <el-table-column prop="version" label="版本" width="80" /><el-table-column prop="item_count" label="条目数" width="90" />
                <el-table-column prop="created_at" label="发布时间" min-width="170" />
                <el-table-column label="操作" width="90"><template #default="scope"><el-button text @click="showVersion(scope.row.version)">查看</el-button></template></el-table-column>
              </el-table>
            </el-tab-pane>
            <el-tab-pane label="编辑" name="edit">
              <el-form label-position="top"><el-form-item label="名称"><el-input v-model="editForm.name" /></el-form-item>
                <el-form-item label="描述"><el-input v-model="editForm.description" type="textarea" /></el-form-item></el-form>
              <el-table :data="selected.items ?? []" size="small">
                <el-table-column label="Query" min-width="220"><template #default="scope"><el-input v-model="scope.row.query" type="textarea" /></template></el-table-column>
                <el-table-column label="Expected" min-width="200"><template #default="scope"><el-input v-model="scope.row.expected" type="textarea" /></template></el-table-column>
              </el-table>
              <el-button type="primary" class="field" :disabled="!canWrite" @click="saveEdit">保存编辑</el-button>
            </el-tab-pane>
            <el-tab-pane label="规则" name="rules">
              <el-alert title="规则校验、确定性 LLM/代码断言与四维 Rubric 同时执行；Judge 独立于被评 Agent" type="info" :closable="false" />
              <el-card v-for="dimension in selected.rubric.dimensions" :key="dimension.key" shadow="never" class="field">
                <div class="card-header"><strong>{{ dimension.name }}（{{ dimension.key }}）</strong><el-input-number v-model="dimension.weight" :min="0" :max="100" /></div>
                <el-input v-model="dimension.description" placeholder="评分说明" class="field" />
                <el-input v-model="dimension.prompt" type="textarea" :rows="2" placeholder="评估 prompt" class="field" />
              </el-card>
              <el-button type="primary" :disabled="!canWrite" @click="saveRubric">保存规则</el-button>
            </el-tab-pane>
            <el-tab-pane label="合成" name="synthesis">
              <el-form label-position="top">
                <el-form-item label="来源"><el-radio-group v-model="synth.source"><el-radio-button value="free_text">自由文本</el-radio-button><el-radio-button value="requirement">需求</el-radio-button><el-radio-button value="file">文件</el-radio-button></el-radio-group></el-form-item>
                <el-input v-model="synth.name" placeholder="确认入库后的评测集名称" class="field" />
                <el-input v-if="synth.source !== 'file'" v-model="synth.text" type="textarea" :rows="6" :placeholder="synth.source === 'requirement' ? '输入需求，生成边界与异常条目' : '每行一个条目'" class="field" />
                <el-upload v-else v-model:file-list="synthesisFileList" :auto-upload="false" :limit="1" :on-change="(file: UploadFile) => synthesisFile = file" class="field"><el-button>选择 PDF / Office / CSV / Markdown / JSON / YAML</el-button></el-upload>
                <el-button type="primary" :loading="submitting" @click="synthesize">生成预览与覆盖率分析</el-button>
              </el-form>
              <template v-if="preview">
                <el-alert class="field" type="success" :closable="false" :title="`边界 ${preview.analysis?.boundary_cases ?? 0} · 异常 ${preview.analysis?.exception_cases ?? 0} · 重复 ${preview.analysis?.duplicates ?? 0} · 覆盖率 ${JSON.stringify(preview.analysis?.coverage ?? {})}`" />
                <el-table :data="preview.items" size="small" max-height="320"><el-table-column prop="query" label="Query" min-width="220" /><el-table-column prop="expected" label="Expected" min-width="180" /></el-table>
                <el-button type="success" class="field" @click="confirmSynthesis">预览确认入库</el-button>
              </template>
              <el-divider>在线采样 / 运行记录筛选</el-divider>
              <el-input v-model="sample.name" placeholder="采样评测集名称" class="field" />
              <el-select v-model="sample.agent_id" clearable placeholder="Agent" class="field"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="String(agent.id)" /></el-select>
              <el-input v-model="sample.task" placeholder="任务关键词" class="field" />
              <el-select v-model="sample.result" clearable placeholder="运行结果" class="field"><el-option label="成功" value="succeeded" /><el-option label="失败" value="failed" /><el-option label="取消" value="canceled" /><el-option label="超时" value="timeout" /></el-select>
              <el-date-picker v-model="sample.from" type="datetime" value-format="YYYY-MM-DDTHH:mm:ssZ" placeholder="开始时间" /><el-date-picker v-model="sample.to" type="datetime" value-format="YYYY-MM-DDTHH:mm:ssZ" placeholder="结束时间" />
              <div class="field"><span>采样率</span><el-input-number v-model="sample.sample_rate" :min="0" :max="1" :step="0.1" /><span> 最大条目</span><el-input-number v-model="sample.limit" :min="1" :max="50" /></div>
              <el-button type="primary" @click="importOnlineRuns">筛选并采样真实运行</el-button>
            </el-tab-pane>
            <el-tab-pane label="运行" name="runs">
              <el-form label-position="top">
                <el-select v-model="runForm.agent_id" placeholder="被评 Agent" class="field" @change="runForm.agent_version = selectedAgent()?.current_version ?? 1"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="String(agent.id)" /></el-select>
                <el-input-number v-model="runForm.agent_version" :min="1" /> <span>被评版本</span>
                <el-input v-model="runForm.judge_model_id" placeholder="Judge 模型 ID（留空默认 Claude Opus 4.8）" class="field" />
                <el-select v-model="runForm.next_agent_id" clearable placeholder="评分全部通过后解锁的下一 Agent" class="field"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="String(agent.id)" /></el-select>
              <el-input v-model="runForm.bindings" type="textarea" :rows="2" placeholder='{"评测条目ID": "AgentRun ID"}；未绑定则使用条目来源运行' class="field" />
                <el-input v-model="runForm.comparison_run_id" placeholder="对比运行 ID（可选；固定 Agent）" class="field" />
                <el-input v-model="runForm.context_package" type="textarea" :rows="2" placeholder="仅替换上下文包 JSON（可选）" class="field" />
                <el-button type="primary" :loading="submitting" :disabled="!canWrite" @click="executeRun">运行真实评分</el-button>
              </el-form>
              <el-table :data="runs" size="small" class="field"><el-table-column prop="id" label="Run" min-width="150" /><el-table-column prop="status" label="状态" width="90" /><el-table-column prop="score" label="总分" width="80" /><el-table-column prop="next_agent_unlocked" label="解锁" width="70" /><el-table-column label="操作"><template #default="scope"><el-button text @click="showRun(scope.row.id)">结果与证据</el-button></template></el-table-column></el-table>
              <template v-if="activeRun">
                <div class="run-session-links"><el-button v-for="binding in activeRun.bindings.filter((item) => item.session_id)" :key="binding.session_id" size="small" type="primary" plain tag="a" :href="`/projects/${projectId}/agent-sessions/${binding.session_id}`">会话回放 · {{ binding.eval_item_id }}</el-button></div>
                <el-alert class="field" :type="activeRun.run.status === 'succeeded' ? 'success' : 'warning'" :closable="false" :title="`状态 ${activeRun.run.status}；总分 ${activeRun.run.score ?? 'null'}；通过 ${activeRun.run.passed_count ?? 0}/${activeRun.run.scored_count ?? 0}；系统错误 ${activeRun.run.system_error_count ?? 0}`" />
                <el-card v-for="entry in activeRun.results" :key="entry.result.id" shadow="never" class="field">
                  <div class="card-header"><strong>条目 {{ entry.result.eval_item_id }} · {{ entry.result.score ?? 'null' }} 分</strong><el-tag :type="entry.result.passed ? 'success' : 'danger'">{{ entry.result.passed == null ? '未评分' : entry.result.passed ? '通过' : '失败' }}</el-tag></div>
                  <p>{{ entry.result.reason }}</p>
                  <el-table :data="entry.dimensions ?? []" size="small"><el-table-column prop="name" label="维度" min-width="120" /><el-table-column prop="weight" label="权重" width="60" /><el-table-column prop="score" label="得分" width="60" /><el-table-column prop="reason" label="反馈" min-width="160" /><el-table-column label="证据锚点" min-width="180"><template #default="scope"><el-button v-for="evidence in scope.row.evidence" :key="`${evidence.start}-${evidence.end}`" text type="primary" @click="anchorEvidence(evidence.run_id, evidence.start, evidence.end)">{{ evidence.quote }}</el-button></template></el-table-column></el-table>
                  <el-alert v-if="entry.result.revision_feedback" class="field" type="warning" :closable="false" title="失败维度修订反馈" :description="entry.result.revision_feedback" />
                  <pre v-if="entry.result.output_text" :id="`eval-output-${entry.result.agent_run_id ?? entry.result.eval_run_id}`" class="output">{{ entry.result.output_text }}</pre>
                </el-card>
              </template>
            </el-tab-pane>
          </el-tabs>
        </el-card>
      </el-col>
    </el-row>
    <el-dialog v-model="sourceDialogVisible" :title="sourceMode === 'jsonl' ? '上传 JSONL' : sourceMode === 'json' ? '粘贴 JSON' : sourceMode === 'ai' ? 'AI 生成评测集' : '从 Session 导入'" width="680px">
      <template v-if="sourceMode === 'json'"><el-input v-model="createForm.name" placeholder="评测集名称" class="field" /><el-input v-model="createForm.description" placeholder="描述" class="field" /><el-input v-model="createForm.text" type="textarea" :rows="8" placeholder='[{"query":"输入","expected":"期望"}]，或每行一个 JSON 对象' class="field" /><el-button type="primary" @click="createJSONSet">校验并创建</el-button></template>
      <template v-else-if="sourceMode === 'jsonl' || sourceMode === 'ai'"><el-input v-model="synth.name" placeholder="确认入库后的评测集名称" class="field" /><el-input v-if="sourceMode === 'ai'" v-model="synth.text" type="textarea" :rows="7" placeholder="输入需求，生成边界与异常条目" class="field" /><el-upload v-else v-model:file-list="synthesisFileList" :auto-upload="false" :limit="1" :on-change="(file: UploadFile) => synthesisFile = file" class="field"><el-button>选择 JSONL / JSON / Office / Markdown 文件</el-button></el-upload><el-button type="primary" :loading="submitting" @click="synthesize">生成预览与覆盖率分析</el-button><template v-if="preview"><el-alert class="field" type="success" :closable="false" :title="`边界 ${preview.analysis?.boundary_cases ?? 0} · 异常 ${preview.analysis?.exception_cases ?? 0} · 重复 ${preview.analysis?.duplicates ?? 0}`" /><el-table :data="preview.items" size="small" max-height="280"><el-table-column prop="query" label="Query" /><el-table-column prop="expected" label="Expected" /></el-table><el-button type="success" class="field" @click="confirmSynthesis">预览确认入库</el-button></template></template>
      <template v-else><el-input v-model="sample.name" placeholder="采样评测集名称" class="field" /><el-select v-model="sample.agent_id" clearable placeholder="Agent" class="field"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="String(agent.id)" /></el-select><el-input v-model="sample.task" placeholder="任务关键词" class="field" /><el-select v-model="sample.result" clearable placeholder="运行结果" class="field"><el-option label="成功" value="succeeded" /><el-option label="失败" value="failed" /></el-select><el-date-picker v-model="sample.from" type="datetime" value-format="YYYY-MM-DDTHH:mm:ssZ" placeholder="开始时间" /><el-date-picker v-model="sample.to" type="datetime" value-format="YYYY-MM-DDTHH:mm:ssZ" placeholder="结束时间" /><div class="field"><span>采样率</span><el-input-number v-model="sample.sample_rate" :min="0" :max="1" :step="0.1" /><span> 最大条目</span><el-input-number v-model="sample.limit" :min="1" :max="50" /></div><el-button type="primary" @click="importOnlineRuns">筛选并采样真实 Session</el-button></template>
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
.full { width: 100%; margin-top: 10px; }
.field { margin-top: 12px; }
.card-header { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.detail-card { min-height: 640px; }
.output { max-height: 220px; overflow: auto; white-space: pre-wrap; background: var(--el-fill-color-light); padding: 12px; border-radius: 6px; }
.evaluation-page { display: grid; gap: 18px; }
.page-header, .card-header, .page-actions, .run-session-links { display: flex; align-items: center; gap: 10px; }
.page-header, .card-header { justify-content: space-between; }
.page-header h1 { margin: 0 0 6px; font-size: 22px; }
.page-header p { margin: 0; color: var(--muted, #7a8199); }
.eval-set-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 16px; }
.eval-set-card { cursor: pointer; }
.eval-set-card h3 { margin: 0; }
.eval-set-card p { color: #646b80; min-height: 40px; }
.eval-set-card dl { display: grid; gap: 8px; font-size: 12px; }
.eval-set-card dl div { display: flex; justify-content: space-between; gap: 8px; }
.eval-set-card dt { color: #8a90a3; }
.eval-set-card dd { margin: 0; text-align: right; }
.eval-overview-grid { display: grid; grid-template-columns: 1fr 1.2fr; gap: 16px; }
.run-session-links { flex-wrap: wrap; margin-bottom: 12px; }
@media (max-width: 1100px) { .eval-set-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } .eval-overview-grid { grid-template-columns: 1fr; } }
@media (max-width: 720px) { .eval-set-grid { grid-template-columns: 1fr; } .page-header { align-items: flex-start; flex-direction: column; } }
</style>
