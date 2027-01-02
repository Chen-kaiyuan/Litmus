<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import ProtoIcon from '@/components/ProtoIcon.vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { errorMessage, searchKnowledge, deleteKnowledgeDoc, getKnowledgeDoc, listKnowledgeDocVersions } from '@/api/litmus'
import type { KnowledgeDocInfo, KnowledgeDocSummary, KnowledgeSearchResult } from '@/api/types'
import CaseEditorDrawer from '@/components/CaseEditorDrawer.vue'
import KnowledgeDocEditDrawer from '@/components/KnowledgeDocEditDrawer.vue'
import KnowledgeDocVersionPanel from '@/components/KnowledgeDocVersionPanel.vue'
import KnowledgeSkillDistillDialog from '@/components/KnowledgeSkillDistillDialog.vue'
import { useKnowledgeStore } from '@/stores/knowledge'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'
import { renderMarkdown } from '@/utils/markdown'

// 知识库页：左目录树 + 右文档列表（标题/分类/更新时间）+ 三源搜索（doc/defect/case
// 分组展示，doc 开编辑抽屉 / defect 跳详情页 / case 开用例编辑器）+ 文档编辑抽屉。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()
const knowledgeStore = useKnowledgeStore()

const projectId = computed(() => String(route.params.projectId ?? ''))
const selectedDoc = ref<KnowledgeDocInfo | null>(null)
const versionsVisible = ref(false)
const selectedVersion = ref(1)
const distillVisible = ref(false)
const selectedHtml = computed(() => renderMarkdown(selectedDoc.value?.content_md || '请选择文档'))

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
    await router.replace({ name: 'home' })
    return
  }
  try {
    await knowledgeStore.init(projectId.value)
    if (knowledgeStore.docs[0]) await selectDoc(knowledgeStore.docs[0])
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

async function selectDoc(row: KnowledgeDocSummary): Promise<void> {
  try { const [doc, versions] = await Promise.all([getKnowledgeDoc(row.id), listKnowledgeDocVersions(row.id)]); selectedDoc.value = doc; selectedVersion.value = versions[0]?.version || 1 } catch (err) { ElMessage.error(errorMessage(err)) }
}
function openDistill(): void {
  if (!selectedDoc.value) { ElMessage.warning('请先选择知识文档'); return }
  distillVisible.value = true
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

// 缺陷仍参与三源检索，但 V1 缺陷页面已下线，不再提供跳转入口。
function goCases(): void {
  void router.push({ name: 'project-cases', params: { projectId: projectId.value } })
}
</script>

<template>
  <div v-loading="projectsStore.currentLoading" class="knowledge-page">
    <div class="page-h"><h1>知识库</h1><span class="sub">{{ projectsStore.current?.name }} · {{ knowledgeStore.docs.length }} 篇 · FTS5 三源搜索（文档 / 缺陷 / 用例）· 自动注入 Agent 会话</span><span class="sp"></span><button class="btn" :disabled="!projectsStore.canWriteKnowledge" @click="openDistill"><ProtoIcon name="spark" :size="15" />提炼为 Skill</button><button class="btn p" :disabled="!projectsStore.canWriteKnowledge" @click="openCreateDoc"><ProtoIcon name="plus" :size="15" />新建文档</button></div>
    <div class="knowledge-layout">
      <div class="card"><div class="ch">目录<span class="sp"></span><input v-model="searchKeyword" class="inp tree-search" placeholder="搜索文档 / 缺陷 / 用例…" @keyup.enter="onSearch" /></div><div class="cb"><div class="mi" :class="{on:!knowledgeStore.selectedNodeId}" @click="knowledgeStore.selectNode(null)"><ProtoIcon name="folder" :size="14" />全部文档<span class="cnt">{{ knowledgeStore.docs.length }}</span></div><div v-for="node in knowledgeStore.nodes" :key="node.id" class="mi" :class="{on:knowledgeStore.selectedNodeId===node.id}" :style="{paddingLeft:node.parent_id?'28px':'10px'}" @click="knowledgeStore.selectNode(node.id)"><ProtoIcon :name="node.name.toLowerCase().includes('skill')?'book':'file'" :size="14" />{{ node.name }}<span v-if="node.name.toLowerCase().includes('skill')" class="chip sk">Skill</span></div><button class="btn sm" style="margin-top:10px" @click="goCases">返回用例库</button></div></div>
      <div class="card">
        <div v-if="searchResults !== null" class="cb search-results"><div class="ch">三源搜索<span class="sp"></span><button class="btn sm" @click="clearSearch">返回文档</button></div><section v-for="group in [{name:'文档',items:docResults},{name:'缺陷',items:defectResults},{name:'用例',items:caseResults}]" :key="group.name" class="result-group"><div class="group-head"><span class="chip">{{ group.name }}</span><b>{{ group.items.length }}</b></div><div v-for="item in group.items" :key="item.id" class="result-row" @click="group.name==='文档'?openSearchDoc(item):group.name==='用例'?openSearchCase(item):undefined"><b>{{ item.title }}</b><div class="mut sm">{{ item.snippet }}</div></div></section><div v-if="!searchResults.length" class="empty">未找到匹配内容</div></div>
        <template v-else><div class="ch"><b>{{ selectedDoc?.title || '选择文档' }}</b><span v-if="selectedDoc" class="chip">v{{ selectedVersion }}</span><span class="mut sm">{{ selectedDoc ? formatDateTime(selectedDoc.updated_at) : '' }}</span><span class="sp"></span><button class="btn sm" :disabled="!selectedDoc" @click="openDistill">提炼为 Skill</button><button class="btn sm" :disabled="!selectedDoc" @click="selectedDoc && openDoc(selectedDoc)">编辑</button><button class="btn sm" :disabled="!selectedDoc" @click="versionsVisible=true">版本</button><button v-if="selectedDoc && projectsStore.canWriteKnowledge" class="btn sm" @click="onDeleteDoc(selectedDoc)">删除</button></div><div class="cb"><div class="doc-select"><span v-for="doc in knowledgeStore.docs" :key="doc.id" class="chip" :class="{on:selectedDoc?.id===doc.id}" @click="selectDoc(doc)">{{ doc.title }}</span></div><article class="markdown-body doc-body" v-html="selectedHtml"></article></div></template>
      </div>
    </div>
    <KnowledgeDocEditDrawer v-model="editorVisible" :doc-id="editorDocId" :project-id="projectId" :default-node-id="editorDefaultNodeId" @saved="onDocSaved" />
    <CaseEditorDrawer v-model="caseEditorVisible" :case-id="caseEditorCaseId" :project-id="projectId" :default-module-id="null" />
    <KnowledgeDocVersionPanel v-model="versionsVisible" :doc-id="selectedDoc?.id || null" @restored="selectedDoc && selectDoc(selectedDoc)" />
    <KnowledgeSkillDistillDialog v-model="distillVisible" :doc-id="selectedDoc?.id || null" />
  </div>
</template>
<style scoped>
.knowledge-layout{display:grid;grid-template-columns:240px minmax(0,1fr);gap:14px}.tree-search{width:140px}.chip.on{border-color:var(--p);color:var(--p)}.doc-select{display:flex;gap:5px;overflow:auto;padding-bottom:12px;margin-bottom:12px;border-bottom:1px solid var(--line)}.doc-body{min-height:420px}.result-group{margin:12px 0}.group-head{display:flex;gap:8px;align-items:center}.result-row{padding:9px;border-bottom:1px solid var(--line);cursor:pointer}.empty{text-align:center;color:var(--mut);padding:30px}@media(max-width:900px){.knowledge-layout{grid-template-columns:1fr}}
</style>
