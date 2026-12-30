<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { listAgentCatalog, type AgentCatalogItem } from '@/api/agents'
import { listAgentSessions, listPendingActions } from '@/api/caseDesigner'
import { getIterationRound, listIterationTasks } from '@/api/iterations'
import { errorMessage } from '@/api/http'
import { useProjectsStore } from '@/stores/projects'

const route = useRoute()
const projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? projects.current?.id ?? ''))
const loading = ref(false)
const error = ref('')
const agents = ref<AgentCatalogItem[]>([])
const sessions = ref<Array<Record<string, unknown>>>([])
const approvals = ref<Array<Record<string, unknown>>>([])
const iterationLift = ref<number | null>(null)
const activeCount = computed(() => sessions.value.filter((item) => ['queued', 'running', 'requires_action', 'waiting_approval'].includes(String(item.status))).length)
const quality = computed(() => agents.value.filter((item) => item.score !== null && item.score !== undefined).sort((a, b) => Number(b.score) - Number(a.score)))
const recentSessions = computed(() => sessions.value.slice(0, 6))

async function load(): Promise<void> {
  if (!projectId.value) return
  loading.value = true; error.value = ''
  try {
    const [agentList, sessionPage, iterationTasks] = await Promise.all([
      listAgentCatalog(projectId.value), listAgentSessions(projectId.value, { limit: 50 }), listIterationTasks(projectId.value),
    ])
    agents.value = agentList
    sessions.value = sessionPage.items as Array<Record<string, unknown>>
    const actionLists = await Promise.all(sessionPage.items.slice(0, 20).map(async (item) => {
      const session = item as unknown as Record<string, unknown>
      const actions = await listPendingActions(String(session.id))
      return actions.filter((action) => action.status === 'pending').map((action) => ({ ...action, session_name: session.name ?? session.title ?? session.id, session_id: session.id }))
    }))
    approvals.value = actionLists.flat()
    const month = new Date().toISOString().slice(0, 7)
    const completed = iterationTasks.filter((task) => String(task.created_at).startsWith(month) && task.best_round_id)
    const rounds = await Promise.all(completed.map((task) => getIterationRound(String(task.id), String(task.best_round_id)).catch(() => null)))
    const deltas = rounds.flatMap((round) => {
      const result = round?.round
      return result && typeof result.candidate_score === 'number' && typeof result.baseline_score === 'number' ? [result.candidate_score - result.baseline_score] : []
    })
    iterationLift.value = deltas.length ? deltas.reduce((sum, value) => sum + value, 0) / deltas.length : null
  } catch (err) { error.value = errorMessage(err) } finally { loading.value = false }
}
onMounted(() => void load())
</script>

