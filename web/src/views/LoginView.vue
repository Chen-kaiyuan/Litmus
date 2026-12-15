<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'

import { useAuthStore, type LoginResult } from '@/stores/auth'

const { t } = useI18n()
const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

const username = ref('')
const password = ref('')
const submitting = ref(false)
const error = ref<Exclude<LoginResult, 'ok'> | null>(null)
// Lark OAuth 登录：可用性后端探测（回调地址+凭据齐备才显示按钮）；
// 点击整页跳转 start 端点（302 授权页），回调由后端 set cookie 后 302 回首页
const larkEnabled = ref(false)
// Lark 回调失败经 /login?lark_error=<kind> 重定向回登录页
const larkErrorKind = typeof route.query.lark_error === 'string' ? route.query.lark_error : ''

onMounted(async () => {
  try {
    const resp = await fetch('/api/v1/auth/lark/config')
    if (resp.ok) {
      larkEnabled.value = (await resp.json() as { enabled: boolean }).enabled
    }
  } catch {
    larkEnabled.value = false
  }
})

function onLarkLogin(): void {
  window.location.href = '/api/v1/auth/lark/start'
}

async function onSubmit(): Promise<void> {
  if (!username.value || !password.value || submitting.value) return
  submitting.value = true
  error.value = null
  const result = await auth.login(username.value, password.value)
  submitting.value = false
  if (result === 'ok') {
    // 路由守卫记录的未登录前目标优先；否则直达项目列表（省去欢迎页中转）
    const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : '/projects'
    await router.push(redirect)
    return
  }
  error.value = result
}
</script>

<template>
  <div class="login-page">
    <el-card class="login-card">
      <h1>{{ t('login.title') }}</h1>
      <form @submit.prevent="onSubmit">
        <div class="form-field">
          <label for="username">{{ t('login.username') }}</label>
          <el-input id="username" v-model="username" autocomplete="username" />
        </div>
        <div class="form-field">
          <label for="password">{{ t('login.password') }}</label>
          <el-input id="password" v-model="password" type="password" show-password autocomplete="current-password" />
        </div>
        <el-button class="login-submit" type="primary" native-type="submit" :loading="submitting">
          {{ t('login.submit') }}
        </el-button>
      </form>
      <template v-if="larkEnabled">
        <el-divider class="lark-divider">{{ t('login.or') }}</el-divider>
        <el-button class="lark-submit" @click="onLarkLogin">
          {{ t('login.lark') }}
        </el-button>
      </template>
      <p v-if="larkErrorKind" class="error" role="alert">
        {{ t(`login.error.${larkErrorKind}`) }}
      </p>
      <p v-if="error" class="error" role="alert">
        {{ error === 'invalid' ? t('login.error.invalid') : t('login.error.network') }}
      </p>
    </el-card>
  </div>
</template>

<style scoped>
.login-page {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: calc(100vh - 48px);
}

.login-card {
  width: 380px;
}

.login-card h1 {
  margin: 0 0 20px;
  font-size: 20px;
  text-align: center;
}

.form-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 16px;
}

.form-field label {
  font-size: 13px;
  color: #4e5969;
}

.login-submit {
  width: 100%;
  margin-top: 8px;
}

.lark-divider {
  margin: 20px 0 12px;
}

.lark-divider :deep(.el-divider__text) {
  font-size: 12px;
  color: #86909c;
}

.lark-submit {
  width: 100%;
}

.error {
  margin: 16px 0 0;
  font-size: 13px;
  color: #f53f3f;
  text-align: center;
}
</style>
