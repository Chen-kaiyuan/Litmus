<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { createUser, deleteUser, errorMessage, listJobRoles, listUsers, updateUser } from '@/api/litmus'
import type { JobRoleInfo, UserInfo } from '@/api/types'
import { useAuthStore } from '@/stores/auth'

// 用户管理页（仅全局管理员，路由入口由左侧导航 is_admin 控制）：
// 用户列表（用户名/显示名/身份 job_role/管理员标记）+ 新建用户对话框 + 行操作
// （重置密码/修改显示名/修改身份/删除）。契约见 openapi users：创建撞名 409、
// PATCH 至少提供 display_name/job_role/password 之一、删除被引用 409 带明细。
// 身份为严格字典（job_role 必须命中 /job-roles 字典；改身份与新建用户的下拉数据源）。
const { t } = useI18n()
const auth = useAuthStore()

const users = ref<UserInfo[]>([])
const loading = ref(false)

// 身份字典候选（严格模式：仅字典内取值；对话框打开时惰性加载，含 loading）
const jobRoles = ref<JobRoleInfo[]>([])
const jobRoleOptionsLoading = ref(false)

const createVisible = ref(false)
const createSubmitting = ref(false)
const createFormRef = ref<FormInstance>()
const createForm = reactive({ username: '', password: '', displayName: '', jobRole: '' })
const createRules: FormRules = {
  username: [{ required: true, message: t('users.dialog.usernameRequired'), trigger: 'blur' }],
  password: [{ required: true, message: t('users.dialog.passwordRequired'), trigger: 'blur' }],
}

const actionUser = ref<UserInfo | null>(null)
const resetVisible = ref(false)
const resetSubmitting = ref(false)
const resetFormRef = ref<FormInstance>()
const resetForm = reactive({ password: '' })
const resetRules: FormRules = {
  password: [{ required: true, message: t('users.reset.passwordRequired'), trigger: 'blur' }],
}

const renameVisible = ref(false)
const renameSubmitting = ref(false)
const renameFormRef = ref<FormInstance>()
const renameForm = reactive({ displayName: '' })
const renameRules: FormRules = {
  displayName: [{ required: true, message: t('users.rename.nameRequired'), trigger: 'blur' }],
}

const jobRoleVisible = ref(false)
const jobRoleSubmitting = ref(false)
const jobRoleForm = reactive({ jobRole: '' })

onMounted(() => void fetchUsers())

// loadJobRoleOptions 惰性拉身份字典（首次加载后复用缓存；失败提示后允许重试）。
async function loadJobRoleOptions(): Promise<void> {
  if (jobRoleOptionsLoading.value || jobRoles.value.length > 0) return
  jobRoleOptionsLoading.value = true
  try {
    jobRoles.value = await listJobRoles()
  } catch (err) {
    // 403 等后端文案直接透出（下拉保持空，保存时后端严格校验兜底）
    ElMessage.error(errorMessage(err))
  } finally {
    jobRoleOptionsLoading.value = false
  }
}

