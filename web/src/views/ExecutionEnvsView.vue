<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useRoute } from 'vue-router'

import { archiveTestEnv, createTestEnv, getTestEnvUsage, listTestEnvs, updateTestEnv, type ExecutionEnv, type ExecutionEnvInput, type ExecutionEnvUsage } from '@/api/execution-envs'
import { errorMessage } from '@/api/http'
import { useProjectsStore } from '@/stores/projects'

// 执行环境与旧“测试环境变量”页面分离；归档是可逆状态，不删除引用或历史记录。
const route = useRoute()
const projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? projects.current?.id ?? ''))
const canWrite = computed(() => projects.canWritePlans)
const loading = ref(false)
const envs = ref<ExecutionEnv[]>([])
const selected = ref<ExecutionEnv | null>(null)
const usage = ref<ExecutionEnvUsage | null>(null)
const editorVisible = ref(false)
const editing = ref(false)
const submitting = ref(false)
const form = reactive<ExecutionEnvInput>({ name: '', type: 'ssh', host: '', port: 22, username: '', status: 'ready', executor_type: 'ssh', vault_ref: '', network: [] })
const networkText = ref('')
const types = [
  { value: 'ssh', label: 'SSH', executor: 'ssh', port: 22 },
  { value: 'winrm', label: 'WinRM', executor: 'winrm', port: 5985 },
  { value: 'browser', label: '浏览器', executor: 'playwright', port: 443 },
  { value: 'mobile', label: '移动端', executor: 'appium', port: 4723 },
  { value: 'http', label: 'HTTP', executor: 'http', port: 443 },
] as const

