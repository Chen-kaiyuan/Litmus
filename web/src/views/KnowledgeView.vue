<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Search } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { errorMessage, searchKnowledge, deleteKnowledgeDoc } from '@/api/litmus'
import type { KnowledgeDocSummary, KnowledgeSearchResult } from '@/api/types'
import CaseEditorDrawer from '@/components/CaseEditorDrawer.vue'
import KnowledgeDocEditDrawer from '@/components/KnowledgeDocEditDrawer.vue'
import KnowledgeNodeTreePanel from '@/components/KnowledgeNodeTreePanel.vue'
import { useKnowledgeStore } from '@/stores/knowledge'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'

// 知识库页：左目录树 + 右文档列表（标题/分类/更新时间）+ 三源搜索（doc/defect/case
// 分组展示，doc 开编辑抽屉 / defect 跳详情页 / case 开用例编辑器）+ 文档编辑抽屉。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()
const knowledgeStore = useKnowledgeStore()

const projectId = computed(() => String(route.params.projectId ?? ''))

// ---- 文档编辑抽屉 ----
const editorVisible = ref(false)
const editorDocId = ref<string | null>(null)
const editorDefaultNodeId = ref<string | null>(null)

// ---- 用例编辑抽屉（搜索命中用例的详情查看/编辑） ----
const caseEditorVisible = ref(false)
const caseEditorCaseId = ref<string | null>(null)

// ---- 三源搜索 ----
const searchKeyword = ref('')
const searchResults = ref<KnowledgeSearchResult[] | null>(null) // null = 未处于搜索结果态
const searching = ref(false)

