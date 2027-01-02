<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import ProtoIcon from '@/components/ProtoIcon.vue'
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
    <div class="page-h"><h1>环境与凭据库</h1><span class="sub">Environment 是蓝图，创建会话时固化为快照；密钥不进 Agent 定义</span><span class="sp"></span><a class="btn" :href="`/projects/${projectId}/vault`"><ProtoIcon name="lock" :size="15" />凭据库</a><button v-if="canWrite" class="btn p" @click="openCreate"><ProtoIcon name="plus" :size="15" />新建环境</button></div>
    <div class="grid g3" v-loading="loading"><div v-for="row in envs" :key="row.id" class="card execution-env-card" :class="{selected:selected?.id===row.id}" @click="selected=row;usage=null"><div class="cb"><div class="env-title"><ProtoIcon name="server" :size="18" /><b>{{ row.name }}</b><code class="mut sm">{{ row.id }}</code><span class="sp"></span><span class="chip" :class="row.archived?'':row.status==='ready'?'g':'o'">{{ row.archived?'已归档':row.status }}</span></div><div class="mut sm env-type">{{ types.find(item=>item.value===row.type)?.label ?? row.type }} · {{ row.executor_type }}</div><div class="kv"><span>凭据</span><b class="mono">{{ row.vault_ref || '无' }}</b><span>用途</span><b>{{ row.host }}:{{ row.port }}</b><span>网络</span><b>{{ (row.network || []).join(', ') || '未配置白名单' }}</b></div><div class="env-actions"><button class="btn sm" @click.stop="selected=row;openEdit()">编辑</button><button class="btn sm" data-test="archive-env" @click.stop="selected=row;archiveSelected()">{{ row.archived?'恢复':'归档' }}</button><button class="btn sm" data-test="env-usage" @click.stop="selected=row;loadUsage()">查看引用</button></div></div></div></div><div v-if="!envs.length&&!loading" class="empty">暂无执行环境</div>
    <div class="card snapshot-note"><div class="cb"><ProtoIcon name="shield" :size="17" /> <b>env_snapshot 不可变：</b><span class="mut sm">会话启动时固化执行器、地址、网络白名单与 vault_ref；密钥仅在执行前从 Vault 注入。修改环境不影响在跑会话。</span></div></div>
    <div v-if="usage" class="card"><div class="ch">真实引用关系</div><div class="cb sm"><p>Agent IDs：{{ usage.agent_ids.join('、') || '无' }}</p><p>测试计划 IDs：{{ usage.plan_ids.join('、') || '无' }}</p><p>{{ usage.can_archive?'当前可归档':'仍有启用中的 Agent 或执行中计划，暂不可归档' }}</p></div></div>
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
.execution-env-card{cursor:pointer}.execution-env-card.selected{border-color:var(--p)}.env-title{display:flex;align-items:center;gap:7px}.env-type{margin:8px 0 12px}.env-actions{display:flex;gap:5px;margin-top:12px}.snapshot-note{margin-top:14px}.snapshot-note .cb{display:flex;align-items:center;gap:6px}.empty{padding:24px;color:var(--mut)}
</style>
