<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import { Delete } from '@element-plus/icons-vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { deleteProject, errorMessage } from '@/api/litmus'
import type { CreateProjectRequest, ProjectInfo } from '@/api/types'
import { useAuthStore } from '@/stores/auth'
import { useProjectsStore } from '@/stores/projects'

// 项目列表（卡片）+ 新建项目对话框（仅全局管理员；项目设置入口在左侧导航，
// 读写均收归管理员，普通用户仅查看）。
const { t } = useI18n()
const router = useRouter()
const projectsStore = useProjectsStore()
const auth = useAuthStore()

const dialogVisible = ref(false)
const submitting = ref(false)
const formRef = ref<FormInstance>()
const form = reactive<CreateProjectRequest>({ name: '', code: '', description: '' })

const rules: FormRules = {
  name: [{ required: true, message: t('projects.dialog.nameRequired'), trigger: 'blur' }],
  code: [{ pattern: /^[A-Za-z][A-Za-z0-9]{0,15}$/, message: t('projects.dialog.codeInvalid'), trigger: 'blur' }],
}

onMounted(() => {
  void projectsStore.fetchList(true)
})

function goCases(projectId: string): void {
  void router.push({ name: 'project-cases', params: { projectId } })
}

function openCreate(): void {
  form.name = ''
  form.code = ''
  form.description = ''
  dialogVisible.value = true
}

async function submitCreate(): Promise<void> {
  if (submitting.value) return
  const valid = await formRef.value?.validate().catch(() => false)
  if (!valid) return
  submitting.value = true
  try {
    await projectsStore.create({
      name: form.name.trim(),
      code: form.code?.trim() || undefined,
      description: form.description?.trim() || undefined,
    })
    ElMessage.success(t('projects.createSuccess'))
    dialogVisible.value = false
  } catch (err) {
    // 项目短码撞号 409 等后端提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    submitting.value = false
  }
}

function onDeleteProject(project: ProjectInfo): void {
  ElMessageBox.confirm(t('projects.deleteConfirm', { name: project.name }), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('common.delete'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteProject(project.id)
        ElMessage.success(t('projects.deleted'))
        // 当前项目即被删项目：清缓存（选中项目由 fetchList 自动清除）
        if (projectsStore.current?.id === project.id) {
          projectsStore.clearCurrent()
        }
        await projectsStore.fetchList(true)
      } catch (err) {
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div class="projects-page" v-loading="projectsStore.listLoading">
    <div class="page-head">
      <div>
        <h1>{{ t('projects.title') }}</h1>
        <p class="subtitle">{{ t('projects.subtitle') }}</p>
      </div>
      <el-button v-if="auth.user?.is_admin" type="primary" @click="openCreate">
        {{ t('projects.create') }}
      </el-button>
    </div>

    <el-empty v-if="!projectsStore.listLoading && projectsStore.list.length === 0" :description="t('projects.empty')" />

    <el-row v-else :gutter="16">
      <el-col v-for="project in projectsStore.list" :key="project.id" :xs="24" :sm="12" :md="8" :lg="6">
        <el-card shadow="hover" class="project-card" @click="goCases(project.id)">
          <div class="card-head">
            <div class="card-tags">
              <el-tag size="small" disable-transitions>{{ project.code }}</el-tag>
            </div>
            <el-button
              v-if="auth.user?.is_admin"
              circle
              size="small"
              text
              type="danger"
              :icon="Delete"
              @click.stop="onDeleteProject(project)"
            />
          </div>
          <h3 class="card-name">{{ project.name }}</h3>
          <p class="card-desc">{{ project.description || '—' }}</p>
          <div class="card-foot">
            <span class="enter-link">{{ t('projects.enter') }} →</span>
          </div>
        </el-card>
      </el-col>
    </el-row>

    <el-dialog v-model="dialogVisible" :title="t('projects.dialog.createTitle')" width="480px" :close-on-click-modal="false">
      <el-form ref="formRef" :model="form" :rules="rules" label-width="88px">
        <el-form-item :label="t('projects.fields.name')" prop="name">
          <el-input v-model="form.name" maxlength="128" />
        </el-form-item>
        <el-form-item :label="t('projects.fields.code')" prop="code">
          <el-input v-model="form.code" maxlength="16" :placeholder="t('projects.dialog.codePlaceholder')" />
          <div class="field-hint">{{ t('projects.codeHint') }}</div>
        </el-form-item>
        <el-form-item :label="t('projects.fields.description')">
          <el-input v-model="form.description" type="textarea" :rows="3" maxlength="1024" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">{{ t('common.cancel') }}</el-button>
        <el-button type="primary" :loading="submitting" @click="submitCreate">{{ t('common.create') }}</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.projects-page {
  max-width: 1200px;
  margin: 0 auto;
}

.page-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 20px;
}

.page-head h1 {
  margin: 0;
  font-size: 20px;
}

.subtitle {
  margin: 4px 0 0;
  font-size: 13px;
  color: #86909c;
}

.project-card {
  margin-bottom: 16px;
  cursor: pointer;
}

.card-head {
  display: flex;
  gap: 4px;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}

.card-tags {
  display: flex;
  gap: 4px;
}

.card-name {
  margin: 0;
  overflow: hidden;
  font-size: 16px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.card-desc {
  display: -webkit-box;
  height: 40px;
  margin: 8px 0 12px;
  overflow: hidden;
  font-size: 13px;
  color: #4e5969;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
}

.card-foot {
  text-align: right;
}

.enter-link {
  font-size: 13px;
  color: #3370ff;
}

.field-hint {
  width: 100%;
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}
</style>
