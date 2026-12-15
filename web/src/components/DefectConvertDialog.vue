<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { convertDefectDraft, errorMessage } from '@/api/litmus'
import type { DefectDraftInfo, DefectPriority, DefectSeverity, UserBrief } from '@/api/types'
import { DEFECT_PRIORITIES, DEFECT_SEVERITIES } from '@/utils/defects'

// 草稿转正式对话框：严重级/优先级默认 S2/P2 + 影响端多选（项目枚举）+ 指派人可选（候选=全量用户简表）；
// 确认调 convert（title/description/discovered 链接由后端从草稿带入），成功跳转新缺陷详情。
// 重复转 409、impact_ends 越界 400 文案直接透出。
const props = defineProps<{
  draft: DefectDraftInfo
  projectId: string
  impactEnds: string[]
  members: UserBrief[]
}>()
const emit = defineEmits<{ converted: [] }>()

const visible = defineModel<boolean>({ required: true })

const { t } = useI18n()
const router = useRouter()

const submitting = ref(false)

const form = reactive({
  severity: 'S2' as DefectSeverity,
  priority: 'P2' as DefectPriority,
  impactEnds: [] as string[],
  assigneeId: '',
})

watch(visible, (open) => {
  if (open) reset()
})

function reset(): void {
  form.severity = 'S2'
  form.priority = 'P2'
  form.impactEnds = []
  form.assigneeId = ''
}

async function submitConvert(): Promise<void> {
  if (submitting.value) return
  if (form.impactEnds.some((end) => !props.impactEnds.includes(end))) {
    ElMessage.warning(t('defects.convert.impactEndInvalid'))
    return
  }
  submitting.value = true
  try {
    const defect = await convertDefectDraft(props.draft.id, {
      severity: form.severity,
      priority: form.priority,
      impact_ends: form.impactEnds,
      assignee_id: form.assigneeId || undefined,
    })
    ElMessage.success(t('defects.convert.done'))
    visible.value = false
    emit('converted')
    // 跳转新缺陷详情（转正式时后端会自动预生成 AI 分析，provider 已配置时）
    void router.push({
      name: 'defect-detail',
      params: { projectId: props.projectId, defectId: defect.id },
    })
  } catch (err) {
    // 重复转 409、枚举/影响端非法 400 文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="t('defects.convert.title')"
    width="520px"
    :close-on-click-modal="false"
    append-to-body
  >
    <p class="draft-line">
      <span class="label">{{ t('defects.fields.title') }}：</span>{{ draft.title }}
    </p>
    <el-form label-width="92px" class="convert-form">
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
        <el-select v-model="form.impactEnds" multiple :placeholder="t('defects.convert.impactEndsPlaceholder')" class="impact-ends-select">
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
    <p class="convert-hint">{{ t('defects.convert.hint') }}</p>
    <template #footer>
      <el-button @click="visible = false">{{ t('common.cancel') }}</el-button>
      <el-button type="primary" :loading="submitting" @click="submitConvert">{{ t('common.confirm') }}</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.draft-line {
  margin: 0 0 12px;
  font-size: 14px;
}

.label {
  color: #86909c;
}

.impact-ends-select {
  max-width: 320px;
}

.convert-hint {
  margin: 0;
  font-size: 12px;
  color: #86909c;
}
</style>
