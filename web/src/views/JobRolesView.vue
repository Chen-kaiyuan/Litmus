<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { createJobRole, deleteJobRole, errorMessage, listJobRoles, updateJobRole } from '@/api/litmus'
import type { JobRoleInfo } from '@/api/types'
import { formatDateTime } from '@/utils/format'

// 身份字典管理页（仅全局管理员，路由入口由左侧导航 is_admin 控制）：
// 字典列表（名称/权限/引用人数/创建时间）+ 新增/改名对话框 + 权限矩阵弹窗 + 删除（被引用 409）。
// 严格模式契约见 openapi job-roles：用户创建/更新的 job_role 必须命中本字典；
// 改名会同步引用用户的 job_role，被引用的项不可删除。
// 权限语义（交集收窄）：未勾选任何权限=不限制（按项目角色正常行权）；勾选后仅放行勾选的
// 资源与动作（管理员不受限）。全不勾保存 → 传 null 清空。
const { t } = useI18n()

const roles = ref<JobRoleInfo[]>([])
const loading = ref(false)

const createVisible = ref(false)
const createSubmitting = ref(false)
const createFormRef = ref<FormInstance>()
const createForm = reactive({ name: '' })
const createRules: FormRules = {
  name: [{ required: true, message: t('jobRoles.dialog.nameRequired'), trigger: 'blur' }],
}

const actionRole = ref<JobRoleInfo | null>(null)
const renameVisible = ref(false)
const renameSubmitting = ref(false)
const renameFormRef = ref<FormInstance>()
const renameForm = reactive({ name: '' })
const renameRules: FormRules = {
  name: [{ required: true, message: t('jobRoles.dialog.nameRequired'), trigger: 'blur' }],
}

// ---- 权限矩阵弹窗（9 资源 × 3 动作，勾选值形如 cases:write）----

const permRole = ref<JobRoleInfo | null>(null)
const permVisible = ref(false)
const permSubmitting = ref(false)
/** 勾选集（元素 res:action）；Vue3 的 ref 深层代理支持 Set 集合响应式 */
const permSet = ref<Set<string>>(new Set())

/** 矩阵行：res 为资源域（勾选键前缀，兼作英文小字展示） */
const permRows: { res: string }[] = [
  { res: 'projects' },
  { res: 'cases' },
  { res: 'plans' },
  { res: 'executions' },
  { res: 'defects' },
  { res: 'knowledge' },
  { res: 'generations' },
  { res: 'envs' },
  { res: 'codes' },
]

/** 动作列（与后端 scope 动作一致） */
const permActions = ['read', 'write', 'delete'] as const

function openPermissions(row: JobRoleInfo): void {
  permRole.value = row
  permSet.value = new Set(row.permissions ?? [])
  permVisible.value = true
}

/** 单格勾选切换（key = res:action） */
function togglePerm(key: string, checked: boolean): void {
  if (checked) permSet.value.add(key)
  else permSet.value.delete(key)
}

function rowCheckedKeys(res: string): string[] {
  return permActions.map((act) => `${res}:${act}`)
}

function isRowAll(res: string): boolean {
  return rowCheckedKeys(res).every((k) => permSet.value.has(k))
}

function isRowIndeterminate(res: string): boolean {
  const keys = rowCheckedKeys(res)
  const n = keys.filter((k) => permSet.value.has(k)).length
  return n > 0 && n < keys.length
}

/** 行首「全选本行」切换：勾=三项全选，取消=三项全清 */
function toggleRow(res: string, checked: boolean): void {
  for (const k of rowCheckedKeys(res)) {
    if (checked) permSet.value.add(k)
    else permSet.value.delete(k)
  }
}

/** 保存：全不勾 → 传 null（清空回未配置）；否则传勾选数组（整体替换） */
async function submitPermissions(): Promise<void> {
  if (permSubmitting.value || !permRole.value) return
  permSubmitting.value = true
  try {
    const perms = Array.from(permSet.value)
    const updated = await updateJobRole(permRole.value.id, {
      permissions: perms.length > 0 ? perms : null,
    })
    ElMessage.success(t('jobRoles.permissions.saved'))
    permVisible.value = false
    const idx = roles.value.findIndex((r) => r.id === updated.id)
    if (idx >= 0) roles.value.splice(idx, 1, updated)
  } catch (err) {
    // 非法勾选值等 400 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    permSubmitting.value = false
  }
}

onMounted(() => void fetchRoles())

