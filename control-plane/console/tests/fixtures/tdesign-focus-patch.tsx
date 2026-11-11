import * as React from 'react'
import { createRoot } from 'react-dom/client'
import 'tdesign-react/dist/tdesign.css'
import { Dialog as CjsDialog } from 'tdesign-react/cjs/dialog/index.js'
import { Dialog as EsDialog } from 'tdesign-react/es/dialog/index.js'
import { Drawer as CjsDrawer } from 'tdesign-react/cjs/drawer/index.js'
import { Drawer as EsDrawer } from 'tdesign-react/es/drawer/index.js'

type Component = React.ElementType
function Harness({
  variant,
  Dialog,
  Drawer
}: {
  variant: string
  Dialog: Component
  Drawer: Component
}) {
  const [dialog, setDialog] = React.useState(false)
  const [nested, setNested] = React.useState(false)
  const [nestedDrawer, setNestedDrawer] = React.useState(false)
  const [drawer, setDrawer] = React.useState(false)
  const [disableEscape, setDisableEscape] = React.useState(false)
  const [events, setEvents] = React.useState<string[]>([])
  const log = (event: string) => setEvents(previous => [...previous, event])
  return (
    <section>
      <button onClick={() => setDialog(true)}>Open {variant} dialog</button>
      <button onClick={() => setDrawer(true)}>Open {variant} drawer</button>
      <button onClick={() => setNested(false)}>Close {variant} nested programmatically</button>
      <label><input type="checkbox" aria-label={`${variant} disable escape`} checked={disableEscape} onChange={event => setDisableEscape(event.target.checked)} />Disable escape</label>
      <output data-testid={`${variant}-events`}>{events.join('|')}</output>
      <Dialog
        visible={dialog}
        destroyOnClose={false}
        header={false}
        footer={false}
        closeBtn={false}
        preventScrollThrough={false}
        closeOnEscKeydown={!disableEscape}
        onEscKeydown={() => log('dialog-esc')}
        onBeforeClose={() => log('dialog-before')}
        onClosed={() => log('dialog-closed')}
        onClose={() => {
          setDialog(false)
          log('dialog-close')
        }}>
        <div role="dialog" aria-label={`${variant} dialog`}>
          <button onClick={() => setNested(true)}>Open {variant} nested dialog</button>
          <button onClick={() => setNestedDrawer(true)}>Open {variant} nested drawer</button>
          <input aria-label={`${variant} dialog field`} />
          <Dialog
            visible={nested}
            destroyOnClose={false}
            header={false}
            footer={false}
            closeBtn={false}
            preventScrollThrough={false}
            closeOnEscKeydown
            onBeforeClose={() => log('nested-before')}
            onClosed={() => log('nested-closed')}
            onClose={() => {
              setNested(false)
              log('nested-close')
            }}>
            <div role="dialog" aria-label={`${variant} nested dialog`}>
              <input aria-label={`${variant} nested field`} />
            </div>
          </Dialog>
          <Drawer
            visible={nestedDrawer}
            destroyOnClose={false}
            header={false}
            footer={false}
            closeBtn={false}
            preventScrollThrough={false}
            closeOnEscKeydown={!disableEscape}
            onEscKeydown={() => log('nested-drawer-esc')}
            onBeforeClose={() => log('nested-drawer-before')}
            onClose={() => {
              setNestedDrawer(false)
              log('nested-drawer-close')
            }}>
            <div role="dialog" aria-label={`${variant} nested drawer`}>
              <input aria-label={`${variant} nested drawer field`} />
            </div>
          </Drawer>
        </div>
      </Dialog>
      <Drawer
        visible={drawer}
        destroyOnClose={false}
        header={false}
        footer={false}
        closeBtn={false}
        preventScrollThrough={false}
        closeOnEscKeydown
        onBeforeClose={() => log('drawer-before')}
        onClose={() => {
          setDrawer(false)
          log('drawer-close')
        }}>
        <div role="dialog" aria-label={`${variant} drawer`}>
          <input aria-label={`${variant} drawer field`} />
        </div>
      </Drawer>
    </section>
  )
}
function Fixture() {
  return (
    <>
      <button>Outside sentinel</button>
      <Harness variant="CJS" Dialog={CjsDialog} Drawer={CjsDrawer} />
      <Harness variant="ES" Dialog={EsDialog} Drawer={EsDrawer} />
    </>
  )
}
createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <Fixture />
  </React.StrictMode>
)
