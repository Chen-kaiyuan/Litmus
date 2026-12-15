<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { Search } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'

import { createDefectCaseLink, errorMessage, listCases } from '@/api/litmus'
import type { CaseInfo, DefectCaseLinkType } from '@/api/types'
import { PAGE_SIZE } from '@/stores/cases'

// 添加缺陷↔用例关联对话框：关联类型（discovered/regression）+ 项目内用例搜索分页单选。
// 同一缺陷+用例+类型重复 409 文案直接透出。
const props = defineProps<{ defectId: string; projectId: string }>()
const emit = defineEmits<{ linked: [] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()

const LINK_TYPES: DefectCaseLinkType[] = ['discovered', 'regression']

const cases = ref<CaseInfo[]>([])
const casesTotal = ref(0)
const page = ref(1)
const keyword = ref('')
const casesLoading = ref(false)
const linkType = ref<DefectCaseLinkType>('discovered')
const selectedCaseId = ref('')
const submitting = ref(false)

watch(visible, (open) => {
  if (open) void reset()
})

function reset(): void {
  keyword.value = ''
  page.value = 1
  linkType.value = 'discovered'
  selectedCaseId.value = ''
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

function pickCase(row: CaseInfo): void {
  selectedCaseId.value = row.id
}

async function submitLink(): Promise<void> {
  if (submitting.value) return
  if (!selectedCaseId.value) {
    ElMessage.warning(t('defects.link.caseRequired'))
    return
  }
  submitting.value = true
  try {
    await createDefectCaseLink(props.defectId, {
      case_id: selectedCaseId.value,
      link_type: linkType.value,
    })
    ElMessage.success(t('defects.link.linked'))
    visible.value = false
    emit('linked')
  } catch (err) {
    // 重复关联 409、用例不属于本项目 400 等文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="t('defects.link.addTitle')"
    width="680px"
    :close-on-click-modal="false"
    append-to-body
  >
    <el-radio-group v-model="linkType">
      <el-radio-button v-for="lt in LINK_TYPES" :key="lt" :value="lt">
        {{ t(`defects.link.type.${lt}`) }}
      </el-radio-button>
    </el-radio-group>

    <div class="picker-head">
      <el-input
        v-model="keyword"
        :prefix-icon="Search"
        :placeholder="t('defects.link.searchPlaceholder')"
        clearable
        class="keyword-input"
        @keyup.enter="onKeywordSearch"
        @clear="onKeywordSearch"
      />
    </div>
    <el-table
      :data="cases"
      v-loading="casesLoading"
      row-key="id"
      highlight-current-row
      :empty-text="t('cases.list.empty')"
      class="picker-table"
      @row-click="pickCase"
    >
      <el-table-column prop="case_no" :label="t('cases.fields.case_no')" width="130" />
      <el-table-column prop="title" :label="t('cases.fields.title')" show-overflow-tooltip />
      <el-table-column prop="priority" :label="t('cases.fields.priority')" width="80" />
      <el-table-column width="70">
        <template #default="{ row }">
          <el-radio :value="row.id" :model-value="selectedCaseId" @change="pickCase(row as CaseInfo)">
            <span class="radio-blank" />
          </el-radio>
        </template>
      </el-table-column>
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
      <el-button @click="visible = false">{{ t('common.cancel') }}</el-button>
      <el-button type="primary" :loading="submitting" @click="submitLink">{{ t('common.confirm') }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.picker-head {
  margin: 12px 0 8px;
}

.keyword-input {
  width: 240px;
}

.picker-table {
  border: 1px solid #e5e6eb;
  border-radius: 4px;
  cursor: pointer;
}

.picker-pagination {
  justify-content: flex-end;
  margin-top: 8px;
}

.radio-blank {
  display: none;
}
</style>
