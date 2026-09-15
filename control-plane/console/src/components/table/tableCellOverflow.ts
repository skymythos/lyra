// Overflowing table cells receive a native `title` with their full text so the
// complete content stays reachable after CSS truncates it with an ellipsis.
// Titles are auto-managed only while the content overflows; titles provided by
// the caller are left untouched. Overflow detection considers the cell itself
// and every descendant so clipped inline spans still surface a title.

export interface TableCellOverflowSyncOptions {
  includeAriaLabel?: boolean
  includeTabindex?: boolean
}

const TITLE_FLAG = 'autoOverflowTitle'
const ARIA_LABEL_FLAG = 'autoOverflowLabel'
const TABINDEX_FLAG = 'autoOverflowTabindex'

function readOverflowingText(cell: HTMLTableCellElement): string {
  const candidates = [cell, ...Array.from(cell.querySelectorAll<HTMLElement>('*'))]
  const isOverflowing = candidates.some(node => node.scrollWidth > node.clientWidth + 1)
  if (!isOverflowing) return ''
  return cell.innerText.trim().replace(/\s+/g, ' ')
}

export function syncTableCellOverflow(
  cell: HTMLTableCellElement,
  options?: TableCellOverflowSyncOptions
) {
  const fullText = readOverflowingText(cell)
  if (!fullText) {
    if (cell.dataset[TITLE_FLAG] === 'true') {
      cell.removeAttribute('title')
      delete cell.dataset[TITLE_FLAG]
    }
    if (options?.includeAriaLabel && cell.dataset[ARIA_LABEL_FLAG] === 'true') {
      cell.removeAttribute('aria-label')
      delete cell.dataset[ARIA_LABEL_FLAG]
    }
    if (options?.includeTabindex && cell.dataset[TABINDEX_FLAG] === 'true') {
      cell.removeAttribute('tabindex')
      delete cell.dataset[TABINDEX_FLAG]
    }
    return
  }

  if (!cell.hasAttribute('title')) {
    cell.title = fullText
    cell.dataset[TITLE_FLAG] = 'true'
  }
  if (options?.includeAriaLabel) {
    cell.setAttribute('aria-label', fullText)
    cell.dataset[ARIA_LABEL_FLAG] = 'true'
  }
  if (
    options?.includeTabindex &&
    !cell.querySelector('button, a, input, select, textarea, [tabindex]')
  ) {
    cell.tabIndex = 0
    cell.dataset[TABINDEX_FLAG] = 'true'
  }
}

export function syncTableCellOverflowWithin(
  root: ParentNode,
  options?: TableCellOverflowSyncOptions
) {
  root
    .querySelectorAll<HTMLTableCellElement>('th, td')
    .forEach(cell => syncTableCellOverflow(cell, options))
}

export function handleTableCellMouseOver(
  event: Pick<MouseEvent, 'target' | 'currentTarget'>,
  options?: TableCellOverflowSyncOptions
) {
  const target = event.target
  if (!(target instanceof Element)) return
  const cell = target.closest<HTMLTableCellElement>('th, td')
  if (!cell || !(event.currentTarget instanceof Node) || !event.currentTarget.contains(cell)) {
    return
  }
  syncTableCellOverflow(cell, options)
}

export function installTableOverflowTitleSync(
  container: HTMLElement,
  options?: TableCellOverflowSyncOptions
): () => void {
  const sync = () => syncTableCellOverflowWithin(container, options)
  sync()
  const observer = new ResizeObserver(sync)
  observer.observe(container)
  const onMouseOver = (event: Event) => handleTableCellMouseOver(event as MouseEvent, options)
  container.addEventListener('mouseover', onMouseOver)
  return () => {
    observer.disconnect()
    container.removeEventListener('mouseover', onMouseOver)
  }
}
