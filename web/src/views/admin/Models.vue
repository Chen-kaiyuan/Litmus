<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { onBeforeRouteLeave } from 'vue-router'
import { useI18n } from 'vue-i18n'

import {
  createAIModel,
  deleteAIModel,
  listAIModels,
  setDefaultAIModel,
  testAIModelCandidate,
  testSavedAIModel,
  updateAIModel,
} from '@/api/admin'
import { errorMessage } from '@/api/http'
import type {
  AIModelAPIFormat,
  AIModelInfo,
  TestAIModelRequest,
  UpdateAIModelRequest,
} from '@/api/types'

const { t } = useI18n()

const models = ref<AIModelInfo[]>([])
const hasLoaded = ref(false)
const loading = ref(false)
const actionError = ref('')
const actionPending = ref('')

const drawerVisible = ref(false)
const editingId = ref<string | null>(null)
const editingKeyMask = ref('')
const saving = ref(false)
const testing = ref(false)
const formError = ref('')
const testMessage = ref('')
const testSucceeded = ref(false)
const initialSnapshot = ref('')

const form = reactive({
  displayName: '',
  modelId: '',
  apiFormat: 'openai-chat' as AIModelAPIFormat,
  baseUrl: 'https://api.openai.com/v1',
  apiKey: '',
  temperature: 0.2,
  visionEnabled: true,
  enabled: true,
})

const protocolDefaults: Record<AIModelAPIFormat, string> = {
  'openai-chat': 'https://api.openai.com/v1',
  'openai-responses': 'https://api.openai.com/v1',
  'anthropic-messages': 'https://api.anthropic.com',
}
const defaultBaseUrls = new Set(Object.values(protocolDefaults))

const drawerDirty = computed(() => drawerVisible.value && JSON.stringify(form) !== initialSnapshot.value)
const formLocked = computed(() => saving.value || testing.value)

watch(form, () => {
  if (!formLocked.value) testMessage.value = ''
})

onMounted(() => void refreshModels())

onBeforeRouteLeave(async (to) => {
  if (to.name === 'login') return true
  if (formLocked.value) return false
  if (!drawerDirty.value) return true
  return confirmDiscardChanges()
})

async function confirmDiscardChanges(): Promise<boolean> {
  try {
    await ElMessageBox.confirm(t('models.drawer.leaveConfirm'), t('common.confirm'), {
      type: 'warning',
      confirmButtonText: t('models.drawer.discard'),
      cancelButtonText: t('common.cancel'),
    })
    return true
  } catch {
    return false
  }
}

async function closeDrawer(done?: () => void): Promise<void> {
  if (formLocked.value) return
  if (drawerDirty.value && !(await confirmDiscardChanges())) return
  drawerVisible.value = false
  done?.()
}

