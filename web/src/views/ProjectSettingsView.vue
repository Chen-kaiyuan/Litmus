<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import { errorMessage } from '@/api/litmus'
import { useProjectsStore } from '@/stores/projects'

// 项目设置页（仅全局管理员；路由已加 requiresAdmin，非管理员只读展示兜底）：聚合三块——
// 基本信息（PATCH projects：名称/短码/描述）、影响端枚举管理（增删，至少留一端）、
// 飞书群通知 chat_id（原 ProjectsView 卡片菜单入口迁移至此，逻辑同 ProjectFeishuDialog：
// 留空保存 = 显式传 null 关闭通知；填值须 oc_ 前缀且 ≤64 字符）。
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectsStore = useProjectsStore()

const projectId = computed(() => String(route.params.projectId ?? ''))

const basic = reactive({ name: '', code: '', description: '' })
const basicSubmitting = ref(false)

const impactEnds = ref<string[]>([])
const impactEndInput = ref('')
const impactSubmitting = ref(false)

const chatId = ref('')
const feishuSubmitting = ref(false)

// GitLab 项目映射（M6）：null=未映射；留空保存 = 显式传 null 解除映射（双向同步跳过本项目）
const gitlabProjectId = ref<number | null>(null)
const gitlabSubmitting = ref(false)

const readonly = computed(() => !projectsStore.canManageProject)

watch(projectId, () => void boot(), { immediate: true })

async function boot(): Promise<void> {
  if (!projectId.value) return
  try {
    if (projectsStore.current?.id !== projectId.value) {
      await projectsStore.fetchCurrent(projectId.value)
    }
  } catch (err) {
    // 不存在：后端 404，回项目列表
    ElMessage.error(errorMessage(err))
    await router.replace({ name: 'projects' })
    return
  }
  resetForm()
}

function resetForm(): void {
  const project = projectsStore.current
  if (!project) return
  basic.name = project.name
  basic.code = project.code
  basic.description = project.description
  impactEnds.value = [...project.impact_ends]
  chatId.value = project.feishu_chat_id ?? ''
  gitlabProjectId.value = project.gitlab_project_id ?? null
}

async function saveBasic(): Promise<void> {
  if (basicSubmitting.value) return
  const name = basic.name.trim()
  if (!name) {
    ElMessage.warning(t('projectSettings.basic.nameRequired'))
    return
  }
  const code = basic.code.trim()
  if (code && !/^[A-Za-z][A-Za-z0-9]{0,15}$/.test(code)) {
    ElMessage.warning(t('projectSettings.basic.codeInvalid'))
    return
  }
  basicSubmitting.value = true
  try {
    await projectsStore.update(projectId.value, {
      name,
      code: code || undefined,
      description: basic.description.trim(),
    })
    ElMessage.success(t('projectSettings.basic.saved'))
  } catch (err) {
    // 短码撞号 409 等后端提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    basicSubmitting.value = false
  }
}

function addImpactEnd(): void {
  const value = impactEndInput.value.trim()
  if (!value || value.length > 64) {
    ElMessage.warning(t('projectSettings.impactEnds.invalid'))
    return
  }
  if (!impactEnds.value.includes(value)) impactEnds.value.push(value)
  impactEndInput.value = ''
}

function removeImpactEnd(end: string): void {
  if (impactEnds.value.length <= 1) {
    ElMessage.warning(t('projectSettings.impactEnds.lastOne'))
    return
  }
  impactEnds.value = impactEnds.value.filter((e) => e !== end)
}

async function saveImpactEnds(): Promise<void> {
  if (impactSubmitting.value) return
  if (impactEnds.value.length === 0) {
    ElMessage.warning(t('projectSettings.impactEnds.lastOne'))
    return
  }
  impactSubmitting.value = true
  try {
    await projectsStore.update(projectId.value, { impact_ends: [...impactEnds.value] })
    ElMessage.success(t('projectSettings.impactEnds.saved'))
  } catch (err) {
    // 至少一端/端数超限 400 等后端提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    impactSubmitting.value = false
  }
}

async function saveFeishu(): Promise<void> {
  if (feishuSubmitting.value) return
  const value = chatId.value.trim()
  if (value && (value.length > 64 || !value.startsWith('oc_'))) {
    ElMessage.warning(t('projectSettings.feishu.chatIdInvalid'))
    return
  }
  feishuSubmitting.value = true
  try {
    await projectsStore.update(projectId.value, {
      // 留空 = 显式传 null 清空（关闭通知）
      feishu_chat_id: value || null,
    })
    ElMessage.success(t('projectSettings.feishu.saved'))
  } catch (err) {
    // oc_ 前缀校验 400 等后端提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    feishuSubmitting.value = false
  }
}

