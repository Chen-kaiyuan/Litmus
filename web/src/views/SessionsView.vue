<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'

import { deleteSession, errorMessage, listSessions } from '@/api/litmus'
import type { SessionInfo } from '@/api/types'
import { formatDateTime } from '@/utils/format'

// 会话管理页（仅全局管理员，路由入口由左侧导航 is_admin 控制）：在线登录会话列表
// （登录时间倒序，is_current 标记请求者当前会话）+ 踢下线（删除服务端 session，对应用户
// 登录态立即失效需重新登录）。当前会话行不渲染踢下线入口——后端 409 保护，退出请走
// 「退出登录」。会话 ID 为 token 的 SHA-256，界面不接触 token 明文。
const { t } = useI18n()

const sessions = ref<SessionInfo[]>([])
const loading = ref(false)

onMounted(() => void fetchSessions())

async function fetchSessions(): Promise<void> {
  loading.value = true
  try {
    sessions.value = await listSessions()
  } catch (err) {
    // 非管理员 403 等后端文案直接透出
    ElMessage.error(errorMessage(err))
  } finally {
    loading.value = false
  }
}

/** 剩余有效天数（不足一天按 1 天计，已过期为 0）——过期时间列的辅助文案 */
function remainingDays(expiresAt: string): number {
  const ms = new Date(expiresAt).getTime() - Date.now()
  return ms <= 0 ? 0 : Math.ceil(ms / 86400000)
}

function onKick(row: SessionInfo): void {
  ElMessageBox.confirm(t('sessions.kickConfirm'), t('common.confirm'), {
    type: 'warning',
    confirmButtonText: t('sessions.kick'),
    cancelButtonText: t('common.cancel'),
  })
    .then(async () => {
      try {
        await deleteSession(row.id)
        ElMessage.success(t('sessions.kicked'))
        await fetchSessions()
      } catch (err) {
        // 404（他处已踢）等后端文案直接透出
        ElMessage.error(errorMessage(err))
      }
    })
    .catch(() => {})
}
</script>

<template>
  <div class="sessions-page">
    <div class="page-head">
      <div>
        <h1>{{ t('sessions.title') }}</h1>
        <p class="subtitle">{{ t('sessions.subtitle') }}</p>
      </div>
      <el-button :loading="loading" @click="() => void fetchSessions()">{{ t('sessions.refresh') }}</el-button>
    </div>

    <section class="sessions-main">
      <el-empty v-if="!loading && sessions.length === 0" :description="t('sessions.empty')" />
      <el-table v-else :data="sessions" v-loading="loading">
        <el-table-column prop="username" :label="t('sessions.fields.username')" min-width="160" show-overflow-tooltip />
        <el-table-column prop="display_name" :label="t('sessions.fields.displayName')" min-width="160" show-overflow-tooltip />
        <el-table-column :label="t('sessions.fields.createdAt')" width="180">
          <template #default="{ row }">{{ formatDateTime((row as SessionInfo).created_at) }}</template>
        </el-table-column>
        <el-table-column :label="t('sessions.fields.expiresAt')" width="200">
          <template #default="{ row }">
            <div>{{ formatDateTime((row as SessionInfo).expires_at) }}</div>
            <div class="expire-hint">{{ t('sessions.remainingDays', { n: remainingDays((row as SessionInfo).expires_at) }) }}</div>
          </template>
        </el-table-column>
        <el-table-column :label="t('sessions.fields.current')" width="100" align="center">
          <template #default="{ row }">
            <el-tag v-if="(row as SessionInfo).is_current" size="small" type="success" disable-transitions>
              {{ t('sessions.currentTag') }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column width="110">
          <template #default="{ row }">
            <el-button
              v-if="!(row as SessionInfo).is_current"
              size="small"
              text
              type="danger"
              @click="onKick(row as SessionInfo)"
            >
              {{ t('sessions.kick') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </section>
  </div>
</template>

<style scoped>
.sessions-page {
  max-width: 960px;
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

.sessions-main {
  padding: 12px;
  background: #fff;
  border: 1px solid #e5e6eb;
  border-radius: 6px;
}

.expire-hint {
  font-size: 12px;
  color: #86909c;
}
</style>
