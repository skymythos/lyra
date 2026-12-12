/// <reference types="vite/client" />

declare module 'virtual:lyra-console-dev'

declare module '*.svg' {
  const src: string
  export default src
}
