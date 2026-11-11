import * as React from 'react'
import { createRoot } from 'react-dom/client'
import 'tdesign-react/dist/tdesign.css'
import '../../src/styles/globals.css'
import {
  ModalRoot,
  ModalSurface,
  ModalTrigger,
  ModalClose,
  ModalTitle,
  ModalDescription
} from '../../src/components/ui/tdesign-modal-compat'
import {
  OverlayDrawer,
  Sheet,
  SheetTrigger,
  SheetContent,
  SheetTitle,
  SheetDescription,
  SheetClose
} from '../../src/components/ui/tdesign-dialog-adapter'
import { PortalContainerProvider } from '../../src/components/ui/portal'
import { Popover, PopoverTrigger, PopoverSurface } from '../../src/components/ui/popover'
function Fixture() {
  const [portalContainer, setPortalContainer] = React.useState<HTMLDivElement | null>(null)
  const [cancelFocus, setCancelFocus] = React.useState(false)
  const [submitCount, setSubmitCount] = React.useState(0)
  const [openFocusCount, setOpenFocusCount] = React.useState(0)
  const [closeFocusCount, setCloseFocusCount] = React.useState(0)
  const [focusCount, setFocusCount] = React.useState(0)
  const [outsideCount, setOutsideCount] = React.useState(0)
  const [wideDrawerOpen, setWideDrawerOpen] = React.useState(false)
  const [drawerOpen, setDrawerOpen] = React.useState(false)
  const [controlled, setControlled] = React.useState(false)
  const [modal, setModal] = React.useState(true)
  const [cancelOutside, setCancelOutside] = React.useState(false)
  const [drawer, setDrawer] = React.useState(false)
  return (
    <>
      <label>
        <input type="checkbox" checked={!modal} onChange={e => setModal(!e.target.checked)} />
        Non-modal
      </label>
      <label>
        <input
          type="checkbox"
          checked={cancelOutside}
          onChange={e => setCancelOutside(e.target.checked)}
        />
        Cancel outside
      </label>
      <label>
        <input type="checkbox" checked={drawer} onChange={e => setDrawer(e.target.checked)} />
        Drawer
      </label>
      <div id="custom-portal" ref={setPortalContainer} />
      <PortalContainerProvider container={portalContainer ?? undefined}>
        <ModalRoot>
          <ModalTrigger asChild>
            <button>Custom portal open</button>
          </ModalTrigger>
          <ModalSurface>
            <ModalTitle>Portal modal</ModalTitle>
            <ModalClose asChild>
              <button>Portal close</button>
            </ModalClose>
          </ModalSurface>
        </ModalRoot>
      </PortalContainerProvider>
      <label>
        <input
          type="checkbox"
          checked={cancelFocus}
          onChange={e => setCancelFocus(e.target.checked)}
        />
        Cancel autofocus
      </label>
      <form
        onSubmit={e => {
          e.preventDefault()
          setSubmitCount(n => n + 1)
        }}>
        <ModalRoot>
          <ModalTrigger asChild>
            <button>Form trigger</button>
          </ModalTrigger>
          <ModalSurface>
            <ModalTitle>Form dialog</ModalTitle>
            <ModalClose asChild>
              <button>Form close</button>
            </ModalClose>
          </ModalSurface>
        </ModalRoot>
      </form>
      <output data-testid="submit-count">{submitCount}</output>
      <ModalRoot>
        <ModalTrigger asChild>
          <button>Long dialog open</button>
        </ModalTrigger>
        <ModalSurface style={{ maxWidth: 960 }}>
          <ModalTitle>Long dialog</ModalTitle>
          {Array.from({ length: 30 }, (_, i) => (
            <div key={i} style={{ height: 40, flexShrink: 0 }}>
              Row {i}
            </div>
          ))}
          <ModalClose asChild>
            <button>Long close</button>
          </ModalClose>
        </ModalSurface>
      </ModalRoot>
      <button onClick={() => setWideDrawerOpen(true)}>Wide drawer open</button>
      <OverlayDrawer
        open={wideDrawerOpen}
        onOpenChange={(_, data) => setWideDrawerOpen(data.open)}
        size="large"
        style={{ width: '100%', maxWidth: 680 }}>
        <ModalTitle>Wide drawer</ModalTitle>
        <ModalClose asChild>
          <button>Wide drawer close</button>
        </ModalClose>
      </OverlayDrawer>
      <button onClick={() => setDrawerOpen(true)}>Adapter drawer open</button>
      <OverlayDrawer
        open={drawerOpen}
        onOpenChange={(_, data) => setDrawerOpen(data.open)}
        position="start"
        size="small">
        <ModalTitle>Adapter drawer</ModalTitle>
        <ModalDescription>Drawer description</ModalDescription>
        <ModalClose asChild>
          <button>Adapter drawer close</button>
        </ModalClose>
      </OverlayDrawer>
      <Sheet>
        <SheetTrigger asChild>
          <button>Sheet open</button>
        </SheetTrigger>
        <SheetContent side="bottom">
          <SheetTitle>Bottom sheet</SheetTitle>
          <SheetDescription>Sheet description</SheetDescription>
          <SheetClose asChild>
            <button>Sheet close</button>
          </SheetClose>
        </SheetContent>
      </Sheet>
      <button onClick={() => setControlled(true)}>Controlled open</button>
      <output data-testid="outside-count">{outsideCount}</output>
      <output data-testid="focus-count">{focusCount}</output>
      <output data-testid="focus-lifecycle">
        {openFocusCount}:{closeFocusCount}
      </output>
      <ModalRoot
        open={controlled}
        onOpenChange={(_, data) => setControlled(data.open)}
        modal={modal}>
        <ModalSurface
          onOpenAutoFocus={event => {
            setOpenFocusCount(n => n + 1)
            if (cancelFocus) event.preventDefault()
          }}
          onCloseAutoFocus={() => setCloseFocusCount(n => n + 1)}
          kind={drawer ? 'drawer' : 'dialog'}
          onFocusOutside={e => {
            setFocusCount(n => n + 1)
            if (cancelOutside) e.preventDefault()
          }}
          onPointerDownOutside={e => {
            setOutsideCount(n => n + 1)
            if (cancelOutside) e.preventDefault()
          }}>
          <ModalTitle id="custom-title">Controlled modal</ModalTitle>
          <ModalDescription id="custom-description">Controlled description</ModalDescription>
          <button>First control</button>
          <button onClick={() => setModal(value => !value)}>Toggle modal</button>
          <ModalClose asChild>
            <button>Controlled close</button>
          </ModalClose>
          <Popover>
            <PopoverTrigger>
              <button>Open popup</button>
            </PopoverTrigger>
            <PopoverSurface>
              <button>Popup action</button>
            </PopoverSurface>
          </Popover>
          <ModalRoot>
            <ModalTrigger asChild>
              <button>Open nested</button>
            </ModalTrigger>
            <ModalSurface>
              <ModalTitle>Nested modal</ModalTitle>
              <ModalDescription>Nested description</ModalDescription>
              <ModalClose asChild>
                <button>Nested close</button>
              </ModalClose>
            </ModalSurface>
          </ModalRoot>
        </ModalSurface>
      </ModalRoot>
      <ModalRoot>
        <ModalTrigger asChild>
          <button>Uncontrolled open</button>
        </ModalTrigger>
        <ModalSurface>
          <ModalTitle>Uncontrolled modal</ModalTitle>
          <ModalDescription>Uncontrolled description</ModalDescription>
          <ModalClose asChild>
            <button>Uncontrolled close</button>
          </ModalClose>
        </ModalSurface>
      </ModalRoot>
    </>
  )
}
createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <Fixture />
  </React.StrictMode>
)
