<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import ProtoIcon from '@/components/ProtoIcon.vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useRoute, useRouter } from 'vue-router'

import { listAgents, type Agent } from '@/api/caseDesigner'
import { errorMessage } from '@/api/http'
import {
  createSkill,
  createSkillVersion,
  diffSkillVersions,
  downloadSkill,
  getSkill,
  getSkillMarketEntry,
  getSkillMarketVersion,
  getSkillVersion,
  installSkillMarketEntry,
  listSkillMarket,
  listSkillMounts,
  listSkillVersions,
  listSkills,
  mountSkill,
  unmountSkill,
  type ContentDiff,
  type Skill,
  type SkillFile,
  type SkillMarketEntry,
  type SkillMarketVersion,
  type SkillMount,
  type SkillVersion,
} from '@/api/skills'
import { useProjectsStore } from '@/stores/projects'
import { formatDateTime } from '@/utils/format'

const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()
const projectId = computed(() => String(route.params.projectId ?? ''))
const canWrite = computed(() => projectsStore.canWriteCases)

const activeTab = ref<'mine' | 'market' | 'mounts'>('mine')
const keyword = ref('')
const skills = ref<Skill[]>([])
const marketEntries = ref<SkillMarketEntry[]>([])
const mounts = ref<SkillMount[]>([])
const agents = ref<Agent[]>([])
const loading = ref(false)

const detailVisible = ref(false)
const detailLoading = ref(false)
const detail = ref<SkillVersion | null>(null)
const versions = ref<SkillVersion[]>([])
const detailSection = ref<'content' | 'versions' | 'mounts'>('content')
const diffFrom = ref(1)
const diffTo = ref(1)
const diffResult = ref<ContentDiff | null>(null)

const editorVisible = ref(false)
const editorSaving = ref(false)
const editingSkill = ref<Skill | null>(null)
const editor = reactive({ name: '', description: '', contentMd: '', files: [] as SkillFile[] })

const marketVisible = ref(false)
const marketLoading = ref(false)
const marketDetail = ref<SkillMarketEntry | null>(null)
const marketVersionNumber = ref(1)
const marketVersion = ref<SkillMarketVersion | null>(null)
const installingId = ref('')

const mountForm = reactive({ agentId: '', skillId: '' })
const mounting = ref(false)

function mountCount(skillID: string): number {
  return mounts.value.filter((mount) => String(mount.skill_id) === String(skillID)).length
}

function openMount(skill: Skill): void {
  mountForm.skillId = skill.id
  activeTab.value = 'mounts'
}

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  try {
    await projectsStore.fetchCurrent(projectId.value)
  } catch (err) {
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'home' })
    return
  }
  await Promise.all([refreshSkills(), refreshMarket(), refreshMounts()])
}