async function saveGitlab(): Promise<void> {
  if (gitlabSubmitting.value) return
  if (gitlabProjectId.value !== null && (!Number.isInteger(gitlabProjectId.value) || gitlabProjectId.value <= 0)) {
    ElMessage.warning(t('projectSettings.gitlab.hint'))
    return
  }
  gitlabSubmitting.value = true
  try {
    await projectsStore.update(projectId.value, {
      // 留空 = 显式传 null 解除映射（缺省不动语义仅在字段未提交时，UI 留空即传 null）
      gitlab_project_id: gitlabProjectId.value,
    })
    ElMessage.success(t('projectSettings.gitlab.saved'))
  } catch (err) {
    // 非正整数 400 等后端提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    gitlabSubmitting.value = false
  }
}
</script>

<template>
  <div class="settings-page">
    <div class="page-head">
      <h1>{{ t('projectSettings.title') }}</h1>
      <p class="subtitle">{{ t('projectSettings.subtitle') }}</p>
    </div>

    <section class="settings-card">
      <h2>{{ t('projectSettings.basic.title') }}</h2>
      <el-form label-width="88px" :disabled="readonly">
        <el-form-item :label="t('projects.fields.name')">
          <el-input v-model="basic.name" maxlength="128" />
        </el-form-item>
        <el-form-item :label="t('projects.fields.code')">
          <el-input v-model="basic.code" maxlength="16" />
          <div class="field-hint">{{ t('projects.codeHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('projects.fields.description')">
          <el-input v-model="basic.description" type="textarea" :rows="3" maxlength="1024" />
        </el-form-item>
      </el-form>
      <div class="card-actions">
        <el-button type="primary" :loading="basicSubmitting" :disabled="readonly" @click="saveBasic">
          {{ t('common.save') }}
        </el-button>
      </div>
    </section>

    <section class="settings-card">
      <h2>{{ t('projectSettings.impactEnds.title') }}</h2>
      <p class="section-hint">{{ t('projectSettings.impactEnds.hint') }}</p>
      <div class="ends-box">
        <el-tag
          v-for="end in impactEnds"
          :key="end"
          closable
          :disable-transitions="true"
          @close="removeImpactEnd(end)"
        >
          {{ end }}
        </el-tag>
        <el-input
          v-model="impactEndInput"
          class="ends-input"
          size="small"
          maxlength="64"
          :placeholder="t('projectSettings.impactEnds.addPlaceholder')"
          :disabled="readonly"
          @keyup.enter="addImpactEnd"
        />
      </div>
      <div class="card-actions">
        <el-button type="primary" :loading="impactSubmitting" :disabled="readonly" @click="saveImpactEnds">
          {{ t('common.save') }}
        </el-button>
      </div>
    </section>

    <section class="settings-card">
      <h2>{{ t('projectSettings.feishu.title') }}</h2>
      <el-form label-width="120px" :disabled="readonly">
        <el-form-item :label="t('projectSettings.feishu.chatId')">
          <el-input
            v-model="chatId"
            maxlength="64"
            :placeholder="t('projectSettings.feishu.chatIdPlaceholder')"
            clearable
          />
          <div class="field-hint">{{ t('projectSettings.feishu.hint') }}</div>
        </el-form-item>
      </el-form>
      <div class="card-actions">
        <el-button type="primary" :loading="feishuSubmitting" :disabled="readonly" @click="saveFeishu">
          {{ t('common.save') }}
        </el-button>
      </div>
    </section>

    <section class="settings-card">
      <h2>{{ t('projectSettings.gitlab.title') }}</h2>
      <el-form label-width="120px" :disabled="readonly">
        <el-form-item :label="t('projectSettings.gitlab.projectId')">
          <el-input-number
            v-model="gitlabProjectId"
            :min="1"
            :step="1"
            step-strictly
            :controls="false"
            class="gitlab-id-input"
            :placeholder="t('projectSettings.gitlab.projectId')"
          />
          <div class="field-hint">{{ t('projectSettings.gitlab.hint') }}</div>
        </el-form-item>
      </el-form>
      <div class="card-actions">
        <el-button type="primary" :loading="gitlabSubmitting" :disabled="readonly" @click="saveGitlab">
          {{ t('common.save') }}
        </el-button>
      </div>
    </section>
  </div>
</template>

<style scoped>
.settings-page {
  max-width: 720px;
  margin: 0 auto;
}

.page-head h1 {
  margin: 0;
  font-size: 20px;
}

.subtitle {
  margin: 4px 0 20px;
  font-size: 13px;
  color: #86909c;
}

.settings-card {
  padding: 16px 20px;
  margin-bottom: 16px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.settings-card h2 {
  margin: 0 0 16px;
  font-size: 15px;
}

.section-hint {
  margin: 0 0 12px;
  font-size: 12px;
  color: #86909c;
}

.ends-box {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}

.ends-input {
  width: 220px;
}

.gitlab-id-input {
  width: 220px;
}

.card-actions {
  margin-top: 16px;
  text-align: right;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}
</style>
