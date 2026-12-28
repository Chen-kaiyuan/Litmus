<template>
  <div class="page">
    <div class="page-header">
      <div><h1>安全与 Worker</h1><p class="subtitle">只写不回显 · AES-256-GCM · 按 URL 模式匹配注入</p></div>
      <div>
        <el-button @click="refreshAll">刷新</el-button>
        <el-button v-if="tab === 'vault'" type="primary" @click="openSecretEditor()">新建凭据</el-button>
        <el-button v-if="tab === 'workers'" type="primary" @click="workerDialog = true">新建 Worker</el-button>
      </div>
    </div>
    <el-alert type="info" :closable="false" show-icon title="凭据仅在受控请求目标中解密注入；列表、日志与审计永不返回明文。" class="security-note" />
    <el-tabs v-model="tab" class="vault-tabs">
      <el-tab-pane label="Vault" name="vault">
        <el-input v-model="secretSearch" placeholder="搜索名称、用途或作用域" clearable class="search" />
        <el-table v-loading="loading" :data="filteredSecrets" row-key="id" empty-text="暂无凭据">
          <el-table-column prop="name" label="名称" min-width="150" />
          <el-table-column prop="type" label="类型" width="100" />
          <el-table-column label="作用域" width="90"><template #default="{ row }"><el-tag size="small" :type="row.scope === 'shared' ? 'success' : 'info'">{{ row.scope === 'shared' ? '共享' : '私有' }}</el-tag></template></el-table-column>
          <el-table-column prop="masked_value" label="脱敏值" min-width="150" />
          <el-table-column label="版本" width="70"><template #default="{ row }">v{{ row.version }}</template></el-table-column>
          <el-table-column label="轮换" min-width="150"><template #default="{ row }"><el-tag size="small" :type="row.rotation_due ? 'danger' : 'success'">{{ row.rotation_due ? '已到期' : `${row.rotation_interval_days || '不'} 天轮换` }}</el-tag><div class="muted">{{ formatTime(row.next_rotation_at) }}</div></template></el-table-column>
          <el-table-column label="操作" width="330" fixed="right"><template #default="{ row }"><el-button link type="primary" @click="openSecretEditor(row)">编辑</el-button><el-button link type="primary" @click="openRotate(row)">轮换</el-button><el-button link @click="openGrant(row)">授权</el-button><el-button link type="danger" @click="removeSecret(row)">删除</el-button></template></el-table-column>
        </el-table>
      </el-tab-pane>
      <el-tab-pane label="Worker" name="workers">
        <el-input v-model="workerSearch" placeholder="搜索 Worker、主机、标签" clearable class="search" />
        <el-table v-loading="loading" :data="filteredWorkers" row-key="id" empty-text="暂无 Worker">
          <el-table-column type="expand"><template #default="{ row }"><div class="worker-detail"><div><strong>能力：</strong>{{ row.capabilities.join('、') || '未上报' }}</div><div><strong>环境：</strong><code>{{ JSON.stringify(row.environment_info) }}</code></div><div><strong>可执行 Agent：</strong>{{ row.agent_ids.length ? row.agent_ids.join('、') : '全部项目 Agent' }}</div><div><strong>回调：</strong>{{ row.callback_url || '未配置' }}</div></div></template></el-table-column>
          <el-table-column prop="name" label="名称" min-width="140" />
          <el-table-column label="状态" width="105"><template #default="{ row }"><el-tag size="small" :type="workerStatusType(row.status)">{{ statusText(row.status) }}</el-tag></template></el-table-column>
          <el-table-column prop="hostname" label="主机" min-width="120" />
          <el-table-column label="版本 / 升级" min-width="125"><template #default="{ row }"><div>{{ row.version || '未注册' }}</div><el-tag v-if="row.upgrade_status === 'rolling'" size="small" type="warning">rolling → {{ row.upgrade_target_version }}</el-tag></template></el-table-column>
          <el-table-column label="任务" width="90"><template #default="{ row }">{{ row.running_tasks }} / {{ row.waiting_tasks }}</template></el-table-column>
          <el-table-column label="心跳" min-width="145"><template #default="{ row }">{{ formatTime(row.last_heartbeat_at) }}</template></el-table-column>
          <el-table-column label="操作" width="270" fixed="right"><template #default="{ row }"><el-button link type="primary" @click="openUpgrade(row)">滚动升级</el-button><el-button link type="primary" @click="rotateToken(row)">轮换 Token</el-button><el-button link :type="row.enabled ? 'danger' : 'success'" @click="toggleWorker(row)">{{ row.enabled ? '停止' : '启用' }}</el-button></template></el-table-column>
        </el-table>
      </el-tab-pane>
      <el-tab-pane label="注入测试" name="injection">
        <el-form label-width="110px" class="inject-form" @submit.prevent>
          <el-form-item label="Vault 凭据"><el-select v-model="injectForm.secret_id" placeholder="选择凭据" style="width:100%"><el-option v-for="secret in secrets" :key="secret.id" :label="`${secret.name} · v${secret.version}`" :value="secret.id" /></el-select></el-form-item>
          <el-form-item label="目标 URL"><el-input v-model="injectForm.target_url" placeholder="https://api.example.com/v1/models" /></el-form-item>
          <el-form-item label="请求方法"><el-select v-model="injectForm.method"><el-option v-for="method in ['GET','POST','PUT','PATCH','DELETE']" :key="method" :value="method" /></el-select></el-form-item>
          <el-form-item label="请求体"><el-input v-model="injectForm.body" type="textarea" :rows="4" placeholder="可选；最大 1 MiB" /></el-form-item>
          <el-form-item><el-button type="primary" :loading="injecting" :disabled="!injectForm.secret_id || !injectForm.target_url" @click="testInjection">测试注入</el-button></el-form-item>
        </el-form>
        <el-alert v-if="injectionResult" type="success" :closable="false" title="目标在白名单内，受控请求已完成凭据注入" :description="`请求头 ${injectionResult.header_name} · 凭据版本 v${injectionResult.version}；响应不包含明文或完整请求头。`" />
        <el-alert v-else type="info" :closable="false" title="非白名单目标将被拒绝，并记录安全审计。" />
      </el-tab-pane>
      <el-tab-pane label="审计" name="audit">
        <div class="audit-filters"><el-select v-model="auditFilter.resource_type" clearable placeholder="全部资源"><el-option label="Vault 凭据" value="vault_secret" /><el-option label="Worker" value="worker" /></el-select><el-input v-model="auditFilter.resource_id" placeholder="资源 ID（可选）" clearable /><el-button @click="loadAudits">查询</el-button></div>
        <el-table v-loading="loading" :data="audits" row-key="id" empty-text="暂无安全审计">
          <el-table-column label="时间" min-width="160"><template #default="{ row }">{{ formatTime(row.created_at) }}</template></el-table-column>
          <el-table-column prop="actor_user_id" label="操作人" width="130"><template #default="{ row }">{{ row.actor_user_id || 'Worker' }}</template></el-table-column>
          <el-table-column prop="action" label="动作" min-width="190" />
          <el-table-column label="资源" min-width="140"><template #default="{ row }">{{ row.resource_type }} / {{ row.resource_id || '—' }}</template></el-table-column>
          <el-table-column type="expand"><template #default="{ row }"><pre class="audit-json">{{ JSON.stringify(row.details, null, 2) }}</pre></template></el-table-column>
        </el-table>
      </el-tab-pane>
    </el-tabs>

    <el-dialog v-model="secretDialog" :title="editingSecret ? '编辑凭据元数据' : '新建凭据'" width="600px" destroy-on-close>
      <el-form label-width="110px" @submit.prevent>
        <el-form-item label="名称" required><el-input v-model="secretForm.name" /></el-form-item>
        <template v-if="!editingSecret"><el-form-item label="类型"><el-select v-model="secretForm.type"><el-option label="Bearer" value="bearer" /><el-option label="API Key" value="api_key" /><el-option label="自定义请求头" value="header" /><el-option label="Basic" value="basic" /></el-select></el-form-item><el-form-item label="作用域"><el-radio-group v-model="secretForm.scope"><el-radio value="private">私有</el-radio><el-radio value="shared">共享</el-radio></el-radio-group></el-form-item></template>
        <el-form-item label="用途说明"><el-input v-model="secretForm.description" /></el-form-item>
        <el-form-item v-if="!editingSecret" :label="secretForm.type === 'basic' ? 'Basic 值' : '凭据明文'" required><el-input v-model="secretForm.value" type="password" show-password autocomplete="new-password" /></el-form-item>
        <el-form-item v-if="!editingSecret && secretForm.type !== 'bearer'" label="请求头"><el-input v-model="secretForm.header_name" /></el-form-item>
        <el-form-item label="URL 白名单" required><el-input v-model="secretForm.patterns" type="textarea" :rows="3" placeholder="每行一个，如 https://*.example.com/v1/*" /></el-form-item>
        <el-form-item label="轮换天数"><el-input-number v-model="secretForm.rotation_interval_days" :min="0" :max="3650" /><span class="form-tip">0 表示不自动到期</span></el-form-item>
      </el-form>
      <template #footer><el-button @click="secretDialog = false">取消</el-button><el-button type="primary" :loading="saving" @click="saveSecret">保存</el-button></template>
    </el-dialog>

    <el-dialog v-model="rotateDialog" title="轮换凭据" width="480px" destroy-on-close><el-alert type="warning" :closable="false" title="保存后立即使用新版本；旧明文不会显示。" /><el-input v-model="rotateValue" type="password" show-password autocomplete="new-password" placeholder="输入新凭据明文" class="dialog-gap" /><template #footer><el-button @click="rotateDialog = false">取消</el-button><el-button type="primary" :disabled="!rotateValue" :loading="saving" @click="saveRotation">确认轮换</el-button></template></el-dialog>
    <el-dialog v-model="grantDialog" title="共享授权" width="480px" destroy-on-close><el-input v-model="grantUserID" placeholder="授权用户 ID" /><el-radio-group v-model="grantMode" class="dialog-gap"><el-radio value="grant">授权</el-radio><el-radio value="revoke">撤销</el-radio></el-radio-group><template #footer><el-button @click="grantDialog = false">取消</el-button><el-button type="primary" :disabled="!grantUserID" :loading="saving" @click="saveGrant">保存</el-button></template></el-dialog>
    <el-dialog v-model="workerDialog" title="新建 Worker" width="520px" destroy-on-close><el-form label-width="110px"><el-form-item label="名称" required><el-input v-model="workerForm.name" /></el-form-item><el-form-item label="标签"><el-input v-model="workerForm.labels" placeholder="逗号分隔，如 macos,ui" /></el-form-item><el-form-item label="可执行 Agent"><el-select v-model="workerForm.agent_ids" multiple clearable placeholder="留空表示全部项目 Agent" style="width:100%"><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="agent.id" /></el-select></el-form-item></el-form><template #footer><el-button @click="workerDialog = false">取消</el-button><el-button type="primary" :disabled="!workerForm.name" :loading="saving" @click="saveWorker">创建</el-button></template></el-dialog>
    <el-dialog v-model="tokenDialog" title="保存注册 Token" width="560px"><el-alert type="warning" :closable="false" title="Token 仅显示这一次，请立即复制并安全保存。" /><el-input v-model="registrationToken" readonly class="dialog-gap"><template #append><el-button @click="copyToken">复制</el-button></template></el-input><template #footer><el-button type="primary" @click="tokenDialog = false">我已保存</el-button></template></el-dialog>
    <el-dialog v-model="upgradeDialog" title="滚动升级 Worker" width="460px" destroy-on-close><el-input v-model="upgradeVersion" placeholder="目标版本，如 2.2.0" /><p class="muted">状态进入 rolling；Worker 以目标版本心跳上报后才标记 completed。</p><template #footer><el-button @click="upgradeDialog = false">取消</el-button><el-button type="primary" :disabled="!upgradeVersion" :loading="saving" @click="saveUpgrade">开始升级</el-button></template></el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useRoute } from 'vue-router'
