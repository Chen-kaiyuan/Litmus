<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'

import { errorMessage } from '@/api/http'
import {
  distillKnowledgeSkill,
  previewKnowledgeSkill,
  type SkillDistillationPreview,
  type SkillVersion,
} from '@/api/skills'

const props = defineProps<{ docId: string | null }>()
const emit = defineEmits<{ saved: [SkillVersion] }>()
const visible = defineModel<boolean>({ required: true })

const loading = ref(false)
const saving = ref(false)
const preview = ref<SkillDistillationPreview | null>(null)
const form = reactive({ name: '', description: '', contentMd: '' })

watch(visible, (open) => {
  if (open) void loadPreview()
}, { immediate: true })

async function loadPreview(): Promise<void> {
  if (!props.docId) return
  loading.value = true
  preview.value = null
  try {
    const result = await previewKnowledgeSkill(props.docId)
    preview.value = result
    form.name = result.name
    form.description = ''
    form.contentMd = result.content_md
  } catch (err) {
    ElMessage.error(errorMessage(err))
    visible.value = false
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  if (!props.docId || saving.value) return
  if (!form.name.trim() || !form.contentMd.trim()) {
    ElMessage.warning('名称与 SKILL.md 正文不能为空')
    return
  }
  saving.value = true
  try {
    const created = await distillKnowledgeSkill(props.docId, {
      name: form.name.trim(),
      description: form.description.trim(),
      content_md: form.contentMd,
      files: [],
    })
    ElMessage.success(`已提炼为 Skill v${created.version}`)
    emit('saved', created)
    visible.value = false
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    saving.value = false
  }
}

defineExpose({ save })
</script>

<template>
  <el-dialog
    v-model="visible"
    title="提炼为 Skill"
    width="760px"
    :close-on-click-modal="false"
    append-to-body
  >
    <div v-loading="loading">
      <el-alert
        title="从当前文档提取最多 8 条清单骨架；编辑名称和正文后保存为不可变 v1，并记录来源文档。"
        type="info"
        :closable="false"
        class="distill-alert"
      />
      <template v-if="preview">
        <p class="source">来源：{{ preview.source_title }} · 已抽取 {{ preview.checklist_count }} 条清单骨架（最多 8 条）</p>
        <el-form label-position="top">
          <el-form-item label="Skill 名称" required>
            <el-input v-model="form.name" maxlength="128" />
          </el-form-item>
          <el-form-item label="简述">
            <el-input v-model="form.description" maxlength="500" />
          </el-form-item>
          <el-form-item label="SKILL.md 正文" required>
            <el-input v-model="form.contentMd" type="textarea" :rows="16" />
          </el-form-item>
        </el-form>
      </template>
    </div>
    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button type="primary" :loading="saving" :disabled="!preview" @click="save">保存 Skill v1</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.distill-alert { margin-bottom: 12px; }
.source { color: #4e5969; font-size: 13px; }
.checklist {
  max-height: 150px;
  margin: 0 0 16px;
  padding: 10px 10px 10px 30px;
  overflow: auto;
  color: #4e5969;
  font-size: 13px;
  line-height: 1.7;
  background: #f7f8fa;
  border-radius: 4px;
}
</style>
