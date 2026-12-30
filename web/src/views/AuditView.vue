<template>
  <div class="audit-view">
    <div class="page-header"><div><h2>系统审计</h2><p>跨模块运行总览与操作流水，所有数据均限制在当前项目。</p></div><el-button :loading="loading" @click="load">刷新</el-button></div>
    <div class="cards">
      <el-card><span>成功</span><strong class="success">{{ overview.succeeded }}</strong></el-card>
      <el-card><span>失败</span><strong class="danger">{{ overview.failed }}</strong></el-card>
      <el-card><span>等待中</span><strong class="warning">{{ overview.waiting }}</strong></el-card>
      <el-card><span>回滚</span><strong>{{ overview.rolled_back }}</strong></el-card>
      <el-card><span>全部运行</span><strong>{{ overview.total }}</strong></el-card>
    </div>
    <el-card class="panel">
      <template #header>分模块运行统计</template>
      <el-table :data="overview.by_source" size="small">
        <el-table-column prop="source" label="模块" min-width="130" />
        <el-table-column prop="succeeded" label="成功" width="90" />
        <el-table-column prop="failed" label="失败" width="90" />
        <el-table-column prop="waiting" label="等待中" width="90" />
        <el-table-column prop="rolled_back" label="回滚" width="90" />
        <el-table-column prop="total" label="合计" width="90" />
      </el-table>
    </el-card>
    <el-card class="panel">
      <template #header><span>操作流水</span></template>
      <el-form :inline="true" @submit.prevent>
        <el-form-item label="全局搜索"><el-input v-model="filters.q" placeholder="操作者、资源、请求 ID、摘要" clearable style="width:260px" @keyup.enter="search" /></el-form-item>
        <el-form-item label="模块"><el-select v-model="filters.source" clearable style="width:145px"><el-option v-for="item in sources" :key="item.value" :label="item.label" :value="item.value" /></el-select></el-form-item>
        <el-form-item label="状态"><el-input v-model="filters.status" placeholder="succeeded / failed" clearable style="width:160px" /></el-form-item>
        <el-form-item label="开始"><el-date-picker v-model="filters.from" type="datetime" value-format="YYYY-MM-DDTHH:mm:ssZ" placeholder="开始时间" /></el-form-item>
        <el-form-item label="结束"><el-date-picker v-model="filters.to" type="datetime" value-format="YYYY-MM-DDTHH:mm:ssZ" placeholder="结束时间" /></el-form-item>
        <el-button type="primary" @click="search">查询</el-button><el-button @click="reset">重置</el-button>
      </el-form>
      <el-table v-loading="loading" :data="page.items" row-key="id">
        <el-table-column label="时间" width="180"><template #default="{ row }">{{ formatTime(row.occurred_at) }}</template></el-table-column>
        <el-table-column label="操作者" min-width="135"><template #default="{ row }">{{ row.actor_name || row.actor_id || '系统' }}</template></el-table-column>
        <el-table-column prop="source" label="模块" width="105" />
        <el-table-column prop="action" label="动作" min-width="145" />
        <el-table-column label="资源" min-width="190"><template #default="{ row }">{{ row.resource_type }}<br><span class="muted">{{ row.resource_id || '—' }}</span></template></el-table-column>
        <el-table-column prop="status" label="状态" width="110" />
        <el-table-column prop="request_id" label="请求 ID" min-width="170" show-overflow-tooltip />
        <el-table-column label="操作" width="170" fixed="right"><template #default="{ row }"><el-button link type="primary" @click="showDetails(row)">详情</el-button><el-button v-if="auditSessionID(row)" link type="primary" tag="a" :href="`/projects/${projectId}/agent-sessions/${auditSessionID(row)}`">会话回放</el-button></template></el-table-column>
      </el-table>
      <div class="pager"><span>共 {{ page.total }} 条</span><el-button :disabled="filters.offset===0" @click="previous">上一页</el-button><el-button :disabled="filters.offset+filters.limit>=page.total" @click="next">下一页</el-button></div>
    </el-card>
    <el-dialog v-model="detailsOpen" title="审计详情" width="760px">
      <el-descriptions v-if="selected" :column="2" border size="small">
        <el-descriptions-item label="资源">{{ selected.resource_type }} / {{ selected.resource_id || '—' }}</el-descriptions-item><el-descriptions-item label="请求 ID">{{ selected.request_id || '—' }}</el-descriptions-item>
        <el-descriptions-item label="变更前" :span="2"><pre>{{ selected.before_summary || '—' }}</pre></el-descriptions-item><el-descriptions-item label="变更后" :span="2"><pre>{{ selected.after_summary || '—' }}</pre></el-descriptions-item>
        <el-descriptions-item label="Details" :span="2"><pre>{{ pretty(selected.details) }}</pre></el-descriptions-item>
      </el-descriptions>
    </el-dialog>
  </div>
