import * as React from 'react'
import { createRoot } from 'react-dom/client'
import { createPortal } from 'react-dom'
import { registerOverlay, registerOverlayBranch } from '../../src/components/ui/overlay-stack'
import { registerModalEscape } from '../../src/components/ui/modal-escape'
import { openModalScope, type ModalScopeHandle } from '../../src/components/ui/modal-scope'

Object.assign(window, { openModalScope, registerOverlay, registerOverlayBranch, registerModalEscape })
document.body.style.setProperty('overflow', 'scroll', 'important')

function Branch({ owner }: { owner: symbol }) {
  const ref = React.useRef<HTMLDivElement>(null)
  React.useLayoutEffect(() => registerOverlayBranch(document, owner, ref.current!), [owner])
  return createPortal(
    <div ref={ref}>
      <button>Portal action</button>
    </div>,
    document.getElementById('branch')!
  )
}

function Scope({
  label,
  onClose,
  children,
  cancelOpen = false,
  cancelClose = false
}: {
  label: string
  onClose: () => void
  children?: React.ReactNode
  cancelOpen?: boolean
  cancelClose?: boolean
}) {
  const ref = React.useRef<HTMLDivElement>(null)
  const scope = React.useRef<ModalScopeHandle | null>(null)
  const [owner] = React.useState(() => Symbol(label))
  const [branch, setBranch] = React.useState(false)
  React.useLayoutEffect(() => {
    const removeOverlay = registerOverlay(document, { id: owner, surface: ref.current! })
    const handle = openModalScope({
      surface: ref.current!,
      overlayId: owner,
      onOpenAutoFocus: event => {
        if (cancelOpen) event.preventDefault()
      },
      onCloseAutoFocus: event => {
        if (cancelClose) event.preventDefault()
      }
    })
    scope.current = handle
    return () => {
      handle.close()
      removeOverlay()
      scope.current = null
    }
  }, [cancelOpen, cancelClose, owner])
  return createPortal(
    <div ref={ref} role="dialog" aria-label={label} tabIndex={-1}>
      <button>First {label}</button>
      <button onClick={() => setBranch(value => !value)}>
        {branch ? 'Remove' : 'Add'} branch {label}
      </button>
      <button onClick={onClose}>Close {label}</button>
      {children}
      {branch && <Branch owner={owner} />}
    </div>,
    document.getElementById('portal')!
  )
}

function App() {
  const [parent, setParent] = React.useState(false)
  const [child, setChild] = React.useState(false)
  const [cancelOpen, setCancelOpen] = React.useState(false)
  const [cancelClose, setCancelClose] = React.useState(false)
  return (
    <>
      <button
        onClick={() => {
          setCancelOpen(false)
          setCancelClose(false)
          setParent(true)
        }}>
        Open parent
      </button>
      <button
        onClick={() => {
          setCancelOpen(true)
          setParent(true)
        }}>
        Open without autofocus
      </button>
      <button
        onClick={() => {
          setCancelClose(true)
          setParent(true)
        }}>
        Open without restore
      </button>
      {parent && (
        <Scope
          label="Parent"
          cancelOpen={cancelOpen}
          cancelClose={cancelClose}
          onClose={() => setParent(false)}>
          <button onClick={() => setChild(true)}>Open child</button>
          {child && <Scope label="Child" onClose={() => setChild(false)} />}
        </Scope>
      )}
    </>
  )
}

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>
)