async function fetchUsers(): Promise<void> {
  loading.value = true
  try {
    users.value = await listUsers()
  } catch (err) {
    // 非管理员 403 等后端文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function openCreate(): void {
  createForm.username = ''
  createForm.password = ''
  createForm.displayName = ''
  createForm.jobRole = ''
  createVisible.value = true
  void loadJobRoleOptions()
}

async function submitCreate(): Promise<void> {
  if (createSubmitting.value) return
  const valid = await createFormRef.value?.validate().catch(() => false)
  if (!valid) return
  createSubmitting.value = true
  try {
    await createUser({
      username: createForm.username.trim(),
      password: createForm.password,
      display_name: createForm.displayName.trim() || undefined,
      // 不选身份则不传字段（后端落 NULL）；选值必命中字典（下拉数据源即字典）
      job_role: createForm.jobRole || undefined,
    })
    ElMessage.success(t('users.dialog.created'))
    createVisible.value = false
    await fetchUsers()
  } catch (err) {
    // 用户名已存在 409 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    createSubmitting.value = false
  }
}

function openReset(row: UserInfo): void {
  actionUser.value = row
  resetForm.password = ''
  resetVisible.value = true
}

async function submitReset(): Promise<void> {
  if (resetSubmitting.value || !actionUser.value) return
  const valid = await resetFormRef.value?.validate().catch(() => false)
  if (!valid) return
  resetSubmitting.value = true
  try {
    await updateUser(actionUser.value.id, { password: resetForm.password })
    ElMessage.success(t('users.reset.done'))
    resetVisible.value = false
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    resetSubmitting.value = false
  }
}

function openRename(row: UserInfo): void {
  actionUser.value = row
  renameForm.displayName = row.display_name
  renameVisible.value = true
}

async function submitRename(): Promise<void> {
  if (renameSubmitting.value || !actionUser.value) return
  const valid = await renameFormRef.value?.validate().catch(() => false)
  if (!valid) return
  renameSubmitting.value = true
  try {
    const updated = await updateUser(actionUser.value.id, {
      display_name: renameForm.displayName.trim(),
    })
    ElMessage.success(t('users.rename.done'))
    renameVisible.value = false
    replaceRow(updated)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    renameSubmitting.value = false
  }
}

function replaceRow(updated: UserInfo): void {
  const idx = users.value.findIndex((u) => u.id === updated.id)
  if (idx >= 0) users.value.splice(idx, 1, updated)
}

function openJobRole(row: UserInfo): void {
  actionUser.value = row
  jobRoleForm.jobRole = row.job_role ?? ''
  jobRoleVisible.value = true
  void loadJobRoleOptions()
}

async function submitJobRole(): Promise<void> {
  if (jobRoleSubmitting.value || !actionUser.value) return
  jobRoleSubmitting.value = true
  try {
    const updated = await updateUser(actionUser.value.id, {
      // 留空保存 = 显式传 null 清除身份（清空无需命中字典）
      job_role: jobRoleForm.jobRole || null,
    })
    ElMessage.success(t('users.jobRole.done'))
    jobRoleVisible.value = false
    replaceRow(updated)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    jobRoleSubmitting.value = false
  }
}

function onDeleteUser(row: UserInfo): void {
  ElMessageBox.confirm(t('users.delete.confirm', { name: row.username }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteUser(row.id)
        ElMessage.success(t('users.delete.done'))
        await fetchUsers()
      } catch (err) {
        // 409 引用明细（创建的数据等）与禁删防线文案直接透出
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div class="users-page">
    <div class="page-head">
      <div>
        <h1>{{ t('users.title') }}</h1>
        <p class="subtitle">{{ t('users.subtitle') }}</p>
      </div>
      <el-button type="primary" @click="openCreate">{{ t('users.create') }}</el-button>
    </div>

    <section class="users-main">
      <el-table :data="users" v-loading="loading" :empty-text="t('users.empty')">
        <el-table-column prop="username" :label="t('users.fields.username')" min-width="160" show-overflow-tooltip />
        <el-table-column prop="display_name" :label="t('users.fields.displayName')" min-width="160" show-overflow-tooltip />
        <el-table-column :label="t('users.fields.jobRole')" width="120">
          <template #default="{ row }">
            <el-tag
              v-if="(row as UserInfo).job_role"
              size="small"
              type="info"
              effect="plain"
              disable-transitions
            >
              {{ (row as UserInfo).job_role }}
            </el-tag>
            <span v-else class="none-text">—</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('users.fields.isAdmin')" width="100">
          <template #default="{ row }">
            <el-tag v-if="(row as UserInfo).is_admin" size="small" type="warning" disable-transitions>
              {{ t('users.adminTag') }}
            </el-tag>
            <span v-else class="none-text">—</span>
          </template>
        </el-table-column>
        <el-table-column width="320">
          <template #default="{ row }">
            <el-button size="small" text type="primary" @click="openReset(row as UserInfo)">
              {{ t('users.actions.resetPassword') }}
            </el-button>
            <el-button size="small" text type="primary" @click="openRename(row as UserInfo)">
              {{ t('users.actions.rename') }}
            </el-button>
            <el-button size="small" text type="primary" @click="openJobRole(row as UserInfo)">
              {{ t('users.actions.jobRole') }}
            </el-button>
            <el-button
              v-if="(row as UserInfo).id !== auth.user?.id"
              size="small"
              text
              type="danger"
              @click="onDeleteUser(row as UserInfo)"
            >
              {{ t('common.delete') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>

    <el-dialog
      v-model="createVisible"
      :title="t('users.dialog.createTitle')"
      width="480px"
      :close-on-click-modal="false"
    >
      <el-form ref="createFormRef" :model="createForm" :rules="createRules" label-width="88px">
        <el-form-item :label="t('users.fields.username')" prop="username">
          <el-input v-model="createForm.username" maxlength="64" />
          <div class="field-hint">{{ t('users.dialog.usernameHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('users.dialog.initialPassword')" prop="password">
          <el-input v-model="createForm.password" type="password" show-password maxlength="128" />
        </el-form-item>
        <el-form-item :label="t('users.fields.displayName')">
          <el-input v-model="createForm.displayName" maxlength="128" />
          <div class="field-hint">{{ t('users.dialog.displayNameHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('users.fields.jobRole')">
          <el-select
            v-model="createForm.jobRole"
            filterable
            clearable
            :loading="jobRoleOptionsLoading"
            style="width: 100%"
          >
            <el-option v-for="role in jobRoles" :key="role.id" :value="role.name" :label="role.name" />
          </el-select>
          <div class="field-hint">{{ t('users.dialog.jobRoleHint') }}</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="createVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="createSubmitting" @click="submitCreate">{{ t('common.create') }}</el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="resetVisible"
      :title="t('users.reset.title', { name: actionUser?.username ?? '' })"
      width="480px"
      :close-on-click-modal="false"
    >
      <el-form ref="resetFormRef" :model="resetForm" :rules="resetRules" label-width="88px">
        <el-form-item :label="t('users.dialog.newPassword')" prop="password">
          <el-input v-model="resetForm.password" type="password" show-password maxlength="128" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="resetVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="resetSubmitting" @click="submitReset">{{ t('common.confirm') }}</el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="renameVisible"
      :title="t('users.rename.title', { name: actionUser?.username ?? '' })"
      width="480px"
      :close-on-click-modal="false"
    >
      <el-form ref="renameFormRef" :model="renameForm" :rules="renameRules" label-width="88px">
        <el-form-item :label="t('users.fields.displayName')" prop="displayName">
          <el-input v-model="renameForm.displayName" maxlength="128" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="renameVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="renameSubmitting" @click="submitRename">{{ t('common.save') }}</el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="jobRoleVisible"
      :title="t('users.jobRole.title', { name: actionUser?.username ?? '' })"
      width="480px"
      :close-on-click-modal="false"
    >
      <el-form label-width="88px">
        <el-form-item :label="t('users.fields.jobRole')">
          <el-select
            v-model="jobRoleForm.jobRole"
            filterable
            clearable
            :loading="jobRoleOptionsLoading"
            style="width: 100%"
          >
            <el-option v-for="role in jobRoles" :key="role.id" :value="role.name" :label="role.name" />
          </el-select>
          <div class="field-hint">{{ t('users.jobRole.hint') }}</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="jobRoleVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="jobRoleSubmitting" @click="submitJobRole">{{ t('common.save') }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.users-page {
  max-width: 960px;
  margin: 0 auto;
}

.page-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 20px;
}

.page-head h1 {
  margin: 0;
  font-size: 20px;
}

.subtitle {
  margin: 4px 0 0;
  font-size: 13px;
  color: #86909c;
}

.users-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.none-text {
  font-size: 13px;
  color: #86909c;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}
</style>
