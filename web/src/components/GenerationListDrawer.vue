<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { deleteGeneration, errorMessage, listGenerations } from '@/api/litmus'
import type { GenerationInfo, GenerationStatus } from '@/api/types'
import { useCasesStore } from '@/stores/cases'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import { generationStatusTagType } from '@/utils/generation'

// 生成会话列表抽屉：状态 / 来源 / 时间 / 创建人；点击行进入审阅视图；删除（confirm）
const props = defineProps<{ projectId: string }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const router = useRouter()
const casesStore = useCasesStore()
const projectsStore = useProjectsStore()

const sessions = ref<GenerationInfo[]>([])
const loading = ref(false)

watch(visible, (open) => {
  if (open) void fetchList()
})

async function fetchList(): Promise<void> {
  loading.value = true
  try {
    sessions.value = await listGenerations(props.projectId)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function statusLabel(status: GenerationStatus): string {
  return t(`generations.status.${status}`)
}

function openReview(row: GenerationInfo): void {
  visible.value = false
  void router.push({
    name: 'generation-review',
    params: { projectId: props.projectId, sessionId: row.id },
  })
}

function onDelete(row: GenerationInfo): void {
  ElMessageBox.confirm(t('generations.list.deleteConfirm'), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteGeneration(row.id)
        ElMessage.success(t('generations.list.deleted'))
        await fetchList()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <el-drawer v-model="visible" :title="t('generations.list.title')" size="640px" append-to-body>
    <el-table
      :data="sessions"
      v-loading="loading"
      :empty-text="t('generations.list.empty')"
      class="sessions-table"
      @row-click="openReview"
    >
      <el-table-column :label="t('generations.fields.status')" width="110">
        <template #default="{ row }">
          <el-tag size="small" :type="generationStatusTagType(row.status)" disable-transitions>
            {{ statusLabel(row.status) }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column :label="t('generations.fields.prdSource')" width="110">
        <template #default="{ row }">{{ t(`generations.source.${row.prd_source}`) }}</template>
      </el-table-column>
      <el-table-column prop="prd_ref" :label="t('generations.fields.prdRef')" show-overflow-tooltip>
        <template #default="{ row }">{{ row.prd_ref || '—' }}</template>
      </el-table-column>
      <el-table-column :label="t('generations.fields.createdBy')" width="110">
        <template #default="{ row }">{{ casesStore.memberName(row.created_by) }}</template>
      </el-table-column>
      <el-table-column :label="t('generations.fields.createdAt')" width="170">
        <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
      </el-table-column>
      <el-table-column width="150">
        <template #default="{ row }">
          <el-button size="small" text type="primary" @click.stop="openReview(row as GenerationInfo)">
            {{ t('generations.list.view') }}
          </el-button>
          <!-- 删除按 generations:delete 判定（资源域 generations，比写门更细一档） -->
          <el-button
            size="small"
            text
            type="danger"
            :disabled="!projectsStore.canDeleteGenerations"
            @click.stop="onDelete(row as GenerationInfo)"
          >
            {{ t('common.delete') }}
          </el-button>
        </template>
      </el-table-column>
    </el-table>
  </el-drawer>
</template>

<style scoped>
.sessions-table {
  cursor: pointer;
}
</style>
