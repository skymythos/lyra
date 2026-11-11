import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import path from 'node:path'
export default defineConfig({
  plugins: [
    {
      name: 'profile-compat-fixture',
      enforce: 'pre',
      resolveId(source, importer) {
        if (
          (source === '@/components/ui/dialog' || source.endsWith('/components/ui/dialog')) &&
          importer?.endsWith('/ProfileView.tsx')
        )
          return path.resolve('src/components/ui/tdesign-dialog-adapter.tsx')
        if (
          (source === '@/state/AuthContext' || source.endsWith('/state/AuthContext')) &&
          importer?.endsWith('/ProfileView.tsx')
        )
          return '\0fixture-auth'
      },
      load(id) {
        if (id === '\0fixture-auth')
          return 'export function useAuth(){return {user:{name:"Fixture User",email:"fixture@example.test"}}}'
      }
    },
    tailwindcss(),
    react()
  ],
  resolve: { alias: { '@': path.resolve('src') } }
})
