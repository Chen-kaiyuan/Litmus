<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { asVersionConflict, diffCaseVersions, errorMessage, getCaseVersion, listCaseVersions, restoreCase } from '@/api/litmus'
import type { CaseInfo, CaseVersionConflict, CaseVersionDetail, CaseVersionDiff, CaseVersionInfo } from '@/api/types'
import { useCasesStore } from '@/stores/cases'
import { caseFieldLabel } from '@/utils/caseFields'
import { formatDateTime } from '@/utils/format'
import FieldValueText from './FieldValueText.vue'

// 版本历史：列表 / 快照 / 两版本对比 / 回滚（confirm 后走 restore，409 上抛给编辑器弹冲突框）
const props = defineProps<{
  caseId: string | null
  /** 编辑器当前乐观锁基准（回滚请求携带；同时也是当前版本高亮） */
  expectedVersion: number
}>()
const emit = defineEmits<{
  restored: [CaseInfo]
  conflict: [CaseVersionConflict]
}>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const casesStore = useCasesStore()

const versions = ref<CaseVersionInfo[]>([])
const loading = ref(false)

const snapshot = ref<CaseVersionDetail | null>(null)
const snapshotLoading = ref(false)

const baseVersion = ref<number | null>(null)
const targetVersion = ref<number | null>(null)
const diff = ref<CaseVersionDiff | null>(null)
const diffLoading = ref(false)

watch(visible, (open) => {
  if (open && props.caseId) {
    baseVersion.value = null
    targetVersion.value = null
    diff.value = null
    snapshot.value = null
    void fetchVersions()
  }
})

