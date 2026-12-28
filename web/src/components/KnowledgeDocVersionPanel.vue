<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'

import {
  errorMessage,
  fetchAllUsers,
  getKnowledgeDocVersion,
  listKnowledgeDocVersions,
  restoreKnowledgeDocVersion,
} from '@/api/litmus'
import type { KnowledgeDocInfo, KnowledgeDocVersionDetail, KnowledgeDocVersionInfo } from '@/api/types'
import { diffKnowledgeVersions, type ContentDiff } from '@/api/skills'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import { renderMarkdown } from '@/utils/markdown'

// 知识库文档版本历史：列表（版本号/保存人/时间）→ 点击行查看快照（marked 渲染 +
// DOMPurify 消毒）→ 恢复（confirm 后把该版本内容保存为最新并生成新版本，历史不破坏）。
// 保存人经全量用户简表解析（失败回退显示用户 ID）；恢复按钮仅写者可见（写门 403 兜底）。
const props = defineProps<{
  docId: string | null
}>()
const emit = defineEmits<{ restored: [KnowledgeDocInfo] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const projectsStore = useProjectsStore()

const canWrite = computed(() => projectsStore.canWriteKnowledge)

const versions = ref<KnowledgeDocVersionInfo[]>([])
const loading = ref(false)
const memberNames = ref<Record<string, string>>({})

const snapshot = ref<KnowledgeDocVersionDetail | null>(null)
const snapshotLoading = ref(false)
const restoring = ref(false)
const diffFrom = ref(1)
const diffTo = ref(1)
const diffResult = ref<ContentDiff | null>(null)
const diffLoading = ref(false)

watch(visible, (open) => {
  if (open && props.docId) {
    snapshot.value = null
    diffResult.value = null
    void fetchVersions()
    void fetchMembers()
  }
})

async function fetchVersions(): Promise<void> {
  if (!props.docId) return
  loading.value = true
  try {
    versions.value = await listKnowledgeDocVersions(props.docId)
    diffTo.value = versions.value[0]?.version ?? 1
    diffFrom.value = versions.value[1]?.version ?? diffTo.value
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

async function compareVersions(): Promise<void> {
  if (!props.docId || diffLoading.value) return
  diffLoading.value = true
  try {
    diffResult.value = await diffKnowledgeVersions(props.docId, diffFrom.value, diffTo.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    diffLoading.value = false
  }
}

defineExpose({ compareVersions })

/** 保存人展示：全量用户简表映射（仅用于展示，失败回退显示用户 ID——同用例版本面板） */
async function fetchMembers(): Promise<void> {
  try {
    const users = await fetchAllUsers()
    const names: Record<string, string> = {}
    for (const u of users) names[u.id] = u.display_name || u.username
    memberNames.value = names
  } catch {
    memberNames.value = {}
  }
}

function memberName(id: string | null | undefined): string {
  if (!id) return ''
  return memberNames.value[id] ?? id
}

async function showSnapshot(version: number): Promise<void> {
  if (!props.docId) return
  snapshotLoading.value = true
  try {
    snapshot.value = await getKnowledgeDocVersion(props.docId, version)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    snapshotLoading.value = false
  }
}

function restore(detail: KnowledgeDocVersionDetail): void {
  const version = detail.version
  ElMessageBox.confirm(t('knowledge.versions.restoreConfirm', { version }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('knowledge.versions.restore'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      if (!props.docId || restoring.value) return
      restoring.value = true
      try {
        const restored = await restoreKnowledgeDocVersion(props.docId, version)
        ElMessage.success(t('knowledge.versions.restored', { version }))
        snapshot.value = null
        emit('restored', restored)
        await fetchVersions()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      } finally {
        restoring.value = false
      }
    })
    .catch(() => {})
}
</script>

<template>
  <el-drawer v-model="visible" :title="t('knowledge.versions.title')" size="640px" append-to-body>
    <div v-loading="loading" class="version-body">
      <el-table
        :data="versions"
        size="small"
        highlight-current-row
        @current-change="(row: KnowledgeDocVersionInfo | null) => row && void showSnapshot(row.version)"
      >
        <el-table-column prop="version" :label="t('knowledge.versions.fields.version')" width="90">
          <template #default="{ row }">
            <el-tag size="small" disable-transitions>v{{ row.version }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column :label="t('knowledge.versions.fields.savedBy')" width="130">
          <template #default="{ row }">{{ memberName(row.created_by) }}</template>
        </el-table-column>
        <el-table-column :label="t('knowledge.versions.fields.savedAt')" width="170">
          <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
        </el-table-column>
      </el-table>
      <p class="hint">{{ t('knowledge.versions.listHint') }}</p>

      <div class="diff-controls">
        <el-select v-model="diffFrom" aria-label="对比起始版本">
          <el-option v-for="item in versions" :key="`from-${item.version}`" :label="`从 v${item.version}`" :value="item.version" />
        </el-select>
        <el-select v-model="diffTo" aria-label="对比目标版本">
          <el-option v-for="item in versions" :key="`to-${item.version}`" :label="`到 v${item.version}`" :value="item.version" />
        </el-select>
        <el-button size="small" :loading="diffLoading" @click="compareVersions">对比版本</el-button>
      </div>
      <pre v-if="diffResult" class="diff-result">{{ diffResult.unified_diff || '两个版本内容一致' }}</pre>

      <!-- 版本快照：MD 渲染（同文档查看态） -->
      <div v-if="snapshot" v-loading="snapshotLoading" class="snapshot">
        <div class="snapshot-head">
          <h3>{{ t('knowledge.versions.view') }} · v{{ snapshot.version }}</h3>
          <span class="snapshot-meta">
            {{ memberName(snapshot.created_by) }} · {{ formatDateTime(snapshot.created_at) }}
          </span>
          <el-button
            v-if="canWrite"
            size="small"
            type="danger"
            plain
            :loading="restoring"
            @click="restore(snapshot)"
          >
            {{ t('knowledge.versions.restore') }}
          </el-button>
        </div>
        <div class="md-content">
          <div v-if="snapshot.content_md" v-html="renderMarkdown(snapshot.content_md)" />
          <span v-else class="content-empty">{{ t('knowledge.editor.contentEmpty') }}</span>
        </div>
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

.snapshot {
  display: flex;
  flex-direction: column;
  gap: 12px;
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

.diff-controls { display: flex; align-items: center; gap: 8px; }
.diff-controls .el-select { width: 140px; }
.diff-result {
  max-height: 300px;
  margin: 0;
  padding: 12px;
  overflow: auto;
  color: #d8dee9;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  background: #1f2329;
  border-radius: 4px;
}

.snapshot-meta {
  flex: 1;
  font-size: 12px;
  color: #86909c;
}

/* MD 快照排版（同 KnowledgeDocEditDrawer 查看态；v-html 需 :deep 穿透） */
.md-content {
  min-height: 200px;
  max-width: 72em;
  padding: 8px 12px;
  overflow: auto;
  font-size: 14px;
  line-height: 1.7;
  word-break: break-word;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 4px;
}

.md-content :deep(p),
.md-content :deep(ul),
.md-content :deep(ol),
.md-content :deep(blockquote),
.md-content :deep(table),
.md-content :deep(pre) {
  margin: 0 0 8px;
}

.md-content :deep(h1),
.md-content :deep(h2),
.md-content :deep(h3),
.md-content :deep(h4),
.md-content :deep(h5),
.md-content :deep(h6) {
  margin: 16px 0 8px;
  font-weight: 600;
}

.md-content :deep(ul),
.md-content :deep(ol) {
  padding-left: 24px;
}

.md-content :deep(pre) {
  padding: 10px 12px;
  overflow: auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  background: #f7f8fa;
  border-radius: 4px;
}

.md-content :deep(code) {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
}

.md-content :deep(:not(pre) > code) {
  padding: 1px 4px;
  background: #f2f3f5;
  border-radius: 3px;
}

.md-content :deep(blockquote) {
  padding: 4px 12px;
  border-left: 3px solid #e5e6eb;
  color: #4e5969;
}

.md-content :deep(table) {
  border-collapse: collapse;
}

.md-content :deep(th),
.md-content :deep(td) {
  padding: 6px 10px;
  border: 1px solid #e5e6eb;
}

.md-content :deep(img) {
  max-width: 100%;
}

.md-content :deep(a) {
  color: var(--el-color-primary);
}

.content-empty {
  font-size: 13px;
  color: #86909c;
}
</style>