import { useProjectsStore } from '@/stores/projects'
import { listAgentCatalog, type AgentCatalogItem } from '@/api/agents'
import { createVaultSecret, createWorker, deleteVaultSecret, injectVaultSecret, listSecurityAudits, listVaultSecrets, listWorkers, rotateVaultSecret, rotateWorkerToken, setVaultGrant, setWorkerEnabled, updateVaultSecret, upgradeWorker, type SecurityAudit, type VaultInjectionResult, type VaultSecret, type VaultSecretInput, type Worker } from '@/api/vault'

const route = useRoute(), projects = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? projects.current?.id ?? ''))
const tab = ref('vault')
const loading = ref(false)
const saving = ref(false)
const injecting = ref(false)
const secrets = ref<VaultSecret[]>([])
const workers = ref<Worker[]>([])
const audits = ref<SecurityAudit[]>([])
const agents = ref<AgentCatalogItem[]>([])
const secretSearch = ref('')
const workerSearch = ref('')
const secretDialog = ref(false)
const rotateDialog = ref(false)
const grantDialog = ref(false)
const workerDialog = ref(false)
const tokenDialog = ref(false)
const upgradeDialog = ref(false)
const editingSecret = ref<VaultSecret | null>(null)
const activeSecret = ref<VaultSecret | null>(null)
const activeWorker = ref<Worker | null>(null)
const rotateValue = ref('')
const grantUserID = ref('')
const grantMode = ref('grant')
const registrationToken = ref('')
const upgradeVersion = ref('')
const injectionResult = ref<VaultInjectionResult | null>(null)
const auditFilter = ref({ resource_type: '', resource_id: '' })
const secretForm = ref({ name: '', type: 'bearer' as VaultSecretInput['type'], scope: 'private' as VaultSecretInput['scope'], description: '', value: '', header_name: 'Authorization', patterns: '', rotation_interval_days: 90 })
const workerForm = ref({ name: '', labels: '', agent_ids: [] as string[] })
const injectForm = ref({ secret_id: '', target_url: '', method: 'GET', body: '' })

