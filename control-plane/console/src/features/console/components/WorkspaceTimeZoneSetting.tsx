import { Globe2, Save } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useMutation } from '@tanstack/react-query'

import { platformSettingsUpdate } from '@/api/endpoints/platform'
import { requestErrorMessage } from '@/api/errors'
import { Button } from '@/components/ui/button'
import { Text } from '@/components/ui/display'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { ConsolePanel } from './ConsolePanel'
import { WorkspaceTimeZoneSelect } from './WorkspaceTimeZoneSelect'
import { useI18n } from '@/i18n/I18nProvider'
import { normalizeIanaTimeZone } from '@/lib/timeZone'
import { usePlatform } from '@/state/PlatformContext'

export function WorkspaceTimeZoneSetting() {
  const { copy, locale } = useI18n()
  const { settings, refetchSettings } = usePlatform()
  const [draft, setDraft] = useState(() => normalizeIanaTimeZone(settings?.timezone))
  useEffect(() => setDraft(normalizeIanaTimeZone(settings?.timezone)), [settings?.timezone])
  const save = useMutation({ mutationFn: () => platformSettingsUpdate({ timezone: draft }), onSuccess: () => refetchSettings() })
  return <ConsolePanel style={{ maxWidth: 760 }}>
    <span style={{ display: 'flex', alignItems: 'center', gap: 8 }}><Globe2 className="h-4 w-4" /><Text size={300} weight="semibold">{copy('实例默认时区', 'Instance default time zone')}</Text></span>
    {save.isError ? <ErrorDialog error={requestErrorMessage(save.error, locale === 'zh' ? 'zh-CN' : 'en-US', copy('时区保存失败，请稍后重试。', 'Time zone could not be saved. Try again later.'))} onClose={() => save.reset()} /> : null}
    <WorkspaceTimeZoneSelect value={draft} onChange={setDraft} />
    <div style={{ display: 'flex', justifyContent: 'flex-end' }}><Button appearance="primary" icon={<Save className="h-4 w-4" />} disabled={save.isPending || draft === normalizeIanaTimeZone(settings?.timezone)} onClick={() => save.mutate()}>{save.isPending ? copy('保存中…', 'Saving…') : copy('保存时区', 'Save time zone')}</Button></div>
  </ConsolePanel>
}
