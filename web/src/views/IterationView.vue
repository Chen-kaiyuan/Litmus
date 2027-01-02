<template>
  <div class="iteration-view">
    <button class="back" @click="$router.push({ name: 'project-evaluations', params: { projectId } })"><ProtoIcon name="back" :size="15" />评测中心</button>
    <div class="task-picker"><select v-model="selectedTaskId" class="tx" aria-label="迭代任务" @change="chooseTask"><option value="" disabled>选择迭代任务</option><option v-for="task in tasks" :key="task.id" :value="task.id">{{ task.name }}</option></select><button class="btn" @click="createOpen = true"><ProtoIcon name="plus" :size="14" />新建迭代任务</button></div>
    <template v-if="selectedTask">
      <div class="page-h iteration-header"><h1>{{ selectedTask.name }}</h1><span class="chip" :class="selectedTask.status === 'applied' ? 'g' : 'o'">{{ selectedTask.status === 'applied' ? '已应用 · 新版本已发布' : `进行中 · 第 ${rounds.length} 轮` }}</span><span class="sub">{{ agentName(selectedTask.agent_id) }} · 基线评测 <b>{{ selectedTask.baseline_eval_run_id }}</b> · 策略 {{ selectedTask.optimization_target }} · 评测集 {{ selectedTask.eval_set_id }}</span><span class="sp"></span><span class="chip o"><ProtoIcon name="clock" :size="13" /> 预算 {{ selectedTask.max_rounds }} 轮 / {{ selectedTask.token_budget }} · 已用 {{ selectedTask.tokens_used }}</span></div>
      <el-alert v-if="selectedTask.drift_detected" type="warning" :closable="false" :title="selectedTask.drift_message || '输入产物已变化，请重新建立基线'" />
      <div class="step iteration-stepper">
        <button class="st" :class="{ on: baselineMode }" @click="selectBaseline"><div class="k">基线</div><div class="s">{{ displayScore(baselineScore) }}</div><div class="v">Baseline</div></button>
        <button v-for="round in rounds" :key="round.id" class="st" :class="{ on: !baselineMode && selectedRound?.round.id === round.id }" @click="openRound(round)"><div class="k">第 {{ round.round_no }} 轮</div><div class="s">{{ displayScore(round.candidate_score) }}</div><div class="v">{{ round.status === 'accepted' ? '接受' : round.status === 'rejected' ? '拒绝' : '失败' }}</div></button>
        <button v-if="rounds.length < selectedTask.max_rounds" class="st" @click="runPendingRound"><div class="k">第 {{ rounds.length + 1 }} 轮</div><div class="s">—</div><div class="v">待运行</div></button>
      </div>
      <div class="grid iteration-main">
        <div class="card comparison-card"><div class="ch"><ProtoIcon name="target" :size="16" />{{ baselineMode ? '基线' : `第 ${selectedRound?.round.round_no ?? '—'} 轮` }} · {{ baselineMode ? displayScore(baselineScore) : displayScore(selectedRound?.round.candidate_score) }} 分<span class="sp"></span><span class="mut sm">真实评分 · 无关键维度退化才接受</span></div><div class="cb">
          <div class="dimension-compare"><div class="bar-legend"><span><i class="baseline-dot"></i>基线</span><span><i class="candidate-dot"></i>本轮候选</span></div>
          <template v-if="selectedRound"><template v-for="dimension in selectedRound.dimension_comparison" :key="dimension.key"><div class="bar"><span>{{ dimension.name }}</span><div class="tr"><i :style="{ width: `${dimension.baseline ?? 0}%`, background: '#C9CDD4' }"></i></div><span class="n">{{ dimension.baseline ?? '—' }}</span></div><div class="bar candidate-bar"><span></span><div class="tr"><i :class="{ low: dimension.regressed }" :style="{ width: `${dimension.candidate ?? 0}%` }"></i></div><span class="n candidate-number">{{ dimension.candidate ?? '—' }}</span></div></template></template>
          <div v-else class="empty">基线 {{ displayScore(baselineScore) }} 分；选择候选轮次查看逐维对比</div>
          </div><div class="score-trend"><svg viewBox="0 0 520 90" width="520" height="90" role="img" aria-label="轮次评分趋势"><path d="M12 80H508" stroke="#E5E7EB" /><polyline :points="scoreTrendPoints" fill="none" stroke="#2F6FED" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" /></svg><div class="trend-labels"><span>基线 {{ displayScore(baselineScore) }}</span><span v-for="round in rounds" :key="round.id">第 {{ round.round_no }} 轮 {{ displayScore(round.candidate_score) }}</span></div></div>
        </div></div>
        <div class="card diagnosis-card"><div class="ch"><ProtoIcon name="spark" :size="16" />诊断 · 候选变更 · 决策<span class="sp"></span><span v-if="selectedRound" class="chip" :class="selectedRound.round.status === 'accepted' ? 'g' : 'r'">{{ selectedRound.round.status === 'accepted' ? '✓ 已接受为候选 · 无关键维度退化' : '拒绝 · 存在退化或失败' }}</span><span v-else class="chip">基线 · 不修改 Agent</span></div><div class="cb">
          <div class="mut sm">低分诊断（LLM）</div><ol v-if="selectedRound?.diagnosis.length" class="diagnosis-list"><li v-for="item in selectedRound.diagnosis" :key="`${item.dimension}-${item.reason}`"><b>{{ item.dimension }}</b>：{{ item.reason }}</li></ol><div v-else class="mut sm diagnosis-empty">基线低分用例将在候选轮进入诊断；系统异常不计分。</div>
          <div class="mut sm">候选变更 diff（Prompt / Skill）</div><div v-if="selectedRound" class="diff candidate-diff"><div v-for="(line, index) in candidateDiff" :key="index" class="add">+ {{ line.replace(/^\+\s*/, '') }}</div><div v-if="selectedRound.round.candidate_config_json" class="ctx">配置：{{ selectedRound.round.candidate_config_json }}</div></div><div v-else class="mut sm diagnosis-empty">无变更。</div>
          <div v-if="selectedRound?.report?.reason" class="mut sm field">复盘：{{ selectedRound.report.reason }}</div><div class="round-actions"><template v-if="selectedRound"><button v-if="selectedRound.round.status === 'accepted' && !selectedTask.applied_agent_version_id" class="btn p" @click="applyRound"><ProtoIcon name="check" :size="14" />应用为 v{{ nextVersion }} 并发布</button><button v-if="canRun" class="btn" @click="roundOpen = true">继续第 {{ rounds.length + 1 }} 轮</button><span v-if="selectedTask.applied_agent_version_id" class="chip g">✓ 已人工应用并发布</span></template><button v-else-if="canRun" class="btn p" @click="roundOpen = true">运行第 {{ rounds.length + 1 }} 轮</button><button class="btn" @click="checkDrift">检测产物漂移</button></div>
        </div></div>
      </div>
      <div class="card iteration-results"><div class="ch">逐条结果（{{ baselineMode ? '基线' : `第 ${selectedRound?.round.round_no ?? '—'} 轮` }}）</div><table class="tb"><thead><tr><th>#</th><th>输入 / 条目</th><th>得分</th><th>通过</th><th>评分理由</th><th>维度</th></tr></thead><tbody><template v-for="result in selectedRound?.results ?? []" :key="result.id"><tr class="row"><td class="mono">{{ result.eval_item_id }}</td><td class="sm">评测条目 {{ result.eval_item_id }}</td><td class="mono"><b :class="{ 'low-score': (result.score ?? 100) < selectedTask.low_score_threshold }">{{ displayScore(result.score) }}</b></td><td><span class="chip" :class="result.passed ? 'g' : 'r'">{{ result.passed == null ? '未评分' : result.passed ? '通过' : '未通过' }}</span></td><td class="sm mut">{{ result.reason || result.revision_feedback || '—' }}</td><td class="mono sm">{{ resultDimensionSummary(result) }}<button v-for="(evidence, index) in resultEvidence(result)" :key="index" class="btn sm" @click="focusEvidence(result, evidence)">定位证据 {{ index + 1 }}</button></td></tr><tr v-if="result.output_text"><td colspan="6"><pre class="output" :id="`iteration-output-${result.id}`"><template v-for="(segment, index) in outputSegments(result)" :key="index"><mark v-if="segment.marked">{{ segment.text }}</mark><template v-else>{{ segment.text }}</template></template></pre></td></tr></template><tr v-if="baselineMode || !selectedRound?.results.length"><td colspan="6" class="empty">{{ baselineMode ? '选择候选轮次查看逐条结果' : '本轮暂无逐条结果' }}</td></tr></tbody></table><div class="cb mut sm"><ProtoIcon name="alert" :size="13" /> 系统异常单列、自动重试后剔除，不计入分母；AI 评分仅为辅助，关键用例需人工复核。</div></div>
      <div class="run-session-links"><el-button v-for="binding in baselineRunView?.bindings.filter((item) => item.session_id) ?? []" :key="binding.session_id" size="small" tag="a" :href="`/projects/${projectId}/agent-sessions/${binding.session_id}`">会话回放 · 基线条目 {{ binding.eval_item_id }}</el-button></div>
    </template>
    <div v-else class="card empty">请选择或新建一个真实迭代任务</div>

    <el-dialog v-model="createOpen" title="新建自迭代任务" width="720px"><el-form label-width="140px"><el-form-item label="任务名称" required><el-input v-model="createForm.name" /></el-form-item><el-form-item label="生产 Agent" required><el-select v-model="createForm.agent_id" filterable style="width:100%"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="agent.id" /></el-select></el-form-item><el-form-item label="Agent 版本" required><el-input-number v-model="createForm.agent_version" :min="1" /></el-form-item><el-form-item label="评测集" required><el-select v-model="createForm.eval_set_id" filterable style="width:100%" @change="loadRuns"><el-option v-for="set in evalSets" :key="set.id" :label="set.name" :value="set.id" /></el-select></el-form-item><el-form-item label="评测集版本" required><el-input-number v-model="createForm.eval_set_version" :min="1" /></el-form-item><el-form-item label="真实基线运行" required><el-select v-model="createForm.baseline_eval_run_id" filterable style="width:100%"><el-option v-for="run in baselineRuns" :key="run.id" :label="`${run.id} · ${run.status} · ${displayScore(run.score)}`" :value="run.id" /></el-select></el-form-item><el-form-item label="优化目标" required><el-input v-model="createForm.optimization_target" type="textarea" :rows="3" /></el-form-item><el-form-item label="输入产物"><el-input v-model="createForm.input_artifacts" type="textarea" :rows="4" /></el-form-item><el-form-item label="最大轮次"><el-input-number v-model="createForm.max_rounds" :min="1" :max="10" /></el-form-item><el-form-item label="Token 预算"><el-input-number v-model="createForm.token_budget" :min="1" :step="1000" /></el-form-item><el-form-item label="低分阈值"><el-input-number v-model="createForm.low_score_threshold" :min="1" :max="100" /></el-form-item></el-form><template #footer><el-button @click="createOpen = false">取消</el-button><el-button type="primary" :loading="saving" @click="createTask">创建</el-button></template></el-dialog>
    <el-dialog v-model="roundOpen" title="运行沙盒候选" width="700px"><el-alert type="info" :closable="false" title="候选配置仅用于本轮独立输出；评分使用基线相同评测集和独立 Judge，不会回写生产 Agent。" /><el-form label-width="130px" class="round-form"><el-form-item label="候选 Prompt" required><el-input v-model="roundForm.candidate_prompt" type="textarea" :rows="9" /></el-form-item><el-form-item label="候选配置 JSON"><el-input v-model="roundForm.candidate_config" type="textarea" :rows="4" placeholder='例如 {"max_steps":12}' /></el-form-item></el-form><template #footer><el-button @click="roundOpen = false">取消</el-button><el-button type="primary" :loading="saving" @click="runRound">开始真实评测</el-button></template></el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useRoute } from 'vue-router'
