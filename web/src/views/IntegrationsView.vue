<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { errorMessage, getIntegrations, updateIntegrations } from '@/api/litmus'
import type { IntegrationInfo } from '@/api/types'

// 系统集成页（系统设置组第四项，仅全局管理员）：三张独立保存的 settings-card——
// AI Provider（Base URL/模型/API Key）、飞书（App ID/App Secret）、GitLab（Base URL/
// API Token + webhook 只读提示）。敏感字段 placeholder 显示当前掩码、留空提交=不修改
//（清空禁用走 API null 语义，UI 不做禁用按钮——见卡片内说明文案）；保存成功即热生效。
const { t } = useI18n()

const loading = ref(false)
const info = ref<IntegrationInfo | null>(null)

const ai = reactive({ baseUrl: '', model: '', apiKey: '' })
const feishu = reactive({ appId: '', appSecret: '' })
const gitlab = reactive({ baseUrl: '', apiToken: '' })
const aiSubmitting = ref(false)
const feishuSubmitting = ref(false)
const gitlabSubmitting = ref(false)

onMounted(() => void fetchInfo())

async function fetchInfo(): Promise<void> {
  loading.value = true
  try {
    info.value = await getIntegrations()
    // 非敏感字段回显当前值；敏感字段不回显（只做 placeholder 掩码提示）
    ai.baseUrl = info.value.ai.base_url
    ai.model = info.value.ai.model
    feishu.appId = info.value.feishu.app_id
    gitlab.baseUrl = info.value.gitlab.base_url
  } catch (err) {
    // 非管理员 403 等后端文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

function resetSecrets(): void {
  ai.apiKey = ''
  feishu.appSecret = ''
  gitlab.apiToken = ''
}

async function saveAI(): Promise<void> {
  if (aiSubmitting.value) return
  aiSubmitting.value = true
  try {
    info.value = await updateIntegrations({
      ai: {
        base_url: ai.baseUrl.trim(),
        model: ai.model.trim(),
        // 留空 = 不修改（null 清空禁用走 API，UI 不提供）
        api_key: ai.apiKey.trim() || undefined,
      },
    })
    ai.baseUrl = info.value.ai.base_url
    ai.model = info.value.ai.model
    resetSecrets()
    ElMessage.success(t('integrations.ai.saved'))
  } catch (err) {
    // 组内不完整 400 等后端提示直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    aiSubmitting.value = false
  }
}

async function saveFeishu(): Promise<void> {
  if (feishuSubmitting.value) return
  feishuSubmitting.value = true
  try {
    info.value = await updateIntegrations({
      feishu: {
        app_id: feishu.appId.trim(),
        app_secret: feishu.appSecret.trim() || undefined,
      },
    })
    feishu.appId = info.value.feishu.app_id
    resetSecrets()
    ElMessage.success(t('integrations.feishu.saved'))
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    feishuSubmitting.value = false
  }
}

async function saveGitlab(): Promise<void> {
  if (gitlabSubmitting.value) return
  gitlabSubmitting.value = true
  try {
    info.value = await updateIntegrations({
      gitlab: {
        base_url: gitlab.baseUrl.trim(),
        api_token: gitlab.apiToken.trim() || undefined,
      },
    })
    gitlab.baseUrl = info.value.gitlab.base_url
    resetSecrets()
    ElMessage.success(t('integrations.gitlab.saved'))
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    gitlabSubmitting.value = false
  }
}
</script>

<template>
  <div class="integrations-page" v-loading="loading">
    <div class="page-head">
      <h1>{{ t('integrations.title') }}</h1>
      <p class="subtitle">{{ t('integrations.subtitle') }}</p>
    </div>

    <!-- AI Provider -->
    <section class="settings-card">
      <div class="card-head">
        <h2>{{ t('integrations.ai.title') }}</h2>
        <el-tag v-if="info?.ai.enabled" size="small" type="success" disable-transitions>
          {{ t('integrations.common.enabled') }}
        </el-tag>
        <el-tag v-else size="small" type="info" disable-transitions>
          {{ t('integrations.common.disabled') }}
        </el-tag>
      </div>
      <el-form label-width="88px">
        <el-form-item :label="t('integrations.ai.baseUrl')">
          <el-input v-model="ai.baseUrl" maxlength="512" :placeholder="t('integrations.ai.baseUrlPlaceholder')" />
        </el-form-item>
        <el-form-item :label="t('integrations.ai.model')">
          <el-input v-model="ai.model" maxlength="128" :placeholder="t('integrations.ai.modelPlaceholder')" />
        </el-form-item>
        <el-form-item :label="t('integrations.ai.apiKey')">
          <el-input
            v-model="ai.apiKey"
            type="password"
            show-password
            maxlength="512"
            :placeholder="info?.ai.api_key ?? t('integrations.ai.apiKey')"
          />
          <div class="field-hint">{{ t('integrations.common.secretHint') }}</div>
        </el-form-item>
      </el-form>
      <div class="card-actions">
        <el-button type="primary" :loading="aiSubmitting" @click="saveAI">
          {{ t('common.save') }}
        </el-button>
      </div>
    </section>

    <!-- 飞书 -->
    <section class="settings-card">
      <div class="card-head">
        <h2>{{ t('integrations.feishu.title') }}</h2>
        <el-tag v-if="info?.feishu.enabled" size="small" type="success" disable-transitions>
          {{ t('integrations.common.enabled') }}
        </el-tag>
        <el-tag v-else size="small" type="info" disable-transitions>
          {{ t('integrations.common.disabled') }}
        </el-tag>
      </div>
      <el-form label-width="88px">
        <el-form-item :label="t('integrations.feishu.appId')">
          <el-input v-model="feishu.appId" maxlength="128" :placeholder="t('integrations.feishu.appIdPlaceholder')" />
        </el-form-item>
        <el-form-item :label="t('integrations.feishu.appSecret')">
          <el-input
            v-model="feishu.appSecret"
            type="password"
            show-password
            maxlength="512"
            :placeholder="info?.feishu.app_secret ?? t('integrations.feishu.appSecret')"
          />
          <div class="field-hint">{{ t('integrations.common.secretHint') }}</div>
        </el-form-item>
      </el-form>
      <div class="card-actions">
        <el-button type="primary" :loading="feishuSubmitting" @click="saveFeishu">
          {{ t('common.save') }}
        </el-button>
      </div>
    </section>

    <!-- GitLab -->
    <section class="settings-card">
      <div class="card-head">
        <h2>{{ t('integrations.gitlab.title') }}</h2>
        <el-tag v-if="info?.gitlab.enabled" size="small" type="success" disable-transitions>
          {{ t('integrations.common.enabled') }}
        </el-tag>
        <el-tag v-else size="small" type="info" disable-transitions>
          {{ t('integrations.common.disabled') }}
        </el-tag>
      </div>
      <el-form label-width="88px">
        <el-form-item :label="t('integrations.gitlab.baseUrl')">
          <el-input v-model="gitlab.baseUrl" maxlength="512" :placeholder="t('integrations.gitlab.baseUrlPlaceholder')" />
        </el-form-item>
        <el-form-item :label="t('integrations.gitlab.apiToken')">
          <el-input
            v-model="gitlab.apiToken"
            type="password"
            show-password
            maxlength="512"
            :placeholder="info?.gitlab.api_token ?? t('integrations.gitlab.apiToken')"
          />
          <div class="field-hint">{{ t('integrations.common.secretHint') }}</div>
        </el-form-item>
      </el-form>
      <p class="section-hint">{{ t('integrations.gitlab.webhookHint') }}</p>
      <div class="card-actions">
        <el-button type="primary" :loading="gitlabSubmitting" @click="saveGitlab">
          {{ t('common.save') }}
        </el-button>
      </div>
    </section>
  </div>
</template>

<style scoped>
.integrations-page {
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

.card-head {
  display: flex;
  gap: 8px;
  align-items: center;
  margin-bottom: 16px;
}

.card-head h2 {
  margin: 0;
  font-size: 15px;
}

.section-hint {
  margin: 0 0 12px;
  font-size: 12px;
  color: #86909c;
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