const filteredSecrets = computed(() => { const q = secretSearch.value.toLowerCase(); return secrets.value.filter((item) => !q || `${item.name} ${item.description} ${item.scope}`.toLowerCase().includes(q)) })
const filteredWorkers = computed(() => { const q = workerSearch.value.toLowerCase(); return workers.value.filter((item) => !q || `${item.name} ${item.hostname} ${item.labels.join(' ')}`.toLowerCase().includes(q)) })

function errorMessage(err: unknown): string { return err instanceof Error ? err.message : '操作失败' }
function formatTime(value?: string): string { return value ? new Date(value).toLocaleString() : '—' }
function lines(value: string): string[] { return value.split('\n').map((item) => item.trim()).filter(Boolean) }
function statusText(status: string): string { return ({ online: '在线', idle: '空闲', executing: '执行中', pending: '待注册', offline: '离线', stopped: '已停止' } as Record<string, string>)[status] || status }
function workerStatusType(status: string): 'success' | 'warning' | 'info' | 'danger' { if (['online','idle','executing'].includes(status)) return 'success'; if (status === 'pending') return 'warning'; if (status === 'offline') return 'danger'; return 'info' }

async function loadSecrets(): Promise<void> { if (!projectId.value) return; secrets.value = await listVaultSecrets(projectId.value); if (!injectForm.value.secret_id && secrets.value.length) injectForm.value.secret_id = secrets.value[0].id }
async function loadWorkers(): Promise<void> { if (projectId.value) workers.value = await listWorkers(projectId.value) }
async function loadAudits(): Promise<void> { if (projectId.value) audits.value = await listSecurityAudits(projectId.value, { resource_type: auditFilter.value.resource_type || undefined, resource_id: auditFilter.value.resource_id || undefined }) }
async function refreshAll(): Promise<void> { if (!projectId.value) return; loading.value = true; try { await Promise.all([loadSecrets(), loadWorkers(), loadAudits()]); agents.value = await listAgentCatalog(projectId.value) } catch (err) { ElMessage.error(errorMessage(err)) } finally { loading.value = false } }

