<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { createDefect, errorMessage } from '@/api/litmus'
import type { DefectDetail, DefectPriority, DefectSeverity, UserBrief } from '@/api/types'
import { DEFECT_PRIORITIES, DEFECT_SEVERITIES } from '@/utils/defects'

// 新建缺陷对话框：标题（必填）/严重级/优先级/描述 MD/影响端多选（项目枚举）/指派人可空。
// 提交走 POST /projects/{id}/defects（初始 open，出向 GitLab 同步由后端自动处理），成功后由列表页刷新。
// 字段契约见 openapi CreateDefectRequest：title 必填、severity/priority 必填（前端默认 S2/P2）、
// impact_ends 须 ∈ 项目枚举、assignee 须为已存在用户（候选=全量用户简表，可空）。
const props = defineProps<{
  projectId: string
  impactEnds: string[]
  members: UserBrief[]
}>()
const emit = defineEmits<{ created: [DefectDetail] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()

const submitting = ref(false)

const form = reactive({
  title: '',
  description: '',
  severity: 'S2' as DefectSeverity,
  priority: 'P2' as DefectPriority,
  impactEnds: [] as string[],
  assigneeId: '',
})

watch(visible, (open) => {
  if (open) reset()
})

function reset(): void {
  form.title = ''
  form.description = ''
  form.severity = 'S2'
  form.priority = 'P2'
  form.impactEnds = []
  form.assigneeId = ''
}

async function submitCreate(): Promise<void> {
  if (submitting.value) return
  if (!form.title.trim()) {
    ElMessage.warning(t('defects.create.titleRequired'))
    return
  }
  if (form.impactEnds.some((end) => !props.impactEnds.includes(end))) {
    ElMessage.warning(t('defects.create.impactEndInvalid'))
    return
  }
  submitting.value = true
  try {
    const defect = await createDefect(props.projectId, {
      title: form.title.trim(),
      description: form.description,
      severity: form.severity,
      priority: form.priority,
      impact_ends: form.impactEnds,
      // 未指派 = 不传（后端记 null）
      assignee_id: form.assigneeId || undefined,
    })
    ElMessage.success(t('defects.create.done'))
    visible.value = false
    emit('created', defect)
  } catch (err) {
    // impact_ends 越界 / assignee 用户不存在 400、无权限 403 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="t('defects.create.dialogTitle')"
    width="520px"
    :close-on-click-modal="false"
    append-to-body
  >
    <el-form label-width="92px" class="create-form">
      <el-form-item :label="t('defects.fields.title')" required>
        <el-input v-model="form.title" maxlength="256" />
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
      <el-form-item :label="t('defects.fields.description')">
        <el-input
          v-model="form.description"
          type="textarea"
          :rows="6"
          maxlength="65536"
          :placeholder="t('defects.create.descriptionPlaceholder')"
        />
      </el-form-item>
      <el-form-item :label="t('defects.fields.impactEnds')">
        <el-select
          v-model="form.impactEnds"
          multiple
          :placeholder="t('defects.create.impactEndsPlaceholder')"
          class="impact-ends-select"
        >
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
    </el-form>
    <template #footer>
      <el-button @click="visible = false">{{ t('common.cancel') }}</el-button>
      <el-button type="primary" :loading="submitting" @click="submitCreate">{{ t('common.create') }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.impact-ends-select {
  max-width: 360px;
}
</style>