async function fetchVersions(): Promise<void> {
  if (!props.caseId) return
  loading.value = true
  try {
    versions.value = await listCaseVersions(props.caseId)
    if (versions.value.length >= 2) {
      targetVersion.value = versions.value[0]!.version
      baseVersion.value = versions.value[1]!.version
    }
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

async function showSnapshot(version: number): Promise<void> {
  if (!props.caseId) return
  snapshotLoading.value = true
  diff.value = null
  try {
    snapshot.value = await getCaseVersion(props.caseId, version)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    snapshotLoading.value = false
  }
}

async function runDiff(): Promise<void> {
  if (!props.caseId) return
  if (baseVersion.value === null || targetVersion.value === null) {
    ElMessage.warning(t('cases.version.comparePick'))
    return
  }
  if (baseVersion.value === targetVersion.value) {
    ElMessage.warning(t('cases.version.compareSame'))
    return
  }
  diffLoading.value = true
  snapshot.value = null
  try {
    diff.value = await diffCaseVersions(props.caseId, targetVersion.value, baseVersion.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    diffLoading.value = false
  }
}

function rollback(detail: CaseVersionDetail): void {
  const version = detail.version
  ElMessageBox.confirm(t('cases.version.rollbackConfirm', { version }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('cases.version.rollback'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      if (!props.caseId) return
      try {
        const restored = await restoreCase(props.caseId, {
          version,
          expected_version: props.expectedVersion,
        })
        ElMessage.success(t('cases.version.rollbackDone', { version }))
        snapshot.value = null
        diff.value = null
        emit('restored', restored)
        await fetchVersions()
      } catch (err) {
        const conflict = asVersionConflict(err)
        if (conflict) emit('conflict', conflict)
        else ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}

function display(field: string, value: unknown): unknown {
  if (field === 'module_id' && typeof value === 'string') return casesStore.moduleName(value)
  return value
}
</script>

<template>
  <el-drawer v-model="visible" :title="t('cases.version.title')" size="640px" append-to-body>
    <div v-loading="loading" class="version-body">
      <el-table
        :data="versions"
        size="small"
        highlight-current-row
        @current-change="(row: CaseVersionInfo | null) => row && showSnapshot(row.version)"
      >
        <el-table-column prop="version" :label="t('cases.fields.version')" width="80">
          <template #default="{ row }">
            <el-tag size="small" :type="row.version === expectedVersion ? 'success' : 'info'" disable-transitions>
              v{{ row.version }}
            </el-tag>
            <span v-if="row.version === expectedVersion" class="current-mark">{{ t('cases.version.current') }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="title" :label="t('cases.fields.title')" show-overflow-tooltip />
        <el-table-column :label="t('cases.fields.created_by')" width="110">
          <template #default="{ row }">{{ casesStore.memberName(row.created_by) }}</template>
        </el-table-column>
        <el-table-column :label="t('cases.fields.created_at')" width="170">
          <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
        </el-table-column>
      </el-table>
      <p class="hint">{{ t('cases.version.listHint') }}</p>

      <!-- 版本对比 -->
      <div class="compare-bar">
        <span class="compare-title">{{ t('cases.version.compare') }}</span>
        <el-select v-model="baseVersion" size="small" :placeholder="t('cases.version.compareBase')" style="width: 110px">
          <el-option v-for="v in versions" :key="`b-${v.version}`" :label="`v${v.version}`" :value="v.version" />
        </el-select>
        <span>→</span>
        <el-select v-model="targetVersion" size="small" :placeholder="t('cases.version.compareTarget')" style="width: 110px">
          <el-option v-for="v in versions" :key="`t-${v.version}`" :label="`v${v.version}`" :value="v.version" />
        </el-select>
        <el-button size="small" type="primary" plain :loading="diffLoading" @click="runDiff">
          {{ t('cases.version.compareRun') }}
        </el-button>
      </div>
      <el-table v-if="diff" :data="diff.changes" size="small" border class="diff-table">
        <el-table-column :label="t('cases.version.diffField')" width="120">
          <template #default="{ row }">{{ caseFieldLabel(row.field) }}</template>
        </el-table-column>
        <el-table-column :label="t('cases.version.diffOld', { version: diff.base_version })" min-width="220">
          <template #default="{ row }"><FieldValueText :value="display(row.field, row.old)" /></template>
        </el-table-column>
        <el-table-column :label="t('cases.version.diffNew', { version: diff.target_version })" min-width="220">
          <template #default="{ row }"><FieldValueText :value="display(row.field, row.new)" /></template>
        </el-table-column>
      </el-table>
      <el-empty v-if="diff && diff.changes.length === 0" :description="t('cases.version.diffEmpty')" :image-size="48" />

      <!-- 版本快照 -->
      <div v-if="snapshot" v-loading="snapshotLoading" class="snapshot">
        <div class="snapshot-head">
          <h3>{{ t('cases.version.snapshot') }} · v{{ snapshot.version }}</h3>
          <span class="snapshot-meta">
            {{ casesStore.memberName(snapshot.created_by) }} · {{ formatDateTime(snapshot.created_at) }}
          </span>
          <el-button size="small" type="danger" plain @click="rollback(snapshot)">
            {{ t('cases.version.rollback') }}
          </el-button>
        </div>
        <el-descriptions :column="2" size="small" border>
          <el-descriptions-item :label="t('cases.fields.module_id')">
            {{ casesStore.moduleName(snapshot.snapshot.module_id) }}
          </el-descriptions-item>
          <el-descriptions-item :label="t('cases.fields.case_no')">{{ snapshot.snapshot.case_no }}</el-descriptions-item>
          <el-descriptions-item :label="t('cases.fields.title')" :span="2">{{ snapshot.snapshot.title }}</el-descriptions-item>
          <el-descriptions-item :label="t('cases.fields.priority')">
            <el-tag size="small" disable-transitions>{{ snapshot.snapshot.priority }}</el-tag>
          </el-descriptions-item>
          <el-descriptions-item :label="t('cases.fields.tags')">
            <el-tag v-for="tag in snapshot.snapshot.tags" :key="tag" size="small" class="snap-tag" disable-transitions>
              {{ tag }}
            </el-tag>
            <span v-if="snapshot.snapshot.tags.length === 0">—</span>
          </el-descriptions-item>
          <el-descriptions-item :label="t('cases.fields.precondition')">
            {{ snapshot.snapshot.precondition || '—' }}
          </el-descriptions-item>
          <el-descriptions-item :label="t('cases.fields.requirement')">
            {{ snapshot.snapshot.requirement || '—' }}
          </el-descriptions-item>
        </el-descriptions>
        <el-table :data="snapshot.snapshot.steps" size="small" border class="steps-table">
          <el-table-column :label="t('cases.fields.no')" width="56">
            <template #default="{ $index }">{{ $index + 1 }}</template>
          </el-table-column>
          <el-table-column prop="step" :label="t('cases.fields.step')" />
          <el-table-column prop="expected" :label="t('cases.fields.expected')" />
        </el-table>
      </div>
    </div>
  </el-drawer>
</template>

<style scoped>
.version-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.hint {
  margin: 0;
  font-size: 12px;
  color: #86909c;
}

.compare-bar {
  display: flex;
  align-items: center;
  gap: 8px;
}

.compare-title {
  font-size: 13px;
  font-weight: 600;
}

.diff-table {
  margin-top: 8px;
}

.snapshot {
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin-top: 8px;
}

.snapshot-head {
  display: flex;
  align-items: center;
  gap: 12px;
}

.snapshot-head h3 {
  margin: 0;
  font-size: 15px;
}

.snapshot-meta {
  flex: 1;
  font-size: 12px;
  color: #86909c;
}

.snap-tag {
  margin-right: 4px;
}
</style>
