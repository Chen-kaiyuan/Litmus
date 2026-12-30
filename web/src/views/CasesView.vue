<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Search } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { deleteCase, errorMessage } from '@/api/litmus'
import type { CaseInfo, CasePriority } from '@/api/types'
import CaseEditorDrawer from '@/components/CaseEditorDrawer.vue'
import GenerationListDrawer from '@/components/GenerationListDrawer.vue'
import GenerationWizardDialog from '@/components/GenerationWizardDialog.vue'
import ModuleTreePanel from '@/components/ModuleTreePanel.vue'
import { PAGE_SIZE, PRIORITIES, useCasesStore } from '@/stores/cases'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'

// 用例库：左模块树 + 右用例列表（keyword/priority 筛选 + 分页）+ 编辑器抽屉 + AI 生成入口（向导/历史）
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()
const casesStore = useCasesStore()
const selectedGroup = ref('')
const caseGroups = [
  { label: '自动化接口', children: ['REST', 'GraphQL', 'RPC'] },
  { label: 'Web UI', children: ['Chrome', 'Safari', '移动端 Web'] },
  { label: '移动 App', children: ['Android', 'iOS', 'HarmonyOS'] },
  { label: '性能', children: ['负载', '压力', '稳定性'] },
]
const visibleCases = computed(() => {
  if (!selectedGroup.value) return casesStore.cases
  const keyword = selectedGroup.value.toLowerCase()
  return casesStore.cases.filter((item) => `${item.title} ${item.tags.join(' ')} ${item.requirement}`.toLowerCase().includes(keyword))
})

const projectId = computed(() => String(route.params.projectId ?? ''))

const editorVisible = ref(false)
const editorCaseId = ref<string | null>(null)
const editorDefaultModuleId = ref<string | null>(null)

const wizardVisible = ref(false)
const historyVisible = ref(false)

