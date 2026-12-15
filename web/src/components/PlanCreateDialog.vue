<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { ElMessage, type FormInstance, type FormRules } from 'element-plus'
import { Search } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'

import { createTestPlan, errorMessage, listCases } from '@/api/litmus'
import type { CaseInfo, TestPlanDetail } from '@/api/types'
import { PAGE_SIZE } from '@/stores/cases'

// 新建计划弹窗：名称/描述 + 勾选用例（分页 + 关键词筛选，row-key + reserve-selection 跨页保留勾选）。
// 创建时逐用例固化快照，此后用例修改不影响本计划。
const props = defineProps<{ projectId: string }>()
const emit = defineEmits<{ created: [TestPlanDetail] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()

const formRef = ref<FormInstance>()
const submitting = ref(false)

const form = reactive({ name: '', description: '' })

// ---- 用例选择（跨页勾选：el-table reserve-selection 保 UI 态，selectedIds 保数据态） ----
const cases = ref<CaseInfo[]>([])
const casesTotal = ref(0)
const page = ref(1)
const keyword = ref('')
const casesLoading = ref(false)
const selectedIds = reactive(new Set<string>())

const rules: FormRules = {
  name: [{ required: true, message: t('plans.dialog.nameRequired'), trigger: 'blur' }],
}

watch(visible, (open) => {
  if (open) void reset()
})

function reset(): void {
  form.name = ''
  form.description = ''
  keyword.value = ''
  page.value = 1
  selectedIds.clear()
  formRef.value?.clearValidate()
  void fetchCases()
}

async function fetchCases(): Promise<void> {
  casesLoading.value = true
  try {
    const res = await listCases(props.projectId, {
      keyword: keyword.value.trim() || undefined,
      limit: PAGE_SIZE,
      offset: (page.value - 1) * PAGE_SIZE,
    })
    cases.value = res.items
    casesTotal.value = res.total
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    casesLoading.value = false
  }
}

function onKeywordSearch(): void {
  page.value = 1
  void fetchCases()
}

function onPageChange(): void {
  void fetchCases()
}

/** 单行勾选/取消：维护 selectedIds（@select 只含当前动作行，不受翻页影响） */
function onSelect(selection: CaseInfo[], row: CaseInfo): void {
  if (selection.includes(row)) selectedIds.add(row.id)
  else selectedIds.delete(row.id)
}

/** 当前页全选/全不选（selection 为当前页选中集） */
function onSelectAll(selection: CaseInfo[]): void {
  for (const row of cases.value) {
    if (selection.includes(row)) selectedIds.add(row.id)
    else selectedIds.delete(row.id)
  }
}

async function submitCreate(): Promise<void> {
  if (submitting.value) return
  const valid = await formRef.value?.validate().catch(() => false)
  if (!valid) return
  if (selectedIds.size === 0) {
    ElMessage.warning(t('plans.dialog.casesRequired'))
    return
  }
  submitting.value = true
  try {
    const plan = await createTestPlan(props.projectId, {
      name: form.name.trim(),
      description: form.description.trim() || undefined,
      case_ids: [...selectedIds],
    })
    ElMessage.success(t('plans.dialog.created'))
    visible.value = false
    emit('created', plan)
  } catch (err) {
    // 用例已删除/跨项目 ID 等 400 提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="t('plans.dialog.createTitle')"
    width="720px"
    :close-on-click-modal="false"
    destroy-on-close
    append-to-body
  >
    <el-form ref="formRef" :model="form" :rules="rules" label-width="88px">
      <el-form-item :label="t('plans.fields.name')" prop="name">
        <el-input v-model="form.name" maxlength="256" />
      </el-form-item>
      <el-form-item :label="t('plans.fields.description')">
        <el-input v-model="form.description" type="textarea" :rows="2" maxlength="2048" />
      </el-form-item>
    </el-form>

    <div class="picker-head">
      <span class="picker-title">{{ t('plans.dialog.pickCases') }}</span>
      <el-input
        v-model="keyword"
        :prefix-icon="Search"
        :placeholder="t('plans.dialog.searchPlaceholder')"
        clearable
        class="keyword-input"
        @keyup.enter="onKeywordSearch"
        @clear="onKeywordSearch"
      />
    </div>
    <el-table
      ref="tableRef"
      :data="cases"
      v-loading="casesLoading"
      row-key="id"
      :empty-text="t('cases.list.empty')"
      class="picker-table"
      @select="onSelect"
      @select-all="onSelectAll"
    >
      <el-table-column type="selection" width="42" reserve-selection />
      <el-table-column prop="case_no" :label="t('cases.fields.case_no')" width="130" />
      <el-table-column prop="title" :label="t('cases.fields.title')" show-overflow-tooltip />
      <el-table-column prop="priority" :label="t('cases.fields.priority')" width="80" />
    </el-table>
    <el-pagination
      v-model:current-page="page"
      class="picker-pagination"
      layout="total, prev, pager, next"
      :page-size="PAGE_SIZE"
      :total="casesTotal"
      @current-change="onPageChange"
    />

    <template #footer>
      <span class="selected-count">{{ t('plans.dialog.selectedCount', { count: selectedIds.size }) }}</span>
      <el-button @click="visible = false">{{ t('common.cancel') }}</el-button>
      <el-button type="primary" :loading="submitting" @click="submitCreate">{{ t('common.create') }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.picker-head {
  display: flex;
  gap: 12px;
  align-items: center;
  margin-bottom: 8px;
}

.picker-title {
  font-weight: 600;
}

.keyword-input {
  width: 220px;
  margin-left: auto;
}

.picker-table {
  border: 1px solid #e5e6eb;
  border-radius: 4px;
}

.picker-pagination {
  justify-content: flex-end;
  margin-top: 8px;
}

.selected-count {
  margin-right: 12px;
  font-size: 13px;
  color: #86909c;
}
</style>