async function refreshModels(): Promise<void> {
  loading.value = true
  try {
    const rows = await listAIModels()
    models.value = rows
    hasLoaded.value = true
    actionError.value = ''
  } catch (err) {
    actionError.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

async function refreshAfterWrite(successMessage: string): Promise<void> {
  ElMessage.success(successMessage)
  loading.value = true
  try {
    models.value = await listAIModels()
    hasLoaded.value = true
    actionError.value = ''
  } catch {
    actionError.value = t('models.refreshFailed')
  } finally {
    loading.value = false
  }
}

function resetForm(): void {
  Object.assign(form, {
    displayName: '',
    modelId: '',
    apiFormat: 'openai-chat' as AIModelAPIFormat,
    baseUrl: protocolDefaults['openai-chat'],
    apiKey: '',
    temperature: 0.2,
    visionEnabled: true,
    enabled: true,
  })
}

function openDrawer(): void {
  formError.value = ''
  testMessage.value = ''
  testSucceeded.value = false
  initialSnapshot.value = JSON.stringify(form)
  drawerVisible.value = true
}

function openCreate(): void {
  editingId.value = null
  editingKeyMask.value = ''
  resetForm()
  openDrawer()
}

function openEdit(row: AIModelInfo): void {
  editingId.value = row.id
  editingKeyMask.value = row.api_key ?? ''
  Object.assign(form, {
    displayName: row.display_name,
    modelId: row.model_id,
    apiFormat: row.api_format,
    baseUrl: row.base_url,
    // 掩码只用于 placeholder，绝不作为秘密值回填或提交。
    apiKey: '',
    temperature: row.temperature,
    visionEnabled: row.vision_enabled,
    enabled: row.enabled,
  })
  openDrawer()
}

function onProtocolChange(): void {
  const current = form.baseUrl.trim()
  if (current === '' || defaultBaseUrls.has(current)) {
    form.baseUrl = protocolDefaults[form.apiFormat]
  }
}

function validate(requireKey: boolean): boolean {
  if (!form.modelId.trim()) {
    formError.value = t('models.drawer.modelIdRequired')
    return false
  }
  if (!form.baseUrl.trim()) {
    formError.value = t('models.drawer.baseUrlRequired')
    return false
  }
  if (requireKey && !form.apiKey.trim()) {
    formError.value = t('models.drawer.apiKeyRequired')
    return false
  }
  formError.value = ''
  return true
}

async function saveModel(): Promise<void> {
  if (saving.value || testing.value || !validate(editingId.value === null)) return
  saving.value = true
  testMessage.value = ''
  try {
    if (editingId.value === null) {
      await createAIModel({
        api_format: form.apiFormat,
        model_id: form.modelId.trim(),
        display_name: form.displayName.trim() || undefined,
        base_url: form.baseUrl.trim(),
        api_key: form.apiKey,
        temperature: form.temperature,
        vision_enabled: form.visionEnabled,
        enabled: form.enabled,
      })
    } else {
      const payload: UpdateAIModelRequest = {
        api_format: form.apiFormat,
        model_id: form.modelId.trim(),
        display_name: form.displayName.trim(),
        base_url: form.baseUrl.trim(),
        temperature: form.temperature,
        vision_enabled: form.visionEnabled,
        enabled: form.enabled,
      }
      if (form.apiKey !== '') payload.api_key = form.apiKey
      await updateAIModel(editingId.value, payload)
    }
    drawerVisible.value = false
    await refreshAfterWrite(t('models.saved'))
  } catch (err) {
    if (drawerVisible.value) formError.value = errorMessage(err)
    else actionError.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}

async function testModel(): Promise<void> {
  if (testing.value || saving.value || !validate(editingId.value === null)) return
  testing.value = true
  testMessage.value = ''
  try {
    const payload: TestAIModelRequest = {
      api_format: form.apiFormat,
      model_id: form.modelId.trim(),
      display_name: form.displayName.trim() || undefined,
      base_url: form.baseUrl.trim(),
      api_key: form.apiKey,
      temperature: form.temperature,
    }
    if (editingId.value === null) await testAIModelCandidate(payload)
    else await testSavedAIModel(editingId.value, payload)
    testSucceeded.value = true
    testMessage.value = t('models.drawer.testSucceeded')
  } catch (err) {
    testSucceeded.value = false
    testMessage.value = errorMessage(err)
  } finally {
    testing.value = false
  }
}

async function onSetDefault(row: AIModelInfo): Promise<void> {
  if (row.is_default || actionPending.value) return
  actionPending.value = row.id
  actionError.value = ''
  try {
    await setDefaultAIModel(row.id)
    await refreshAfterWrite(t('models.defaultSet'))
  } catch (err) {
    actionError.value = errorMessage(err)
  } finally {
    actionPending.value = ''
  }
}

async function onEnabledChange(row: AIModelInfo, value: string | number | boolean): Promise<void> {
  if (row.is_default || actionPending.value) return
  actionPending.value = row.id
  actionError.value = ''
  try {
    await updateAIModel(row.id, { enabled: value === true })
    await refreshAfterWrite(t('models.enabledSaved'))
  } catch (err) {
    actionError.value = errorMessage(err)
  } finally {
    actionPending.value = ''
  }
}

async function onDelete(row: AIModelInfo): Promise<void> {
  if (actionPending.value) return
  try {
    await ElMessageBox.confirm(t('models.deleteConfirm', { name: row.display_name }), t('common.confirm'), {
      type: 'warning',
      confirmButtonText: t('common.delete'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return
  }
  actionPending.value = row.id
  actionError.value = ''
  try {
    await deleteAIModel(row.id)
    await refreshAfterWrite(t('models.deleted'))
  } catch (err) {
    // 默认模型/历史会话引用等 409 后端文案保留在行内，便于管理员处理冲突。
    actionError.value = errorMessage(err)
  } finally {
    actionPending.value = ''
  }
}
</script>

<template>
  <div class="models-page">
    <div class="page-head">
      <div>
        <h1>{{ t('models.title') }}</h1>
        <p class="subtitle">{{ t('models.subtitle') }}</p>
      </div>
      <el-button data-test="new-model" type="primary" :disabled="!!actionPending || loading" @click="openCreate">{{ t('models.create') }}</el-button>
    </div>

    <el-alert
      v-if="actionError"
      data-test="model-action-error"
      class="action-alert"
      :title="actionError"
      type="error"
      :closable="false"
      show-icon
    />
    <el-button v-if="actionError" data-test="retry-models" class="retry-button" :disabled="loading" @click="refreshModels">
      {{ t('models.retry') }}
    </el-button>

    <section class="models-main">
      <p v-if="loading" class="loading-text">{{ t('common.loading') }}</p>
      <table class="model-table">
        <thead>
          <tr>
            <th>{{ t('models.fields.displayName') }}</th>
            <th>{{ t('models.fields.modelId') }}</th>
            <th>{{ t('models.fields.protocol') }}</th>
            <th>{{ t('models.fields.apiKey') }}</th>
            <th>{{ t('models.fields.vision') }}</th>
            <th>{{ t('models.fields.enabled') }}</th>
            <th>{{ t('models.fields.default') }}</th>
            <th class="actions-column">{{ t('models.fields.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in models" :key="row.id">
            <td>
              <span class="model-name">{{ row.display_name }}</span>
              <el-tag v-if="row.is_default" size="small" type="warning" disable-transitions>
                {{ t('models.list.default') }}
              </el-tag>
            </td>
            <td><code>{{ row.model_id }}</code></td>
            <td>{{ row.api_format }}</td>
            <td><span class="masked-key">{{ row.api_key ?? '—' }}</span></td>
            <td>
              <el-tag :type="row.vision_enabled ? 'success' : 'info'" size="small" disable-transitions>
                {{ row.vision_enabled ? t('models.list.visionOn') : t('models.list.visionOff') }}
              </el-tag>
            </td>
            <td>
              <el-switch
                :data-test="`enabled-model-${row.id}`"
                :model-value="row.enabled"
                :disabled="row.is_default || !!actionPending || loading"
                @change="onEnabledChange(row, $event)"
              />
              <div v-if="row.is_default" class="field-hint">{{ t('models.list.defaultEnabledHint') }}</div>
            </td>
            <td>
              <el-button
                :data-test="`default-model-${row.id}`"
                size="small"
                text
                type="primary"
                :disabled="row.is_default || !!actionPending || loading"
                @click="onSetDefault(row)"
              >
                {{ row.is_default ? t('models.list.default') : t('models.list.setDefault') }}
              </el-button>
            </td>
            <td class="row-actions">
              <el-button :data-test="`edit-model-${row.id}`" size="small" text type="primary" :disabled="!!actionPending || loading" @click="openEdit(row)">
                {{ t('common.edit') }}
              </el-button>
              <el-button
                :data-test="`delete-model-${row.id}`"
                size="small"
                text
                type="danger"
                :disabled="actionPending !== '' || loading"
                @click="onDelete(row)"
              >
                {{ t('common.delete') }}
              </el-button>
            </td>
          </tr>
          <tr v-if="models.length === 0 && !loading && hasLoaded">
            <td colspan="8" class="empty-cell">{{ t('models.empty') }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <el-drawer
      v-model="drawerVisible"
      :title="editingId ? t('models.drawer.editTitle') : t('models.drawer.createTitle')"
      size="520px"
      :close-on-click-modal="false"
      :before-close="closeDrawer"
      :show-close="!formLocked"
      :close-on-press-escape="!formLocked"
    >
      <el-form label-width="96px" @submit.prevent>
        <el-form-item :label="t('models.fields.displayName')">
          <el-input v-model="form.displayName" data-test="model-display-name" maxlength="128" :disabled="formLocked" />
        </el-form-item>
        <el-form-item :label="t('models.fields.modelId')" required>
          <el-input v-model="form.modelId" data-test="model-id" maxlength="128" :disabled="formLocked" />
        </el-form-item>
        <el-form-item :label="t('models.fields.protocol')" required>
          <el-select v-model="form.apiFormat" data-test="model-protocol" style="width: 100%" :disabled="formLocked" @change="onProtocolChange">
            <el-option value="openai-chat" label="OpenAI Chat Completions" />
            <el-option value="openai-responses" label="OpenAI Responses" />
            <el-option value="anthropic-messages" label="Anthropic Messages" />
          </el-select>
        </el-form-item>
        <el-form-item :label="t('models.fields.baseUrl')" required>
          <el-input v-model="form.baseUrl" data-test="model-base-url" maxlength="512" :disabled="formLocked" />
        </el-form-item>
        <el-form-item :label="t('models.fields.apiKey')" :required="editingId === null">
          <el-input
            v-model="form.apiKey"
            data-test="model-api-key"
            type="password"
            show-password
            maxlength="512"
            :disabled="formLocked"
            :placeholder="editingKeyMask || t('models.drawer.apiKeyPlaceholder')"
          />
          <div class="field-hint">
            {{ editingId ? t('models.drawer.editKeyHint') : t('models.drawer.createKeyHint') }}
          </div>
        </el-form-item>
        <el-form-item :label="t('models.fields.temperature')">
          <el-input-number v-model="form.temperature" data-test="model-temperature" :min="0" :max="2" :step="0.1" :disabled="formLocked" />
        </el-form-item>
        <el-form-item :label="t('models.fields.vision')">
          <el-switch v-model="form.visionEnabled" data-test="model-vision" :disabled="formLocked" />
        </el-form-item>
        <el-form-item :label="t('models.fields.enabled')">
          <el-switch v-model="form.enabled" data-test="model-enabled" :disabled="formLocked || (!!editingId && models.find((row) => row.id === editingId)?.is_default)" />
        </el-form-item>
      </el-form>

      <el-alert
        v-if="formError"
        data-test="model-form-error"
        class="drawer-alert"
        :title="formError"
        type="error"
        :closable="false"
      />
      <div
        v-if="testMessage"
        data-test="model-test-result"
        class="test-result"
        :class="testSucceeded ? 'success' : 'error'"
        role="status"
      >
        {{ testMessage }}
      </div>
      <p class="section-hint">{{ t('models.drawer.testHint') }}</p>

      <template #footer>
        <el-button data-test="test-model" :loading="testing" :disabled="saving" @click="testModel">
          {{ t('models.drawer.test') }}
        </el-button>
        <el-button :disabled="formLocked" @click="closeDrawer()">{{ t('common.cancel') }}</el-button>
        <el-button data-test="save-model" type="primary" :loading="saving" :disabled="testing" @click="saveModel">
          {{ t('common.save') }}
        </el-button>
      </template>
    </el-drawer>
  </div>
</template>

<style scoped>
.models-page {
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

.action-alert {
  margin-bottom: 12px;
}

.retry-button {
  margin: 0 0 12px;
}

.models-main {
  padding: 12px;
  overflow-x: auto;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.loading-text,
.empty-cell {
  padding: 24px;
  color: #86909c;
  text-align: center;
}

.model-table {
  width: 100%;
  font-size: 13px;
  border-collapse: collapse;
}

.model-table th,
.model-table td {
  padding: 12px 10px;
  text-align: left;
  vertical-align: middle;
  border-bottom: 1px solid #f2f3f5;
}

.model-table th {
  font-weight: 600;
  color: #4e5969;
  white-space: nowrap;
  background: #f7f8fa;
}

.model-name {
  margin-right: 8px;
  font-weight: 600;
}

.masked-key {
  font-family: monospace;
  color: #4e5969;
}

.actions-column {
  min-width: 120px;
}

.row-actions {
  white-space: nowrap;
}

.field-hint,
.section-hint {
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.4;
  color: #86909c;
}

.drawer-alert {
  margin-top: 12px;
}

.test-result {
  padding: 10px 12px;
  margin-top: 12px;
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
</style>
