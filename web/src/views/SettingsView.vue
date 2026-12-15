<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { createPat, changePassword, errorMessage, listPats, revokePat } from '@/api/litmus'
import type { PatCreated, PatInfo } from '@/api/types'
import { formatDateTime } from '@/utils/format'

// 个人设置页（登录即可见）：个人访问令牌管理 + 自助修改密码。
// 创建对话框仅填名称（scope 缺省=全开）；创建响应中的明文 token 只在本页弹一次
//（警告文案 + 复制按钮），关闭后不可再查看（后端库内只存哈希）。
// 吊销走 confirm，幂等（204）。改密验证旧密码，成功后其他登录会话被后端吊销。
const { t } = useI18n()

const pats = ref<PatInfo[]>([])
const loading = ref(false)

const createVisible = ref(false)
const createSubmitting = ref(false)
const createFormRef = ref<FormInstance>()
const createForm = reactive({ name: '' })
const createRules: FormRules = {
  name: [{ required: true, message: t('settings.pat.nameRequired'), trigger: 'blur' }],
}

/** 创建结果（含一次性明文 token）；关闭结果视图即清空，不可再看 */
const created = ref<PatCreated | null>(null)
const revoking = ref(false)

onMounted(() => void fetchPats())

async function fetchPats(): Promise<void> {
  loading.value = true
  try {
    pats.value = await listPats()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function openCreate(): void {
  createForm.name = ''
  created.value = null
  createVisible.value = true
}

async function submitCreate(): Promise<void> {
  if (createSubmitting.value) return
  const valid = await createFormRef.value?.validate().catch(() => false)
  if (!valid) return
  createSubmitting.value = true
  try {
    // 明文 token 仅出现在本次响应，保存到 created 一次性展示
    created.value = await createPat({ name: createForm.name.trim() })
    ElMessage.success(t('settings.pat.created'))
    await fetchPats()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    createSubmitting.value = false
  }
}

/** 关闭创建对话框：明文 token 随之丢弃 */
function closeCreate(): void {
  createVisible.value = false
  created.value = null
}

async function copyToken(): Promise<void> {
  if (!created.value) return
  try {
    await navigator.clipboard.writeText(created.value.token)
    ElMessage.success(t('settings.pat.copied'))
  } catch {
    ElMessage.error(t('settings.pat.copyFailed'))
  }
}

function openDocs(): void {
  window.open('/docs', '_blank', 'noopener')
}

function onRevoke(row: PatInfo): void {
  ElMessageBox.confirm(t('settings.pat.revokeConfirm', { name: row.name }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('settings.pat.revoke'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      if (revoking.value) return
      revoking.value = true
      try {
        await revokePat(row.id)
        ElMessage.success(t('settings.pat.revoked'))
        await fetchPats()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      } finally {
        revoking.value = false
      }
    })
    .catch(() => {})
}

// ---- 修改密码 ----

const pwdFormRef = ref<FormInstance>()
const pwdSubmitting = ref(false)
const pwdForm = reactive({ old_password: '', new_password: '', confirm: '' })
const pwdRules: FormRules = {
  old_password: [{ required: true, message: t('settings.password.oldRequired'), trigger: 'blur' }],
  new_password: [
    { required: true, message: t('settings.password.newRequired'), trigger: 'blur' },
    { max: 128, message: t('settings.password.tooLong'), trigger: 'blur' },
  ],
  confirm: [
    { required: true, message: t('settings.password.confirmRequired'), trigger: 'blur' },
    {
      validator: (_rule, value, callback) => {
        if (value !== pwdForm.new_password) callback(new Error(t('settings.password.mismatch')))
        else callback()
      },
      trigger: 'blur',
    },
  ],
}

async function submitPassword(): Promise<void> {
  if (pwdSubmitting.value) return
  const valid = await pwdFormRef.value?.validate().catch(() => false)
  if (!valid) return
  pwdSubmitting.value = true
  try {
    await changePassword({ old_password: pwdForm.old_password, new_password: pwdForm.new_password })
    ElMessage.success(t('settings.password.success'))
    pwdFormRef.value?.resetFields()
  } catch (err) {
    // 旧密码不正确等 400 提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    pwdSubmitting.value = false
  }
}
</script>

<template>
  <div class="settings-page">
    <div class="page-head">
      <h1>{{ t('settings.title') }}</h1>
      <p class="subtitle">{{ t('settings.subtitle') }}</p>
    </div>

    <section class="settings-card">
      <h2>{{ t('settings.docs.cardTitle') }}</h2>
      <p class="section-hint">{{ t('settings.docs.subtitle') }}</p>
      <div class="card-actions docs-actions">
        <el-button type="primary" plain @click="openDocs">{{ t('settings.docs.open') }}</el-button>
      </div>
    </section>

    <section class="settings-card">
      <h2>{{ t('settings.pat.cardTitle') }}</h2>
      <p class="section-hint">{{ t('settings.pat.subtitle') }}</p>
      <el-table :data="pats" v-loading="loading" :empty-text="t('settings.pat.empty')">
        <el-table-column prop="name" :label="t('settings.pat.fields.name')" min-width="180" show-overflow-tooltip />
        <el-table-column :label="t('settings.pat.fields.createdAt')" width="180">
          <template #default="{ row }">{{ formatDateTime((row as PatInfo).created_at) }}</template>
        </el-table-column>
        <el-table-column :label="t('settings.pat.fields.lastUsedAt')" width="180">
          <template #default="{ row }">
            <span v-if="(row as PatInfo).last_used_at">{{ formatDateTime((row as PatInfo).last_used_at) }}</span>
            <span v-else class="none-text">{{ t('settings.pat.neverUsed') }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('settings.pat.fields.status')" width="100">
          <template #default="{ row }">
            <el-tag
              v-if="(row as PatInfo).revoked_at"
              size="small"
              type="info"
              disable-transitions
            >
              {{ t('settings.pat.revoked') }}
            </el-tag>
            <el-tag v-else size="small" type="success" disable-transitions>{{ t('settings.pat.active') }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column width="100">
          <template #default="{ row }">
            <el-button
              size="small"
              text
              type="danger"
              :disabled="!!(row as PatInfo).revoked_at"
              @click="onRevoke(row as PatInfo)"
            >
              {{ t('settings.pat.revoke') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
      <div class="card-actions">
        <el-button type="primary" @click="openCreate">{{ t('settings.pat.create') }}</el-button>
      </div>
    </section>

    <section class="settings-card">
      <h2>{{ t('settings.password.title') }}</h2>
      <el-form ref="pwdFormRef" :model="pwdForm" :rules="pwdRules" label-width="88px">
        <el-form-item :label="t('settings.password.oldPassword')" prop="old_password">
          <el-input v-model="pwdForm.old_password" type="password" show-password maxlength="128" />
        </el-form-item>
        <el-form-item :label="t('settings.password.newPassword')" prop="new_password">
          <el-input v-model="pwdForm.new_password" type="password" show-password maxlength="128" />
        </el-form-item>
        <el-form-item :label="t('settings.password.confirmPassword')" prop="confirm">
          <el-input v-model="pwdForm.confirm" type="password" show-password maxlength="128" />
        </el-form-item>
      </el-form>
      <div class="card-actions">
        <el-button type="primary" :loading="pwdSubmitting" @click="submitPassword">
          {{ t('common.save') }}
        </el-button>
      </div>
    </section>

    <el-dialog
      v-model="createVisible"
      :title="t('settings.pat.createTitle')"
      width="520px"
      :close-on-click-modal="false"
      @close="closeCreate"
    >
      <template v-if="!created">
        <el-form ref="createFormRef" :model="createForm" :rules="createRules" label-width="88px">
          <el-form-item :label="t('settings.pat.fields.name')" prop="name">
            <el-input v-model="createForm.name" maxlength="64" :placeholder="t('settings.pat.namePlaceholder')" />
          </el-form-item>
        </el-form>
        <p class="create-hint">{{ t('settings.pat.scopeHint') }}</p>
      </template>
      <template v-else>
        <el-alert :title="t('settings.pat.tokenWarning')" type="warning" :closable="false" show-icon />
        <el-input :model-value="created.token" readonly class="token-input">
          <template #append>
            <el-button @click="copyToken">{{ t('settings.pat.copy') }}</el-button>
          </template>
        </el-input>
      </template>
      <template #footer>
        <template v-if="!created">
          <el-button @click="createVisible = false">{{ t('common.cancel') }}</el-button>
          <el-button type="primary" :loading="createSubmitting" @click="submitCreate">
            {{ t('common.create') }}
          </el-button>
        </template>
        <el-button v-else type="primary" @click="closeCreate">{{ t('common.close') }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.settings-page {
  max-width: 960px;
  margin: 0 auto;
}

.page-head h1 {
  margin: 0;
  font-size: 20px;
}

.subtitle {
  margin: 4px 0 20px;
  font-size: 13px;
  color: #86909c;
}

.settings-card {
  padding: 16px 20px;
  margin-bottom: 16px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.settings-card h2 {
  margin: 0 0 16px;
  font-size: 15px;
}

.section-hint {
  margin: 0 0 12px;
  font-size: 12px;
  color: #86909c;
}

.card-actions {
  margin-top: 16px;
  text-align: right;
}

.docs-actions {
  text-align: left;
  margin-top: 4px;
}

.none-text {
  font-size: 13px;
  color: #86909c;
}

.create-hint {
  margin: 0 0 4px;
  font-size: 12px;
  color: #86909c;
}

.token-input {
  margin-top: 12px;
}
</style>
