<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { createKnowledgeDoc, errorMessage, getKnowledgeDoc, updateKnowledgeDoc } from '@/api/litmus'
import type { KnowledgeDocInfo } from '@/api/types'
import { useProjectsStore } from '@/stores/projects'
import { renderMarkdown } from '@/utils/markdown'
import KnowledgeDocVersionPanel from './KnowledgeDocVersionPanel.vue'
import KnowledgeSkillDistillDialog from './KnowledgeSkillDistillDialog.vue'

// 知识库文档编辑抽屉：标题 + MD 源文本（编辑=textarea 纯文本 / 预览=marked 渲染 + DOMPurify
// 消毒，防 XSS）。新建走 POST（归属目录取打开抽屉时的选中目录）；编辑走 PATCH 覆盖
//（保存即生成版本快照，版本历史走内嵌抽屉 KnowledgeDocVersionPanel）。只读角色
//（developer/viewer）默认预览态且不显示保存。
const props = defineProps<{
  docId: string | null
  projectId: string
  /** 新建时的归属目录（null=未归类）；编辑时忽略（保持原目录） */
  defaultNodeId: string | null
}>()
const emit = defineEmits<{ saved: [KnowledgeDocInfo] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const projectsStore = useProjectsStore()

const loading = ref(false)
const saving = ref(false)
const editingDocId = ref<string | null>(null)
const versionPanelVisible = ref(false)
const distillVisible = ref(false)

const form = reactive({
  title: '',
  contentMd: '',
})

const canWrite = computed(() => projectsStore.canWriteKnowledge)
const isEdit = computed(() => editingDocId.value !== null)
const drawerTitle = computed(() =>
  isEdit.value ? t('knowledge.editor.editTitle') : t('knowledge.editor.createTitle'),
)

/** pre/textarea 双模式：写者默认编辑，只读者默认预览 */
const mode = ref<'edit' | 'preview'>('edit')

watch(visible, (open) => {
  if (open) void load()
})

async function load(): Promise<void> {
  editingDocId.value = props.docId
  versionPanelVisible.value = false
  distillVisible.value = false
  mode.value = canWrite.value ? 'edit' : 'preview'
  if (props.docId) {
    loading.value = true
    try {
      const doc = await getKnowledgeDoc(props.docId)
      form.title = doc.title
      form.contentMd = doc.content_md
    } catch (err) {
      ElMessage.error(errorMessage(err))
      visible.value = false
    } finally {
      loading.value = false
    }
    return
  }
  form.title = ''
  form.contentMd = ''
}

async function save(): Promise<void> {
  if (saving.value) return
  if (!form.title.trim()) {
    ElMessage.warning(t('knowledge.editor.titleRequired'))
    return
  }
  saving.value = true
  try {
    if (editingDocId.value) {
      const updated = await updateKnowledgeDoc(editingDocId.value, {
        title: form.title.trim(),
        content_md: form.contentMd,
      })
      ElMessage.success(t('knowledge.editor.saved'))
      emit('saved', updated)
    } else {
      const created = await createKnowledgeDoc(props.projectId, {
        title: form.title.trim(),
        content_md: form.contentMd,
        node_id: props.defaultNodeId,
      })
      ElMessage.success(t('knowledge.editor.saved'))
      emit('saved', created)
      visible.value = false
    }
  } catch (err) {
    // 标题为空 400 / 正文超限 400 等后端提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    saving.value = false
  }
}

/** 版本面板恢复成功：同步表单内容并通知列表刷新（updated_at 已变更） */
function onVersionRestored(doc: KnowledgeDocInfo): void {
  form.contentMd = doc.content_md
  emit('saved', doc)
}
</script>

<template>
  <el-drawer
    v-model="visible"
    :title="drawerTitle"
    size="640px"
    :close-on-click-modal="false"
    append-to-body
  >
    <div v-loading="loading" class="doc-editor-body">
      <el-form label-width="88px" class="doc-form">
        <el-form-item :label="t('knowledge.fields.title')" required>
          <el-input v-model="form.title" maxlength="128" :readonly="!canWrite" />
        </el-form-item>
        <el-form-item :label="t('knowledge.editor.contentLabel')">
          <div class="content-block">
            <div class="content-toolbar">
              <el-radio-group v-model="mode" size="small">
                <el-radio-button value="edit">{{ t('knowledge.editor.modeEdit') }}</el-radio-button>
                <el-radio-button value="preview">{{ t('knowledge.editor.modePreview') }}</el-radio-button>
              </el-radio-group>
              <!-- 编辑态才有版本历史（新建尚无文档） -->
              <el-button v-if="isEdit" size="small" plain @click="versionPanelVisible = true">
                {{ t('knowledge.versions.button') }}
              </el-button>
              <el-button v-if="isEdit && canWrite" size="small" type="primary" plain @click="distillVisible = true">
                提炼为 Skill
              </el-button>
            </div>
            <el-input
              v-if="mode === 'edit'"
              v-model="form.contentMd"
              type="textarea"
              :rows="16"
              class="content-input"
              :readonly="!canWrite"
              :placeholder="t('knowledge.editor.contentPlaceholder')"
            />
            <!-- 查看态（预览）：MD 渲染（marked+DOMPurify 消毒）；编辑态 textarea 纯文本不动 -->
            <div v-else class="md-content">
              <div v-if="form.contentMd" v-html="renderMarkdown(form.contentMd)" />
              <span v-else class="content-empty">{{ t('knowledge.editor.contentEmpty') }}</span>
            </div>
          </div>
        </el-form-item>
      </el-form>
    </div>
    <template #footer>
      <div>
        <el-button @click="visible = false">{{ t('common.close') }}</el-button>
        <el-button v-if="canWrite" type="primary" :loading="saving" @click="save">
          {{ t('common.save') }}
        </el-button>
      </div>
    </template>

    <!-- 版本历史（内嵌抽屉：列表 / MD 快照 / 恢复） -->
    <KnowledgeDocVersionPanel
      v-model="versionPanelVisible"
      :doc-id="editingDocId"
      @restored="onVersionRestored"
    />
    <KnowledgeSkillDistillDialog v-model="distillVisible" :doc-id="editingDocId" />
  </el-drawer>
</template>

<style scoped>
.doc-editor-body {
  min-height: 200px;
}

.content-block {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 100%;
}

.content-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.content-input {
  width: 100%;
}

/* MD 查看态排版（v-html 生成内容不受 scoped 覆盖，需 :deep 穿透） */
.md-content {
  min-height: 300px;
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
