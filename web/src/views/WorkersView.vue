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

<template>
  <div class="workers-page">
    <div class="page-head"><div><h1>执行器节点</h1><p class="subtitle">Worker 注册令牌接入 · 30s 心跳 · 标签匹配任务 · 打断由 Worker 执行进程组 kill</p></div><el-button type="primary" @click="createOpen = true">注册 Worker</el-button></div>
    <el-alert v-if="registrationToken" type="warning" :closable="false" title="注册令牌仅本次显示，请立即安全保存"><code>{{ registrationToken }}</code></el-alert>
    <div class="workers-grid">
      <el-card><template #header>自托管 Worker</template>
        <el-table :data="workers" v-loading="loading">
          <el-table-column prop="name" label="节点" min-width="140" /><el-table-column label="标签" min-width="150"><template #default="{ row }"><el-tag v-for="label in row.labels" :key="label" size="small">{{ label }}</el-tag></template></el-table-column>
          <el-table-column prop="last_heartbeat_at" label="心跳" min-width="170" /><el-table-column prop="running_tasks" label="运行中" width="80" />
          <el-table-column label="状态" width="100"><template #default="{ row }"><el-tag :type="row.enabled ? 'success' : 'info'">{{ row.status }}</el-tag></template></el-table-column>
          <el-table-column label="操作" min-width="210"><template #default="{ row }"><el-button size="small" @click="toggle(row as Worker)">{{ row.enabled ? '停用' : '启用' }}</el-button><el-button size="small" @click="rotate(row as Worker)">轮换 Token</el-button><el-button size="small" :disabled="!form.targetVersion" @click="upgrade(row as Worker)">升级</el-button></template></el-table-column>
        </el-table>
      </el-card>
      <el-card><template #header>云沙箱池</template><div class="sandbox"><p><span>镜像</span><b>litmus-sandbox · 快照恢复</b></p><p><span>容量</span><b>由部署侧池配置提供（无实时容量数据）</b></p><p><span>网络</span><b>出站 80/443 · 项目环境网络白名单</b></p><p><span>Checkpoint</span><b>按部署策略保留磁盘快照</b></p><p><span>协议</span><b>注册、心跳、SSE 任务流、stdout/stderr、kill 回执</b></p></div></el-card>
    </div>
    <el-card class="protocol"><template #header>Worker 协议</template><pre>POST /api/v1/workers/register  {name, labels, token} → worker_id
POST /api/v1/workers/{id}/heartbeat → 分配任务流
GET /api/v1/workers/{id}/tasks (SSE) → {task_id, tool, cwd, env, timeout, output_budget}
POST /api/v1/workers/{id}/tasks/{tid}/stream → stdout / stderr 分块回传
POST /api/v1/workers/{id}/tasks/{tid}/kill → SIGTERM → 3s → SIGKILL → 回执</pre></el-card>
    <el-dialog v-model="createOpen" title="注册 Worker" width="480px"><el-form label-position="top"><el-form-item label="节点名称"><el-input v-model="form.name" /></el-form-item><el-form-item label="标签（逗号分隔）"><el-input v-model="form.labels" /></el-form-item><el-form-item label="滚动升级目标版本"><el-input v-model="form.targetVersion" placeholder="例如 2.1.0" /></el-form-item></el-form><template #footer><el-button @click="createOpen = false">取消</el-button><el-button type="primary" :loading="submitting" @click="register">创建注册凭据</el-button></template></el-dialog>
  </div>
</template>

<style scoped>
.workers-page{padding:20px}.page-head{display:flex;justify-content:space-between;align-items:center;margin-bottom:16px}.page-head h1{margin:0 0 6px}.subtitle{color:var(--text-2,#8a94ad);margin:0}.workers-grid{display:grid;grid-template-columns:minmax(0,2fr) minmax(280px,1fr);gap:14px;margin-top:14px}.sandbox p{display:flex;justify-content:space-between;gap:16px}.sandbox span{color:var(--text-2,#8a94ad)}.protocol{margin-top:14px}pre{white-space:pre-wrap;color:var(--text-2,#8a94ad);font-size:12px}@media(max-width:1100px){.workers-grid{grid-template-columns:1fr}}
</style>
