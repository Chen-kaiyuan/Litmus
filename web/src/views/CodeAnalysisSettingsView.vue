<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { ArrowDown, ArrowUp } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'

import {
  createCodeDimension,
  deleteCodeDimension,
  errorMessage,
  listCodeDimensions,
  updateCodeDimension,
} from '@/api/litmus'
import type { CodeDimensionInfo, DimensionOption } from '@/api/types'

// AI 分析-页面设置（M7，仅全局管理员——路由 requiresAdmin 守卫）：维度字典管理表
// （展示名/标识 key/排序[上下移]/枚举值[tag 增删]）+ 新增/编辑对话框（label+key+
// 枚举值列表编辑）。分析记录存维度快照，字典改动不影响历史报告；key 撞名 409 文案
// 直接透出。维度变更后发起分析页进入时重新拉取即可拿到新数据。
const { t } = useI18n()

const dims = ref<CodeDimensionInfo[]>([])
const loading = ref(false)
/** 上下移批量保存中（防连点） */
const moving = ref(false)

onMounted(() => void fetchDims())

async function fetchDims(): Promise<void> {
  loading.value = true
  try {
    dims.value = await listCodeDimensions()
  } catch (err) {
    // 非管理员 403 等后端文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

/** options 重排为 1..n（增删后统一归一，避免空洞/重复 sort） */
function normalizedOptions(values: string[]): DimensionOption[] {
  return values.map((value, i) => ({ value, sort: i + 1 }))
}

// ---- 行内枚举值 tag 增删 ----

/** 行内添加枚举值（回车提交；重打整组 options） */
async function addOption(dim: CodeDimensionInfo, value: string): Promise<void> {
  const v = value.trim()
  if (!v) return
  if (dim.options.some((o) => o.value === v)) {
    ElMessage.warning(t('codeAnalysis.settings.dialog.optionDuplicated', { value: v }))
    return
  }
  try {
    await updateCodeDimension(dim.id, {
      options: normalizedOptions([...dim.options.map((o) => o.value), v]),
    })
    ElMessage.success(t('codeAnalysis.settings.optionAdded'))
    await fetchDims()
  } catch (err) {
    // 枚举值重复/超限 400 文案直接透出
    ElMessage.error(errorMessage(err))
  }
}

/** 行内删除枚举值（confirm；删后整组重排） */
function removeOption(dim: CodeDimensionInfo, value: string): void {
  ElMessageBox.confirm(
    t('codeAnalysis.settings.optionDeleteConfirm', { value }),
    t('common.confirm'),
    { type: 'warning', confirmButtonText: t('common.delete'), cancelButtonText: t('common.cancel') },
  )
    .then(async () => {
      try {
        await updateCodeDimension(dim.id, {
          options: normalizedOptions(dim.options.filter((o) => o.value !== value).map((o) => o.value)),
        })
        ElMessage.success(t('codeAnalysis.settings.optionDeleted'))
        await fetchDims()
      } catch (err) {
        // 至少 1 个枚举值等 400 文案直接透出
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}

/** 行内 tag 添加输入的本地状态（维度 id → 输入值） */
const optionInputs = reactive<Record<string, string>>({})

function onOptionInputEnter(dim: CodeDimensionInfo): Promise<void> {
  const value = (optionInputs[dim.id] ?? '').trim()
  if (!value) return Promise.resolve()
  optionInputs[dim.id] = ''
  return addOption(dim, value)
}

// ---- 维度行上下移（交换后整表 sort 归一化为索引，逐行 PATCH 变化项） ----

async function moveDim(index: number, delta: -1 | 1): Promise<void> {
  if (moving.value) return
  const target = index + delta
  if (target < 0 || target >= dims.value.length) return
  const list = [...dims.value]
  const [item] = list.splice(index, 1)
  list.splice(target, 0, item)
  moving.value = true
  try {
    for (let i = 0; i < list.length; i++) {
      if (list[i].sort !== i) await updateCodeDimension(list[i].id, { sort: i })
    }
    ElMessage.success(t('codeAnalysis.settings.sortSaved'))
    await fetchDims()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    moving.value = false
  }
}

// ---- 新增 / 编辑对话框 ----

const dialogVisible = ref(false)
const dialogSubmitting = ref(false)
/** null=新增；否则编辑该维度 */
const editingDim = ref<CodeDimensionInfo | null>(null)
const dialogFormRef = ref<FormInstance>()
const dialogForm = reactive({ key: '', label: '' })
/** 对话框内枚举值列表（顺序即 sort；保存时归一化） */
const dialogOptions = ref<string[]>([])
const dialogOptionInput = ref('')

const dialogRules: FormRules = {
  key: [
    { required: true, message: t('codeAnalysis.settings.dialog.keyRequired'), trigger: 'blur' },
    { pattern: /^[a-z][a-z0-9_]{0,31}$/, message: t('codeAnalysis.settings.dialog.keyHint'), trigger: 'blur' },
  ],
  label: [{ required: true, message: t('codeAnalysis.settings.dialog.labelRequired'), trigger: 'blur' }],
}

function openCreate(): void {
  editingDim.value = null
  dialogForm.key = ''
  dialogForm.label = ''
  dialogOptions.value = []
  dialogOptionInput.value = ''
  dialogVisible.value = true
}

function openEdit(dim: CodeDimensionInfo): void {
  editingDim.value = dim
  dialogForm.key = dim.key
  dialogForm.label = dim.label
  dialogOptions.value = dim.options.map((o) => o.value)
  dialogOptionInput.value = ''
  dialogVisible.value = true
}

/** 对话框内添加枚举值（回车；重复忽略——后端保存时也会拦） */
function addDialogOption(): void {
  const v = dialogOptionInput.value.trim()
  if (!v || v.length > 64) {
    ElMessage.warning(t('codeAnalysis.settings.dialog.optionRequired'))
    return
  }
  if (!dialogOptions.value.includes(v)) dialogOptions.value.push(v)
  dialogOptionInput.value = ''
}

function removeDialogOption(index: number): void {
  dialogOptions.value.splice(index, 1)
}

function moveDialogOption(index: number, delta: -1 | 1): void {
  const target = index + delta
  if (target < 0 || target >= dialogOptions.value.length) return
  const [item] = dialogOptions.value.splice(index, 1)
  dialogOptions.value.splice(target, 0, item)
}

async function submitDialog(): Promise<void> {
  if (dialogSubmitting.value) return
  const valid = await dialogFormRef.value?.validate().catch(() => false)
  if (!valid) return
  if (dialogOptions.value.length === 0) {
    ElMessage.warning(t('codeAnalysis.settings.dialog.optionsRequired'))
    return
  }
  dialogSubmitting.value = true
  try {
    const options = normalizedOptions(dialogOptions.value)
    if (editingDim.value) {
      await updateCodeDimension(editingDim.value.id, {
        key: dialogForm.key.trim(),
        label: dialogForm.label.trim(),
        options,
      })
      ElMessage.success(t('codeAnalysis.settings.dialog.updated'))
    } else {
      await createCodeDimension({
        key: dialogForm.key.trim(),
        label: dialogForm.label.trim(),
        options,
      })
      ElMessage.success(t('codeAnalysis.settings.dialog.created'))
    }
    dialogVisible.value = false
    await fetchDims()
  } catch (err) {
    // key 撞名 409 / 校验 400 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    dialogSubmitting.value = false
  }
}

// ---- 删除维度 ----

function onDeleteDim(dim: CodeDimensionInfo): void {
  ElMessageBox.confirm(
    t('codeAnalysis.settings.delete.confirm', { label: dim.label }),
    t('common.confirm'),
    { type: 'warning', confirmButtonText: t('common.delete'), cancelButtonText: t('common.cancel') },
  )
    .then(async () => {
      try {
        await deleteCodeDimension(dim.id)
        ElMessage.success(t('codeAnalysis.settings.delete.done'))
        await fetchDims()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div class="dims-page">
    <div class="page-head">
      <div>
        <h1>{{ t('codeAnalysis.settings.title') }}</h1>
        <p class="subtitle">{{ t('codeAnalysis.settings.subtitle') }}</p>
      </div>
      <el-button type="primary" @click="openCreate">{{ t('codeAnalysis.settings.create') }}</el-button>
    </div>

    <el-alert
      :title="t('codeAnalysis.safetyAlert')"
      type="info"
      :closable="false"
      show-icon
      class="safety-alert"
    />

    <section class="dims-main">
      <el-empty v-if="!loading && dims.length === 0" :description="t('codeAnalysis.settings.empty')" />
      <el-table v-else :data="dims" v-loading="loading">
        <el-table-column prop="label" :label="t('codeAnalysis.settings.fields.label')" min-width="120" show-overflow-tooltip />
        <el-table-column :label="t('codeAnalysis.settings.fields.key')" width="130">
          <template #default="{ row }">
            <span class="key-text">{{ (row as CodeDimensionInfo).key }}</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.settings.fields.sort')" width="130">
          <template #default="{ $index }">
            <span class="sort-value">{{ ($index + 1) }}</span>
            <el-button
              size="small"
              text
              :icon="ArrowUp"
              :disabled="moving || $index === 0"
              :title="t('codeAnalysis.settings.actions.moveUp')"
              @click="moveDim($index, -1)"
            />
            <el-button
              size="small"
              text
              :icon="ArrowDown"
              :disabled="moving || $index === dims.length - 1"
              :title="t('codeAnalysis.settings.actions.moveDown')"
              @click="moveDim($index, 1)"
            />
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.settings.fields.options')" min-width="280">
          <template #default="{ row }">
            <div class="options-cell">
              <span v-for="opt in (row as CodeDimensionInfo).options" :key="opt.value">
                <el-tag
                  size="small"
                  type="info"
                  effect="plain"
                  closable
                  disable-transitions
                  @close="removeOption(row as CodeDimensionInfo, opt.value)"
                >
                  {{ opt.value }}
                </el-tag>
              </span>
              <el-input
                v-model="optionInputs[(row as CodeDimensionInfo).id]"
                size="small"
                maxlength="64"
                class="option-add-input"
                @keyup.enter="onOptionInputEnter(row as CodeDimensionInfo)"
              />
            </div>
          </template>
        </el-table-column>
        <el-table-column :label="t('codeAnalysis.list.actions')" width="140">
          <template #default="{ row }">
            <el-button size="small" text type="primary" @click="openEdit(row as CodeDimensionInfo)">
              {{ t('codeAnalysis.settings.actions.edit') }}
            </el-button>
            <el-button size="small" text type="danger" @click="onDeleteDim(row as CodeDimensionInfo)">
              {{ t('common.delete') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>

    <!-- 新增 / 编辑维度对话框：key + 展示名 + 枚举值列表（增删/上下移） -->
    <el-dialog
      v-model="dialogVisible"
      :title="editingDim
        ? t('codeAnalysis.settings.dialog.editTitle', { label: editingDim.label })
        : t('codeAnalysis.settings.dialog.createTitle')"
      width="560px"
      :close-on-click-modal="false"
    >
      <el-form ref="dialogFormRef" :model="dialogForm" :rules="dialogRules" label-width="88px">
        <el-form-item :label="t('codeAnalysis.settings.fields.label')" prop="label">
          <el-input v-model="dialogForm.label" maxlength="64" />
        </el-form-item>
        <el-form-item :label="t('codeAnalysis.settings.fields.key')" prop="key">
          <el-input v-model="dialogForm.key" maxlength="32" />
          <div class="field-hint">{{ t('codeAnalysis.settings.dialog.keyHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('codeAnalysis.settings.fields.options')">
          <div class="dialog-options">
            <div v-for="(value, index) in dialogOptions" :key="value" class="dialog-option-row">
              <span class="option-value">{{ value }}</span>
              <span class="option-ops">
                <el-button
                  size="small"
                  text
                  :icon="ArrowUp"
                  :disabled="index === 0"
                  @click="moveDialogOption(index, -1)"
                />
                <el-button
                  size="small"
                  text
                  :icon="ArrowDown"
                  :disabled="index === dialogOptions.length - 1"
                  @click="moveDialogOption(index, 1)"
                />
                <el-button size="small" text type="danger" @click="removeDialogOption(index)">
                  {{ t('common.delete') }}
                </el-button>
              </span>
            </div>
            <el-input
              v-model="dialogOptionInput"
              size="small"
              maxlength="64"
              :placeholder="t('codeAnalysis.settings.dialog.optionPlaceholder')"
              @keyup.enter="addDialogOption"
            />
          </div>
          <div class="field-hint">{{ t('codeAnalysis.settings.dialog.optionsRequired') }}</div>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="dialogSubmitting" @click="submitDialog">
          {{ t('common.save') }}
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.dims-page {
  max-width: 1080px;
  margin: 0 auto;
}

.page-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 16px;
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

.safety-alert {
  margin-bottom: 16px;
}

.dims-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.key-text {
  font-family: 'JetBrains Mono', Menlo, Consolas, monospace;
  font-size: 12px;
  color: #86909c;
}

.sort-value {
  display: inline-block;
  min-width: 16px;
  font-size: 13px;
  color: #4e5969;
}

.options-cell {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  align-items: center;
}

.option-add-input {
  width: 120px;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}

/* 对话框枚举值列表 */
.dialog-options {
  width: 100%;
}

.dialog-option-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 2px 0;
  margin-bottom: 4px;
  border-bottom: 1px dashed #e5e6eb;
}

.option-value {
  font-size: 13px;
}

.option-ops {
  flex-shrink: 0;
}

.dialog-options .el-input {
  margin-top: 4px;
}
</style>
