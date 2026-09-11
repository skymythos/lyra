import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Copy, Eye, EyeOff } from 'lucide-react'

import { ApiError, ErrorCode } from '@/api/errors'
import {
  apikeyModels,
  apikeyPersonal,
  apikeyRecentLogs,
  apikeyReveal,
  apikeySpendLimits
} from '@/api/endpoints/apikey'
import { memberSpendLimits } from '@/api/endpoints/workspace'
import { Button } from '@/components/ui/button'
import { Badge, MessageBar, MessageBarBody, Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import type { SpendLimitPeriod } from '@/api/types'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { Toast } from '@/features/console/components/Toast'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatBrowserDate } from '@/lib/dateTime'
import { formatUsdExact } from '@/lib/formatCurrency'

import { fixedKeyPolicy } from './keyMembersViewModel'

const mono: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
}

function formatSpendLimit(value: string | null, unlimited = false) {
  if (value == null) return unlimited ? '∞' : '—'
  return formatUsdExact(value) ?? value
}

function SpendPeriod({ period }: { period: SpendLimitPeriod }) {
  const { copy } = useI18n()
  return (
    <div>
      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
        {copy(`${period.period_days} 日`, `${period.period_days} days`)}
      </Text>
      <Text size={200} style={mono}>
        {copy('已用 ', 'Used ')}
        {formatSpendLimit(period.spent_usd)}
      </Text>
      <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
        {copy('预留 ', 'Reserved ')}
        {formatSpendLimit(period.reserved_usd)}
      </Text>
      <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
        {copy('剩余 ', 'Remaining ')}
        {formatSpendLimit(period.remaining_usd, true)}
      </Text>
      <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
        {copy('上限 ', 'Limit ')}
        {formatSpendLimit(period.limit_usd, true)}
      </Text>
    </div>
  )
}