function fillForm(env?: ExecutionEnv): void {
  form.name = env?.name ?? ''
  form.type = env?.type ?? 'ssh'
  form.host = env?.host ?? ''
  form.port = env?.port ?? 22
  form.username = env?.username ?? ''
  form.status = env?.status ?? 'ready'
  form.executor_type = env?.executor_type ?? 'ssh'
  form.vault_ref = env?.vault_ref ?? ''
  form.network = env?.network ?? []
  networkText.value = form.network.join(', ')
}
function onTypeChange(): void {
  const type = types.find((item) => item.value === form.type)
  if (type) { form.executor_type = type.executor; form.port = type.port }
}
async function loadEnvs(selectID?: string): Promise<void> {
  loading.value = true
  try {
    envs.value = await listTestEnvs(projectId.value)
    selected.value = envs.value.find((item) => item.id === selectID) ?? envs.value[0] ?? null
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { loading.value = false }
}
function openCreate(): void { editing.value = false; fillForm(); editorVisible.value = true }
function openEdit(): void { if (!selected.value) return; editing.value = true; fillForm(selected.value); editorVisible.value = true }
async function submit(): Promise<void> {
  submitting.value = true
  try {
    const payload = { ...form, network: networkText.value.split(',').map((item) => item.trim()).filter(Boolean) }
    const result = editing.value ? await updateTestEnv(selected.value!.id, payload) : await createTestEnv(projectId.value, payload)
    ElMessage.success(editing.value ? '执行环境已更新' : '执行环境已创建')
    editorVisible.value = false
    await loadEnvs(result.id)
  } catch (err) { ElMessage.error(errorMessage(err)) } finally { submitting.value = false }
}
async function archiveSelected(): Promise<void> {
  if (!selected.value) return
  try {
    const result = await archiveTestEnv(selected.value.id, { archived: !selected.value.archived })
    ElMessage.success(result.archived ? '已归档（历史记录保留）' : '已恢复')
    await loadEnvs(result.id)
  } catch (err) { ElMessage.error(errorMessage(err)) }
}
async function loadUsage(): Promise<void> {
  if (!selected.value) return
  try { usage.value = await getTestEnvUsage(selected.value.id) } catch (err) { ElMessage.error(errorMessage(err)) }
}
onMounted(() => void loadEnvs())
</script>

<template>
  <div class="env-page">
    <el-card>
      <div class="head"><div><h2>执行环境</h2><p>Environment 是蓝图，创建会话时固化为快照；密钥不进 Agent 定义</p></div><el-button v-if="canWrite" type="primary" @click="openCreate">新建执行环境</el-button></div>
      <div class="env-grid" v-loading="loading"><el-card v-for="row in envs" :key="row.id" class="execution-env-card" :class="{ selected: selected?.id === row.id }" @click="selected = row; usage = null"><div class="head"><div><h3>{{ row.name }}</h3><code>{{ row.id }}</code></div><el-tag :type="row.archived ? 'info' : row.status === 'ready' ? 'success' : 'warning'">{{ row.archived ? '已归档' : row.status }}</el-tag></div><p>{{ types.find((item) => item.value === row.type)?.label ?? row.type }} · {{ row.executor_type }}</p><p class="muted">{{ row.host }}:{{ row.port }}</p><div><span class="muted">网络白名单</span><el-tag v-for="host in row.network ?? []" :key="host" size="small">{{ host }}</el-tag><span v-if="!(row.network ?? []).length" class="muted">未配置</span></div></el-card></div>
      <el-empty v-if="!envs.length && !loading" description="暂无执行环境" />
      <section v-if="selected" class="env-detail">
        <div class="head"><div><h3>{{ selected.name }}</h3><code>{{ selected.id }}</code><p>{{ selected.type.toUpperCase() }} · {{ selected.host }}:{{ selected.port }} · {{ selected.username }}</p></div><div v-if="canWrite"><el-button @click="openEdit">编辑</el-button><el-button data-test="archive-env" @click="archiveSelected">{{ selected.archived ? '恢复' : '归档' }}</el-button><el-button data-test="env-usage" @click="loadUsage">查看引用</el-button></div></div>
        <el-descriptions :column="3" border><el-descriptions-item label="执行器">{{ selected.executor_type }}</el-descriptions-item><el-descriptions-item label="状态">{{ selected.status }}</el-descriptions-item><el-descriptions-item label="Vault 引用">{{ selected.vault_ref || '无' }}</el-descriptions-item></el-descriptions>
        <el-alert v-if="usage" :closable="false" type="info" title="真实引用关系">
          <p>Agent IDs：{{ usage.agent_ids.join('、') || '无' }}</p><p>测试计划 IDs：{{ usage.plan_ids.join('、') || '无' }}</p><p>{{ usage.can_archive ? '当前可归档' : '仍有启用中的 Agent 或执行中计划，暂不可归档' }}</p>
        </el-alert>
      </section>
    </el-card>

    <el-dialog v-model="editorVisible" :title="editing ? '编辑执行环境' : '新建执行环境'" width="620px">
      <el-form label-position="top">
        <el-form-item label="名称"><el-input v-model="form.name" /></el-form-item>
        <div class="grid"><el-form-item label="类型"><el-select v-model="form.type" @change="onTypeChange"><el-option v-for="item in types" :key="item.value" :label="item.label" :value="item.value" /></el-select></el-form-item><el-form-item label="状态"><el-select v-model="form.status"><el-option label="ready" value="ready" /><el-option label="maintenance" value="maintenance" /><el-option label="offline" value="offline" /><el-option label="error" value="error" /></el-select></el-form-item></div>
        <el-form-item label="主机 / Endpoint"><el-input v-model="form.host" placeholder="10.0.0.8 或 grid.example.test" /></el-form-item>
        <div class="grid"><el-form-item label="端口"><el-input-number v-model="form.port" :min="1" :max="65535" /></el-form-item><el-form-item label="用户名"><el-input v-model="form.username" /></el-form-item></div>
        <el-form-item label="执行器"><el-select v-model="form.executor_type"><el-option v-for="item in ['ssh','winrm','playwright','appium','http']" :key="item" :value="item" :label="item" /></el-select></el-form-item>
        <el-form-item label="Vault 引用（不得填写密码或私钥）"><el-input v-model="form.vault_ref" placeholder="vault/project/env/credential" /></el-form-item>
        <el-form-item label="网络白名单（逗号分隔）"><el-input v-model="networkText" placeholder="api.example.com, grid.example.test" /></el-form-item>
      </el-form>
      <template #footer><el-button @click="editorVisible = false">取消</el-button><el-button type="primary" :loading="submitting" @click="submit">保存</el-button></template>
    </el-dialog>
  </div>
</template>

<style scoped>
.env-page{padding:20px}.env-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:12px;margin-bottom:16px}.execution-env-card{cursor:pointer}.execution-env-card.selected{border-color:var(--primary,#5566e5)}.execution-env-card .el-tag{margin:2px}.muted{color:var(--text-2,#8a94ad)}.head{display:flex;justify-content:space-between;align-items:center;gap:12px}.head h2,.head h3{margin:0 0 6px}.head p{margin:0;color:var(--el-text-color-secondary)}.env-detail{margin-top:22px;border-top:1px solid var(--el-border-color);padding-top:18px}.env-detail .el-alert{margin-top:16px}.grid{display:grid;grid-template-columns:1fr 1fr;gap:12px}code{word-break:break-all}
</style>
