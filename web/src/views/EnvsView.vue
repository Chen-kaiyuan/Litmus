<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { createEnv, deleteEnv, errorMessage, updateEnv } from '@/api/litmus'
import type { EnvInfo } from '@/api/types'
import EnvDetailDrawer from '@/components/EnvDetailDrawer.vue'
import { useEnvsStore } from '@/stores/envs'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'

// 环境页：全局环境列表（状态启停/项目数/变量数）+ 创建弹窗；行点击进详情抽屉
// （变量管理 + 关联项目 + 编辑名称描述）。删除在列表行（级联删变量与关联）。
// 写/删权限为后端身份门（envs:write / envs:delete；管理员直过），前端按身份权限显隐。
const { t } = useI18n()
const envsStore = useEnvsStore()
const projectsStore = useProjectsStore()

const detailEnvId = ref<string | null>(null)
const detailVisible = ref(false)

const dialogVisible = ref(false)
const submitting = ref(false)
const formRef = ref<FormInstance>()
const form = reactive({ name: '', description: '' })

const rules: FormRules = {
  name: [{ required: true, message: t('envs.dialog.nameRequired'), trigger: 'blur' }],
}

const canCreate = computed(() => projectsStore.canWriteEnvs)
const canWrite = computed(() => projectsStore.canWriteEnvs)
const canDelete = computed(() => projectsStore.canDeleteEnvs)

onMounted(() => {
  void envsStore.fetchEnvs(true)
})

function openDetail(row: EnvInfo): void {
  detailEnvId.value = row.id
  detailVisible.value = true
}

function openCreate(): void {
  form.name = ''
  form.description = ''
  dialogVisible.value = true
}

async function submitCreate(): Promise<void> {
  if (submitting.value) return
  const valid = await formRef.value?.validate().catch(() => false)
  if (!valid) return
  submitting.value = true
  try {
    await createEnv({
      name: form.name.trim(),
      description: form.description.trim() || undefined,
    })
    ElMessage.success(t('envs.dialog.created'))
    dialogVisible.value = false
    // 留在列表（点行进入详情继续配变量与关联项目，不自动弹抽屉遮挡列表）
    await envsStore.fetchEnvs(true)
  } catch (err) {
    // 环境名全局唯一，撞名 409 提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}

/** 启停开关：失败回滚 UI 状态（403/409 等由后端提示） */
async function onToggle(row: EnvInfo): Promise<void> {
  const target = row.status === 'enabled' ? 'disabled' : 'enabled'
  try {
    await updateEnv(row.id, { status: target })
    row.status = target
    ElMessage.success(t(target === 'enabled' ? 'envs.list.enabled' : 'envs.list.disabled'))
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

function onDelete(row: EnvInfo): void {
  ElMessageBox.confirm(t('envs.list.deleteConfirm', { name: row.name }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteEnv(row.id)
        ElMessage.success(t('envs.list.deleted'))
        if (detailEnvId.value === row.id) {
          detailEnvId.value = null
          detailVisible.value = false
        }
        await envsStore.fetchEnvs(true)
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div class="envs-page">
    <div class="page-head">
      <div>
        <h1>{{ t('envs.list.title') }}</h1>
        <p class="subtitle">{{ t('envs.list.subtitle') }}</p>
      </div>
      <el-button type="primary" :disabled="!canCreate" @click="openCreate">
        {{ t('envs.list.create') }}
      </el-button>
    </div>

    <section class="envs-main">
      <el-table
        :data="envsStore.envs"
        v-loading="envsStore.loading"
        :empty-text="t('envs.list.empty')"
        class="envs-table"
        @row-click="openDetail"
      >
        <el-table-column prop="name" :label="t('envs.fields.name')" min-width="160" show-overflow-tooltip />
        <el-table-column prop="description" :label="t('envs.fields.description')" min-width="200" show-overflow-tooltip>
          <template #default="{ row }">{{ row.description || '—' }}</template>
        </el-table-column>
        <el-table-column :label="t('envs.fields.status')" width="90">
          <template #default="{ row }">
            <el-switch
              :model-value="row.status === 'enabled'"
              :disabled="!canWrite"
              class="status-switch"
              inline-prompt
              :active-text="t('envs.status.enabled')"
              :inactive-text="t('envs.status.disabled')"
              @change="onToggle(row as EnvInfo)"
            />
          </template>
        </el-table-column>
        <el-table-column :label="t('envs.fields.projectCount')" width="100">
          <template #default="{ row }">{{ row.project_count }}</template>
        </el-table-column>
        <el-table-column :label="t('envs.fields.varCount')" width="90">
          <template #default="{ row }">{{ row.var_count }}</template>
        </el-table-column>
        <el-table-column :label="t('envs.fields.updatedAt')" width="170">
          <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column width="90">
          <template #default="{ row }">
            <el-button
              size="small"
              text
              type="danger"
              :disabled="!canDelete"
              @click.stop="onDelete(row as EnvInfo)"
            >
              {{ t('common.delete') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>

    <EnvDetailDrawer v-if="detailEnvId" v-model="detailVisible" :env-id="detailEnvId" />

    <el-dialog
      v-model="dialogVisible"
      :title="t('envs.dialog.createTitle')"
      width="480px"
      :close-on-click-modal="false"
    >
      <el-form ref="formRef" :model="form" :rules="rules" label-width="88px">
        <el-form-item :label="t('envs.fields.name')" prop="name">
          <el-input v-model="form.name" maxlength="256" />
          <div class="field-hint">{{ t('envs.dialog.nameHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('envs.fields.description')">
          <el-input v-model="form.description" type="textarea" :rows="3" maxlength="2048" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="submitting" @click="submitCreate">{{ t('common.create') }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.envs-page {
  max-width: 1200px;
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

.envs-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.envs-table {
  cursor: pointer;
}

.status-switch {
  width: 56px;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}
</style>
