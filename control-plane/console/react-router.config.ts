import type { Config } from '@react-router/dev/config'
export default {
  appDirectory: 'src',
  ssr: false,
  buildDirectory: 'dist',
  routeDiscovery: { mode: 'initial' }
} satisfies Config