function openSecretEditor(row?: Record<string, unknown>): void { const secret = row as VaultSecret | undefined; editingSecret.value = secret || null; secretForm.value.name = secret?.name || ''; secretForm.value.type = secret?.type || 'bearer'; secretForm.value.scope = secret?.scope || 'private'; secretForm.value.description = secret?.description || ''; secretForm.value.value = ''; secretForm.value.header_name = secret?.header_name || 'Authorization'; secretForm.value.patterns = secret?.target_url_patterns.join('\n') || ''; secretForm.value.rotation_interval_days = secret?.rotation_interval_days ?? 90; secretDialog.value = true }
async function saveSecret(): Promise<void> { if (!projectId.value) return; saving.value = true; try { if (editingSecret.value) await updateVaultSecret(editingSecret.value.id, { name: secretForm.value.name, description: secretForm.value.description, target_url_patterns: lines(secretForm.value.patterns), rotation_interval_days: secretForm.value.rotation_interval_days }); else await createVaultSecret(projectId.value, { name: secretForm.value.name, type: secretForm.value.type, scope: secretForm.value.scope, description: secretForm.value.description, value: secretForm.value.value, header_name: secretForm.value.header_name, target_url_patterns: lines(secretForm.value.patterns), rotation_interval_days: secretForm.value.rotation_interval_days }); secretDialog.value = false; ElMessage.success('凭据已保存'); await Promise.all([loadSecrets(), loadAudits()]) } catch (err) { ElMessage.error(errorMessage(err)) } finally { saving.value = false } }
function openRotate(row: Record<string, unknown>): void { const secret = row as unknown as VaultSecret; activeSecret.value = secret; rotateValue.value = ''; rotateDialog.value = true }
async function saveRotation(): Promise<void> { if (!activeSecret.value) return; saving.value = true; try { await rotateVaultSecret(activeSecret.value.id, rotateValue.value); rotateDialog.value = false; rotateValue.value = ''; ElMessage.success('轮换完成'); await Promise.all([loadSecrets(), loadAudits()]) } catch (err) { ElMessage.error(errorMessage(err)) } finally { saving.value = false } }
function openGrant(row: Record<string, unknown>): void { const secret = row as unknown as VaultSecret; activeSecret.value = secret; grantUserID.value = ''; grantMode.value = 'grant'; grantDialog.value = true }
async function saveGrant(): Promise<void> { if (!activeSecret.value) return; saving.value = true; try { await setVaultGrant(activeSecret.value.id, grantUserID.value, grantMode.value === 'grant'); grantDialog.value = false; ElMessage.success('授权已更新'); await Promise.all([loadSecrets(), loadAudits()]) } catch (err) { ElMessage.error(errorMessage(err)) } finally { saving.value = false } }
async function removeSecret(row: Record<string, unknown>): Promise<void> { const secret = row as unknown as VaultSecret; try { await ElMessageBox.confirm(`删除凭据「${secret.name}」？`, '确认删除', { type: 'warning' }); await deleteVaultSecret(secret.id); await Promise.all([loadSecrets(), loadAudits()]) } catch (err) { if (err !== 'cancel') ElMessage.error(errorMessage(err)) } }
async function saveWorker(): Promise<void> { if (!projectId.value) return; saving.value = true; try { const worker = await createWorker(projectId.value, { name: workerForm.value.name, labels: workerForm.value.labels.split(',').map((item) => item.trim()).filter(Boolean), agent_ids: workerForm.value.agent_ids }); registrationToken.value = worker.registration_token || ''; workerDialog.value = false; tokenDialog.value = true; workerForm.value.name = ''; workerForm.value.labels = ''; workerForm.value.agent_ids = []; await Promise.all([loadWorkers(), loadAudits()]) } catch (err) { ElMessage.error(errorMessage(err)) } finally { saving.value = false } }
async function copyToken(): Promise<void> { await navigator.clipboard.writeText(registrationToken.value); ElMessage.success('已复制') }
async function toggleWorker(row: Record<string, unknown>): Promise<void> { const worker = row as unknown as Worker; try { await setWorkerEnabled(worker.id, !worker.enabled); await Promise.all([loadWorkers(), loadAudits()]) } catch (err) { ElMessage.error(errorMessage(err)) } }
async function rotateToken(row: Record<string, unknown>): Promise<void> { const worker = row as unknown as Worker; try { const rotated = await rotateWorkerToken(worker.id); registrationToken.value = rotated.registration_token || ''; tokenDialog.value = true; await Promise.all([loadWorkers(), loadAudits()]) } catch (err) { ElMessage.error(errorMessage(err)) } }
function openUpgrade(row: Record<string, unknown>): void { const worker = row as unknown as Worker; activeWorker.value = worker; upgradeVersion.value = ''; upgradeDialog.value = true }
async function saveUpgrade(): Promise<void> { if (!activeWorker.value) return; saving.value = true; try { await upgradeWorker(activeWorker.value.id, upgradeVersion.value); upgradeDialog.value = false; ElMessage.success('已进入 rolling，等待 Worker 以目标版本心跳确认'); await Promise.all([loadWorkers(), loadAudits()]) } catch (err) { ElMessage.error(errorMessage(err)) } finally { saving.value = false } }
async function testInjection(): Promise<void> { injecting.value = true; injectionResult.value = null; try { injectionResult.value = await injectVaultSecret(injectForm.value.secret_id, { target_url: injectForm.value.target_url, method: injectForm.value.method, body: injectForm.value.body }); await loadAudits() } catch (err) { ElMessage.error(errorMessage(err)); await loadAudits().catch(() => undefined) } finally { injecting.value = false } }

onMounted(() => { void refreshAll() })
</script>

<style scoped>
.page { padding: 24px; }
.page-header { display: flex; justify-content: space-between; gap: 16px; margin-bottom: 16px; }
h1 { margin: 0 0 6px; font-size: 24px; }
.subtitle, .muted { color: var(--el-text-color-secondary); font-size: 12px; }
.subtitle { margin: 0; }
.security-note { margin-bottom: 16px; }
.search { max-width: 420px; margin-bottom: 16px; }
.vault-tabs { min-height: 520px; }
.form-tip { margin-left: 10px; color: var(--el-text-color-secondary); }
.dialog-gap { margin-top: 16px; }
.inject-form { max-width: 760px; margin: 8px 0 18px; }
.worker-detail { display: grid; gap: 8px; padding: 8px 16px; }
.audit-filters { display: flex; gap: 10px; margin-bottom: 16px; }
.audit-json { max-height: 320px; overflow: auto; white-space: pre-wrap; word-break: break-all; }
</style>
