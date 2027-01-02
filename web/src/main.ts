import { createPinia } from 'pinia'
import { createApp } from 'vue'
import ElementPlus from 'element-plus'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import * as ElementPlusIconsVue from '@element-plus/icons-vue'
import './theme/tokens.css'
import 'element-plus/dist/index.css'

import App from './App.vue'
import { i18n } from './i18n'
import router from './router'
import { useTheme } from './theme/useTheme'
import './style.css'
import './styles/prototype.css'

useTheme()

const app = createApp(App)
for (const [key, component] of Object.entries(ElementPlusIconsVue)) {
  app.component(key, component)
}
app.use(createPinia())
app.use(router)
app.use(i18n)
app.use(ElementPlus, { locale: zhCn })
app.mount('#app')
