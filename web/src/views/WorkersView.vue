<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useRoute } from 'vue-router'
import { createWorker, listWorkers, rotateWorkerToken, setWorkerEnabled, upgradeWorker, type Worker } from '@/api/vault'
import { errorMessage } from '@/api/http'

const route = useRoute()
const projectId = computed(() => String(route.params.projectId ?? ''))
const workers = ref<Worker[]>([])
const loading = ref(false)
const createOpen = ref(false)
const submitting = ref(false)
const registrationToken = ref('')
const form = reactive({ name: '', labels: '', targetVersion: '' })
async function load(): Promise<void> {
  loading.value = true
  try { workers.value = await listWorkers(projectId.value) } catch (err) { ElMessage.error(errorMessage(err)) } finally { loading.value = false }
}
async function register(): Promise<void> {
  if (!form.name.trim()) return
  submitting.value = true
  try {
    const worker = await createWorker(projectId.value, { name: form.name.trim(), labels: form.labels.split(',').map((item) => item.trim()).filter(Boolean), agent_ids: [] })
    registrationToken.value = worker.registration_token ?? ''
    createOpen.value = false
    await load()
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { submitting.value = false }
}
async function toggle(worker: Worker): Promise<void> {
  try { await setWorkerEnabled(worker.id, !worker.enabled); await load() } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function rotate(worker: Worker): Promise<void> {
  try { const result = await rotateWorkerToken(worker.id); registrationToken.value = result.registration_token ?? ''; await load() } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function upgrade(worker: Worker): Promise<void> {
  if (!form.targetVersion.trim()) return
  try { await upgradeWorker(worker.id, form.targetVersion.trim()); await load() } catch (err) { ElMessage.error(errorMessage(err)) }
}
onMounted(() => void load())
</script>

<template><div class="workers-page"><div class="page-h"><h1>执行器节点</h1><span class="sub">Worker 注册令牌接入 · 30s 心跳 · 标签匹配任务 · 打断由 Worker 执行进程组 kill</span><span class="sp"></span><button class="btn p" @click="createOpen=true">注册 Worker</button></div><el-alert v-if="registrationToken" type="warning" :closable="false" title="注册令牌仅本次显示，请立即安全保存"><code>{{ registrationToken }}</code></el-alert><div class="grid g2"><div class="card"><div class="ch">自托管 Worker</div><table class="tb"><thead><tr><th>节点</th><th>标签</th><th>心跳</th><th>运行中</th><th>状态</th><th>操作</th></tr></thead><tbody><tr v-for="worker in workers" :key="worker.id"><td class="mono"><b>{{ worker.name }}</b><div class="mut sm">{{ worker.version || '未注册' }}</div></td><td><span v-for="label in worker.labels" :key="label" class="chip">{{ label }}</span></td><td class="mono sm">{{ worker.last_heartbeat_at || '—' }}</td><td class="mono">{{ worker.running_tasks }}</td><td><span class="chip" :class="worker.enabled?'g':'r'">{{ worker.status }}</span></td><td class="worker-actions"><button class="btn sm" @click="ElMessage.info(`运行 ${worker.running_tasks} · 等待 ${worker.waiting_tasks}`)">查看任务</button><button class="btn sm" @click="toggle(worker)">{{ worker.enabled?'停止':'启用' }}</button><button class="btn sm" @click="rotate(worker)">轮换 Token</button><input v-model="form.targetVersion" class="inp version-input" placeholder="目标版本" /><button class="btn sm" :disabled="!form.targetVersion" @click="upgrade(worker)">升级</button></td></tr><tr v-if="!workers.length"><td colspan="6" class="empty">暂无 Worker</td></tr></tbody></table></div><div class="card"><div class="ch">云沙箱池</div><div class="cb"><div class="kv"><span>镜像</span><b>litmus-sandbox:playwright-1.45 · 预热</b><span>容量</span><b>由部署侧池配置提供</b><span>冷启动</span><b>快照恢复</b><span>网络</span><b>出站 80/443 · 项目环境网络白名单</b><span>Checkpoint</span><b>默认 24h · 只保留磁盘</b></div></div></div></div><div class="card protocol"><div class="ch">Worker 协议</div><div class="cb mono sm protocol-lines">POST /api/v1/workers/register  {name, labels, token} → worker_id<br>POST /api/v1/workers/{id}/heartbeat → 分配任务流<br>GET /api/v1/workers/{id}/tasks (SSE) → {task_id, tool, cwd, env(已注入), timeout, output_budget}<br>POST /api/v1/workers/{id}/tasks/{tid}/stream → stdout / stderr 分块回传<br>POST /api/v1/workers/{id}/tasks/{tid}/kill → SIGTERM → 3s → SIGKILL → 回执</div></div><el-dialog v-model="createOpen" title="注册 Worker" width="480px"><el-form label-position="top"><el-form-item label="节点名称"><el-input v-model="form.name" /></el-form-item><el-form-item label="标签（逗号分隔）"><el-input v-model="form.labels" /></el-form-item></el-form><template #footer><el-button @click="createOpen=false">取消</el-button><el-button type="primary" :loading="submitting" @click="register">创建注册凭据</el-button></template></el-dialog></div></template><style scoped>.workers-page{display:grid;gap:14px}.worker-actions{white-space:nowrap}.version-input{width:90px;height:28px}.protocol{margin-top:0}.protocol-lines{line-height:1.8;color:var(--mut)}.empty{text-align:center;color:var(--mut);padding:20px}@media(max-width:1100px){.grid.g2{grid-template-columns:1fr}}</style>