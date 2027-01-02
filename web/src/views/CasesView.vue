<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import ProtoIcon from '@/components/ProtoIcon.vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { deleteCase, errorMessage } from '@/api/litmus'
import type { CaseInfo } from '@/api/types'
import CaseEditorDrawer from '@/components/CaseEditorDrawer.vue'
import GenerationListDrawer from '@/components/GenerationListDrawer.vue'
import GenerationWizardDialog from '@/components/GenerationWizardDialog.vue'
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
const sourceFilter = ref('')
const caseGroups = [
  { label: '自动化接口', children: ['REST', 'GraphQL', 'RPC'] },
  { label: 'Web UI', children: ['Chrome', 'Safari', '移动端 Web'] },
  { label: '移动 App', children: ['Android', 'iOS', 'HarmonyOS'] },
  { label: '性能', children: ['负载', '压力', '稳定性'] },
]
const visibleCases = computed(() => {
  const keyword = selectedGroup.value.toLowerCase()
  return casesStore.cases.filter((item) => {
    const inGroup = !keyword || `${item.title} ${item.tags.join(' ')} ${item.requirement}`.toLowerCase().includes(keyword)
    const isAgent = item.source === 'agent' || item.source === 'case_designer' || Boolean(item.source_agent_id)
    return inGroup && (!sourceFilter.value || (sourceFilter.value === 'agent' ? isAgent : !isAgent))
  })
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
    <div class="page-h"><h1>用例库</h1><span class="sub">{{ projectsStore.current?.name }} · 审批采纳后的正式用例；草稿不进入用例库</span></div>
    <div v-if="visibleCases.some(row => row.source === 'agent' || row.source === 'case_designer' || row.source_agent_id)" class="card source-banner"><ProtoIcon name="bot" :size="18" /><b>来源 Agent · 已采纳</b><span class="mut">正式用例保留生成会话，可回放原始证据。</span></div>
    <div class="cases-layout">
      <div class="card case-module-tree"><div class="ch">测试模块<span class="sp"></span><span class="mut sm">{{ casesStore.cases.length }}</span></div><div class="cb">
        <div class="mi" :class="{on:!selectedGroup}" @click="selectedGroup=''"><ProtoIcon name="grid" :size="14" />全部用例<span class="cnt">{{ casesStore.cases.length }}</span></div>
        <div v-for="group in caseGroups" :key="group.label"><div class="mi" :class="{on:selectedGroup===group.label}" @click="selectedGroup=group.label"><ProtoIcon name="folder" :size="14" />{{ group.label }}<span class="cnt">{{ visibleCases.length && selectedGroup===group.label ? visibleCases.length : '' }}</span></div><div v-for="child in group.children" :key="child" class="mi sub-mi" :class="{on:selectedGroup===child}" @click="selectedGroup=child"><span class="mut">{{ child }}</span></div></div>
        <button class="btn sm mt10" @click="goKnowledge">知识库</button>
      </div></div>
      <div class="card"><div class="ch case-toolbar"><input v-model="casesStore.keyword" class="inp" placeholder="搜索编号 / 标题" @keyup.enter="onKeywordSearch" /><el-select v-model="casesStore.priority" clearable placeholder="优先级" style="width:100px" @change="onPriorityChange"><el-option v-for="p in PRIORITIES" :key="p" :label="p" :value="p" /></el-select><span class="chip" :class="{on:sourceFilter==='agent'}" @click="sourceFilter=sourceFilter==='agent'?'':'agent'">来源 Agent</span><span class="chip" :class="{on:sourceFilter==='human'}" @click="sourceFilter=sourceFilter==='human'?'':'human'">人工</span><span class="sp"></span><button class="btn sm" :disabled="!projectsStore.canWriteGenerations" @click="wizardVisible=true">AI 生成</button><button class="btn sm" @click="historyVisible=true">历史</button><button class="btn sm p" :disabled="!projectsStore.canWriteCases || noModule" @click="openCreate">新建用例</button></div>
        <table class="tb"><thead><tr><th>编号</th><th>标题</th><th>模块</th><th>优先级</th><th>来源</th><th>版本</th><th>更新</th><th></th></tr></thead><tbody><tr v-for="row in visibleCases" :key="row.id" class="row" @click="openCase(row)"><td class="mono sm">{{ row.case_no }}</td><td><b>{{ row.title }}</b></td><td class="sm">{{ casesStore.modules.find(module => module.id === row.module_id)?.name || '—' }}</td><td><span class="chip" :class="row.priority==='P0'?'r':row.priority==='P1'?'o':row.priority==='P2'?'y':''">{{ row.priority }}</span></td><td><span v-if="row.source === 'agent' || row.source === 'case_designer' || row.source_agent_id" class="case-source"><span class="chip p">Agent</span><a v-if="row.agent_session_id" :href="`/projects/${projectId}/agent-sessions/${row.agent_session_id}`" @click.stop>来源会话</a></span><span v-else class="chip">人工</span></td><td class="mono sm">v{{ row.version }}</td><td class="mono sm">{{ formatDateTime(row.updated_at) }}</td><td><button class="btn sm" :disabled="!projectsStore.canWriteCases" @click.stop="onDeleteCase(row)">删除</button></td></tr><tr v-if="!visibleCases.length"><td colspan="8" class="empty">暂无正式用例</td></tr></tbody></table>
        <el-pagination v-model:current-page="casesStore.page" class="cases-pagination" layout="total, prev, pager, next" :page-size="PAGE_SIZE" :total="casesStore.casesTotal" @current-change="onPageChange" />
      </div>
    </div>
    <CaseEditorDrawer v-model="editorVisible" :case-id="editorCaseId" :project-id="projectId" :default-module-id="editorDefaultModuleId" @saved="onSaved" />
    <GenerationWizardDialog v-model="wizardVisible" :project-id="projectId" />
    <GenerationListDrawer v-model="historyVisible" :project-id="projectId" />
  </div>
</template>
<style scoped>
.cases-layout{display:grid;grid-template-columns:220px minmax(0,1fr);gap:14px}.source-banner{display:flex;align-items:center;gap:8px;padding:10px 14px;margin-bottom:14px;color:var(--p)}.case-toolbar{gap:8px;flex-wrap:wrap}.case-toolbar .inp{width:190px}.chip.on{border-color:var(--p);color:var(--p)}.sub-mi{padding-left:30px}.case-source{display:flex;align-items:center;gap:5px}.case-source a{color:var(--p)}.cases-pagination{margin:14px}.empty{text-align:center;color:var(--mut);padding:24px}.mt10{margin-top:10px}@media(max-width:900px){.cases-layout{grid-template-columns:1fr}}
</style>
