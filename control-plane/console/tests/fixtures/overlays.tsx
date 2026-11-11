import * as React from 'react'
import { createRoot } from 'react-dom/client'
import 'tdesign-react/dist/tdesign.css'
import { getOverlayStack, isInOverlay } from '../../src/components/ui/overlay-stack'
import { Dialog, DialogSurface, DialogTitle } from '../../src/components/ui/dialog'
import {
  Menu,
  MenuDivider,
  MenuItem,
  MenuItemRadio,
  MenuList,
  MenuPopover,
  MenuTrigger
} from '../../src/components/ui/menu'
import { Popover, PopoverSurface, PopoverTrigger } from '../../src/components/ui/popover'
import { Combobox, Dropdown, Option } from '../../src/components/ui/select'
import { Tooltip } from '../../src/components/ui/tooltip'

Object.assign(window, {
  overlayFixture: () => {
    const stack = getOverlayStack(document)
    return {
      count: stack.length,
      nested: stack.length > 1 && stack[1].parentId === stack[0].id,
      containsChild: stack.length > 1 && isInOverlay(document, stack[0].id, stack[1].surface)
    }
  }
})

function Fixture() {
  const [mounted, setMounted] = React.useState(true)
  const [outsideCount, setOutsideCount] = React.useState(0)
  const [dialogOpen, setDialogOpen] = React.useState(false)
  const [query, setQuery] = React.useState('')
  const [selection, setSelection] = React.useState('')
  const [theme, setTheme] = React.useState('light')
  return (
    <>
      <button onClick={() => setMounted(false)}>Unmount</button>
      <button onClick={() => setOutsideCount(count => count + 1)}>
        Outside action {outsideCount}
      </button>
      <Menu
        checkedValues={{ theme: [theme] }}
        onCheckedValueChange={(_, data) => setTheme(data.checkedItems[0])}>
        <MenuTrigger>
          <button>Preferences</button>
        </MenuTrigger>
        <MenuPopover className="fixture-preferences">
          <MenuList>
            <MenuItemRadio name="theme" value="light">
              Light
            </MenuItemRadio>
            <MenuItemRadio name="theme" value="dark">
              Dark
            </MenuItemRadio>
          </MenuList>
        </MenuPopover>
      </Menu>
      {mounted && (
        <Popover>
          <PopoverTrigger>
            <button>Popover</button>
          </PopoverTrigger>
          <PopoverSurface aria-label="Popover content">
            <button onClick={() => setDialogOpen(true)}>Open dialog</button>
            <Menu>
              <MenuTrigger>
                <button>Menu</button>
              </MenuTrigger>
              <MenuPopover className="fixture-account">
                <div>Account header</div>
                <MenuDivider />
                <MenuList>
                  <MenuItem>Action</MenuItem>
                  <MenuItem>Archive</MenuItem>
                </MenuList>
              </MenuPopover>
            </Menu>
            <Dropdown
              aria-label="Dropdown"
              onOptionSelect={(_, data) => setSelection(data.optionValue ?? '')}>
              <Option value="alpha">Alpha</Option>
            </Dropdown>
            <Combobox
              aria-label="Combobox"
              value={query}
              onChange={event => setQuery(event.currentTarget.value)}
              onOptionSelect={(_, data) => setSelection(data.optionValue ?? '')}>
              <Option value="beta">Beta</Option>
            </Combobox>
            <Tooltip content="Tooltip description" showDelay={0} hideDelay={1000}>
              <button>Tooltip</button>
            </Tooltip>
            <output>{selection}</output>
            <Dialog open={dialogOpen} onOpenChange={(_, data) => setDialogOpen(data.open)}>
              <DialogSurface>
                <DialogTitle>Details</DialogTitle>
                <input aria-label="Dialog field" />
              </DialogSurface>
            </Dialog>
          </PopoverSurface>
        </Popover>
      )}
    </>
  )
}

createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <Fixture />
  </React.StrictMode>
)