export default function PersonalKeyView() {
  const { copy } = useI18n()
  const [toast, setToast] = useState<{
    message: string
    visible: boolean
    tone?: 'success' | 'danger'
  }>({ message: '', visible: false })
  const [secret, setSecret] = useState<string | null>(null)
  const [revealing, setRevealing] = useState(false)
  const query = useQuery({ queryKey: ['apikey/personal'], queryFn: apikeyPersonal })
  const key = query.data?.key
  const limits = useQuery({
    queryKey: ['apikey/spend_limits', 'personal', key?.id],
    queryFn: () => apikeySpendLimits({ apikey_id: key!.id }),
    enabled: Boolean(key)
  })
  const memberLimits = useQuery({
    queryKey: ['member/spend_limits', 'personal', key?.user_id],
    queryFn: () => memberSpendLimits({ user_id: key!.user_id as string }),
    enabled: Boolean(key?.user_id)
  })
  const models = useQuery({
    queryKey: ['apikey/models', 'personal', key?.id],
    queryFn: () => apikeyModels({ key_id: key!.id }),
    enabled: Boolean(key)
  })
  const calls = useQuery({
    queryKey: ['apikey/recent_calls', 'personal', key?.id],
    queryFn: () => apikeyRecentLogs({ key_id: key!.id, scope: 'self', page_size: 5 }),
    enabled: Boolean(key)
  })
  const policy = fixedKeyPolicy(key?.can_reveal, false)

  async function revealOrCopy(copyOnly = false) {
    if (!copyOnly && secret) {
      setSecret(null)
      return
    }
    if (!key || !policy.canReveal || revealing) return
    setRevealing(true)
    try {
      const result = await apikeyReveal({ key_id: key.id })
      if (!result.full_secret) throw new Error('secret unavailable')
      if (copyOnly) {
        const copied = await copyTextToClipboard(result.full_secret)
        if (!copied.ok) throw new Error('clipboard unavailable')
        setToast({
          message: copy('完整密钥已复制。', 'The full key was copied.'),
          visible: true,
          tone: 'success'
        })
      } else {
        setSecret(current => (current ? null : result.full_secret))
      }
    } catch (error) {
      const message =
        error instanceof ApiError && error.code === ErrorCode.PERMISSION_DENIED
          ? copy('只能查看或复制自己的密钥。', 'You can view or copy only your own key.')
          : copy('读取或复制失败，请重试。', 'Could not read or copy the key. Try again.')
      setToast({ message, visible: true, tone: 'danger' })
    } finally {
      setRevealing(false)
    }
  }

  return (
    <>
      <ConsolePageHeader title={copy('API 密钥', 'API Key')} />
      <ConsoleSection>
        {query.isLoading ? (
          <Text>{copy('正在加载密钥…', 'Loading key…')}</Text>
        ) : query.isError || !key ? (
          <MessageBar intent="error">
            <MessageBarBody>
              {copy('个人密钥暂不可用。', 'Your personal key is unavailable.')}
            </MessageBarBody>
          </MessageBar>
        ) : (
          <div className="flex flex-col gap-4">
            <ConsolePanel style={{ maxWidth: 900 }}>
              <div className="flex flex-wrap items-start justify-between gap-4">
                <div>
                  <Text size={400} weight="semibold">
                    {key.name}
                  </Text>
                  <Text className="font-mono" size={200} style={{ display: 'block', marginTop: 6 }}>
                    {secret ?? `${key.request_prefix}••••••••`}
                  </Text>
                </div>
                <Badge appearance="tint" color={key.status === 'active' ? 'success' : 'subtle'}>
                  {key.status === 'active' ? copy('启用', 'Active') : copy('停用', 'Disabled')}
                </Badge>
              </div>
              <Text
                size={200}
                style={{ color: tokens.colorNeutralForeground3, display: 'block', marginTop: 16 }}>
                {copy(
                  '这是你唯一的固定 API Key。你可以查看或复制明文；不能新建、删除、轮换、启停或修改金额额度。',
                  'This is your one fixed API key. You may reveal or copy it; creating, deleting, rotating, changing status and editing limits are unavailable.'
                )}
              </Text>
              <div className="mt-4 flex flex-wrap gap-2">
                <Button
                  appearance="secondary"
                  icon={secret ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                  disabled={!secret && (!policy.canReveal || key.status !== 'active' || revealing)}
                  onClick={() => void revealOrCopy()}>
                  {revealing
                    ? copy('读取中…', 'Loading…')
                    : secret
                      ? copy('隐藏明文', 'Hide key')
                      : copy('查看明文', 'Show key')}
                </Button>
                <Button
                  appearance="primary"
                  icon={<Copy className="h-4 w-4" />}
                  disabled={!policy.canReveal || key.status !== 'active' || revealing}
                  onClick={() => void revealOrCopy(true)}>
                  {copy('复制完整密钥', 'Copy full key')}
                </Button>
              </div>
            </ConsolePanel>
            <ConsolePanel style={{ maxWidth: 900 }}>
              <Text size={300} weight="semibold">
                {copy('Key 固定周期额度', 'Key fixed-period spending status')}
              </Text>
              <Text
                size={200}
                style={{ color: tokens.colorNeutralForeground3, display: 'block', marginTop: 8 }}>
                {copy(
                  '此处只显示 Key 本身的额度。实际调用还会受下方成员额度限制。',
                  'This section shows only the key limit. Actual calls are also limited by the member limit below.'
                )}
              </Text>
              {limits.isLoading ? (
                <Text size={200}>{copy('正在读取 Key 额度…', 'Loading key limits…')}</Text>
              ) : limits.isError || !limits.data ? (
                <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                  {copy('Key 额度暂不可用。', 'Key limits are unavailable.')}
                </Text>
              ) : (
                <div className="mt-3 grid gap-3 sm:grid-cols-3">
                  {limits.data.periods.map(period => (
                    <SpendPeriod key={period.period_days} period={period} />
                  ))}
                </div>
              )}
            </ConsolePanel>
            <ConsolePanel style={{ maxWidth: 900 }}>
              <Text size={300} weight="semibold">
                {copy('成员固定周期额度', 'Member fixed-period spending status')}
              </Text>
              <Text
                size={200}
                style={{ color: tokens.colorNeutralForeground3, display: 'block', marginTop: 8 }}>
                {copy(
                  '实际调用同时受成员额度和 Key 额度限制；Key 显示不限不代表实际不限。',
                  'Actual calls are subject to both member and key limits. An unlimited key does not mean unlimited effective spend.'
                )}
              </Text>
              {memberLimits.isLoading ? (
                <Text size={200}>{copy('正在读取成员额度…', 'Loading member limits…')}</Text>
              ) : memberLimits.isError || !memberLimits.data ? (
                <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                  {copy('成员额度暂不可用。', 'Member limits are unavailable.')}
                </Text>
              ) : (
                <div className="mt-3 grid gap-3 sm:grid-cols-3">
                  {memberLimits.data.periods.map(period => (
                    <SpendPeriod key={period.period_days} period={period} />
                  ))}
                </div>
              )}
            </ConsolePanel>
            <ConsolePanel style={{ maxWidth: 900 }}>
              <Text size={300} weight="semibold">
                {copy('可用模型', 'Available models')}
              </Text>
              {models.isLoading ? (
                <Text size={200}>{copy('正在读取可用模型…', 'Loading available models…')}</Text>
              ) : models.isError ? (
                <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                  {copy('可用模型暂不可用。', 'Available models are unavailable.')}
                </Text>
              ) : models.data?.items.length ? (
                <div className="mt-3 flex flex-wrap gap-2">
                  {models.data.items.map(model => (
                    <Badge
                      key={model.id}
                      appearance="tint"
                      color="brand"
                      title={model.protocols.join(', ')}>
                      <span style={mono}>{model.id}</span>
                    </Badge>
                  ))}
                </div>
              ) : (
                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                  {copy('当前没有可用模型。', 'No models are currently available.')}
                </Text>
              )}
            </ConsolePanel>
            <ConsolePanel style={{ maxWidth: 900 }}>
              <Text size={300} weight="semibold">
                {copy('近期调用', 'Recent calls')}
              </Text>
              {calls.isLoading ? (
                <Text size={200}>{copy('正在读取近期调用…', 'Loading recent calls…')}</Text>
              ) : calls.isError ? (
                <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                  {copy('近期调用暂不可用。', 'Recent calls are unavailable.')}
                </Text>
              ) : calls.data?.items.length ? (
                <div className="mt-3 flex flex-col gap-2">
                  {calls.data.items.map(call => (
                    <div
                      key={call.id}
                      className="flex flex-wrap items-center justify-between gap-2">
                      <Text size={200} style={mono}>
                        {call.model}
                      </Text>
                      <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
                        {formatBrowserDate(call.time)} ·{' '}
                        {call.ok ? copy('成功', 'Succeeded') : copy('失败', 'Failed')}
                      </Text>
                    </div>
                  ))}
                </div>
              ) : (
                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                  {copy('近 7 天没有调用记录。', 'No calls in the last 7 days.')}
                </Text>
              )}
            </ConsolePanel>
          </div>
        )}
      </ConsoleSection>
      <Toast
        message={toast.message}
        visible={toast.visible}
        tone={toast.tone}
        onDismiss={() => setToast(current => ({ ...current, visible: false }))}
      />
    </>
  )
}
