import * as React from 'react'
import { createRoot } from 'react-dom/client'
import { Dialog as TDialog } from 'tdesign-react/cjs/dialog/index.js'
import { Drawer as TDrawer } from 'tdesign-react/cjs/drawer/index.js'
import 'tdesign-react/dist/tdesign.css'
import { OverlayOwnerProvider, registerOverlay, useOverlayOwner } from '../../src/components/ui/overlay-stack'
import { openModalScope } from '../../src/components/ui/modal-scope'
import { registerModalEscape } from '../../src/components/ui/modal-escape'
import * as Radix from '@radix-ui/react-dialog'
import { Popover, PopoverTrigger, PopoverSurface } from '../../src/components/ui/popover'

function Surface({ children, close, modal = true, cancel = false }: {children: React.ReactNode; close: () => void; modal?: boolean; cancel?: boolean}) {
  const ref = React.useRef<HTMLDivElement>(null)
  const [id] = React.useState(() => Symbol('fixture-modal'))
  const parentId = useOverlayOwner()
  React.useEffect(() => {
    const surface = ref.current!
    const remove = registerOverlay(document, {id, parentId, surface})
    const scope = modal ? openModalScope({surface, overlayId: id, onOpenAutoFocus: event => { if (cancel) event.preventDefault() }}) : undefined
    const unescape = registerModalEscape(document, id, close)
    return () => { unescape(); scope?.close(); remove() }
  }, [id, parentId, modal, cancel, close])
  return <OverlayOwnerProvider id={id}><div ref={ref} role="dialog" aria-label="Fixture surface" tabIndex={-1}>{children}</div></OverlayOwnerProvider>
}
function Fixture() {
  const [outsideCount, setOutsideCount] = React.useState(0)
  const [visible, setVisible] = React.useState(false)
  const [drawer, setDrawer] = React.useState(false)
  const [modal, setModal] = React.useState(true)
  const [cancel, setCancel] = React.useState(false)
  const close = React.useCallback(() => setVisible(false), [])
  const Wrapper = drawer ? TDrawer : TDialog
  return <>
    <Radix.Root><Radix.Trigger>Open Radix</Radix.Trigger><Radix.Portal><Radix.Overlay /><Radix.Content aria-label="Radix surface" onOpenAutoFocus={e => e.preventDefault()}><Radix.Title>Radix</Radix.Title><button>Radix first</button></Radix.Content></Radix.Portal></Radix.Root>
    <button onClick={() => setVisible(true)}>Open</button>
    <button onClick={() => setOutsideCount(n => n + 1)}>Outside {outsideCount}</button>
    <label><input type="checkbox" checked={drawer} onChange={e => setDrawer(e.target.checked)} />Drawer</label>
    <label><input type="checkbox" checked={!modal} onChange={e => setModal(!e.target.checked)} />Non-modal</label>
    <label><input type="checkbox" checked={cancel} onChange={e => setCancel(e.target.checked)} />Cancel autofocus</label>
    <Wrapper {...(!drawer ? { mode: modal ? 'modal' : 'modeless' } : {})} visible={visible} destroyOnClose header={false} footer={false} closeBtn={false} preventScrollThrough={false} closeOnEscKeydown={false} closeOnOverlayClick={false} showOverlay={modal}>
      <Surface close={close} modal={modal} cancel={cancel}>
        <button>First modal</button>
        <Popover><PopoverTrigger><button>Open popup</button></PopoverTrigger><PopoverSurface aria-label="Popup"><button>Popup action</button></PopoverSurface></Popover>
      </Surface>
    </Wrapper>
  </>
}
createRoot(document.getElementById('root')!).render(<React.StrictMode><Fixture /></React.StrictMode>)
