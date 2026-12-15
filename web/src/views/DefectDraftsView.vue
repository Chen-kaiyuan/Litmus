<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { errorMessage, fetchAllUsers, listDefectDrafts } from '@/api/litmus'
import type { DefectDraftInfo, UserBrief } from '@/api/types'
import DefectConvertDialog from '@/components/DefectConvertDialog.vue'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'

// 缺陷草稿列表页（M3 执行抽屉一键生成的草稿在此汇总）：
// 未转草稿行提供「转为正式缺陷」入口（转正式对话框）；已转草稿展示状态与目标缺陷链接。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))

const drafts = ref<DefectDraftInfo[]>([])
const loading = ref(false)
const users = ref<UserBrief[]>([])

const activeDraft = ref<DefectDraftInfo | null>(null)
const previewVisible = ref(false)
const convertVisible = ref(false)

const impactEnds = computed(() => projectsStore.current?.impact_ends ?? [])
const canConvert = computed(() => projectsStore.canWriteDefects)

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  drafts.value = []
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  try {
    users.value = await fetchAllUsers()
  } catch {
    // 用户列表仅用于转正式对话框指派下拉，失败不阻断
    users.value = []
  }
  await fetchDrafts()
}

async function fetchDrafts(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try {
    drafts.value = await listDefectDrafts(projectId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function openPreview(row: DefectDraftInfo): void {
  activeDraft.value = row
  previewVisible.value = true
}

function openConvert(row: DefectDraftInfo): void {
  activeDraft.value = row
  convertVisible.value = true
}

/** 转正式成功后对话框自行跳转新缺陷详情；此处刷新列表，返回本页时数据已新 */
function onConverted(): void {
  void fetchDrafts()
}

function goDefects(): void {
  void router.push({ name: 'project-defects', params: { projectId: projectId.value } })
}

async function copyReproSteps(): Promise<void> {
  if (!activeDraft.value) return
  try {
    await navigator.clipboard.writeText(activeDraft.value.repro_steps)
    ElMessage.success(t('plans.execute.draftCopied'))
  } catch {
    ElMessage.error(t('plans.execute.draftCopyFailed'))
  }
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="drafts-page">
    <div class="project-head">
      <div>
        <h1>
          <el-tag size="small" disable-transitions>{{ projectsStore.current?.code }}</el-tag>
          {{ projectsStore.current?.name }}
        </h1>
        <p v-if="projectsStore.current?.description" class="subtitle">{{ projectsStore.current.description }}</p>
      </div>
    </div>

    <section class="drafts-main">
      <div class="list-toolbar">
        <el-button plain @click="goDefects">{{ t('defects.drafts.backToDefects') }}</el-button>
      </div>

      <el-table
        :data="drafts"
        v-loading="loading"
        :empty-text="t('defects.drafts.empty')"
        class="drafts-table"
      >
        <el-table-column prop="title" :label="t('defects.fields.title')" min-width="220" show-overflow-tooltip />
        <el-table-column :label="t('defects.fields.status')" width="110">
          <template #default="{ row }">
            <el-tag size="small" :type="row.status === 'converted' ? 'success' : 'warning'" disable-transitions>
              {{ t(`defects.drafts.status.${row.status}`) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('defects.drafts.target')" width="130">
          <template #default="{ row }">
            <RouterLink
              v-if="row.status === 'converted' && row.converted_defect_id"
              class="target-link"
              :to="{ name: 'defect-detail', params: { projectId, defectId: row.converted_defect_id } }"
            >
              {{ t('defects.drafts.viewTarget') }}
            </RouterLink>
            <span v-else class="none-text">—</span>
          </template>
        </el-table-column>
        <el-table-column :label="t('defects.fields.createdAt')" width="170">
          <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
        </el-table-column>
        <el-table-column width="230">
          <template #default="{ row }">
            <el-button size="small" text type="primary" @click="openPreview(row as DefectDraftInfo)">
              {{ t('defects.drafts.preview') }}
            </el-button>
            <el-button
              v-if="row.status === 'open'"
              size="small"
              text
              type="danger"
              :disabled="!canConvert"
              @click="openConvert(row as DefectDraftInfo)"
            >
              {{ t('defects.drafts.convert') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>

    <!-- 草稿预览（标题/复现步骤 MD，M3 拼装模式） -->
    <el-dialog
      v-model="previewVisible"
      :title="t('plans.execute.draftPreviewTitle')"
      width="640px"
      append-to-body
    >
      <template v-if="activeDraft">
        <p class="draft-title-line">
          <span class="label">{{ t('plans.fields.name') }}：</span>{{ activeDraft.title }}
        </p>
        <p class="draft-title-line">
          <span class="label">{{ t('plans.execute.draftRepro') }}</span>
        </p>
        <pre class="draft-repro">{{ activeDraft.repro_steps }}</pre>
        <p class="draft-atts">
          {{ t('plans.execute.draftAttachmentCount', { count: activeDraft.attachment_ids.length }) }}
        </p>
      </template>
      <template #footer>
        <el-button @click="copyReproSteps">{{ t('plans.execute.draftCopy') }}</el-button>
        <el-button type="primary" @click="previewVisible = false">{{ t('common.close') }}</el-button>
      </template>
    </el-dialog>

    <DefectConvertDialog
      v-if="activeDraft"
      v-model="convertVisible"
      :draft="activeDraft"
      :project-id="projectId"
      :impact-ends="impactEnds"
      :members="users"
      @converted="onConverted"
    />
  </div>
</template>

<style scoped>
.drafts-page {
  min-height: 320px;
}

.project-head {
  margin-bottom: 16px;
}

.project-head h1 {
  display: flex;
  gap: 8px;
  align-items: center;
  margin: 0;
  font-size: 20px;
}

.subtitle {
  margin: 4px 0 0;
  font-size: 13px;
  color: #86909c;
}

.drafts-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.list-toolbar {
  display: flex;
  gap: 12px;
  margin-bottom: 12px;
}

.target-link {
  font-size: 13px;
}

.none-text {
  font-size: 13px;
  color: #86909c;
}

.draft-title-line {
  margin: 0 0 8px;
  font-size: 14px;
}

.label {
  color: #86909c;
}

.draft-repro {
  max-height: 380px;
  padding: 12px;
  overflow: auto;
  margin: 0 0 8px;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
  background: #f7f8fa;
  border-radius: 4px;
}

.draft-atts {
  margin: 0;
  font-size: 13px;
  color: #86909c;
}
</style>
