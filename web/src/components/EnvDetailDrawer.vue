<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { useI18n } from 'vue-i18n'

import {
  createEnvVar,
  deleteEnvVar,
  errorMessage,
  getEnv,
  linkEnvProject,
  unlinkEnvProject,
  updateEnv,
} from '@/api/litmus'
import type { CreateEnvVarRequest, EnvDetail, EnvVarInfo } from '@/api/types'
import { useEnvsStore } from '@/stores/envs'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'

// 环境详情抽屉：基本信息（编辑名称/描述）+ 变量管理（增删，敏感值 password 输入、列表恒 ****、
// 无明文回读——编辑=删旧建新）+ 关联项目（增删）。
// 写权限（同后端身份门）：envs:write（管理员直过），前端按身份权限显隐。
const props = defineProps<{ envId: string }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const envsStore = useEnvsStore()
const projectsStore = useProjectsStore()

const detail = ref<EnvDetail | null>(null)
const loading = ref(false)
const busy = ref(false)

// ---- 编辑环境（名称/描述） ----
const editVisible = ref(false)
const editSubmitting = ref(false)
const editForm = reactive({ name: '', description: '' })

// ---- 变量（添加/编辑共用弹窗；编辑=删旧建新） ----
const varDialogVisible = ref(false)
const varEditing = ref<EnvVarInfo | null>(null) // null = 添加
const varSubmitting = ref(false)
const varFormRef = ref<FormInstance>()
// remark 为 string（弹窗表单态；提交时按 CreateEnvVarRequest 语义处理空串）
const varForm = reactive<{ key: string; value: string; is_sensitive: boolean; remark: string }>({
  key: '',
  value: '',
  is_sensitive: false,
  remark: '',
})

const varRules: FormRules = {
  key: [{ required: true, message: t('envs.var.keyRequired'), trigger: 'blur' }],
  value: [{ required: true, message: t('envs.var.valueRequired'), trigger: 'blur' }],
}

// ---- 关联项目 ----
const linkProjectId = ref<string | null>(null)

const canWrite = computed(() => projectsStore.canWriteEnvs)

/** 可关联项目 = 全部项目 − 已关联（列表接口可见性受限时仍可输入已知的其他项目——简化为下拉候选） */
const linkableProjects = computed(() => {
  if (!detail.value) return []
  const linked = new Set(detail.value.projects.map((p) => p.project_id))
  return projectsStore.list.filter((p) => !linked.has(p.id))
})

watch(visible, (open) => {
  if (open) void fetchDetail()
})

async function fetchDetail(): Promise<void> {
  loading.value = true
  try {
    detail.value = await getEnv(props.envId)
  } catch (err) {
    ElMessage.error(errorMessage(err))
    visible.value = false
  } finally {
    loading.value = false
  }
}

async function refresh(): Promise<void> {
  // 环境列表统计（变量数/关联数）随之刷新，抽屉详情也重拉
  await Promise.all([fetchDetail(), envsStore.fetchEnvs(true)])
}

// ---- 编辑环境 ----

function openEdit(): void {
  if (!detail.value) return
  editForm.name = detail.value.name
  editForm.description = detail.value.description
  editVisible.value = true
}

async function submitEdit(): Promise<void> {
  if (!detail.value || editSubmitting.value) return
  if (!editForm.name.trim()) {
    ElMessage.warning(t('envs.dialog.nameRequired'))
    return
  }
  editSubmitting.value = true
  try {
    detail.value = await updateEnv(detail.value.id, {
      name: editForm.name.trim(),
      description: editForm.description.trim(),
    })
    ElMessage.success(t('envs.edit.saved'))
    editVisible.value = false
    await envsStore.fetchEnvs(true)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    editSubmitting.value = false
  }
}

// ---- 变量 ----

function openVarCreate(): void {
  varEditing.value = null
  varForm.key = ''
  varForm.value = ''
  varForm.is_sensitive = false
  varForm.remark = ''
  varDialogVisible.value = true
  varFormRef.value?.clearValidate()
}

function openVarEdit(row: EnvVarInfo): void {
  varEditing.value = row
  varForm.key = row.key
  varForm.value = '' // 无明文回读，编辑须重新输入
  varForm.is_sensitive = row.is_sensitive
  varForm.remark = row.remark
  varDialogVisible.value = true
  varFormRef.value?.clearValidate()
}

