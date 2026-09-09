/// <reference types="vite/client" />

interface ImportMetaEnv {
  readonly VITE_AIRWALLEX_ENV?: 'demo' | 'prod'
  readonly VITE_DEV_API_DELAY_MS?: string
  readonly VITE_DEV_API_DELAY_MATCH?: string
}

declare module '*.svg' {
  const src: string
  export default src
}
