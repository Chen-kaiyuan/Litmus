<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { onBeforeRouteLeave } from 'vue-router'
import { useI18n } from 'vue-i18n'

import { testFigmaMCPConnection } from '@/api/admin'
import { errorMessage, getIntegrations, updateIntegrations } from '@/api/litmus'
import type { IntegrationInfo, TestFigmaMCPRequest } from '@/api/types'

// 系统集成页（系统设置组第五项，仅全局管理员）：AI Provider、飞书、GitLab 与 Figma MCP
// 四张独立保存的 settings-card。敏感字段 placeholder 显示掩码、留空提交=不修改；
// GitLab webhook 提示只读，Figma 连接测试不自动保存；保存成功即热生效。
const { t } = useI18n()

const loading = ref(false)
const info = ref<IntegrationInfo | null>(null)

const ai = reactive({ baseUrl: '', model: '', apiKey: '' })
const feishu = reactive({ appId: '', appSecret: '' })
const gitlab = reactive({ baseUrl: '', apiToken: '' })
const aiSubmitting = ref(false)
const feishuSubmitting = ref(false)
const gitlabSubmitting = ref(false)
const figma = reactive({ url: '', accessToken: '', clearToken: false })
const figmaSubmitting = ref(false)
const figmaTesting = ref(false)
const figmaSaveError = ref('')
const figmaTestMessage = ref('')
const figmaTestSucceeded = ref(false)

const figmaDirty = computed(() => {
  const saved = info.value?.figma_mcp
  if (!saved) return figma.url !== '' || figma.accessToken !== '' || figma.clearToken
  return figma.url !== saved.url || figma.accessToken !== '' || figma.clearToken
})

const figmaLocked = computed(() => figmaSubmitting.value || figmaTesting.value)

watch(figma, () => {
  if (!figmaLocked.value) figmaTestMessage.value = ''
})

onBeforeRouteLeave(async (to) => {
  if (to.name === 'login') return true
  if (figmaLocked.value) return false
  if (!figmaDirty.value) return true
  try {
    await ElMessageBox.confirm(t('integrations.figma.leaveConfirm'), t('common.confirm'), {
      type: 'warning',
      confirmButtonText: t('integrations.figma.discard'),
      cancelButtonText: t('common.cancel'),
    })
    return true
  } catch {
    return false
  }
})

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
    figma.url = info.value.figma_mcp.url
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

async function saveFigma(): Promise<void> {
  if (figmaSubmitting.value || figmaTesting.value) return
  figmaSubmitting.value = true
  figmaSaveError.value = ''
  figmaTestMessage.value = ''
  try {
    const patch: { url: string; access_token?: string | null } = { url: figma.url.trim() }
    if (figma.clearToken) patch.access_token = null
    else if (figma.accessToken.trim() !== '') patch.access_token = figma.accessToken.trim()
    info.value = await updateIntegrations({ figma_mcp: patch })
    figma.url = info.value.figma_mcp.url
    figma.accessToken = ''
    figma.clearToken = false
    ElMessage.success(t('integrations.figma.saved'))
  } catch (err) {
    figmaSaveError.value = errorMessage(err)
  } finally {
    figmaSubmitting.value = false
  }
}

async function testFigma(): Promise<void> {
  if (figmaTesting.value || figmaSubmitting.value) return
  figmaTesting.value = true
  figmaTestMessage.value = ''
  figmaSaveError.value = ''
  try {
    const url = figma.url.trim()
    const token = figma.clearToken ? '' : figma.accessToken.trim()
    const savedUrl = info.value?.figma_mcp.url.trim() ?? ''
    let payload: TestFigmaMCPRequest
    if (!figma.clearToken && url === savedUrl && token === '') {
      // 空 body 明确表示测试已保存配置，后端才会复用已存 URL 与 Token。
      payload = {}
    } else {
      // 候选 URL 不继承旧 Token；新 Token 仅用于本次测试，不自动保存。
      payload = { url }
      if (token !== '') payload.access_token = token
    }
    await testFigmaMCPConnection(payload)
    figmaTestSucceeded.value = true
    figmaTestMessage.value = t('integrations.figma.testSucceeded')
  } catch (err) {
    figmaTestSucceeded.value = false
    figmaTestMessage.value = errorMessage(err)
  } finally {
    figmaTesting.value = false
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

    <!-- Figma MCP：静态连接配置；测试与保存严格分离 -->
    <section class="settings-card">
      <div class="card-head">
        <h2>{{ t('integrations.figma.title') }}</h2>
        <span data-test="figma-state">
          <el-tag v-if="info?.figma_mcp.enabled" size="small" type="success" disable-transitions>
            {{ t('integrations.common.enabled') }}
          </el-tag>
          <el-tag v-else size="small" type="info" disable-transitions>
            {{ t('integrations.common.disabled') }}
          </el-tag>
        </span>
      </div>
      <el-alert
        class="figma-warning"
        :title="t('integrations.figma.warning')"
        type="warning"
        :closable="false"
        show-icon
      />
      <el-form label-width="88px">
        <el-form-item :label="t('integrations.figma.url')">
          <el-input
            v-model="figma.url"
            data-test="figma-url"
            maxlength="512"
            :disabled="figmaLocked"
            :placeholder="t('integrations.figma.urlPlaceholder')"
          />
        </el-form-item>
        <el-form-item :label="t('integrations.figma.accessToken')">
          <el-input
            v-model="figma.accessToken"
            data-test="figma-token"
            type="password"
            show-password
            maxlength="512"
            :disabled="figma.clearToken || figmaLocked"
            :placeholder="info?.figma_mcp.access_token ?? t('integrations.figma.accessToken')"
          />
          <div class="field-hint">{{ t('integrations.figma.tokenHint') }}</div>
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="figma.clearToken" data-test="figma-clear-token" :disabled="figmaLocked">
            {{ t('integrations.figma.clearToken') }}
          </el-checkbox>
        </el-form-item>
      </el-form>
      <el-alert
        v-if="figmaSaveError"
        data-test="figma-save-error"
        class="figma-result"
        :title="figmaSaveError"
        type="error"
        :closable="false"
      />
      <div
        v-if="figmaTestMessage"
        data-test="figma-test-result"
        class="test-result"
        :class="figmaTestSucceeded ? 'success' : 'error'"
        role="status"
      >
        {{ figmaTestMessage }}
      </div>
      <div class="card-actions figma-actions">
        <el-button data-test="test-figma" :loading="figmaTesting" :disabled="figmaSubmitting" @click="testFigma">
          {{ t('integrations.figma.test') }}
        </el-button>
        <el-button data-test="save-figma" type="primary" :loading="figmaSubmitting" :disabled="figmaTesting" @click="saveFigma">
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

.figma-warning {
  margin-bottom: 16px;
}

.figma-result,
.test-result {
  margin-top: 12px;
}

.test-result {
  padding: 10px 12px;
  font-size: 13px;
  border-radius: 4px;
}

.test-result.success {
  color: #337047;
  background: #f0f9eb;
}

.test-result.error {
  color: #c45656;
  background: #fef0f0;
}

.figma-actions {
  display: flex;
  gap: 8px;
  justify-content: flex-end;
}
</style>
