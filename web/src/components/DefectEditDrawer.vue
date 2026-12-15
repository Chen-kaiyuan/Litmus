<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { errorMessage, updateDefect } from '@/api/litmus'
import type { DefectDetail, DefectPriority, DefectSeverity, UserBrief } from '@/api/types'
import { DEFECT_PRIORITIES, DEFECT_SEVERITIES } from '@/utils/defects'

// 缺陷编辑抽屉：全字段表单（标题/描述 MD/严重级/优先级/影响端多选=项目枚举/指派人可清空/里程碑/标签）。
// 提交走 PATCH 全量字段（assignee_id 显式三态：选值/清空传 null）；指派人候选=全量用户简表。
const props = defineProps<{
  defect: DefectDetail
  projectId: string
  impactEnds: string[]
  members: UserBrief[]
}>()
const emit = defineEmits<{ saved: [DefectDetail] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()

const saving = ref(false)

const form = reactive({
  title: '',
  description: '',
  severity: 'S2' as DefectSeverity,
  priority: 'P2' as DefectPriority,
  impactEnds: [] as string[],
  assigneeId: '' as string,
  milestone: '',
  tags: [] as string[],
})

watch(visible, (open) => {
  if (open) applyDefect()
})

function applyDefect(): void {
  form.title = props.defect.title
  form.description = props.defect.description
  form.severity = props.defect.severity
  form.priority = props.defect.priority
  form.impactEnds = [...props.defect.impact_ends]
  form.assigneeId = props.defect.assignee_id ?? ''
  form.milestone = props.defect.milestone
  form.tags = [...props.defect.tags]
}

async function save(): Promise<void> {
  if (saving.value) return
  if (!form.title.trim()) {
    ElMessage.warning(t('defects.edit.titleRequired'))
    return
  }
  if (form.impactEnds.some((end) => !props.impactEnds.includes(end))) {
    ElMessage.warning(t('defects.edit.impactEndInvalid'))
    return
  }
  saving.value = true
  try {
    const updated = await updateDefect(props.defect.id, {
      title: form.title.trim(),
      description: form.description,
      severity: form.severity,
      priority: form.priority,
      impact_ends: form.impactEnds,
      // 清空指派 = 显式传 null（后端三态语义）
      assignee_id: form.assigneeId || null,
      milestone: form.milestone.trim(),
      tags: form.tags,
    })
    ElMessage.success(t('defects.edit.saved'))
    emit('saved', updated)
    visible.value = false
  } catch (err) {
    // 非法状态迁移 409、impact_ends 越界 400 等后端文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <el-drawer
    v-model="visible"
    :title="t('defects.edit.title')"
    size="560px"
    :close-on-click-modal="false"
    append-to-body
  >
    <el-form label-width="92px" class="edit-form">
      <el-form-item :label="t('defects.fields.title')" required>
        <el-input v-model="form.title" maxlength="256" />
      </el-form-item>
      <el-form-item :label="t('defects.fields.description')">
        <el-input
          v-model="form.description"
          type="textarea"
          :rows="8"
          maxlength="65536"
          :placeholder="t('defects.edit.descriptionPlaceholder')"
        />
      </el-form-item>
      <el-form-item :label="t('defects.fields.severity')">
        <el-select v-model="form.severity" style="width: 140px">
          <el-option v-for="s in DEFECT_SEVERITIES" :key="s" :label="s" :value="s" />
        </el-select>
      </el-form-item>
      <el-form-item :label="t('defects.fields.priority')">
        <el-select v-model="form.priority" style="width: 140px">
          <el-option v-for="p in DEFECT_PRIORITIES" :key="p" :label="p" :value="p" />
        </el-select>
      </el-form-item>
      <el-form-item :label="t('defects.fields.impactEnds')">
        <el-select v-model="form.impactEnds" multiple :placeholder="t('defects.edit.impactEndsPlaceholder')" class="impact-ends-select">
          <el-option v-for="end in impactEnds" :key="end" :label="end" :value="end" />
        </el-select>
      </el-form-item>
      <el-form-item :label="t('defects.fields.assignee')">
        <el-select
          v-model="form.assigneeId"
          :placeholder="t('defects.detail.unassigned')"
          clearable
          filterable
          style="width: 200px"
        >
          <el-option
            v-for="u in members"
            :key="u.id"
            :label="u.display_name || u.username"
            :value="u.id"
          />
        </el-select>
      </el-form-item>
      <el-form-item :label="t('defects.fields.milestone')">
        <el-input v-model="form.milestone" maxlength="128" :placeholder="t('defects.edit.milestonePlaceholder')" />
      </el-form-item>
      <el-form-item :label="t('defects.fields.tags')">
        <el-select
          v-model="form.tags"
          multiple
          filterable
          allow-create
          default-first-option
          :placeholder="t('cases.editor.tagsPlaceholder')"
          class="tags-select"
        />
      </el-form-item>
    </el-form>
    <template #footer>
      <div>
        <el-button @click="visible = false">{{ t('common.close') }}</el-button>
        <el-button type="primary" :loading="saving" @click="save">{{ t('common.save') }}</el-button>
      </div>
    </template>
  </el-drawer>
</template>

<style scoped>
.edit-form {
  padding-right: 12px;
}

.impact-ends-select {
  max-width: 360px;
}

.tags-select {
  max-width: 360px;
}
</style>
