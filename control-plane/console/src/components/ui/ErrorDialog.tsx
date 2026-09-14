import { CircleAlert } from 'lucide-react'

import { useI18n } from '@/i18n/I18nProvider'

import { Button } from './button'
import { Text } from './display'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle
} from './dialog'

/**
 * Centered tips dialog for failed requests and operations. Field-level
 * validation guidance and whole-page load failures stay inline; everything a
 * failed mutation or fetch should surface goes through this dialog so no page
 * keeps its own red banner.
 */
export function ErrorDialog({
  error,
  title,
  onClose
}: {
  /** The message to show; null keeps the dialog closed. */
  error: string | null
  title?: string
  onClose: () => void
}) {
  const { copy } = useI18n()
  return (
    <Dialog
      open={error !== null}
      onOpenChange={(_, data) => {
        if (!data.open) onClose()
      }}>
      <DialogSurface style={{ maxWidth: 440 }}>
        <DialogBody>
          <DialogTitle className="flex items-center gap-2">
            <CircleAlert
              aria-hidden
              className="h-5 w-5 shrink-0 text-ui-destructive"
            />
            {title ?? copy('操作失败', 'Action failed')}
          </DialogTitle>
          <DialogContent>
            <Text as="p" size={300} style={{ margin: 0, wordBreak: 'break-word' }}>
              {error}
            </Text>
          </DialogContent>
          <DialogActions>
            <Button appearance="primary" onClick={onClose}>
              {copy('知道了', 'Got it')}
            </Button>
          </DialogActions>
        </DialogBody>
      </DialogSurface>
    </Dialog>
  )
}