</template>
<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRoute } from 'vue-router'
import { ElMessage } from 'element-plus'
import { getAuditOverview, listAuditEvents, type AuditEvent, type AuditEventPage, type AuditOverview, type AuditQuery } from '../api/audit'
import { errorMessage } from '../api/http'

const route = useRoute()
const projectId = String(route.params.projectId || '')
const emptyOverview = (): AuditOverview => ({ succeeded: 0, failed: 0, waiting: 0, rolled_back: 0, total: 0, by_source: [] })
const emptyPage = (): AuditEventPage => ({ items: [], total: 0, limit: 50, offset: 0 })
const loading = ref(false)
const overview = ref<AuditOverview>(emptyOverview())
const page = ref<AuditEventPage>(emptyPage())
const filters = reactive({ q: '', source: '', status: '', from: '', to: '', limit: 50, offset: 0 })
const sources = [{ value: 'http', label: 'HTTP 操作' }, { value: 'security', label: 'Vault / Worker' }, { value: 'agent', label: 'Agent' }, { value: 'watch', label: '值守' }, { value: 'eval', label: '评测' }, { value: 'iteration', label: '自迭代' }]
const detailsOpen = ref(false)
const selected = ref<AuditEvent | null>(null)
function query(): AuditQuery { return { q: filters.q || undefined, source: filters.source || undefined, status: filters.status || undefined, from: filters.from || undefined, to: filters.to || undefined, limit: filters.limit, offset: filters.offset } }
async function load(): Promise<void> {
  loading.value = true
  try { const params = query(); const [counts, events] = await Promise.all([getAuditOverview(projectId, params), listAuditEvents(projectId, params)]); overview.value = counts; page.value = events }
  catch (err) { ElMessage.error(errorMessage(err)) }
  finally { loading.value = false }
}
function search(): void { filters.offset = 0; void load() }
function reset(): void { Object.assign(filters, { q: '', source: '', status: '', from: '', to: '', offset: 0 }); void load() }
function previous(): void { filters.offset = Math.max(0, filters.offset - filters.limit); void load() }
function next(): void { filters.offset += filters.limit; void load() }
function showDetails(row: Record<string, unknown>): void { selected.value = row as unknown as AuditEvent; detailsOpen.value = true }
function auditSessionID(event: Record<string, unknown>): string {
  const payload = event.payload as Record<string, unknown> | undefined
  return String(event.agent_session_id ?? payload?.agent_session_id ?? payload?.session_id ?? '')
}
function pretty(value: unknown): string { return JSON.stringify(value ?? {}, null, 2) }
function formatTime(value?: string): string { return value ? new Date(value).toLocaleString() : '—' }
onMounted(load)
</script>
<style scoped>
.audit-view{padding:20px;max-width:1600px;margin:0 auto}.page-header{display:flex;justify-content:space-between;align-items:center;margin-bottom:16px}.page-header h2{margin:0 0 6px}.page-header p,.muted{color:var(--el-text-color-secondary);margin:0}.cards{display:grid;grid-template-columns:repeat(5,1fr);gap:12px;margin-bottom:14px}.cards :deep(.el-card__body){display:flex;flex-direction:column;gap:8px}.cards strong{font-size:28px}.success{color:var(--el-color-success)}.danger{color:var(--el-color-danger)}.warning{color:var(--el-color-warning)}.panel{margin-bottom:14px}.pager{display:flex;justify-content:flex-end;align-items:center;gap:12px;margin-top:14px}pre{white-space:pre-wrap;word-break:break-all;max-height:280px;overflow:auto;margin:0}@media(max-width:1000px){.cards{grid-template-columns:repeat(2,1fr)}}
</style>