async function fetchRoles(): Promise<void> {
  loading.value = true
  try {
    roles.value = await listJobRoles()
  } catch (err) {
    // 非管理员 403 等后端文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function openCreate(): void {
  createForm.name = ''
  createVisible.value = true
}

async function submitCreate(): Promise<void> {
  if (createSubmitting.value) return
  const valid = await createFormRef.value?.validate().catch(() => false)
  if (!valid) return
  createSubmitting.value = true
  try {
    await createJobRole({ name: createForm.name.trim() })
    ElMessage.success(t('jobRoles.dialog.created'))
    createVisible.value = false
    await fetchRoles()
  } catch (err) {
    // 撞名 409 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    createSubmitting.value = false
  }
}

function openRename(row: JobRoleInfo): void {
  actionRole.value = row
  renameForm.name = row.name
  renameVisible.value = true
}

async function submitRename(): Promise<void> {
  if (renameSubmitting.value || !actionRole.value) return
  const valid = await renameFormRef.value?.validate().catch(() => false)
  if (!valid) return
  renameSubmitting.value = true
  try {
    const updated = await updateJobRole(actionRole.value.id, { name: renameForm.name.trim() })
    ElMessage.success(t('jobRoles.rename.done'))
    renameVisible.value = false
    const idx = roles.value.findIndex((r) => r.id === updated.id)
    if (idx >= 0) roles.value.splice(idx, 1, updated)
  } catch (err) {
    // 新名撞名 409 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    renameSubmitting.value = false
  }
}

function onDeleteRole(row: JobRoleInfo): void {
  ElMessageBox.confirm(t('jobRoles.delete.confirm', { name: row.name }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteJobRole(row.id)
        ElMessage.success(t('jobRoles.delete.done'))
        await fetchRoles()
      } catch (err) {
        // 被引用 409（带使用人数）文案直接透出
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div class="job-roles-page">
    <div class="page-head">
      <div>
        <h1>{{ t('jobRoles.title') }}</h1>
        <p class="subtitle">{{ t('jobRoles.subtitle') }}</p>
      </div>
      <el-button type="primary" @click="openCreate">{{ t('jobRoles.create') }}</el-button>
    </div>

    <section class="job-roles-main">
      <el-empty v-if="!loading && roles.length === 0" :description="t('jobRoles.empty')" />
      <el-table v-else :data="roles" v-loading="loading">
        <el-table-column prop="name" :label="t('jobRoles.fields.name')" min-width="200" show-overflow-tooltip />
        <el-table-column :label="t('jobRoles.fields.permissions')" width="120">
          <template #default="{ row }">
            <el-tag
              v-if="(row as JobRoleInfo).permissions && (row as JobRoleInfo).permissions!.length > 0"
              size="small"
              type="primary"
              disable-transitions
            >
              {{ t('jobRoles.permissions.count', { n: (row as JobRoleInfo).permissions!.length }) }}
            </el-tag>
            <el-tag v-else size="small" type="info" disable-transitions>
              {{ t('jobRoles.permissions.unrestricted') }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('jobRoles.fields.userCount')" width="120">
          <template #default="{ row }">{{ (row as JobRoleInfo).user_count }}</template>
        </el-table-column>
        <el-table-column :label="t('jobRoles.fields.createdAt')" width="180">
          <template #default="{ row }">{{ formatDateTime((row as JobRoleInfo).created_at) }}</template>
        </el-table-column>
        <el-table-column width="210">
          <template #default="{ row }">
            <el-button size="small" text type="primary" @click="openPermissions(row as JobRoleInfo)">
              {{ t('jobRoles.actions.permissions') }}
            </el-button>
            <el-button size="small" text type="primary" @click="openRename(row as JobRoleInfo)">
              {{ t('jobRoles.actions.rename') }}
            </el-button>
            <el-button size="small" text type="danger" @click="onDeleteRole(row as JobRoleInfo)">
              {{ t('common.delete') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>

    <el-dialog
      v-model="createVisible"
      :title="t('jobRoles.dialog.createTitle')"
      width="480px"
      :close-on-click-modal="false"
    >
      <el-form ref="createFormRef" :model="createForm" :rules="createRules" label-width="88px">
        <el-form-item :label="t('jobRoles.fields.name')" prop="name">
          <el-input v-model="createForm.name" maxlength="64" />
          <div class="field-hint">{{ t('jobRoles.dialog.nameHint') }}</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="createVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="createSubmitting" @click="submitCreate">{{ t('common.create') }}</el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="renameVisible"
      :title="t('jobRoles.rename.title', { name: actionRole?.name ?? '' })"
      width="480px"
      :close-on-click-modal="false"
    >
      <el-form ref="renameFormRef" :model="renameForm" :rules="renameRules" label-width="88px">
        <el-form-item :label="t('jobRoles.fields.name')" prop="name">
          <el-input v-model="renameForm.name" maxlength="64" />
          <div class="field-hint">{{ t('jobRoles.rename.hint') }}</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="renameVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="renameSubmitting" @click="submitRename">{{ t('common.save') }}</el-button>
      </template>
    </el-dialog>

    <!-- 权限矩阵弹窗：9 资源 × 3 动作勾选（res:action），行首「全选本行」 -->
    <el-dialog
      v-model="permVisible"
      :title="t('jobRoles.permissions.title', { name: permRole?.name ?? '' })"
      width="640px"
      :close-on-click-modal="false"
    >
      <el-alert :title="t('jobRoles.permissions.hint')" type="info" :closable="false" show-icon class="perm-alert" />
      <el-table :data="permRows" size="small" class="perm-table">
        <el-table-column :label="t('jobRoles.permissions.resourceColumn')" min-width="190">
          <template #default="{ row }">
            <el-checkbox
              :model-value="isRowAll(row.res)"
              :indeterminate="isRowIndeterminate(row.res)"
              @change="(v: string | number | boolean) => toggleRow(row.res, v === true)"
            >
              {{ t(`jobRoles.permissions.resources.${row.res}`) }}
              <span class="res-code">{{ row.res }}</span>
            </el-checkbox>
          </template>
        </el-table-column>
        <el-table-column
          v-for="act in permActions"
          :key="act"
          :label="t(`jobRoles.permissions.actions.${act}`)"
          align="center"
        >
          <template #default="{ row }">
            <el-checkbox
              :model-value="permSet.has(`${row.res}:${act}`)"
              @change="(v: string | number | boolean) => togglePerm(`${row.res}:${act}`, v === true)"
            />
          </template>
        </el-table-column>
      </el-table>
      <template #footer>
        <el-button @click="permVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="permSubmitting" @click="submitPermissions">
          {{ t('common.save') }}
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.job-roles-page {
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

.job-roles-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}

.perm-alert {
  margin-bottom: 12px;
}

.perm-table :deep(.el-checkbox__label) {
  font-size: 13px;
}

.res-code {
  margin-left: 4px;
  font-size: 12px;
  color: #86909c;
}
</style>
