import tailwindcss from '@tailwindcss/vite'
import { reactRouter } from '@react-router/dev/vite'
import { fileURLToPath, URL } from 'node:url'
import { defineConfig, loadEnv } from 'vite'
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '')
  return {
    plugins: [tailwindcss(), reactRouter()],
    server: {
      host: '0.0.0.0',
      proxy: {
        '/api': {
          target: env.VITE_DEV_PLATFORM_PROXY_TARGET || 'http://127.0.0.1:18888',
          changeOrigin: true,
          rewrite: path => path
        }
      }
    },
    resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } }
  }
})