// 空模块守禁（UX）：项目无任何模块时禁用「新建用例」并提示先建模块
//（openCreate 内的 guard 保留兜底，防绕过禁用态）
const noModule = computed(() => !casesStore.modulesLoading && casesStore.modules.length === 0)

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'home' })
    return
  }
  try {
    await casesStore.init(projectId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

function priorityTagType(priority: CasePriority): 'danger' | 'warning' | 'primary' | 'info' {
  if (priority === 'P0') return 'danger'
  if (priority === 'P1') return 'warning'
  if (priority === 'P2') return 'primary'
  return 'info'
}

function onKeywordSearch(): void {
  void casesStore.resetAndFetch()
}

function onPriorityChange(): void {
  void casesStore.resetAndFetch()
}

function onPageChange(): void {
  void casesStore.fetchCases()
}

function openCreate(): void {
  if (!casesStore.firstModuleId) {
    ElMessage.warning(t('cases.editor.noModule'))
    return
  }
  editorCaseId.value = null
  editorDefaultModuleId.value = casesStore.selectedModuleId ?? casesStore.firstModuleId
  editorVisible.value = true
}

function openCase(row: CaseInfo): void {
  editorCaseId.value = row.id
  editorDefaultModuleId.value = null
  editorVisible.value = true
}

function onDeleteCase(row: CaseInfo): void {
  ElMessageBox.confirm(t('cases.list.deleteConfirm', { title: row.title }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteCase(row.id)
        ElMessage.success(t('cases.list.deleted'))
        // 删除的是当前页最后一条且非首页：回退一页再拉取，避免停留在空页
        if (casesStore.cases.length === 1 && casesStore.page > 1) {
          casesStore.page--
        }
        await casesStore.fetchCases()
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}

function onSaved(_case: CaseInfo): void {
  void casesStore.fetchCases()
}

function goKnowledge(): void {
  void router.push({ name: 'project-knowledge', params: { projectId: projectId.value } })
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="cases-page">
    <div class="project-head">
      <div>
        <h1>
          <el-tag size="small" disable-transitions>{{ projectsStore.current?.code }}</el-tag>
          {{ projectsStore.current?.name }}
        </h1>
        <p v-if="projectsStore.current?.description" class="subtitle">{{ projectsStore.current.description }}</p>
      </div>
    </div>

    <div class="cases-layout">
      <aside class="cases-aside">
        <el-card class="case-module-tree"><template #header><strong>测试模块</strong></template><el-tree :data="caseGroups" node-key="label" :props="{ label: 'label', children: 'children' }" default-expand-all highlight-current @node-click="(node: { label: string }) => { selectedGroup = selectedGroup === node.label ? '' : node.label }" /></el-card>
        <ModuleTreePanel />
      </aside>
      <section class="cases-main">
        <div class="list-toolbar">
          <el-input
            v-model="casesStore.keyword"
            :prefix-icon="Search"
            :placeholder="t('cases.list.searchPlaceholder')"
            clearable
            class="keyword-input"
            @keyup.enter="onKeywordSearch"
            @clear="onKeywordSearch"
          />
          <el-select
            v-model="casesStore.priority"
            :placeholder="t('cases.list.priorityPlaceholder')"
            clearable
            class="priority-select"
            @change="onPriorityChange"
          >
            <el-option v-for="p in PRIORITIES" :key="p" :label="p" :value="p" />
          </el-select>
          <span class="toolbar-spacer" />
          <el-button plain @click="goKnowledge">{{ t('knowledge.entry') }}</el-button>
          <el-button plain @click="historyVisible = true">{{ t('generations.entry.history') }}</el-button>
          <el-button
            type="primary"
            plain
            :disabled="!projectsStore.canWriteGenerations"
            @click="wizardVisible = true"
          >
            {{ t('generations.entry.create') }}
          </el-button>
          <el-tooltip :disabled="!noModule" :content="t('cases.editor.noModule')" placement="top">
            <span class="create-case-wrap">
              <el-button type="primary" :disabled="!projectsStore.canWriteCases || noModule" @click="openCreate">
                {{ t('cases.list.create') }}
              </el-button>
            </span>
          </el-tooltip>
        </div>

        <el-table
          :data="visibleCases"
          v-loading="casesStore.casesLoading"
          :empty-text="t('cases.list.empty')"
          class="cases-table"
          @row-click="openCase"
        >
          <el-table-column prop="case_no" :label="t('cases.fields.case_no')" width="140" />
          <el-table-column prop="title" :label="t('cases.fields.title')" show-overflow-tooltip />
          <el-table-column :label="t('cases.fields.priority')" width="90">
            <template #default="{ row }">
              <el-tag size="small" :type="priorityTagType(row.priority)" disable-transitions>{{ row.priority }}</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="来源 Agent · 人工" min-width="180">
            <template #default="{ row }"><div v-if="row.source === 'agent' || row.source === 'case_designer' || row.source_agent_id" class="case-source"><span>Agent</span><a v-if="row.agent_session_id" :href="`/projects/${projectId}/agent-sessions/${row.agent_session_id}`" @click.stop>来源会话</a><span v-else>已采纳</span></div><span v-else>人工</span></template>
          </el-table-column>
          <el-table-column :label="t('cases.editor.updatedAt')" width="170">
            <template #default="{ row }">{{ formatDateTime(row.updated_at) }}</template>
          </el-table-column>
          <el-table-column :label="t('cases.list.actions')" width="90">
            <template #default="{ row }">
              <el-button
                size="small"
                text
                type="danger"
                :disabled="!projectsStore.canWriteCases"
                @click.stop="onDeleteCase(row as CaseInfo)"
              >
                {{ t('common.delete') }}
              </el-button>
            </template>
          </el-table-column>
        </el-table>

        <el-pagination
          v-model:current-page="casesStore.page"
          class="cases-pagination"
          layout="total, prev, pager, next"
          :page-size="PAGE_SIZE"
          :total="casesStore.casesTotal"
          @current-change="onPageChange"
        />
      </section>
    </div>

    <CaseEditorDrawer
      v-model="editorVisible"
      :case-id="editorCaseId"
      :project-id="projectId"
      :default-module-id="editorDefaultModuleId"
      @saved="onSaved"
    />

    <GenerationWizardDialog v-model="wizardVisible" :project-id="projectId" />

    <GenerationListDrawer v-model="historyVisible" :project-id="projectId" />
  </div>
</template>

<style scoped>
.cases-page {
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

.cases-layout {
  display: flex;
  gap: 16px;
  align-items: stretch;
}

.cases-aside {
  flex-shrink: 0;
  width: 260px;
}

.case-module-tree { margin-bottom: 12px; }
.case-module-tree :deep(.el-card__body) { padding: 8px; }
.case-source { display: flex; align-items: center; gap: 8px; }
.case-source a { color: var(--primary, #5566e5); text-decoration: none; }
.cases-main {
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
  width: 240px;
}

.priority-select {
  width: 120px;
}

.toolbar-spacer {
  flex: 1;
}

.create-case-wrap {
  display: inline-flex;
}

.cases-table {
  cursor: pointer;
}

.cases-pagination {
  justify-content: flex-end;
  margin-top: 12px;
}
</style>
