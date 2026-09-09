import { ConsolePanel } from './ConsolePanel'
import { Globe2, Save } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'

import { Button } from '@/components/ui/button'
import { MessageBar, MessageBarBody, Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'

import { workspaceUpdate } from '@/api/endpoints/workspace'
import type { LegacyWorkspace } from '@/features/console/state/legacyWorkspace'
import { WorkspaceTimeZoneSelect } from '@/features/console/components/WorkspaceTimeZoneSelect'
import { useI18n } from '@/i18n/I18nProvider'
import { normalizeIanaTimeZone } from '@/lib/timeZone'
import { useWorkspace as useWorkspaceContext } from '@/state/WorkspaceContext'

export function WorkspaceTimeZoneSetting({
  workspace
}: {
  workspace: Pick<LegacyWorkspace, 'id' | 'type' | 'timeZone'>
}) {
  const { copy } = useI18n()
  const { refetch: refreshWorkspace } = useWorkspaceContext()
  const activeWorkspaceIdRef = useRef(workspace.id)
  const saveOperationRef = useRef(0)
  const [draft, setDraft] = useState(normalizeIanaTimeZone(workspace.timeZone))
  const [selectionValid, setSelectionValid] = useState(true)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState<{ intent: 'success' | 'error'; text: string } | null>(null)

  useEffect(() => {
    activeWorkspaceIdRef.current = workspace.id
    saveOperationRef.current += 1
    setSaving(false)
    setMessage(null)
    setSelectionValid(true)
  }, [workspace.id])

  useEffect(() => {
    setDraft(normalizeIanaTimeZone(workspace.timeZone))
    setSelectionValid(true)
  }, [workspace.timeZone])

  async function saveTimeZone() {
    if (saving) return
    const next = draft

    setSaving(true)
    setMessage(null)
    const submittedWorkspaceId = workspace.id
    const operationId = ++saveOperationRef.current
    const isCurrentOperation = () =>
      activeWorkspaceIdRef.current === submittedWorkspaceId &&
      saveOperationRef.current === operationId
    try {
      await workspaceUpdate({ workspace_id: workspace.id, timezone: next })
      await refreshWorkspace()
      if (!isCurrentOperation()) return
      setMessage({
        intent: 'success',
        text: copy('Workspace 默认时区已更新。', 'Workspace default time zone updated.')
      })
    } catch (error) {
      if (!isCurrentOperation()) return
      setMessage({
        intent: 'error',
        text:
          error instanceof Error
            ? error.message
            : copy('时区保存失败，请稍后重试。', 'Time zone could not be saved. Try again.')
      })
    } finally {
      if (isCurrentOperation()) setSaving(false)
    }
  }

  return (
    <ConsolePanel style={{ maxWidth: 760 }}>
      <span style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <Globe2 className="h-4 w-4" style={{ color: tokens.colorBrandForeground1 }} />
        <Text size={300} weight="semibold">
          {workspace.type === 'personal'
            ? copy('个人 Workspace 时区', 'Personal workspace time zone')
            : copy('企业 Workspace 时区', 'Enterprise workspace time zone')}
        </Text>
      </span>
      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
        {copy(
          '账单导出、月度消费预算和 80% / 100% 通知都按此 IANA 时区的自然月计算。',
          'Billing exports, monthly spend budgets, and the 80% / 100% notifications all use calendar months in this IANA time zone.'
        )}
      </Text>
      {message ? (
        <MessageBar intent={message.intent}>
          <MessageBarBody>{message.text}</MessageBarBody>
        </MessageBar>
      ) : null}
      <WorkspaceTimeZoneSelect
        value={draft}
        onSelectionValidityChange={setSelectionValid}
        onChange={timeZone => {
          setDraft(timeZone)
          setMessage(null)
        }}
      />
      <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
        <Button
          appearance="primary"
          disabled={
            saving || !selectionValid || draft === normalizeIanaTimeZone(workspace.timeZone)
          }
          icon={<Save className="h-4 w-4" />}
          onClick={() => void saveTimeZone()}>
          {saving ? copy('保存中…', 'Saving…') : copy('保存时区', 'Save time zone')}
        </Button>
      </div>
    </ConsolePanel>
  )
}
