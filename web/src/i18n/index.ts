import { createI18n } from 'vue-i18n'

import zhCN from '@/locales/zh-CN.json'

// 一期仅提供中文；文案外置于 locales/，后续补英文只需新增文件并注册
export const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  fallbackLocale: 'zh-CN',
  messages: {
    'zh-CN': zhCN,
  },
})