import { useProjectsStore } from '@/stores/projects'
import { listAgentCatalog, type AgentCatalogItem } from '../api/agents'
import ProtoIcon from '@/components/ProtoIcon.vue'
import { getEvaluationRun, listEvaluationRuns, listEvaluationSets, type EvalRun, type EvalRunView, type EvalSet } from '../api/evaluations'
import { applyIterationRound, checkIterationDrift, createIterationTask, getIterationRound, getIterationTask, listIterationTasks, runIterationRound, type CreateIterationTaskInput, type IterationResult, type IterationRound, type IterationRoundView, type IterationTask } from '../api/iterations'
import type { components } from '../api/schema'

type Dimension = components['schemas']['EvalDimensionResult']
type Evidence = components['schemas']['EvalEvidence']
const route = useRoute(), projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? projects.current?.id ?? ''))
const tab = ref('overview')
const activeEvidence = ref<{ resultId: string; start: number; end: number; quote: string } | null>(null)
const tasks = ref<IterationTask[]>([])
const selectedTask = ref<IterationTask | null>(null)
const selectedTaskId = ref('')
const baselineMode = ref(false)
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
const createForm = ref({ name: '', agent_id: '', agent_version: 1, eval_set_id: '', eval_set_version: 1, baseline_eval_run_id: '', optimization_target: '', input_artifacts: '{}', strategy: 'prompt', low_score_threshold: 70, max_rounds: 3, token_budget: 100000 })
const roundForm = ref({ candidate_prompt: '', candidate_config: '' })
const baselineRuns = computed(() => evalRuns.value.filter(run => run.agent_id === createForm.value.agent_id))
const canRun = computed(() => !!selectedTask.value && !selectedTask.value.drift_detected && !selectedTask.value.applied_agent_version_id && rounds.value.length < selectedTask.value.max_rounds && selectedTask.value.tokens_used < selectedTask.value.token_budget)
const baselineScore = computed(() => baselineRunView.value?.run?.score ?? rounds.value[0]?.baseline_score)
const nextVersion = computed(() => (agents.value.find((agent) => agent.id === selectedTask.value?.agent_id)?.current_version ?? 0) + 1)
const scoreTrendPoints = computed(() => {
  const scores = [baselineScore.value, ...rounds.value.map((round) => round.candidate_score)].filter((score): score is number => score != null)
  if (!scores.length) return ''
  const min = Math.min(...scores), max = Math.max(...scores), span = max - min || 1
  return scores.map((score, index) => `${scores.length === 1 ? 260 : 12 + index * 496 / (scores.length - 1)},${80 - (score - min) / span * 64}`).join(' ')
})
const candidateDiff = computed(() => selectedRound.value?.round.candidate_prompt.split(/\r?\n/) ?? [])
function errorMessage(err: unknown): string { return err instanceof Error ? err.message : '操作失败' }
function displayScore(score: number | null | undefined): string { return score == null ? '—' : score.toFixed(2) }
function agentName(id: string): string { return agents.value.find(agent => agent.id === id)?.name || id }
function resultDimensions(result: IterationResult): Dimension[] { try { return JSON.parse(result.dimensions_json || '[]') as Dimension[] } catch { return [] } }
function resultEvidence(result: IterationResult): Evidence[] { return resultDimensions(result).flatMap(dimension => dimension.evidence || []) }
function outputSegments(result: IterationResult): Array<{ text: string; marked: boolean }> {
  const text = result.output_text || '', evidence = activeEvidence.value
  if (!evidence || evidence.resultId !== result.id) return [{ text, marked: false }]
  let start = evidence.start, end = evidence.end
  if (evidence.quote && text.slice(start, end) !== evidence.quote) {
    const quotedStart = text.indexOf(evidence.quote)
    if (quotedStart >= 0) { start = quotedStart; end = quotedStart + evidence.quote.length }
  }
  return [{ text: text.slice(0, start), marked: false }, { text: text.slice(start, end), marked: true }, { text: text.slice(end), marked: false }]
}
async function focusEvidence(result: IterationResult, evidence: Evidence): Promise<void> {
  activeEvidence.value = { resultId: result.id, start: evidence.start, end: evidence.end, quote: evidence.quote }
  await nextTick(); document.getElementById(`iteration-output-${result.id}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
}
async function loadTasks(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try { tasks.value = await listIterationTasks(projectId.value, '', statusFilter.value) } catch (err) { ElMessage.error(errorMessage(err)) } finally { loading.value = false }
}
async function selectTask(task: IterationTask | null): Promise<void> {
  if (!task) return
  try {
    selectedTaskId.value = task.id
    const detail = await getIterationTask(task.id)
    selectedTask.value = detail.task
    baselineRunView.value = await Promise.resolve(getEvaluationRun(detail.task.baseline_eval_run_id)).catch(() => null)
    rounds.value = detail.rounds || []
    driftArtifacts.value = detail.task.input_artifacts
    selectedRound.value = null
    if (rounds.value.length) await openRound(rounds.value[rounds.value.length - 1])
    else baselineMode.value = true
  } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function openRound(round: IterationRound | Record<string, unknown>): Promise<void> {
  if (!selectedTask.value) return
  try { selectedRound.value = await getIterationRound(selectedTask.value.id, String(round.id)); baselineMode.value = false } catch (err) { ElMessage.error(errorMessage(err)) }
}
function selectBaseline(): void { baselineMode.value = true; selectedRound.value = null }
function chooseTask(): void { const task = tasks.value.find((row) => row.id === selectedTaskId.value); if (task) void selectTask(task) }
function runPendingRound(): void { if (canRun.value) roundOpen.value = true }
function resultDimensionSummary(result: IterationResult): string { return resultDimensions(result).map((dimension) => `${dimension.name} ${dimension.score ?? '—'}`).join(' / ') || '—' }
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
  if (!projectId.value) return
  try {
    [agents.value, evalSets.value] = await Promise.all([listAgentCatalog(projectId.value), listEvaluationSets(projectId.value)])
    await loadTasks()
    if (route.query.create === '1') createOpen.value = true
    else if (tasks.value.length) await selectTask(tasks.value[0])
  } catch (err) { ElMessage.error(errorMessage(err)) }
})
</script>

<style scoped>
.iteration-view{display:grid;gap:14px}.task-picker{display:flex;justify-content:flex-end;gap:8px}.task-picker .tx{max-width:360px}.iteration-header{margin-top:0}.iteration-stepper{margin-bottom:0}.iteration-main{grid-template-columns:1fr 1fr}.bar-legend{display:flex;gap:14px;font-size:11.5px;color:var(--mut);margin-bottom:8px}.bar-legend i{display:inline-block;width:10px;height:10px;border-radius:2px;margin-right:4px}.baseline-dot{background:#C9CDD4}.candidate-dot{background:#2F6FED}.candidate-bar{margin-top:-6px}.candidate-number{color:var(--p)!important}.score-trend{margin-top:12px}.score-trend svg{width:100%;height:90px}.trend-labels{display:flex;justify-content:space-between;font-size:11px;color:var(--mut2)}.diagnosis-list{padding-left:18px;margin:6px 0 12px;font-size:12.5px;line-height:1.8}.diagnosis-empty{margin:6px 0 12px}.candidate-diff{margin:6px 0 12px}.round-actions{display:flex;gap:8px;flex-wrap:wrap}.iteration-results .low-score{color:var(--danger)}.output{white-space:pre-wrap;background:var(--bg);padding:10px;border-radius:6px;max-height:220px;overflow:auto}.output mark{background:#FDE68A}.field{margin-top:10px}.run-session-links{display:flex;gap:8px;flex-wrap:wrap}.round-form{margin-top:16px}.empty{text-align:center;color:var(--mut);padding:20px}@media(max-width:1000px){.iteration-main{grid-template-columns:1fr}}
</style>
