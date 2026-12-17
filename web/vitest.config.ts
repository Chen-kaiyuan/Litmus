import { fileURLToPath, URL } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vitest/config'

// 单测配置：与 vite.config.ts 共用 @ 别名；组件测试在 happy-dom 环境运行。
// 用例与源码同目录放置（src/**/*.spec.ts），会被 vue-tsc -b 一并做类型检查。
export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  test: {
    environment: 'happy-dom',
    include: ['src/**/*.{spec,test}.ts'],
  },
})
