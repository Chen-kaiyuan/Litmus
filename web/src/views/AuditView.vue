<template><div class="audit-view"><div class="page-h"><h1>审计与事件</h1><span class="sub">接口审计（人做了什么）与事件流（AI 做了什么）合流；append-only，可按会话回放</span><span class="sp"></span><button class="btn" @click="load">刷新</button></div><div class="card"><div class="ch audit-filters"><input v-model="filters.q" class="inp" placeholder="操作者、资源、请求 ID、摘要" @keyup.enter="search" /><select v-model="filters.source" class="inp" @change="search"><option value="">全部类型</option><option v-for="item in sources" :key="item.value" :value="item.value">{{ item.label }}</option></select><button class="btn sm" @click="search">查询</button><button class="btn sm" @click="reset">重置</button><span class="sp"></span><span class="mut sm">共 {{ page.total }} 条</span></div><table class="tb"><thead><tr><th>时间</th><th>类型</th><th>主体</th><th>动作</th><th>对象</th></tr></thead><tbody><tr v-for="row in page.items" :key="row.id" class="row" @click="showDetails(row)"><td class="mono sm">{{ formatTime(row.occurred_at) }}</td><td><span class="chip" :class="row.source==='agent'?'p':row.status==='failed'?'r':''">{{ row.source }}</span></td><td class="sm">{{ row.actor_name || row.actor_id || '系统' }}</td><td class="sm">{{ row.action }}<span class="chip">{{ row.status }}</span></td><td class="mono sm mut">{{ row.resource_type }} / {{ row.resource_id || '—' }}<a v-if="auditSessionID(row)" class="replay" :href="`/projects/${projectId}/agent-sessions/${auditSessionID(row)}`" @click.stop>回放会话</a></td></tr><tr v-if="!page.items.length"><td colspan="5" class="empty">暂无审计事件</td></tr></tbody></table><div class="cb mut sm">点击任意行查看事件 JSON、复制、回放会话。</div><div class="pager"><button class="btn sm" :disabled="filters.offset===0" @click="previous">上一页</button><button class="btn sm" :disabled="filters.offset+filters.limit>=page.total" @click="next">下一页</button></div></div><el-dialog v-model="detailsOpen" title="事件 JSON" width="760px"><el-descriptions v-if="selected" :column="2" border size="small"><el-descriptions-item label="资源">{{ selected.resource_type }} / {{ selected.resource_id || '—' }}</el-descriptions-item><el-descriptions-item label="请求 ID">{{ selected.request_id || '—' }}</el-descriptions-item><el-descriptions-item label="变更前" :span="2"><pre>{{ selected.before_summary || '—' }}</pre></el-descriptions-item><el-descriptions-item label="变更后" :span="2"><pre>{{ selected.after_summary || '—' }}</pre></el-descriptions-item><el-descriptions-item label="Details" :span="2"><pre>{{ pretty(selected.details) }}</pre></el-descriptions-item></el-descriptions><template #footer><el-button @click="copySelected">复制 JSON</el-button><a v-if="selected && auditSessionID(selected)" class="btn p" :href="`/projects/${projectId}/agent-sessions/${auditSessionID(selected)}`">回放会话</a></template></el-dialog></div></template><script setup lang="ts">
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
async function copySelected(): Promise<void> { await navigator.clipboard.writeText(pretty(selected.value?.details)); ElMessage.success('事件 JSON 已复制') }
function pretty(value: unknown): string { return JSON.stringify(value ?? {}, null, 2) }
function formatTime(value?: string): string { return value ? new Date(value).toLocaleString() : '—' }
onMounted(load)
</script><style scoped>.audit-filters{gap:8px}.audit-filters .inp{width:220px}.replay{display:block;color:var(--p)}.empty{text-align:center;color:var(--mut);padding:24px}.pager{display:flex;justify-content:flex-end;gap:8px;padding:10px}.pager+pre,pre{white-space:pre-wrap;word-break:break-all;max-height:280px;overflow:auto}</style>