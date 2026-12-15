import { writeFileSync } from 'node:fs'
import { fileURLToPath, URL } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { defineConfig, type Plugin } from 'vite'

// vite build 会清空 dist（emptyOutDir），构建收尾时重建 go:embed 兜底占位文件，
// 保证未构建前端时 Go 侧（web/embed.go）仍可编译
function keepEmbedPlaceholder(): Plugin {
  return {
    name: 'keep-embed-placeholder',
    closeBundle() {
      writeFileSync(
        'dist/.placeholder',
        '此目录由前端构建填充（make build / cd web && npm run build）。\n占位文件保证未构建前端时 go:embed 仍可编译。\n',
      )
    },
  }
}

// https://vite.dev/config/
export default defineConfig({
  plugins: [vue(), keepEmbedPlaceholder()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    proxy: {
      // 开发模式：前端请求 /api 转发到本地后端（make dev-backend，默认 :8080）
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: true,
      },
    },
  },
})
