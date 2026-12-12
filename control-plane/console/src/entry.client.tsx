import 'virtual:lyra-console-dev'
import { StrictMode, startTransition } from 'react'
import { hydrateRoot } from 'react-dom/client'
import { HydratedRouter } from 'react-router/dom'
import { NonceContext } from './framework/nonce'
startTransition(() => {
  const nonce = document.querySelector<HTMLScriptElement>('script[nonce]')?.nonce
  hydrateRoot(
    document,
    <StrictMode>
      <NonceContext.Provider value={nonce}>
        <HydratedRouter />
      </NonceContext.Provider>
    </StrictMode>
  )
})