async function submitVar(): Promise<void> {
  if (!detail.value || varSubmitting.value) return
  const valid = await varFormRef.value?.validate().catch(() => false)
  if (!valid) return
  varSubmitting.value = true
  try {
    const input: CreateEnvVarRequest = {
      key: varForm.key.trim(),
      value: varForm.value,
      is_sensitive: varForm.is_sensitive,
      remark: varForm.remark.trim() || undefined,
    }
    // 编辑 = 删旧建新（后端无 PATCH 变量；敏感值不回读，新值由本次输入提供）
    if (varEditing.value) await deleteEnvVar(detail.value.id, varEditing.value.id)
    await createEnvVar(detail.value.id, input)
    ElMessage.success(varEditing.value ? t('envs.var.updated') : t('envs.var.created'))
    varDialogVisible.value = false
    await refresh()
  } catch (err) {
    ElMessage.error(errorMessage(err))
    // 删旧建新中间失败（如 key 撞号 409）：旧变量可能已删，重拉详情呈现真实状态
    await fetchDetail()
  } finally {
    varSubmitting.value = false
  }
}

function onDeleteVar(row: EnvVarInfo): void {
  if (!detail.value) return
  ElMessageBox.confirm(t('envs.var.deleteConfirm', { key: row.key }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteEnvVar(detail.value!.id, row.id)
        ElMessage.success(t('envs.var.deleted'))
        await refresh()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}

// ---- 关联项目 ----

async function onLinkProject(): Promise<void> {
  if (!detail.value || !linkProjectId.value || busy.value) return
  busy.value = true
  try {
    await linkEnvProject(detail.value.id, linkProjectId.value)
    ElMessage.success(t('envs.projects.linked'))
    linkProjectId.value = null
    await refresh()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    busy.value = false
  }
}

function onUnlinkProject(projectId: string, projectName: string): void {
  if (!detail.value) return
  ElMessageBox.confirm(t('envs.projects.unlinkConfirm', { name: projectName }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await unlinkEnvProject(detail.value!.id, projectId)
        ElMessage.success(t('envs.projects.unlinked'))
        await refresh()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <el-drawer v-model="visible" :title="detail?.name ?? t('envs.detail.title')" size="640px" append-to-body>
    <div v-loading="loading">
      <template v-if="detail">
        <!-- 基本信息 -->
        <div class="section-head">
          <span class="section-title">{{ t('envs.detail.info') }}</span>
          <el-button v-if="canWrite" size="small" text type="primary" @click="openEdit">
            {{ t('envs.detail.edit') }}
          </el-button>
        </div>
        <p class="info-line">
          <span class="label">{{ t('envs.fields.description') }}：</span>{{ detail.description || '—' }}
        </p>
        <p class="info-line">
          <span class="label">{{ t('envs.fields.status') }}：</span>
          <el-tag size="small" :type="detail.status === 'enabled' ? 'success' : 'info'" disable-transitions>
            {{ t(`envs.status.${detail.status}`) }}
          </el-tag>
        </p>
        <p class="info-line">
          <span class="label">{{ t('envs.fields.updatedAt') }}：</span>{{ formatDateTime(detail.updated_at) }}
        </p>

        <!-- 变量管理 -->
        <el-divider />
        <div class="section-head">
          <span class="section-title">{{ t('envs.detail.vars') }}（{{ detail.vars.length }}）</span>
          <el-button v-if="canWrite" size="small" type="primary" plain @click="openVarCreate">
            {{ t('envs.var.add') }}
          </el-button>
        </div>
        <p class="section-hint">{{ t('envs.var.hint') }}</p>
        <el-table :data="detail.vars" :empty-text="t('envs.var.empty')" size="small">
          <el-table-column prop="key" :label="t('envs.var.key')" min-width="140" show-overflow-tooltip />
          <el-table-column :label="t('envs.var.value')" min-width="120">
            <template #default="{ row }">
              <span class="masked-value">{{ row.is_sensitive ? '****' : row.value }}</span>
            </template>
          </el-table-column>
          <el-table-column :label="t('envs.var.isSensitive')" width="80">
            <template #default="{ row }">
              <el-tag v-if="row.is_sensitive" size="small" type="warning" disable-transitions>
                {{ t('envs.var.sensitive') }}
              </el-tag>
              <span v-else>—</span>
            </template>
          </el-table-column>
          <el-table-column prop="remark" :label="t('envs.var.remark')" min-width="120" show-overflow-tooltip>
            <template #default="{ row }">{{ row.remark || '—' }}</template>
          </el-table-column>
          <el-table-column v-if="canWrite" width="120">
            <template #default="{ row }">
              <el-button size="small" text type="primary" @click="openVarEdit(row as EnvVarInfo)">
                {{ t('envs.var.edit') }}
              </el-button>
              <el-button size="small" text type="danger" @click="onDeleteVar(row as EnvVarInfo)">
                {{ t('common.delete') }}
              </el-button>
            </template>
          </el-table-column>
        </el-table>

        <!-- 关联项目 -->
        <el-divider />
        <div class="section-head">
          <span class="section-title">{{ t('envs.detail.projects') }}（{{ detail.projects.length }}）</span>
        </div>
        <div v-if="canWrite" class="link-row">
          <el-select
            v-model="linkProjectId"
            :placeholder="t('envs.projects.linkPlaceholder')"
            clearable
            filterable
            class="link-select"
          >
            <el-option v-for="p in linkableProjects" :key="p.id" :label="p.name" :value="p.id" />
          </el-select>
          <el-button type="primary" plain :disabled="!linkProjectId" :loading="busy" @click="onLinkProject">
            {{ t('envs.projects.link') }}
          </el-button>
        </div>
        <el-table :data="detail.projects" :empty-text="t('envs.projects.empty')" size="small">
          <el-table-column prop="project_name" :label="t('envs.fields.name')" min-width="140" show-overflow-tooltip />
          <el-table-column :label="t('envs.projects.linkedAt')" width="170">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column v-if="canWrite" width="90">
            <template #default="{ row }">
              <el-button size="small" text type="danger" @click="onUnlinkProject(row.project_id, row.project_name)">
                {{ t('envs.projects.unlink') }}
              </el-button>
            </template>
          </el-table-column>
        </el-table>
      </template>
    </div>

    <!-- 编辑环境（名称/描述） -->
    <el-dialog v-model="editVisible" :title="t('envs.edit.title')" width="480px" append-to-body>
      <el-form label-width="88px">
        <el-form-item :label="t('envs.fields.name')" required>
          <el-input v-model="editForm.name" maxlength="256" />
        </el-form-item>
        <el-form-item :label="t('envs.fields.description')">
          <el-input v-model="editForm.description" type="textarea" :rows="3" maxlength="2048" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="editVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="editSubmitting" @click="submitEdit">{{ t('common.save') }}</el-button>
      </template>
    </el-dialog>

    <!-- 变量添加/编辑（敏感值 password 输入；编辑须重新输入值） -->
    <el-dialog
      v-model="varDialogVisible"
      :title="varEditing ? t('envs.var.editTitle', { key: varEditing.key }) : t('envs.var.addTitle')"
      width="480px"
      :close-on-click-modal="false"
      append-to-body
    >
      <el-form ref="varFormRef" :model="varForm" :rules="varRules" label-width="88px">
        <el-form-item :label="t('envs.var.key')" prop="key">
          <el-input v-model="varForm.key" maxlength="128" />
        </el-form-item>
        <el-form-item :label="t('envs.var.value')" prop="value">
          <el-input
            v-model="varForm.value"
            :type="varForm.is_sensitive ? 'password' : 'text'"
            :show-password="varForm.is_sensitive"
            :placeholder="varEditing ? t('envs.var.valueEditPlaceholder') : ''"
            maxlength="2048"
          />
          <div v-if="varForm.is_sensitive" class="field-hint">{{ t('envs.var.sensitiveHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('envs.var.isSensitive')">
          <el-switch v-model="varForm.is_sensitive" />
        </el-form-item>
        <el-form-item :label="t('envs.var.remark')">
          <el-input v-model="varForm.remark" maxlength="2048" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="varDialogVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="varSubmitting" @click="submitVar">
          {{ varEditing ? t('common.save') : t('common.create') }}
        </el-button>
      </template>
    </el-dialog>
  </el-drawer>
</template>

<style scoped>
.section-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}

.section-title {
  font-weight: 600;
}

.section-hint {
  margin: 0 0 8px;
  font-size: 12px;
  color: #86909c;
}

.info-line {
  margin: 0 0 6px;
  font-size: 13px;
  color: #4e5969;
}

.label {
  color: #86909c;
}

.masked-value {
  font-family: monospace;
}

.link-row {
  display: flex;
  gap: 12px;
  margin-bottom: 8px;
}

.link-select {
  flex: 1;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}
</style>
