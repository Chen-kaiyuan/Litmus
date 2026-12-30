<template>
  <div class="page iteration-page">
    <div class="page-header">
      <div><h2>自迭代</h2><p class="subtitle">候选 Prompt / 配置只在沙盒中评测，人工应用后才发布生产 Agent 新版本</p></div>
      <el-button type="primary" @click="createOpen = true">新建迭代任务</el-button>
    </div>
    <el-alert v-if="selectedTask?.drift_detected" type="warning" :closable="false" show-icon :title="selectedTask.drift_message || '输入产物已变化，请重新建立基线'" />
    <el-tabs v-model="tab" class="iteration-tabs">
      <el-tab-pane label="概览" name="overview">
        <div class="overview-grid">
          <el-card>
            <template #header><div class="card-header"><span>迭代任务</span><el-select v-model="statusFilter" clearable placeholder="状态" style="width: 140px" @change="loadTasks"><el-option label="ready" value="ready" /><el-option label="applied" value="applied" /></el-select></div></template>
            <el-table v-loading="loading" :data="tasks" highlight-current-row @current-change="selectTask">
              <el-table-column prop="name" label="任务" min-width="180" />
              <el-table-column prop="status" label="状态" width="100" />
              <el-table-column label="最佳轮次" width="100"><template #default="{ row }">{{ row.best_round_id || '—' }}</template></el-table-column>
              <el-table-column label="预算消耗" width="100"><template #default="{ row }">{{ row.tokens_used }}/{{ row.token_budget }}</template></el-table-column>
            </el-table>
          </el-card>
          <el-card v-if="selectedTask">
            <template #header><span>{{ selectedTask.name }}</span></template>
            <el-descriptions :column="1" border>
              <el-descriptions-item label="优化目标">{{ selectedTask.optimization_target }}</el-descriptions-item>
              <el-descriptions-item label="Agent">{{ agentName(selectedTask.agent_id) }}</el-descriptions-item>
              <el-descriptions-item label="预算">{{ selectedTask.token_budget }} token 单位 / {{ selectedTask.max_rounds }} 轮</el-descriptions-item>
              <el-descriptions-item label="最佳轮次">{{ selectedTask.best_round_id || '—' }}</el-descriptions-item>
              <el-descriptions-item label="生产发布">{{ selectedTask.applied_agent_version_id ? '已人工应用' : '未写回生产' }}</el-descriptions-item>
            </el-descriptions>
          </el-card>
        </div>
      </el-tab-pane>
      <el-tab-pane label="运行" name="runs" :disabled="!selectedTask">
        <div class="toolbar"><el-button type="primary" :disabled="!canRun" @click="roundOpen = true">运行沙盒轮次</el-button><span class="muted">失败输出与报告保留，不影响生产 Agent</span></div>
        <el-table :data="rounds">
          <el-table-column prop="round_no" label="轮次" width="80" />
          <el-table-column prop="status" label="状态" width="110" />
          <el-table-column label="基线" width="100"><template #default="{ row }">{{ displayScore(row.baseline_score) }}</template></el-table-column>
          <el-table-column label="候选" width="100"><template #default="{ row }">{{ displayScore(row.candidate_score) }}</template></el-table-column>
          <el-table-column prop="tokens_used" label="预算消耗" width="120" />
          <el-table-column label="操作" width="100"><template #default="{ row }"><el-button link type="primary" @click="openRound(row)">查看</el-button></template></el-table-column>
        </el-table>
      </el-tab-pane>
      <el-tab-pane label="优化" name="optimize" :disabled="!selectedRound">
        <template v-if="selectedRound">
          <div class="iteration-stepper"><div class="iteration-step"><span>基线</span><strong>{{ displayScore(selectedRound.round.baseline_score) }}</strong><el-tag size="small">Baseline</el-tag></div><button v-for="round in rounds" :key="round.id" class="iteration-step" :class="{ active: round.id === selectedRound.round.id }" @click="openRound(round)"><span>第 {{ round.round_no }} 轮</span><strong>{{ displayScore(round.candidate_score) }}</strong><el-tag size="small" :type="round.status === 'accepted' ? 'success' : 'danger'">{{ round.status === 'accepted' ? '接受' : '拒绝' }}</el-tag></button></div>
          <div class="toolbar"><div class="run-session-links"><el-button v-for="binding in baselineRunView?.bindings.filter((item) => item.session_id) ?? []" :key="binding.session_id" size="small" tag="a" :href="`/projects/${projectId}/agent-sessions/${binding.session_id}`">会话回放 · 基线条目 {{ binding.eval_item_id }}</el-button></div></div>
          <div class="toolbar"><el-tag :type="selectedRound.round.status === 'accepted' ? 'success' : 'warning'">{{ selectedRound.round.status }}</el-tag><el-button v-if="selectedRound.round.status === 'accepted' && !selectedTask?.applied_agent_version_id" type="primary" @click="applyRound">人工应用并发布新版本</el-button></div>
          <div class="dimension-compare"><div v-for="dimension in selectedRound.dimension_comparison" :key="dimension.key" class="dimension-compare__row"><div><strong>{{ dimension.name }}</strong><span>基线 {{ displayScore(dimension.baseline) }} → 候选 {{ displayScore(dimension.candidate) }}</span></div><div class="compare-track"><i class="baseline" :style="{ width: `${dimension.baseline ?? 0}%` }"></i><i class="candidate" :style="{ width: `${dimension.candidate ?? 0}%` }"></i></div></div></div>
          <el-table :data="selectedRound.dimension_comparison" border>
            <el-table-column prop="name" label="维度" min-width="150" />
            <el-table-column label="基线" width="100"><template #default="{ row }">{{ displayScore(row.baseline) }}</template></el-table-column>
            <el-table-column label="候选" width="100"><template #default="{ row }">{{ displayScore(row.candidate) }}</template></el-table-column>
            <el-table-column label="变化" width="100"><template #default="{ row }">{{ row.delta == null ? '—' : row.delta.toFixed(2) }}</template></el-table-column>
            <el-table-column label="回退" width="90"><template #default="{ row }"><el-tag v-if="row.regressed" type="danger">回退</el-tag><span v-else>否</span></template></el-table-column>
          </el-table>
          <el-card class="candidate-card"><template #header>候选变更 diff</template><pre>{{ selectedRound.round.candidate_prompt }}</pre></el-card>
          <el-collapse><el-collapse-item title="候选配置 JSON" name="config"><pre>{{ selectedRound.round.candidate_config_json }}</pre></el-collapse-item></el-collapse>
        </template>
      </el-tab-pane>
      <el-tab-pane label="复盘" name="review" :disabled="!selectedRound">
        <template v-if="selectedRound">
          <el-card class="diagnosis-card"><template #header><strong>低分诊断（LLM）</strong></template><p v-if="!selectedRound.diagnosis.length" class="muted">本轮没有低分维度</p></el-card>
          <el-table :data="selectedRound.diagnosis" border><el-table-column prop="dimension" label="失败维度" width="190" /><el-table-column prop="reason" label="进入修订的反馈" /></el-table>
          <el-card v-for="result in selectedRound.results" :key="result.id" class="result-card">
            <template #header><span>条目 {{ result.eval_item_id }} · {{ result.status }} · {{ displayScore(result.score) }}</span></template>
            <p v-if="result.reason" class="error-text">{{ result.reason }}</p>
            <div :id="`iteration-output-${result.id}`" class="sandbox-output"><template v-for="(segment, index) in outputSegments(result)" :key="index"><mark v-if="segment.anchor">{{ segment.text }}</mark><template v-else>{{ segment.text }}</template></template></div>
            <el-collapse><el-collapse-item title="四维评分与证据锚点" name="evidence">
              <div v-for="dimension in resultDimensions(result)" :key="dimension.key" class="dimension-result">
                <strong>{{ dimension.name }} {{ dimension.score }}</strong><span class="muted"> · {{ dimension.reason }}</span>
                <div><el-button v-for="(evidence, index) in dimension.evidence" :key="index" link type="primary" @click="focusEvidence(result, evidence)">定位证据 {{ index + 1 }}</el-button></div>
              </div>
            </el-collapse-item></el-collapse>
          </el-card>
          <el-card><template #header>轮次报告</template><pre>{{ prettyJSON(selectedRound.report) }}</pre></el-card>
        </template>
      </el-tab-pane>
      <el-tab-pane label="设置" name="settings" :disabled="!selectedTask">
        <template v-if="selectedTask">
          <el-form label-width="140px" class="settings-form">
            <el-form-item label="输入产物"><el-input v-model="driftArtifacts" type="textarea" :rows="6" /></el-form-item>
            <el-form-item><el-button @click="checkDrift">检测产物漂移</el-button></el-form-item>
            <el-form-item label="运行时段">{{ selectedTask.schedule_start || '立即' }} — {{ selectedTask.schedule_end || '不限' }}</el-form-item>
            <el-form-item label="基线评测">{{ selectedTask.baseline_eval_run_id }}</el-form-item>
            <el-form-item label="独立 Judge">{{ selectedTask.judge_model_id }}</el-form-item>
          </el-form>
        </template>
      </el-tab-pane>
    </el-tabs>

    <el-dialog v-model="createOpen" title="新建自迭代任务" width="720px">
      <el-form label-width="140px">
        <el-form-item label="任务名称" required><el-input v-model="createForm.name" /></el-form-item>
        <el-form-item label="生产 Agent" required><el-select v-model="createForm.agent_id" filterable style="width:100%"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="agent.id" /></el-select></el-form-item>
        <el-form-item label="Agent 版本" required><el-input-number v-model="createForm.agent_version" :min="1" /></el-form-item>
        <el-form-item label="评测集" required><el-select v-model="createForm.eval_set_id" filterable style="width:100%" @change="loadRuns"><el-option v-for="set in evalSets" :key="set.id" :label="set.name" :value="set.id" /></el-select></el-form-item>
        <el-form-item label="评测集版本" required><el-input-number v-model="createForm.eval_set_version" :min="1" /></el-form-item>
        <el-form-item label="真实基线运行" required><el-select v-model="createForm.baseline_eval_run_id" filterable style="width:100%"><el-option v-for="run in baselineRuns" :key="run.id" :label="`${run.id} · ${run.status} · ${displayScore(run.score)}`" :value="run.id" /></el-select></el-form-item>
        <el-form-item label="优化目标" required><el-input v-model="createForm.optimization_target" type="textarea" :rows="3" /></el-form-item>
        <el-form-item label="输入产物"><el-input v-model="createForm.input_artifacts" type="textarea" :rows="4" placeholder="需求、文件摘要或其他版本化输入" /></el-form-item>
        <el-form-item label="最大轮次"><el-input-number v-model="createForm.max_rounds" :min="1" :max="10" /></el-form-item>
        <el-form-item label="Token 预算"><el-input-number v-model="createForm.token_budget" :min="1" :step="1000" /></el-form-item>
        <el-form-item label="低分阈值"><el-input-number v-model="createForm.low_score_threshold" :min="1" :max="100" /></el-form-item>
      </el-form>
      <template #footer><el-button @click="createOpen = false">取消</el-button><el-button type="primary" :loading="saving" @click="createTask">创建</el-button></template>
    </el-dialog>

    <el-dialog v-model="roundOpen" title="运行沙盒候选" width="700px">
      <el-alert type="info" :closable="false" title="候选配置仅用于本轮独立输出；评分使用基线相同评测集和独立 Judge，不会回写生产 Agent。" />
      <el-form label-width="130px" class="round-form">
        <el-form-item label="候选 Prompt" required><el-input v-model="roundForm.candidate_prompt" type="textarea" :rows="9" /></el-form-item>
        <el-form-item label="候选配置 JSON"><el-input v-model="roundForm.candidate_config" type="textarea" :rows="4" placeholder='例如 {"max_steps":12}；留空继承基线模型与配置' /></el-form-item>
      </el-form>
      <template #footer><el-button @click="roundOpen = false">取消</el-button><el-button type="primary" :loading="saving" @click="runRound">开始真实评测</el-button></template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useRoute } from 'vue-router'
