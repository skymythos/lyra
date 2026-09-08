import { createContext, useContext, type ReactNode } from 'react'

const PortalContainerContext = createContext<HTMLElement | undefined>(undefined)

/** Isolated mount points such as Scalar navigation explicitly provide an overlay container; ordinary pages use document.body. */
export function PortalContainerProvider({
  container,
  children
}: {
  container: HTMLElement | undefined
  children: ReactNode
}) {
  return (
    <PortalContainerContext.Provider value={container}>{children}</PortalContainerContext.Provider>
  )
}
export function usePortalContainer() {
  return useContext(PortalContainerContext)
}
