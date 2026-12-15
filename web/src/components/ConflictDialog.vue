<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import type { CaseVersionConflict } from '@/api/types'
import { useCasesStore } from '@/stores/cases'
import { caseFieldLabel } from '@/utils/caseFields'
import FieldValueText from './FieldValueText.vue'

// 乐观锁 409 冲突对话框：逐字段展示 服务端当前值 vs 提交值；
// 「基于当前版本重新编辑」由父组件（编辑器）加载服务端内容并更新 expected_version
const props = defineProps<{ conflict: CaseVersionConflict }>()
const emit = defineEmits<{ reloadCurrent: [] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const casesStore = useCasesStore()

const currentVersionTag = computed(() => `v${props.conflict.current_version}`)

function display(field: string, value: unknown): unknown {
  if (field === 'module_id' && typeof value === 'string') return casesStore.moduleName(value)
  return value
}
</script>

<template>
  <el-dialog v-model="visible" :title="t('cases.conflict.title')" width="760px" :close-on-click-modal="false">
    <div class="conflict-head">
      <p class="conflict-message">{{ conflict.message }}</p>
      <el-tag type="warning">
        {{ t('cases.conflict.currentVersion') }}：{{ currentVersionTag }}
      </el-tag>
    </div>
    <el-table v-if="conflict.conflicts.length > 0" :data="conflict.conflicts" size="small" border>
      <el-table-column :label="t('cases.conflict.field')" width="120">
        <template #default="{ row }">{{ caseFieldLabel(row.field) }}</template>
      </el-table-column>
      <el-table-column :label="t('cases.conflict.current')" min-width="220">
        <template #default="{ row }">
          <FieldValueText :value="display(row.field, row.current)" />
        </template>
      </el-table-column>
      <el-table-column :label="t('cases.conflict.submitted')" min-width="220">
        <template #default="{ row }">
          <FieldValueText :value="display(row.field, row.submitted)" />
        </template>
      </el-table-column>
    </el-table>
    <!-- 兜底：内容一致仅版本号推进时 conflicts 为空（服务端 diff 无字段差异），避免空白表格 -->
    <el-empty v-else :description="t('cases.conflict.noFieldDiff')" :image-size="72" />
    <template #footer>
      <el-button @click="visible = false">{{ t('common.cancel') }}</el-button>
      <el-button type="primary" @click="emit('reloadCurrent')">
        {{ t('cases.conflict.reloadCurrent') }}
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.conflict-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 12px;
}

.conflict-message {
  margin: 0;
  font-weight: 600;
}
</style>