<template>
  <div class="workbench" v-loading="loading">
    <header class="workbench-head"><div><h1>工作台</h1><p>{{ projects.current?.name || '当前项目' }} · Agent 测试工作的实时控制面</p></div><span class="sub">评分、审批与提升均来自真实运行数据</span></header>
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <section class="kpi-grid">
      <el-card><div class="kpi"><span>活跃会话</span><strong>{{ activeCount }}</strong><small>排队、运行及待审批</small></div></el-card>
      <el-card><div class="kpi"><span>待我审批</span><strong>{{ approvals.length }}</strong><small>需要人工决定的工具动作</small></div></el-card>
      <el-card><div class="kpi"><span>测试 Agents</span><strong>{{ agents.length }}</strong><small>{{ agents.filter((agent) => agent.enabled).length }} 个已启用</small></div></el-card>
      <el-card><div class="kpi"><span>本月自迭代提升</span><strong>{{ iterationLift === null ? '—' : `${iterationLift >= 0 ? '+' : ''}${iterationLift.toFixed(1)}` }}</strong><small>最佳轮次优化前后平均分</small></div></el-card>
    </section>
    <div class="workbench-grid">
      <el-card class="quality-card"><template #header><div class="section-head"><h2>Agent 质量榜</h2><a :href="`/projects/${projectId}/agents`">全部 Agents</a></div></template><div v-for="agent in quality" :key="agent.id" class="quality-row"><div class="quality-name"><span class="agent-dot">{{ agent.name.slice(0, 1) }}</span><div><strong>{{ agent.name }}</strong><small>v{{ agent.current_version }} · {{ agent.runs_total ?? 0 }} 次运行</small></div><b>{{ agent.score }}</b></div><div class="quality-progress" :style="{ '--score': `${agent.score}%` }"><i :style="{ width: `${agent.score}%` }"></i></div></div><el-empty v-if="!quality.length && !loading" description="暂无真实评分" /></el-card>
      <el-card class="approval-card"><template #header><div class="section-head"><h2>待我审批</h2><span>{{ approvals.length }}</span></div></template><a v-for="action in approvals.slice(0, 6)" :key="String(action.id)" class="approval-row" :href="`/projects/${projectId}/agent-sessions/${action.session_id}`"><div><strong>{{ action.tool_name }}</strong><small>{{ action.session_name }}</small></div><el-tag type="warning">{{ action.action || '审批' }}</el-tag></a><el-empty v-if="!approvals.length && !loading" description="暂无待审批动作" /></el-card>
    </div>
    <el-card><template #header><div class="section-head"><h2>最近会话</h2><a :href="`/projects/${projectId}/agent-sessions`">全部会话</a></div></template><div class="session-table"><div class="session-row session-row--head"><span>任务</span><span>Agent</span><span>状态</span><span>消息</span></div><a v-for="session in recentSessions" :key="String(session.id)" class="session-row" :href="`/projects/${projectId}/agent-sessions/${session.id}`"><span>{{ session.name || session.title || session.id }}</span><span>{{ session.agent_name || session.agent_id }}</span><span><el-tag size="small">{{ session.status }}</el-tag></span><span>{{ session.message_count ?? '—' }}</span></a><el-empty v-if="!recentSessions.length && !loading" description="暂无测试会话" /></div></el-card>
  </div>
</template>

<style scoped>
.workbench{display:grid;gap:18px;color:#202436}.workbench-head,.section-head,.quality-name,.approval-row{display:flex;align-items:center;justify-content:space-between;gap:12px}.workbench-head h1{margin:0 0 6px;font-size:22px}.workbench-head p,.sub{margin:0;color:#7a8199;font-size:13px}.kpi-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:16px}.kpi{display:grid;gap:7px}.kpi span{font-size:13px;color:#646b80}.kpi strong{font-size:28px;color:#202436}.kpi small{color:#9298aa}.workbench-grid{display:grid;grid-template-columns:1.3fr 1fr;gap:16px}.section-head h2{margin:0;font-size:16px}.section-head a{color:#5566e5;text-decoration:none;font-size:13px}.quality-row{margin:16px 0}.quality-name{justify-content:flex-start}.quality-name>div{display:grid;gap:3px;flex:1}.quality-name small{color:#8a90a3}.quality-name b{color:#5566e5}.agent-dot{display:grid;place-items:center;width:34px;height:34px;border-radius:10px;background:#eef0ff;color:#5566e5}.quality-progress{height:7px;overflow:hidden;border-radius:9px;background:#edf0f6}.quality-progress i{display:block;height:100%;border-radius:inherit;background:#5566e5}.approval-row{padding:12px 0;border-bottom:1px solid #edf0f6;color:#343a50;text-decoration:none}.approval-row>div{display:grid;gap:3px}.approval-row small{color:#8a90a3}.session-table{display:grid}.session-row{display:grid;grid-template-columns:2fr 1fr 1fr .5fr;gap:12px;align-items:center;padding:12px 8px;border-bottom:1px solid #edf0f6;color:#343a50;text-decoration:none}.session-row--head{color:#8a90a3;font-size:12px}@media(max-width:1000px){.kpi-grid{grid-template-columns:repeat(2,1fr)}.workbench-grid{grid-template-columns:1fr}}@media(max-width:620px){.kpi-grid{grid-template-columns:1fr}.session-row{grid-template-columns:1.5fr 1fr 1fr}.session-row>*:last-child{display:none}}
</style>