async function refreshSkills(): Promise<void> {
  if (!projectId.value) return
  loading.value = true
  try {
    skills.value = await listSkills(projectId.value, keyword.value.trim())
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

async function refreshMarket(): Promise<void> {
  if (!projectId.value) return
  try {
    marketEntries.value = await listSkillMarket(projectId.value, keyword.value.trim())
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

async function refreshMounts(): Promise<void> {
  if (!projectId.value) return
  try {
    const [mountRows, agentRows] = await Promise.all([
      listSkillMounts(projectId.value),
      listAgents(projectId.value),
    ])
    mounts.value = mountRows
    agents.value = agentRows
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

async function search(): Promise<void> {
  await Promise.all([refreshSkills(), refreshMarket()])
}

function originText(origin: Skill['origin']): string {
  return { manual: '人工创建', knowledge: '知识库提炼', backtest: '回测沉淀', market: '市场安装' }[origin]
}

async function openDetail(skill: Skill): Promise<void> {
  detailVisible.value = true
  detailLoading.value = true
  detailSection.value = 'content'
  diffResult.value = null
  try {
    const [current, history] = await Promise.all([
      getSkill(projectId.value, skill.id),
      listSkillVersions(projectId.value, skill.id),
    ])
    detail.value = current
    versions.value = history
    diffTo.value = current.current_version
    diffFrom.value = Math.max(1, current.current_version - 1)
  } catch (err) {
    ElMessage.error(errorMessage(err))
    detailVisible.value = false
  } finally {
    detailLoading.value = false
  }
}

async function showVersion(version: number): Promise<void> {
  if (!detail.value) return
  detailLoading.value = true
  try {
    detail.value = await getSkillVersion(projectId.value, detail.value.skill_id, version)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    detailLoading.value = false
  }
}

async function compareVersions(): Promise<void> {
  if (!detail.value || diffFrom.value === diffTo.value) {
    diffResult.value = { from_version: diffFrom.value, to_version: diffTo.value, unified_diff: '' }
    return
  }
  try {
    diffResult.value = await diffSkillVersions(
      projectId.value,
      detail.value.skill_id,
      diffFrom.value,
      diffTo.value,
    )
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

function saveBlob(blob: Blob, skill: SkillVersion): void {
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  const zip = blob.type.includes('zip')
  anchor.href = url
  anchor.download = `${skill.name}-v${skill.version}.${zip ? 'zip' : 'md'}`
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  URL.revokeObjectURL(url)
}

async function onDownload(skill: Skill | SkillVersion, version?: number): Promise<void> {
  try {
    const skillId = 'skill_id' in skill ? skill.skill_id : skill.id
    const blob = await downloadSkill(projectId.value, skillId, version)
    const metadata: SkillVersion = 'skill_id' in skill
      ? skill
      : { ...skill, skill_id: skill.id, version: version ?? skill.current_version, content_md: '', files: [] }
    saveBlob(blob, metadata)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

async function openEditor(skill?: Skill | SkillVersion): Promise<void> {
  const base: Skill | null = skill && 'skill_id' in skill
    ? { ...skill, id: skill.skill_id, market_entry_id: null, market_version: 0, updated_at: skill.created_at }
    : skill ?? null
  editingSkill.value = base
  editor.name = base?.name ?? ''
  editor.description = base?.description ?? ''
  editor.contentMd = ''
  editor.files = []
  if (base) {
    try {
      const current = await getSkill(projectId.value, base.id)
      editor.contentMd = current.content_md
      editor.files = current.files.map((file) => ({ ...file }))
    } catch (err) {
      ElMessage.error(errorMessage(err))
      return
    }
  }
  editorVisible.value = true
}

function addFile(): void {
  editor.files.push({ path: '', content: '' })
}

function removeFile(index: number): void {
  editor.files.splice(index, 1)
}

async function saveEditor(): Promise<void> {
  if (!editor.name.trim()) {
    ElMessage.warning('请输入技能包名称')
    return
  }
  if (!editor.contentMd.trim()) {
    ElMessage.warning('请输入 SKILL.md 正文')
    return
  }
  editorSaving.value = true
  try {
    const files = editor.files.filter((file) => file.path.trim() || file.content)
    if (editingSkill.value) {
      const created = await createSkillVersion(projectId.value, editingSkill.value.id, {
        content_md: editor.contentMd,
        files,
      })
      if (detail.value?.skill_id === editingSkill.value.id) detail.value = created
      ElMessage.success(`已保存不可变版本 v${created.version}`)
    } else {
      await createSkill(projectId.value, {
        name: editor.name.trim(),
        description: editor.description.trim(),
        content_md: editor.contentMd,
        files,
      })
      ElMessage.success('技能包 v1 已创建')
    }
    editorVisible.value = false
    await refreshSkills()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    editorSaving.value = false
  }
}

function mountsForSkill(skillId: string): SkillMount[] {
  return mounts.value.filter((mount) => mount.skill_id === skillId)
}

function rowMount(row: unknown): SkillMount {
  return row as SkillMount
}

async function onMount(): Promise<void> {
  if (!mountForm.agentId || !mountForm.skillId) {
    ElMessage.warning('请选择 Agent 和技能包')
    return
  }
  mounting.value = true
  try {
    await mountSkill(projectId.value, { agent_id: mountForm.agentId, skill_id: mountForm.skillId })
    ElMessage.success('挂载成功；新会话将使用当前版本快照')
    mountForm.agentId = ''
    mountForm.skillId = ''
    await refreshMounts()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    mounting.value = false
  }
}

async function onUnmount(mount: SkillMount): Promise<void> {
  try {
    await ElMessageBox.confirm(
      `确定将「${mount.skill_name}」从「${mount.agent_name}」卸下吗？在跑会话不受影响。`,
      '卸下技能包',
      { type: 'warning' },
    )
  } catch {
    return
  }
  try {
    await unmountSkill(projectId.value, mount.agent_id, mount.skill_id)
    ElMessage.success('已卸下')
    await refreshMounts()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

function installedVersion(entry: SkillMarketEntry): number {
  return skills.value.find((skill) => skill.market_entry_id === entry.id)?.market_version ?? 0
}

async function openMarket(entry: SkillMarketEntry): Promise<void> {
  marketVisible.value = true
  marketLoading.value = true
  marketDetail.value = null
  marketVersion.value = null
  try {
    marketDetail.value = await getSkillMarketEntry(projectId.value, entry.id)
    marketVersionNumber.value = entry.latest_version
    await selectMarketVersion(entry.latest_version)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    marketLoading.value = false
  }
}

async function selectMarketVersion(version: number): Promise<void> {
  if (!marketDetail.value) return
  marketLoading.value = true
  try {
    marketVersionNumber.value = version
    marketVersion.value = await getSkillMarketVersion(projectId.value, marketDetail.value.id, version)
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    marketLoading.value = false
  }
}

async function installMarket(entry: SkillMarketEntry, version?: number): Promise<void> {
  installingId.value = entry.id
  try {
    const installed = await installSkillMarketEntry(projectId.value, entry.id, version)
    ElMessage.success(`已${installed.current_version > 1 ? '升级并创建新版本' : '安装'}：${installed.name}`)
    marketVisible.value = false
    await refreshSkills()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    installingId.value = ''
  }
}
</script>

<template>
  <div class="skills-page">
    <div class="page-h"><h1>Skills 技能包</h1><span class="sub">从知识库提炼的领域检查清单 · 版本化 · 挂载到 Agent（单版本 ≤ 20 MB / 200 文件）</span><span class="sp"></span><button v-if="canWrite" class="btn p" @click="router.push(`/projects/${projectId}/knowledge`)"><ProtoIcon name="spark" :size="15" />从知识库提炼</button><button v-if="canWrite" class="btn" @click="openEditor()">新建技能包</button></div>
    <div class="skill-tools"><input v-model="keyword" class="inp" placeholder="搜索名称、简述或来源" @keyup.enter="search" /><button class="btn sm" @click="search">搜索</button><span class="chip" :class="{on:activeTab==='mine'}" @click="activeTab='mine'">我的技能包</span><span class="chip" :class="{on:activeTab==='market'}" @click="activeTab='market'">Skills 市场</span><span class="chip" :class="{on:activeTab==='mounts'}" @click="activeTab='mounts'">挂载映射</span></div>
    <div v-if="activeTab==='mine'" v-loading="loading" class="grid g3"><div v-for="skill in skills" :key="skill.id" class="card"><div class="cb"><div class="skill-title"><ProtoIcon name="book" :size="17" /><b>{{ skill.name }}</b><span class="chip">v{{ skill.current_version }}</span></div><code class="mut sm stable-id">{{ skill.id }}</code><div class="mut sm skill-desc">{{ skill.description || '暂无简述' }}</div><div class="skill-meta"><span class="chip">挂载 {{ mountCount(skill.id) }}</span><span class="chip" :class="skill.origin==='knowledge'?'p':skill.origin==='backtest'?'o':''">{{ originText(skill.origin) }}</span></div><div v-if="skill.from" class="mut sm">来源：{{ skill.from }}</div><div class="skill-actions"><button class="btn sm" @click="openDetail(skill)">查看 / 版本</button><button v-if="canWrite" class="btn sm" @click="openEditor(skill)">编辑新版本</button><button class="btn sm" @click="onDownload(skill)">下载</button><button v-if="canWrite" class="btn sm p" @click="openMount(skill)">挂载到 Agent</button></div></div></div><div v-if="!loading && !skills.length" class="empty">暂无技能包</div></div>
    <div v-if="activeTab==='market'" class="grid g3"><div v-for="entry in marketEntries" :key="entry.id" class="card"><div class="cb"><div class="skill-title"><ProtoIcon name="book" :size="17" /><b>{{ entry.name }}</b><span class="chip g">v{{ entry.latest_version }}</span></div><div class="mut sm">发布者：{{ entry.publisher }}</div><p class="sm">{{ entry.description }}</p><div class="skill-meta"><span v-for="permission in entry.permissions" :key="permission" class="chip o">{{ permission }}</span></div><div class="skill-actions"><button class="btn sm" @click="openMarket(entry)">说明与版本</button><button v-if="canWrite" class="btn sm p" :disabled="installingId===entry.id" @click="installMarket(entry)">{{ installedVersion(entry) ? '安装 / 升级' : '安装' }}</button></div></div></div></div>
    <div v-if="activeTab==='mounts'" class="card"><div class="ch">挂载映射<span class="sp"></span><span class="mut sm">新会话立即生效；在跑会话沿用启动快照</span></div><div class="cb mount-form"><el-select v-model="mountForm.agentId" placeholder="选择 Agent" filterable><el-option v-for="agent in agents" :key="agent.id" :label="agent.name" :value="agent.id" /></el-select><el-select v-model="mountForm.skillId" placeholder="选择技能包" filterable><el-option v-for="skill in skills" :key="skill.id" :label="`${skill.name} · v${skill.current_version}`" :value="skill.id" /></el-select><button class="btn p" :disabled="mounting" @click="onMount">挂载</button></div><table class="tb"><thead><tr><th>Agent</th><th>技能包</th><th>稳定 ID</th><th>挂载时版本</th><th>时间</th><th></th></tr></thead><tbody><tr v-for="mount in mounts" :key="mount.id"><td>{{ mount.agent_name }}</td><td>{{ mount.skill_name }}</td><td class="mono sm">{{ mount.skill_id }}</td><td>v{{ mount.skill_version }}</td><td class="mono sm">{{ formatDateTime(mount.created_at) }}</td><td><button v-if="canWrite" class="btn sm" @click="onUnmount(rowMount(mount))">卸下</button></td></tr></tbody></table></div>

    <el-dialog v-model="detailVisible" :title="detail?.name ?? '技能包详情'" width="860px" destroy-on-close>
      <div v-loading="detailLoading" class="detail-body">
        <template v-if="detail">
          <div class="detail-meta">
            <code>{{ detail.skill_id }}</code>
            <el-tag size="small">{{ originText(detail.origin) }}</el-tag>
            <span>当前 v{{ detail.current_version }} · 正在查看 v{{ detail.version }}</span>
          </div>
          <el-tabs v-model="detailSection">
            <el-tab-pane label="正文" name="content">
              <div class="version-switch">
                <span>查看版本</span>
                <el-select :model-value="detail.version" @change="showVersion">
                  <el-option v-for="item in versions" :key="item.id" :label="`v${item.version}`" :value="item.version" />
                </el-select>
                <el-button @click="onDownload(detail, detail.version)">下载此版本</el-button>
                <el-button v-if="canWrite" type="primary" plain @click="openEditor(detail)">编辑新版本</el-button>
              </div>
              <pre class="markdown-source">{{ detail.content_md }}</pre>
              <div v-if="detail.files.length" class="file-list">
                <h4>附加文件（{{ detail.files.length }}）</h4>
                <div v-for="file in detail.files" :key="file.path">
                  <code>{{ file.path }}</code>
                  <pre>{{ file.content }}</pre>
                </div>
              </div>
            </el-tab-pane>
            <el-tab-pane label="版本与对比" name="versions">
              <div class="diff-controls">
                <el-select v-model="diffFrom">
                  <el-option v-for="item in versions" :key="`from-${item.id}`" :label="`从 v${item.version}`" :value="item.version" />
                </el-select>
                <el-select v-model="diffTo">
                  <el-option v-for="item in versions" :key="`to-${item.id}`" :label="`到 v${item.version}`" :value="item.version" />
                </el-select>
                <el-button @click="compareVersions">对比</el-button>
              </div>
              <pre v-if="diffResult" class="diff-result">{{ diffResult.unified_diff || '两个版本内容一致' }}</pre>
              <el-table :data="versions">
                <el-table-column prop="version" label="版本" width="90">
                  <template #default="{ row }">v{{ row.version }}</template>
                </el-table-column>
                <el-table-column label="创建时间" width="180">
                  <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
                </el-table-column>
                <el-table-column label="操作">
                  <template #default="{ row }">
                    <el-button text @click="showVersion(row.version); detailSection = 'content'">查看</el-button>
                    <el-button text @click="onDownload(detail!, row.version)">下载</el-button>
                  </template>
                </el-table-column>
              </el-table>
            </el-tab-pane>
            <el-tab-pane label="挂载 Agent" name="mounts">
              <el-table :data="mountsForSkill(detail.skill_id)" empty-text="尚未挂载">
                <el-table-column prop="agent_name" label="Agent" />
                <el-table-column prop="skill_version" label="挂载时版本" width="120" />
              </el-table>
            </el-tab-pane>
          </el-tabs>
        </template>
      </div>
    </el-dialog>

    <el-dialog
      v-model="editorVisible"
      :title="editingSkill ? `编辑新版本 · ${editingSkill.name}` : '新建技能包'"
      width="760px"
      :close-on-click-modal="false"
    >
      <el-form label-position="top">
        <el-form-item label="名称" required>
          <el-input v-model="editor.name" maxlength="128" :disabled="Boolean(editingSkill)" />
        </el-form-item>
        <el-form-item label="简述">
          <el-input v-model="editor.description" maxlength="500" :disabled="Boolean(editingSkill)" />
        </el-form-item>
        <el-form-item label="SKILL.md 正文" required>
          <el-input v-model="editor.contentMd" type="textarea" :rows="16" />
        </el-form-item>
        <div class="files-head">
          <h4>附加文件</h4>
          <el-button size="small" @click="addFile">添加文件</el-button>
        </div>
        <div v-for="(file, index) in editor.files" :key="index" class="file-editor">
          <el-input v-model="file.path" placeholder="安全相对路径，例如 references/guide.md" />
          <el-input v-model="file.content" type="textarea" :rows="3" placeholder="文本内容" />
          <el-button text type="danger" @click="removeFile(index)">移除</el-button>
        </div>
      </el-form>
      <template #footer>
        <el-button @click="editorVisible = false">取消</el-button>
        <el-button type="primary" :loading="editorSaving" @click="saveEditor">
          {{ editingSkill ? '保存为新版本' : '创建 v1' }}
        </el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="marketVisible" :title="marketDetail?.name ?? '市场条目'" width="760px">
      <div v-loading="marketLoading">
        <template v-if="marketDetail">
          <p>{{ marketDetail.description }}</p>
          <p class="publisher">发布者：{{ marketDetail.publisher }}</p>
          <div class="permissions">
            <span>权限要求：</span>
            <el-tag v-for="permission in marketDetail.permissions" :key="permission" size="small" type="warning">
              {{ permission }}
            </el-tag>
          </div>
          <div class="version-switch">
            <span>市场版本</span>
            <el-select :model-value="marketVersionNumber" @change="selectMarketVersion">
              <el-option
                v-for="item in marketDetail.versions ?? []"
                :key="item.id"
                :label="`v${item.version}`"
                :value="item.version"
              />
            </el-select>
          </div>
          <p v-if="marketVersion" class="changelog">{{ marketVersion.changelog }}</p>
          <pre v-if="marketVersion" class="markdown-source">{{ marketVersion.content_md }}</pre>
        </template>
      </div>
      <template #footer>
        <el-button @click="marketVisible = false">关闭</el-button>
        <el-button
          v-if="canWrite && marketDetail"
          type="primary"
          :loading="installingId === marketDetail.id"
          @click="installMarket(marketDetail, marketVersionNumber)"
        >
          安装 / 升级为本地 Skill
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.skills-page { min-height: 320px; }
.page-head, .card-title, .toolbar, .detail-meta, .version-switch, .diff-controls, .files-head, .mount-form {
  display: flex;
  align-items: center;
  gap: 12px;
}
.page-head { justify-content: space-between; margin-bottom: 16px; }
.page-head h1 { display: flex; align-items: center; gap: 8px; margin: 0; font-size: 22px; }
.page-head p, .meta, .from, .publisher, .changelog { margin: 6px 0 0; color: #86909c; font-size: 12px; }
.toolbar { margin-bottom: 12px; }
.search-input { width: 320px; }
.skills-tabs { padding: 0 16px 16px; background: #fff; border: 1px solid #e5e6eb; border-radius: 6px; }
.card-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(300px, 1fr)); gap: 16px; min-height: 120px; }
.skill-card-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.page-actions { display: flex; gap: 10px; }
@media (max-width: 1100px) { .skill-card-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 720px) { .skill-card-grid { grid-template-columns: 1fr; } }
.card-title { justify-content: space-between; }
.card-title h3 { margin: 0; font-size: 16px; }
.stable-id { display: block; margin-top: 8px; color: #86909c; font-size: 11px; overflow-wrap: anywhere; }
.description { min-height: 42px; color: #4e5969; line-height: 1.6; }
.from { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.card-actions { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 16px; }
.permissions { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 10px; }
.mount-alert { margin-bottom: 16px; }
.mount-form { margin-bottom: 16px; }
.mount-form .el-select { min-width: 220px; }
.detail-meta { flex-wrap: wrap; margin-bottom: 8px; color: #4e5969; font-size: 13px; }
.detail-meta code { overflow-wrap: anywhere; }
.version-switch, .diff-controls { margin: 12px 0; }
.version-switch .el-select, .diff-controls .el-select { width: 150px; }
.markdown-source, .diff-result, .file-list pre {
  max-height: 460px;
  padding: 16px;
  overflow: auto;
  color: #1f2329;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  line-height: 1.65;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  background: #f7f8fa;
  border: 1px solid #e5e6eb;
  border-radius: 4px;
}
.diff-result { color: #4e5969; background: #1f2329; color: #d8dee9; }
.file-editor { display: grid; grid-template-columns: 1fr auto; gap: 8px; padding: 12px 0; border-top: 1px solid #e5e6eb; }
.file-editor .el-button { grid-column: 2; grid-row: 1 / span 2; }
.files-head { justify-content: space-between; }
.files-head h4 { margin: 8px 0; }
.skill-tools{display:flex;gap:8px;align-items:center;margin-bottom:14px}.skill-tools .inp{width:260px}.chip.on{border-color:var(--p);color:var(--p)}.skill-title{display:flex;align-items:center;gap:7px}.skill-title b{font-size:13px}.skill-desc{margin:10px 0;min-height:36px}.skill-meta,.skill-actions{display:flex;gap:5px;flex-wrap:wrap;margin:8px 0}.mount-form{display:flex;gap:8px}.empty{color:var(--mut);padding:24px}
</style>
