import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import path from 'node:path'
export default defineConfig({
  plugins: [
    {
      name: 'console-fixture',
      enforce: 'pre',
      resolveId(source, importer) {
        if (importer && /\/(SupplyView|RoutingView|ApiKeysView)\.tsx$/.test(importer)) {
          if (source.endsWith('/state/PlatformContext')) return '\0fixture-platform'
          if (source.endsWith('/state/platformConsoleState')) return '\0fixture-console'
        }
      },
      load(id) {
        if (id === '\0fixture-platform')
          return 'export function usePlatform(){return {isAdmin:true}}'
        if (id === '\0fixture-console')
          return `export * from '/src/features/console/state/platformConsoleState.ts'; export function useConsoleState(){return {sessionKey:'fixture',ready:false,platform:{apiKeys:[],members:[]},permissions:{role:'admin',canManageWorkspace:true,canCreateApiKeys:true,canViewTeamUsage:true,scope:'all'},saveRoutingRule:async()=>{},deleteRoutingRule:async()=>{},setRoutingRuleStatus:async()=>{},createApiKey:async()=>{},setApiKeyStatus:async()=>{},deleteApiKey:async()=>{},updateApiKeyLimits:async()=>{}}}`
      },
      transform(code, id) {
        if (!process.env.DECISION_REAL_FIXTURE && id.endsWith('/supplyMockData.ts')) {
          let fixture = code.replace(
            'export const USE_SUPPLY_MOCK = false',
            'export const USE_SUPPLY_MOCK = true'
          )
          if (process.env.LEGACY_FLAT_FIXTURE) {
            fixture = fixture.replace("cache_write_pricing_contract: offer.cache_write_pricing_contract ?? '', ", '')
            fixture = fixture.replace('  await delay(300)\n  const existing = input.id ? findModel(input.id) : undefined', '  ;(window as any).__lastModelInput = input\n  await delay(300)\n  const existing = input.id ? findModel(input.id) : undefined')
          }
          if (process.env.LEGACY_TTL_FIXTURE) {
            for (const ttl of ['5m', '1h', '30m', '12h']) {
              fixture = fixture.replace(`    employee_cache_write_${ttl}_price: model.employee_cache_write_${ttl}_price ?? null,\n`, '')
              fixture = fixture.replace(`cache_write_${ttl}_price: offer.cache_write_${ttl}_price ?? null, `, '')
            }
            fixture = fixture.replace('  await delay(300)\n  const existing = input.id ? findModel(input.id) : undefined', '  ;(window as any).__lastModelInput = input\n  await delay(300)\n  const existing = input.id ? findModel(input.id) : undefined')
          }
          return fixture
        }
      }
    },
    tailwindcss(),
    react()
  ],
  resolve: { alias: { '@': path.resolve('src') } }
})
