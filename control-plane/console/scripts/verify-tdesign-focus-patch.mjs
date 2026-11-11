import { readFileSync } from 'node:fs'

const packageRoot = new URL('../node_modules/tdesign-react/', import.meta.url)
const manifest = JSON.parse(readFileSync(new URL('package.json', packageRoot), 'utf8'))
if (manifest.version !== '1.18.6')
  throw new Error(`Unsupported tdesign-react version: ${manifest.version}`)

for (const variant of ['cjs', 'es', 'lib', 'esm']) {
  const dialog = readFileSync(
    new URL(`${variant}/dialog/hooks/useDialogEsc.js`, packageRoot),
    'utf8'
  )
  const drawer = readFileSync(new URL(`${variant}/drawer/Drawer.js`, packageRoot), 'utf8')
  if (
    /focusTopDialog\(\);/.test(dialog) ||
    !dialog.includes('dialogStack.push(dialog)') ||
    !dialog.includes('dialogStack.splice(index, 1)')
  ) {
    throw new Error(`TDesign Dialog focus patch missing or incompatible: ${variant}`)
  }
  if (
    drawer.includes('_containerRef$current2.call(_containerRef$current)') ||
    !drawer.includes('setAnimationStart(true)') ||
    !drawer.includes('&& onClose) e.stopPropagation();')
  ) {
    throw new Error(`TDesign Drawer focus patch missing or incompatible: ${variant}`)
  }
}