const docResults = computed(() => searchResults.value?.filter((r) => r.type === 'doc') ?? [])
const defectResults = computed(() => searchResults.value?.filter((r) => r.type === 'defect') ?? [])
const caseResults = computed(() => searchResults.value?.filter((r) => r.type === 'case') ?? [])

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  searchKeyword.value = ''
  searchResults.value = null
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  try {
    await knowledgeStore.init(projectId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

async function onSearch(): Promise<void> {
  const q = searchKeyword.value.trim()
  if (!q) {
    clearSearch()
    return
  }
  if (searching.value) return
  searching.value = true
  try {
    searchResults.value = await searchKnowledge(projectId.value, q)
  } catch (err) {
    // 关键词为空 400 等后端提示透出
    ElMessage.error(errorMessage(err))
  } finally {
    searching.value = false
  }
}

function clearSearch(): void {
  searchKeyword.value = ''
  searchResults.value = null
}

function openCreateDoc(): void {
  editorDocId.value = null
  // 选中具体目录时新建入该目录；「全部文档」态新建为未归类
  editorDefaultNodeId.value = knowledgeStore.selectedNodeId
  editorVisible.value = true
}

function openDoc(row: KnowledgeDocSummary): void {
  editorDocId.value = row.id
  editorDefaultNodeId.value = null
  editorVisible.value = true
}

function onDocSaved(): void {
  void knowledgeStore.fetchDocs()
}

// 删除文档（级联清其版本历史；@click.stop 防触发整行打开编辑抽屉）
async function onDeleteDoc(row: KnowledgeDocSummary): Promise<void> {
  try {
    await ElMessageBox.confirm(
      t('knowledge.list.deleteConfirm', { title: row.title }),
      t('common.confirm'),
      { type: 'warning', confirmButtonText: t('common.delete'), cancelButtonText: t('common.cancel') },
    )
  } catch {
    return
  }
  try {
    await deleteKnowledgeDoc(row.id)
    ElMessage.success(t('knowledge.list.deleted'))
    void knowledgeStore.fetchDocs()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

function openSearchDoc(item: KnowledgeSearchResult): void {
  editorDocId.value = item.id
  editorDefaultNodeId.value = null
  editorVisible.value = true
}

function openSearchCase(item: KnowledgeSearchResult): void {
  caseEditorCaseId.value = item.id
  caseEditorVisible.value = true
}

function openSearchDefect(item: KnowledgeSearchResult): void {
  void router.push({
    name: 'defect-detail',
    params: { projectId: projectId.value, defectId: item.id },
  })
}

function goCases(): void {
  void router.push({ name: 'project-cases', params: { projectId: projectId.value } })
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="knowledge-page">
    <div class="project-head">
      <div>
        <h1>
          <el-tag size="small" disable-transitions>{{ projectsStore.current?.code }}</el-tag>
          {{ t('knowledge.title') }}
        </h1>
        <p v-if="projectsStore.current?.description" class="subtitle">{{ projectsStore.current.description }}</p>
      </div>
    </div>

    <div class="knowledge-layout">
      <aside class="knowledge-aside">
        <KnowledgeNodeTreePanel />
      </aside>
      <section class="knowledge-main">
        <div class="list-toolbar">
          <el-input
            v-model="searchKeyword"
            :prefix-icon="Search"
            :placeholder="t('knowledge.list.searchPlaceholder')"
            clearable
            class="keyword-input"
            @keyup.enter="onSearch"
            @clear="clearSearch"
          />
          <el-button v-if="searchResults !== null" plain @click="clearSearch">
            {{ t('knowledge.list.backToDocs') }}
          </el-button>
          <span class="toolbar-spacer" />
          <el-button plain @click="goCases">{{ t('knowledge.list.backToCases') }}</el-button>
          <el-button
            type="primary"
            :disabled="!projectsStore.canWriteKnowledge"
            @click="openCreateDoc"
          >
            {{ t('knowledge.list.create') }}
          </el-button>
        </div>

        <!-- 三源搜索结果：doc / defect / case 分组，组内行可点击跳详情 -->
        <div v-if="searchResults !== null" v-loading="searching" class="search-results">
          <el-empty
            v-if="!searching && searchResults.length === 0"
            :description="t('knowledge.list.searchEmpty')"
          />
          <template v-else>
            <section v-if="docResults.length > 0" class="result-group">
              <div class="group-head">
                <el-tag size="small" type="primary" disable-transitions>{{ t('knowledge.search.doc') }}</el-tag>
                <span class="group-count">{{ docResults.length }}</span>
              </div>
              <div v-for="item in docResults" :key="item.id" class="result-row" @click="openSearchDoc(item)">
                <div class="result-title">{{ item.title }}</div>
                <div class="result-snippet">{{ item.snippet }}</div>
              </div>
            </section>
            <section v-if="defectResults.length > 0" class="result-group">
              <div class="group-head">
                <el-tag size="small" type="danger" disable-transitions>{{ t('knowledge.search.defect') }}</el-tag>
                <span class="group-count">{{ defectResults.length }}</span>
              </div>
              <div v-for="item in defectResults" :key="item.id" class="result-row" @click="openSearchDefect(item)">
                <div class="result-title">{{ item.title }}</div>
                <div class="result-snippet">{{ item.snippet }}</div>
              </div>
            </section>
            <section v-if="caseResults.length > 0" class="result-group">
              <div class="group-head">
                <el-tag size="small" type="success" disable-transitions>{{ t('knowledge.search.case') }}</el-tag>
                <span class="group-count">{{ caseResults.length }}</span>
              </div>
              <div v-for="item in caseResults" :key="item.id" class="result-row" @click="openSearchCase(item)">
                <div class="result-title">{{ item.title }}</div>
                <div class="result-snippet">{{ item.snippet }}</div>
              </div>
            </section>
          </template>
        </div>

        <!-- 文档列表（标题 / 分类 / 更新时间） -->
        <el-table
          v-else
          :data="knowledgeStore.docs"
          v-loading="knowledgeStore.docsLoading"
          :empty-text="t('knowledge.list.empty')"
          class="docs-table"
          @row-click="openDoc"
        >
          <el-table-column prop="title" :label="t('knowledge.fields.title')" min-width="240" show-overflow-tooltip />
          <el-table-column :label="t('knowledge.fields.category')" width="160">
            <template #default="{ row }">
              <span v-if="row.node_id">{{ knowledgeStore.nodeName(row.node_id) }}</span>
              <span v-else class="none-text">{{ t('knowledge.list.unclassified') }}</span>
            </template>
          </el-table-column>
          <el-table-column :label="t('knowledge.fields.updatedAt')" width="170">
            <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
          </el-table-column>
          <el-table-column v-if="projectsStore.canWriteKnowledge" :label="t('knowledge.list.actions')" width="90">
            <template #default="{ row }">
              <el-button text type="danger" @click.stop="onDeleteDoc(row as KnowledgeDocSummary)">
                {{ t('common.delete') }}
              </el-button>
            </template>
          </el-table-column>
        </el-table>
      </section>
    </div>

    <KnowledgeDocEditDrawer
      v-model="editorVisible"
      :doc-id="editorDocId"
      :project-id="projectId"
      :default-node-id="editorDefaultNodeId"
      @saved="onDocSaved"
    />

    <CaseEditorDrawer
      v-model="caseEditorVisible"
      :case-id="caseEditorCaseId"
      :project-id="projectId"
      :default-module-id="null"
    />
  </div>
</template>

<style scoped>
.knowledge-page {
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

.knowledge-layout {
  display: flex;
  gap: 16px;
  align-items: stretch;
}

.knowledge-aside {
  flex-shrink: 0;
  width: 260px;
}

.knowledge-main {
  flex: 1;
  min-width: 0;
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

.keyword-input {
  width: 260px;
}

.toolbar-spacer {
  flex: 1;
}

.docs-table {
  cursor: pointer;
}

.none-text {
  font-size: 13px;
  color: #86909c;
}

.search-results {
  min-height: 200px;
}

.result-group {
  margin-bottom: 20px;
}

.group-head {
  display: flex;
  gap: 8px;
  align-items: center;
  margin-bottom: 8px;
}

.group-count {
  font-size: 12px;
  color: #86909c;
}

.result-row {
  padding: 8px 12px;
  margin-bottom: 6px;
  cursor: pointer;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.result-row:hover {
  background: #f2f3f5;
}

.result-title {
  font-size: 14px;
  color: #1f2329;
}

.result-snippet {
  margin-top: 2px;
  overflow: hidden;
  font-size: 12px;
  color: #86909c;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