import { useProjectsStore } from '@/stores/projects'
import { listAgentCatalog, type AgentCatalogItem } from '../api/agents'
import { getEvaluationRun, listEvaluationRuns, listEvaluationSets, type EvalRun, type EvalRunView, type EvalSet } from '../api/evaluations'
import { applyIterationRound, checkIterationDrift, createIterationTask, getIterationRound, getIterationTask, listIterationTasks, runIterationRound, type CreateIterationTaskInput, type IterationResult, type IterationRound, type IterationRoundView, type IterationTask } from '../api/iterations'
import type { components } from '../api/schema'

type Evidence = components['schemas']['EvalEvidence']
type Dimension = components['schemas']['EvalDimensionResult']
const route = useRoute(), projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? projects.current?.id ?? ''))
const tab = ref('overview')
const tasks = ref<IterationTask[]>([])
const selectedTask = ref<IterationTask | null>(null)
const rounds = ref<IterationRound[]>([])
const selectedRound = ref<IterationRoundView | null>(null)
const agents = ref<AgentCatalogItem[]>([])
const evalSets = ref<EvalSet[]>([])
const evalRuns = ref<EvalRun[]>([])
const baselineRunView = ref<EvalRunView | null>(null)
const loading = ref(false)
const saving = ref(false)
const createOpen = ref(false)
const roundOpen = ref(false)
const statusFilter = ref('')
const driftArtifacts = ref('')
const activeEvidence = ref<{ resultId: string; start: number; end: number } | null>(null)
const createForm = ref({ name: '', agent_id: '', agent_version: 1, eval_set_id: '', eval_set_version: 1, baseline_eval_run_id: '', optimization_target: '', input_artifacts: '{}', strategy: 'prompt', low_score_threshold: 70, max_rounds: 3, token_budget: 100000 })
const roundForm = ref({ candidate_prompt: '', candidate_config: '' })
const baselineRuns = computed(() => evalRuns.value.filter(run => run.agent_id === createForm.value.agent_id))
const canRun = computed(() => !!selectedTask.value && !selectedTask.value.drift_detected && !selectedTask.value.applied_agent_version_id && rounds.value.length < selectedTask.value.max_rounds && selectedTask.value.tokens_used < selectedTask.value.token_budget)
function errorMessage(err: unknown): string { return err instanceof Error ? err.message : '操作失败' }
function displayScore(score: number | null | undefined): string { return score == null ? '—' : score.toFixed(2) }
function agentName(id: string): string { return agents.value.find(agent => agent.id === id)?.name || id }
function prettyJSON(value: unknown): string { return JSON.stringify(value ?? {}, null, 2) }
function resultDimensions(result: IterationResult): Dimension[] { try { return JSON.parse(result.dimensions_json || '[]') as Dimension[] } catch { return [] } }
function outputSegments(result: IterationResult): Array<{ text: string; anchor: boolean }> {
  const output = result.output_text || ''
  const active = activeEvidence.value
  if (!active || active.resultId !== result.id) return [{ text: output, anchor: false }]
  return [{ text: output.slice(0, active.start), anchor: false }, { text: output.slice(active.start, active.end), anchor: true }, { text: output.slice(active.end), anchor: false }]
}
function focusEvidence(result: IterationResult, evidence: Evidence): void {
  // 后端证据 offset 是 UTF-8 字节位置；用已校验的原文 quote 转成 JS UTF-16 下标，中文也能准确锚定。
  const start = (result.output_text || '').indexOf(evidence.quote)
  if (start < 0) { ElMessage.warning('证据原文已变化，无法定位'); return }
  activeEvidence.value = { resultId: result.id, start, end: start + evidence.quote.length }
  void nextTick(() => document.getElementById(`iteration-output-${result.id}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' }))
}
async function loadTasks(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try { tasks.value = await listIterationTasks(projectId.value, '', statusFilter.value) } catch (err) { ElMessage.error(errorMessage(err)) } finally { loading.value = false }
}
async function selectTask(task: IterationTask | null): Promise<void> {
  if (!task) return
  try {
    const detail = await getIterationTask(task.id)
    selectedTask.value = detail.task
    baselineRunView.value = await Promise.resolve(getEvaluationRun(detail.task.baseline_eval_run_id)).catch(() => null)
    rounds.value = detail.rounds || []
    driftArtifacts.value = detail.task.input_artifacts
    selectedRound.value = null
    if (rounds.value.length) await openRound(rounds.value[rounds.value.length - 1])
  } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function openRound(round: IterationRound | Record<string, unknown>): Promise<void> {
  if (!selectedTask.value) return
  try { selectedRound.value = await getIterationRound(selectedTask.value.id, String(round.id)); activeEvidence.value = null } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function loadRuns(): Promise<void> {
  createForm.value.baseline_eval_run_id = ''
  if (!createForm.value.eval_set_id) { evalRuns.value = []; return }
  try { evalRuns.value = await listEvaluationRuns(createForm.value.eval_set_id) } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function createTask(): Promise<void> {
  const baseline = evalRuns.value.find(run => run.id === createForm.value.baseline_eval_run_id)
  if (!baseline) { ElMessage.warning('请选择真实基线评测运行'); return }
  saving.value = true
  try {
    const body = { ...createForm.value, judge_model_id: baseline.judge_model_id } as CreateIterationTaskInput
    const task = await createIterationTask(projectId.value, body)
    createOpen.value = false
    ElMessage.success('迭代任务已创建，生产 Agent 未改变')
    await loadTasks()
    await selectTask(task)
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { saving.value = false }
}
async function runRound(): Promise<void> {
  if (!selectedTask.value || !roundForm.value.candidate_prompt.trim()) { ElMessage.warning('请输入候选 Prompt'); return }
  let config: Record<string, unknown> = {}
  if (roundForm.value.candidate_config.trim()) {
    try { config = JSON.parse(roundForm.value.candidate_config) as Record<string, unknown> } catch { ElMessage.warning('候选配置必须是合法 JSON'); return }
  }
  saving.value = true
  try {
    selectedRound.value = await runIterationRound(selectedTask.value.id, { candidate_prompt: roundForm.value.candidate_prompt, candidate_config: config })
    roundOpen.value = false
    tab.value = 'optimize'
    ElMessage.success(selectedRound.value.round.status === 'accepted' ? '候选通过真实评分对比' : '候选未通过，失败报告已保留')
    await selectTask(selectedTask.value)
    tab.value = 'optimize'
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { saving.value = false }
}
async function checkDrift(): Promise<void> {
  if (!selectedTask.value) return
  try { selectedTask.value = await checkIterationDrift(selectedTask.value.id, driftArtifacts.value); ElMessage[selectedTask.value.drift_detected ? 'warning' : 'success'](selectedTask.value.drift_detected ? '检测到产物漂移，后续轮次已锁定' : '输入产物未变化') } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function applyRound(): Promise<void> {
  if (!selectedTask.value || !selectedRound.value) return
  try {
    await ElMessageBox.confirm('这是唯一会写回生产的操作：将候选 Prompt/配置发布为 Agent 新版本。继续？', '人工应用', { type: 'warning' })
    const version = await applyIterationRound(selectedTask.value.id, selectedRound.value.round.id)
    ElMessage.success(`已人工发布生产 Agent v${version.version}`)
    await selectTask(selectedTask.value)
  } catch (err) { if (err !== 'cancel') ElMessage.error(errorMessage(err)) }
}
onMounted(async () => {
  await loadTasks()
  if (!projectId.value) return
  try { [agents.value, evalSets.value] = await Promise.all([listAgentCatalog(projectId.value), listEvaluationSets(projectId.value)]) } catch (err) { ElMessage.error(errorMessage(err)) }
})
</script>

<style scoped>
.iteration-tabs { margin-top: 16px; }
.overview-grid { display: grid; grid-template-columns: minmax(0, 1.5fr) minmax(300px, 1fr); gap: 16px; }
.card-header,.toolbar { display:flex; align-items:center; justify-content:space-between; gap:12px; }
.muted { color: var(--el-text-color-secondary); }
.candidate-card,.result-card { margin-top:16px; }
pre,.sandbox-output { white-space:pre-wrap; word-break:break-word; font-family:ui-monospace,SFMono-Regular,Consolas,monospace; }
.sandbox-output { padding:12px; border-radius:6px; background:var(--el-fill-color-light); max-height:320px; overflow:auto; }
.dimension-result { padding:8px 0; border-bottom:1px solid var(--el-border-color-lighter); }
.error-text { color:var(--el-color-danger); }
.round-form { margin-top:16px; }
.settings-form { max-width:850px; }
.iteration-stepper { display:flex; gap:10px; overflow-x:auto; margin-bottom:16px; }
.iteration-step { min-width:140px; display:grid; gap:6px; padding:12px; border:1px solid #e1e5ef; border-radius:10px; background:#fff; color:#343a50; text-align:left; }
.iteration-step.active { border-color:#5566e5; box-shadow:0 0 0 2px #5566e51a; }
.iteration-step strong { font-size:22px; }
.dimension-compare { display:grid; gap:14px; margin:16px 0; }
.dimension-compare__row>div:first-child { display:flex; justify-content:space-between; gap:12px; margin-bottom:6px; }
.dimension-compare__row span { color:#7a8199; font-size:12px; }
.compare-track { position:relative; height:12px; border-radius:8px; background:#edf0f6; }
.compare-track i { position:absolute; left:0; height:5px; border-radius:6px; }
.compare-track .baseline { top:0; background:#a9b0c4; }
.compare-track .candidate { bottom:0; background:#5566e5; }
.diagnosis-card { margin-bottom:12px; }
.run-session-links { display:flex; flex-wrap:wrap; gap:8px; }
@media (max-width:1000px) { .overview-grid { grid-template-columns:1fr; } }
</style>
