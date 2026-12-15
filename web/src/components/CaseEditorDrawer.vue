<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { asVersionConflict, createCase, errorMessage, getCase, updateCase } from '@/api/litmus'
import type { CaseInfo, CasePriority, CaseVersionConflict } from '@/api/types'
import { useCasesStore } from '@/stores/cases'
import ConflictDialog from './ConflictDialog.vue'
import VersionPanel from './VersionPanel.vue'

interface StepRow {
  step: string
  expected: string
}

// 用例编辑器：新建走 POST（保存成功后关闭抽屉回列表，继续编辑点列表行重新进入）；
// 编辑走 PATCH（必须带打开表单时记录的 expected_version）。
// 409 版本冲突 → 冲突对话框（服务端当前值 vs 提交值），可一键载入当前内容并更新 expected_version。
const props = defineProps<{
  caseId: string | null
  projectId: string
  defaultModuleId: string | null
}>()
const emit = defineEmits<{ saved: [CaseInfo] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const casesStore = useCasesStore()

const loading = ref(false)
const saving = ref(false)
const currentCase = ref<CaseInfo | null>(null)
const expectedVersion = ref(0)
// 编辑中的用例 ID（打开已有用例时由 applyCase 设置；新建保存成功直接关抽屉，不切换编辑态）
const editingCaseId = ref<string | null>(null)

const form = reactive({
  title: '',
  caseNo: '',
  priority: 'P1' as CasePriority,
  precondition: '',
  tags: [] as string[],
  requirement: '',
  steps: [{ step: '', expected: '' }] as StepRow[],
})

const conflict = ref<CaseVersionConflict | null>(null)
const conflictVisible = ref(false)
const versionPanelVisible = ref(false)

const isEdit = computed(() => editingCaseId.value !== null)
const drawerTitle = computed(() => (isEdit.value ? t('cases.editor.editTitle') : t('cases.editor.createTitle')))
const moduleNameLabel = computed(
  () => casesStore.moduleName(currentCase.value?.module_id ?? props.defaultModuleId) || '—',
)
const priorities: CasePriority[] = ['P0', 'P1', 'P2', 'P3']

watch(visible, (open) => {
  if (open) void load()
})

async function load(): Promise<void> {
  conflict.value = null
  versionPanelVisible.value = false
  if (props.caseId) {
    loading.value = true
    try {
      applyCase(await getCase(props.caseId))
    } catch (err) {
      ElMessage.error(errorMessage(err))
      visible.value = false
    } finally {
      loading.value = false
    }
    return
  }
  editingCaseId.value = null
  currentCase.value = null
  expectedVersion.value = 0
  resetForm()
}

function resetForm(): void {
  form.title = ''
  form.caseNo = ''
  form.priority = 'P1'
  form.precondition = ''
  form.tags = []
  form.requirement = ''
  form.steps = [{ step: '', expected: '' }]
}

function applyCase(c: CaseInfo): void {
  currentCase.value = c
  expectedVersion.value = c.version
  editingCaseId.value = c.id
  form.title = c.title
  form.caseNo = c.case_no
  form.priority = c.priority
  form.precondition = c.precondition
  form.tags = [...c.tags]
  form.requirement = c.requirement
  form.steps = c.steps.map((s) => ({ step: s.step, expected: s.expected }))
}

// ---- 步骤表 ----
function addStep(): void {
  form.steps.push({ step: '', expected: '' })
}

function removeStep(index: number): void {
  form.steps.splice(index, 1)
}

function moveStep(index: number, delta: number): void {
  const target = index + delta
  if (target < 0 || target >= form.steps.length) return
  const [row] = form.steps.splice(index, 1)
  form.steps.splice(target, 0, row!)
}

// ---- 保存 ----
function validate(): string | null {
  if (!form.title.trim()) return t('cases.editor.validation.titleRequired')
  if (isEdit.value && !form.caseNo.trim()) return t('cases.editor.validation.caseNoRequired')
  if (form.steps.length === 0) return t('cases.editor.validation.stepsRequired')
  for (const [index, s] of form.steps.entries()) {
    if (!s.step.trim() || !s.expected.trim()) {
      return t('cases.editor.validation.stepIncomplete', { index: index + 1 })
    }
  }
  return null
}

async function save(): Promise<void> {
  if (saving.value) return
  const problem = validate()
  if (problem) {
    ElMessage.warning(problem)
    return
  }
  saving.value = true
  try {
    const steps = form.steps.map((s) => ({ step: s.step.trim(), expected: s.expected.trim() }))
    if (editingCaseId.value) {
      const updated = await updateCase(editingCaseId.value, {
        expected_version: expectedVersion.value,
        case_no: form.caseNo.trim(),
        title: form.title.trim(),
        precondition: form.precondition.trim(),
        priority: form.priority,
        tags: form.tags,
        requirement: form.requirement.trim(),
        steps,
      })
      onSaved(updated)
    } else {
      if (!props.defaultModuleId) {
        ElMessage.warning(t('cases.editor.noModule'))
        return
      }
      const created = await createCase(props.projectId, {
        module_id: props.defaultModuleId,
        title: form.title.trim(),
        precondition: form.precondition.trim(),
        priority: form.priority,
        tags: form.tags,
        requirement: form.requirement.trim(),
        steps,
      })
      // 新建保存成功：关抽屉回列表（saved 事件触发列表刷新），消除抽屉持续遮挡工具栏的问题
      ElMessage.success(t('cases.editor.saved'))
      emit('saved', created)
      visible.value = false
    }
  } catch (err) {
    const conflictPayload = asVersionConflict(err)
    if (conflictPayload) {
      conflict.value = conflictPayload
      conflictVisible.value = true
    } else {
      ElMessage.error(errorMessage(err)) // 编号撞号 409 等普通错误
    }
  } finally {
    saving.value = false
  }
}

function onSaved(c: CaseInfo): void {
  applyCase(c)
  ElMessage.success(t('cases.editor.saved'))
  emit('saved', c)
}

// ---- 冲突处理 ----
async function reloadCurrent(): Promise<void> {
  conflictVisible.value = false
  if (!editingCaseId.value) return
  loading.value = true
  try {
    applyCase(await getCase(editingCaseId.value))
    ElMessage.success(t('cases.conflict.reloaded'))
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

// ---- 版本面板联动 ----
function onRestored(c: CaseInfo): void {
  applyCase(c)
  emit('saved', c)
}

function onRestoreConflict(payload: CaseVersionConflict): void {
  conflict.value = payload
  conflictVisible.value = true
}
</script>

<template>
  <el-drawer v-model="visible" :title="drawerTitle" size="72%" :close-on-click-modal="false">
    <div v-loading="loading" class="editor-body">
      <div class="editor-head">
        <el-tag v-if="isEdit" type="info" disable-transitions>v{{ expectedVersion }}</el-tag>
        <el-button v-if="isEdit" size="small" plain @click="versionPanelVisible = true">
          {{ t('cases.editor.history') }}
        </el-button>
      </div>
      <el-form label-width="92px" class="editor-form">
        <el-form-item :label="t('cases.fields.title')" required>
          <el-input v-model="form.title" maxlength="256" />
        </el-form-item>
        <el-form-item v-if="isEdit" :label="t('cases.fields.case_no')">
          <el-input v-model="form.caseNo" maxlength="64" />
          <div class="field-hint">{{ t('cases.editor.caseNoHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('cases.fields.priority')">
          <el-select v-model="form.priority" style="width: 140px">
            <el-option v-for="p in priorities" :key="p" :label="p" :value="p" />
          </el-select>
        </el-form-item>
        <el-form-item :label="t('cases.fields.precondition')">
          <el-input v-model="form.precondition" type="textarea" :rows="2" maxlength="2048" />
        </el-form-item>
        <el-form-item :label="t('cases.fields.tags')">
          <el-select
            v-model="form.tags"
            multiple
            filterable
            allow-create
            default-first-option
            :placeholder="t('cases.editor.tagsPlaceholder')"
            class="tags-select"
          />
        </el-form-item>
        <el-form-item :label="t('cases.fields.requirement')">
          <el-input v-model="form.requirement" maxlength="512" />
        </el-form-item>
        <el-form-item :label="t('cases.fields.steps')" required>
          <div class="steps-editor">
            <div v-for="(row, index) in form.steps" :key="index" class="step-row">
              <span class="step-no">{{ index + 1 }}</span>
              <el-input v-model="row.step" type="textarea" autosize :placeholder="t('cases.fields.step')" class="step-input" />
              <el-input v-model="row.expected" type="textarea" autosize :placeholder="t('cases.fields.expected')" class="step-input" />
              <span class="step-actions">
                <el-button size="small" text :disabled="index === 0" @click="moveStep(index, -1)">↑</el-button>
                <el-button size="small" text :disabled="index === form.steps.length - 1" @click="moveStep(index, 1)">↓</el-button>
                <el-button size="small" text type="danger" :disabled="form.steps.length <= 1" @click="removeStep(index)">×</el-button>
              </span>
            </div>
            <el-button size="small" plain @click="addStep">{{ t('cases.editor.addStep') }}</el-button>
          </div>
        </el-form-item>
      </el-form>
    </div>
    <template #footer>
      <div class="editor-footer">
        <span class="footer-meta">{{ t('cases.fields.module_id') }}：{{ moduleNameLabel }}</span>
        <div>
          <el-button @click="visible = false">{{ t('common.close') }}</el-button>
          <el-button type="primary" :loading="saving" @click="save">{{ t('common.save') }}</el-button>
        </div>
      </div>
    </template>

    <ConflictDialog v-if="conflict" v-model="conflictVisible" :conflict="conflict" @reload-current="reloadCurrent" />
    <VersionPanel
      v-model="versionPanelVisible"
      :case-id="editingCaseId"
      :expected-version="expectedVersion"
      @restored="onRestored"
      @conflict="onRestoreConflict"
    />
  </el-drawer>
</template>

<style scoped>
.editor-body {
  min-height: 200px;
}

.editor-head {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 16px;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}

.tags-select {
  max-width: 420px;
}

.steps-editor {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 100%;
}

.step-row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.step-no {
  width: 20px;
  padding-top: 6px;
  font-size: 13px;
  text-align: center;
  color: #86909c;
}

.step-input {
  flex: 1;
  min-width: 180px;
}

.step-actions {
  display: flex;
  flex-shrink: 0;
  gap: 2px;
}

.step-actions :deep(.el-button) {
  margin: 0;
  padding: 4px 6px;
}

.editor-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.footer-meta {
  font-size: 13px;
  color: #86909c;
}
</style>
