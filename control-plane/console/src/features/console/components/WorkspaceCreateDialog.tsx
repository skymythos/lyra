import { useRef, useState, type FormEvent } from 'react'

import { workspaceCreate } from '@/api/endpoints/workspace'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/forms'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import { useI18n } from '@/i18n/I18nProvider'
import { useWorkspace } from '@/state/WorkspaceContext'

export function WorkspaceCreateDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { copy } = useI18n()
  const { refreshAndSetActiveWorkspace } = useWorkspace()
  const createdWorkspaceId = useRef<string | null>(null)
  const submissionInFlight = useRef(false)
  const [label, setLabel] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)

  function close() {
    if (submitting) return
    createdWorkspaceId.current = null
    setLabel('')
    setError(null)
    onClose()
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submissionInFlight.current) return
    const workspaceLabel = label.trim()
    if (!workspaceLabel) {
      setError(copy('请输入 Workspace 名称', 'Enter a workspace name'))
      return
    }

    submissionInFlight.current = true
    setSubmitting(true)
    setError(null)
    try {
      if (!createdWorkspaceId.current) {
        const workspace = await workspaceCreate({ label: workspaceLabel, type: 'enterprise' })
        createdWorkspaceId.current = workspace.id
      }
      const activated = await refreshAndSetActiveWorkspace(createdWorkspaceId.current)
      if (!activated)
        throw new Error(copy('无法切换到新 Workspace', 'Could not open the new workspace'))
      createdWorkspaceId.current = null
      setLabel('')
      onClose()
    } catch (createError) {
      setError(
        createError instanceof Error
          ? createError.message
          : copy('创建失败，请重试', 'Creation failed. Try again.')
      )
    } finally {
      submissionInFlight.current = false
      setSubmitting(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(_, data) => !data.open && close()}>
      <DialogSurface style={{ maxWidth: 480 }}>
        <form onSubmit={submit}>
          <DialogBody>
            <DialogTitle>
              {copy('创建 Enterprise Workspace', 'Create Enterprise Workspace')}
            </DialogTitle>
            <DialogContent>
              <Text
                as="p"
                size={200}
                style={{ margin: '0 0 16px', color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '创建后会立即切换到新的企业 Workspace，你的 Personal Workspace 会继续保留。',
                  'After creation, you will switch to the new Enterprise Workspace. Your Personal Workspace remains available.'
                )}
              </Text>
              <Field label={copy('Workspace 名称', 'Workspace name')}>
                <Input
                  autoFocus
                  maxLength={120}
                  placeholder={copy('例如：研发团队', 'For example: Engineering')}
                  value={label}
                  onChange={(_, data) => setLabel(data.value)}
                />
              </Field>
              {error ? (
                <Text as="p" size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                  {error}
                </Text>
              ) : null}
            </DialogContent>
            <DialogActions>
              <Button appearance="secondary" disabled={submitting} type="button" onClick={close}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" disabled={submitting} type="submit">
                {submitting
                  ? copy('创建中…', 'Creating…')
                  : copy('创建 Workspace', 'Create Workspace')}
              </Button>
            </DialogActions>
          </DialogBody>
        </form>
      </DialogSurface>
    </Dialog>
  )
}
