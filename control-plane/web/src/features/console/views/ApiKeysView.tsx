import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import {
  Check,
  Copy,
  Eye,
  EyeOff,
  KeyRound,
  MoreHorizontal,
  Pencil,
  Plus,
  Power,
  Trash2,
  X
} from 'lucide-react'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'

import {
  Badge,
  Card,
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableHeaderCell,
  TableRow,
  Text
} from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle,
  OverlayDrawer
} from '@/components/ui/dialog'
import {
  Menu,
  MenuDivider,
  MenuItem,
  MenuList,
  MenuPopover,
  MenuTrigger
} from '@/components/ui/menu'
import { Dropdown, Option } from '@/components/ui/select'
import { Field, Input } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'

import { apikeyGet, apikeyList, apikeyReveal, apikeySpendLimits } from '@/api/endpoints/console'
import { memberSpendLimits } from '@/api/endpoints/workspace'
import { ApiError, ErrorCode } from '@/api/errors'
import type { SpendLimitPeriod, TokenTrendPreset } from '@/api/types'
import {
  ConsoleDrawerSkeleton,
  ConsoleTableSkeleton
} from '@/features/console/components/ConsoleLoadingSkeleton'
import { DateTimeRangePicker } from '@/features/console/components/DateTimeRangePicker'
import { resolveDateTimeRangePreset } from '@/features/console/components/dateTimeRange'
import { QueryFilterBar, type QueryFilterTag } from '@/features/console/components/QueryFilterBar'
import { TokenTrendPanel } from '@/features/console/components/TokenTrendPanel'
import { DataTableViewport } from '@/components/table/DataTable'
import {
  dataTableClassName,
  viewportFillingDataTableStyle,
  viewportFillingTableCardStyle,
  viewportFillingTablePageStyle
} from '@/components/table/dataTableStyles'
import { TablePager } from '@/features/console/components/TablePager'
import { Toast } from '@/features/console/components/Toast'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { toLegacyKey } from '@/features/console/state/apiKeyAdapter'
import type {
  LegacyApiKey as ApiKeyRecord,
  LegacyKeyLimits as KeyLimits,
  LegacyMember
} from '@/features/console/state/legacyWorkspace'
import { useWorkspace } from '@/features/console/state/legacyWorkspace'
import {
  readEnumQueryParam,
  readQueryParam,
  replaceManagedQueryParams
} from '@/features/console/state/queryFilterUrl'
import { useUrlFilterState } from '@/features/console/state/useUrlFilterState'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatBrowserDate } from '@/lib/dateTime'
import { formatUsd, formatUsdExact } from '@/lib/formatCurrency'
import { canRevealAPIKeySecret } from '@/lib/apiKeySecretAccess'
import { DEFAULT_MONITORING_TIME_RANGE } from '@/lib/monitoringRefresh'

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: tokens.fontFamilyMonospace
}

const USD_SPEND_FORMATTER = new Intl.NumberFormat('en-US', {
  style: 'currency',
  currency: 'USD',
  minimumFractionDigits: 2,
  maximumFractionDigits: 8
})

function formatUsdSpend(value: number): string {
  return USD_SPEND_FORMATTER.format(value)
}

interface LimitsForm {
  dayLimit: string
  d7Limit: string
  d30Limit: string
}

function initialLimitsForm(limits?: KeyLimits | null): LimitsForm {
  return {
    dayLimit: limits?.dayLimitUsd?.toString() ?? '',
    d7Limit: limits?.d7LimitUsd?.toString() ?? '',
    d30Limit: limits?.d30LimitUsd?.toString() ?? ''
  }
}

type LimitFormField = keyof LimitsForm

interface NewKeyForm extends LimitsForm {
  name: string
  memberId: string
  ownerKind: 'member' | 'workspace'
  touchedLimits: Record<LimitFormField, boolean>
}

const defaultNewKeyLimits: LimitsForm = {
  dayLimit: '0',
  d7Limit: '0',
  d30Limit: '0'
}

const assignedNewKeyLimits: Record<LimitFormField, boolean> = {
  dayLimit: true,
  d7Limit: true,
  d30Limit: true
}

function parseUsd(value: string): number | 'invalid' | undefined {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  const n = Number(trimmed)
  if (!Number.isFinite(n) || n < 0) return 'invalid'
  return n
}

function LimitInput({
  label,
  hint,
  value,
  onChange
}: {
  label: string
  hint?: string
  value: string
  onChange: (v: string) => void
}) {
  return (
    <Field label={label} hint={hint}>
      <Input
        contentBefore={
          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
            $
          </Text>
        }
        inputMode="decimal"
        placeholder="0"
        value={value}
        style={{ ...mono, width: '100%', minWidth: 0 }}
        onChange={(_, data) => onChange(data.value)}
      />
    </Field>
  )
}

function CreateKeyDialog({
  open,
  onClose,
  onCreate,
  members,
  requiresMemberAssignment
}: {
  open: boolean
  onClose: () => void
  onCreate: (form: NewKeyForm) => Promise<{ fullSecret?: string; name: string } | null>
  members: LegacyMember[]
  requiresMemberAssignment: boolean
}) {
  const { copy } = useI18n()
  const [form, setForm] = useState<NewKeyForm>(() => ({
    name: '',
    memberId: '',
    ownerKind: requiresMemberAssignment ? 'member' : 'workspace',
    ...defaultNewKeyLimits,
    touchedLimits: assignedNewKeyLimits
  }))
  const [error, setError] = useState<string | null>(null)
  const [created, setCreated] = useState<{ fullSecret?: string; name: string } | null>(null)
  const [copiedSecret, setCopiedSecret] = useState(false)

  if (!open) return null

  function close() {
    setForm({
      name: '',
      memberId: '',
      ownerKind: requiresMemberAssignment ? 'member' : 'workspace',
      ...defaultNewKeyLimits,
      touchedLimits: assignedNewKeyLimits
    })
    setCreated(null)
    setCopiedSecret(false)
    setError(null)
    onClose()
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!form.name.trim()) {
      setError(copy('请填写密钥名称', 'Key name is required'))
      return
    }
    if (requiresMemberAssignment && form.ownerKind === 'member' && !form.memberId) {
      setError(copy('请选择要分配密钥的成员', 'Select the member who will receive this key'))
      return
    }
    for (const [field, label] of [
      ['dayLimit', copy('日', 'daily')],
      ['d7Limit', copy('7 日', '7-day')],
      ['d30Limit', copy('30 日', '30-day')]
    ] as const) {
      const parsed = parseUsd(form[field])
      if (parsed === 'invalid') {
        setError(copy(`${label}限额需要是非负数`, `${label} limit must be non-negative`))
        return
      }
    }
    setError(null)
    try {
      const result = await onCreate(form)
      if (result) {
        setCreated(result)
      }
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e)
      setError(copy(`创建失败：${msg}`, `Create failed: ${msg}`))
    }
  }

  async function handleCopySecret() {
    if (!created?.fullSecret) return
    const result = await copyTextToClipboard(created.fullSecret)
    if (result.ok) {
      setCopiedSecret(true)
      window.setTimeout(() => setCopiedSecret(false), 1800)
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(_, data) => {
        if (!data.open) close()
      }}>
      <DialogSurface style={{ maxWidth: 560 }}>
        {created ? (
          <DialogBody>
            <DialogTitle>
              {requiresMemberAssignment
                ? copy('API Key 已分配', 'API key assigned')
                : copy('密钥已创建', 'Key created')}
            </DialogTitle>
            <DialogContent>
              <Text as="p" size={200} style={{ margin: 0, color: tokens.colorNeutralForeground3 }}>
                {requiresMemberAssignment
                  ? copy(
                      'API Key 已安全分配。只有所属成员可以查看和复制完整密钥；管理员和经理仍可管理状态与配额。',
                      'The API key is assigned securely. Only its member can view or copy the full key; admins and managers can still manage status and quotas.'
                    )
                  : copy(
                      '完整密钥已保存，可随时在列表直接复制，或从「更多」打开详情查看。',
                      'The full secret is saved. Copy it directly from the list, or open details from More to view it.'
                    )}
              </Text>
              <div className="api-key-created-fields">
                <Card appearance="outline" className="api-key-created-name">
                  <Text
                    className="locale-uppercase"
                    size={100}
                    weight="semibold"
                    style={{
                      letterSpacing: '0.16em',
                      textTransform: 'uppercase',
                      color: tokens.colorNeutralForeground3
                    }}>
                    {copy('名称', 'Name')}
                  </Text>
                  <Text as="p" size={300} weight="semibold" style={{ margin: 0 }}>
                    {created.name}
                  </Text>
                </Card>
                {!requiresMemberAssignment && created.fullSecret ? (
                  <Card appearance="outline" className="api-key-created-secret">
                    <Text
                      className="locale-uppercase"
                      size={100}
                      weight="semibold"
                      style={{
                        letterSpacing: '0.16em',
                        textTransform: 'uppercase',
                        color: tokens.colorNeutralForeground3
                      }}>
                      {copy('完整密钥', 'Full key')}
                    </Text>
                    <Text
                      as="p"
                      size={200}
                      style={{
                        ...mono,
                        margin: '10px 0 0',
                        lineHeight: 1.65,
                        wordBreak: 'break-all',
                        color: tokens.colorNeutralForeground1
                      }}>
                      {created.fullSecret}
                    </Text>
                    <div className="api-key-created-secret-actions">
                      <Button
                        appearance="secondary"
                        type="button"
                        icon={
                          copiedSecret ? (
                            <Check className="h-3.5 w-3.5" />
                          ) : (
                            <Copy className="h-3.5 w-3.5" />
                          )
                        }
                        onClick={handleCopySecret}
                        aria-live="polite">
                        {copiedSecret ? copy('已复制', 'Copied') : copy('复制密钥', 'Copy secret')}
                      </Button>
                    </div>
                  </Card>
                ) : null}
              </div>
            </DialogContent>
            <DialogActions>
              <Button appearance="primary" onClick={close}>
                {copy('完成', 'Done')}
              </Button>
            </DialogActions>
          </DialogBody>
        ) : (
          <form onSubmit={handleSubmit}>
            <DialogBody>
              <DialogTitle>
                {requiresMemberAssignment
                  ? copy('分配 API Key', 'Assign API key')
                  : copy('新建 API Key', 'Create API key')}
              </DialogTitle>
              <DialogContent>
                <Text
                  as="p"
                  size={200}
                  style={{ margin: '0 0 16px', color: tokens.colorNeutralForeground3 }}>
                  {copy(
                    '新 Key 默认不分配额度。留空仅用于管理员显式设置无限额度。',
                    'New keys default to no allocated limit. Blank is only for an administrator to set an explicit unlimited limit.'
                  )}
                </Text>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
                  <Field label={copy('密钥名称', 'Key name')}>
                    <Input
                      autoComplete="off"
                      autoFocus
                      placeholder="production-agent"
                      value={form.name}
                      onChange={(_, data) => setForm(prev => ({ ...prev, name: data.value }))}
                    />
                  </Field>
                  {requiresMemberAssignment ? (
                    <Field label={copy('归属', 'Ownership')}>
                      <Dropdown
                        selectedOptions={[form.ownerKind]}
                        value={
                          form.ownerKind === 'member'
                            ? copy('成员个人 Key', 'Member key')
                            : copy('工作区 service Key', 'Workspace service key')
                        }
                        onOptionSelect={(_, data) =>
                          setForm(prev => ({
                            ...prev,
                            ownerKind: data.optionValue === 'workspace' ? 'workspace' : 'member',
                            memberId: data.optionValue === 'workspace' ? '' : prev.memberId
                          }))
                        }>
                        <Option value="member">{copy('成员个人 Key', 'Member key')}</Option>
                        <Option value="workspace">
                          {copy('工作区 service Key', 'Workspace service key')}
                        </Option>
                      </Dropdown>
                    </Field>
                  ) : null}
                  {requiresMemberAssignment && form.ownerKind === 'member' ? (
                    <Field
                      label={copy('分配给', 'Assign to')}
                      hint={copy(
                        '密钥归属于所选成员，成员可在自己的 API Key 页面查看和使用。',
                        'The selected member owns the key and can view and use it from their API Keys page.'
                      )}>
                      <Dropdown
                        placeholder={copy('选择已激活成员', 'Select an active member')}
                        selectedOptions={form.memberId ? [form.memberId] : []}
                        value={members.find(member => member.id === form.memberId)?.name ?? ''}
                        onOptionSelect={(_, data) =>
                          setForm(prev => ({ ...prev, memberId: String(data.optionValue ?? '') }))
                        }>
                        {members.map(member => (
                          <Option
                            key={member.id}
                            text={`${member.name} · ${member.email}`}
                            value={member.id}>
                            {member.name} · {member.email} · {member.role.toUpperCase()}
                          </Option>
                        ))}
                      </Dropdown>
                    </Field>
                  ) : null}
                  <div
                    style={{
                      display: 'grid',
                      gap: 12,
                      gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))'
                    }}>
                    <LimitInput
                      label={copy('日限额', 'Daily limit')}
                      value={form.dayLimit}
                      onChange={v =>
                        setForm(prev => ({
                          ...prev,
                          dayLimit: v,
                          touchedLimits: { ...prev.touchedLimits, dayLimit: true }
                        }))
                      }
                    />
                    <LimitInput
                      label={copy('7 日限额', '7-day limit')}
                      value={form.d7Limit}
                      onChange={v =>
                        setForm(prev => ({
                          ...prev,
                          d7Limit: v,
                          touchedLimits: { ...prev.touchedLimits, d7Limit: true }
                        }))
                      }
                    />
                    <LimitInput
                      label={copy('30 日限额', '30-day limit')}
                      value={form.d30Limit}
                      onChange={v =>
                        setForm(prev => ({
                          ...prev,
                          d30Limit: v,
                          touchedLimits: { ...prev.touchedLimits, d30Limit: true }
                        }))
                      }
                    />
                  </div>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy(
                      '周期从首次生效时间开始固定分段。任一档留空表示无限；任一档超限时调用会返回 402，直到该固定周期重置。',
                      'Periods are fixed from the initial anchor. Leave any bucket blank for unlimited; exceeding a bucket returns 402 until that fixed period resets.'
                    )}
                  </Text>
                  {error ? (
                    <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                      {error}
                    </Text>
                  ) : null}
                </div>
              </DialogContent>
              <DialogActions>
                <Button appearance="secondary" type="button" onClick={close}>
                  {copy('取消', 'Cancel')}
                </Button>
                <Button appearance="primary" type="submit" icon={<Plus className="h-4 w-4" />}>
                  {requiresMemberAssignment ? copy('分配', 'Assign') : copy('创建', 'Create')}
                </Button>
              </DialogActions>
            </DialogBody>
          </form>
        )}
      </DialogSurface>
    </Dialog>
  )
}

function DeleteKeyDialog({
  keyRecord,
  onClose,
  onDelete
}: {
  keyRecord: ApiKeyRecord | null
  onClose: () => void
  onDelete: (keyId: string) => Promise<void>
}) {
  const { copy } = useI18n()
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  if (!keyRecord) return null
  const selectedKey = keyRecord

  function close() {
    if (submitting) return
    setError(null)
    onClose()
  }

  async function confirmDelete() {
    setSubmitting(true)
    setError(null)
    try {
      await onDelete(selectedKey.id)
      onClose()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(_, data) => {
        if (!data.open) close()
      }}>
      <DialogSurface style={{ maxWidth: 460 }}>
        <DialogBody>
          <DialogTitle>{copy('删除 API Key', 'Delete API key')}</DialogTitle>
          <DialogContent>
            <Text as="p" size={300} style={{ margin: 0 }}>
              {copy(
                `确定删除「${selectedKey.name}」吗？删除后立即失效，名称将在 30 天后才可复用。`,
                `Delete “${selectedKey.name}”? It stops working immediately, and its name can be reused after 30 days.`
              )}
            </Text>
            {error ? (
              <Text
                as="p"
                size={200}
                style={{ margin: '12px 0 0', color: tokens.colorPaletteRedForeground1 }}>
                {copy(`删除失败：${error}`, `Delete failed: ${error}`)}
              </Text>
            ) : null}
          </DialogContent>
          <DialogActions>
            <Button appearance="secondary" disabled={submitting} onClick={close}>
              {copy('取消', 'Cancel')}
            </Button>
            <Button
              appearance="primary"
              aria-label={copy(`删除 ${selectedKey.name}`, `Delete ${selectedKey.name}`)}
              disabled={submitting}
              icon={<Trash2 className="h-4 w-4" />}
              onClick={confirmDelete}>
              {submitting ? copy('删除中…', 'Deleting…') : copy('删除', 'Delete')}
            </Button>
          </DialogActions>
        </DialogBody>
      </DialogSurface>
    </Dialog>
  )
}

function EditLimitsDialog({
  keyRecord,
  onClose,
  onSave
}: {
  keyRecord: ApiKeyRecord | null
  onClose: () => void
  onSave: (limits: KeyLimits) => Promise<void>
}) {
  const { copy } = useI18n()
  const [form, setForm] = useState<LimitsForm>(() => initialLimitsForm(keyRecord))
  const [error, setError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)

  if (!keyRecord) return null

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const parsed: KeyLimits = {}
    for (const [field, target, label] of [
      ['dayLimit', 'dayLimitUsd', copy('日', 'daily')],
      ['d7Limit', 'd7LimitUsd', copy('7 日', '7-day')],
      ['d30Limit', 'd30LimitUsd', copy('30 日', '30-day')]
    ] as const) {
      const val = parseUsd(form[field])
      if (val === 'invalid') {
        setError(copy(`${label}限额需要是非负数`, `${label} limit must be non-negative`))
        return
      }
      parsed[target] = val
    }
    setError(null)
    setSubmitting(true)
    try {
      await onSave(parsed)
    } catch (saveError) {
      setError(
        saveError instanceof Error
          ? saveError.message
          : copy('保存失败，请重试', 'Failed to save — try again')
      )
      setSubmitting(false)
    }
  }

  return (
    <Dialog
      open={keyRecord != null}
      onOpenChange={(_, data) => {
        if (!data.open) onClose()
      }}>
      <DialogSurface style={{ maxWidth: 560 }}>
        <form onSubmit={handleSubmit}>
          <DialogBody>
            <DialogTitle>{copy('编辑 API Key 配额', 'Edit API key quotas')}</DialogTitle>
            <DialogContent>
              <Text
                as="p"
                size={200}
                style={{
                  display: 'block',
                  margin: '0 0 16px',
                  color: tokens.colorNeutralForeground3
                }}>
                <span style={mono}>{keyRecord.name}</span>
                {' · '}
                {copy(
                  '周期从首次生效时间开始固定分段。留空表示无限，0 禁止正费用请求。',
                  'Periods are fixed from the initial anchor. Blank is unlimited; 0 blocks positive-cost requests.'
                )}
              </Text>
              <Text
                as="h3"
                size={300}
                weight="semibold"
                style={{ display: 'block', margin: '0 0 10px' }}>
                {copy('消费额度', 'Spending limits')}
              </Text>
              <div
                style={{
                  display: 'grid',
                  gap: 12,
                  gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))'
                }}>
                <LimitInput
                  hint={copy('当前 ', 'Now ') + formatUsd(keyRecord.daySpendUsd)}
                  label={copy('日限额', 'Daily limit')}
                  value={form.dayLimit}
                  onChange={v => setForm(prev => ({ ...prev, dayLimit: v }))}
                />
                <LimitInput
                  hint={copy('当前 ', 'Now ') + formatUsd(keyRecord.d7SpendUsd)}
                  label={copy('7 日限额', '7-day limit')}
                  value={form.d7Limit}
                  onChange={v => setForm(prev => ({ ...prev, d7Limit: v }))}
                />
                <LimitInput
                  hint={copy('当前 ', 'Now ') + formatUsd(keyRecord.d30SpendUsd)}
                  label={copy('30 日限额', '30-day limit')}
                  value={form.d30Limit}
                  onChange={v => setForm(prev => ({ ...prev, d30Limit: v }))}
                />
              </div>
              {error ? (
                <Text
                  size={200}
                  style={{
                    display: 'block',
                    marginTop: 12,
                    color: tokens.colorPaletteRedForeground1
                  }}>
                  {error}
                </Text>
              ) : null}
            </DialogContent>
            <DialogActions>
              <Button appearance="secondary" type="button" disabled={submitting} onClick={onClose}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={submitting}>
                {submitting ? copy('保存中…', 'Saving…') : copy('保存', 'Save')}
              </Button>
            </DialogActions>
          </DialogBody>
        </form>
      </DialogSurface>
    </Dialog>
  )
}

function SpendLimitCell({ spend, limit }: { spend: number; limit?: number }) {
  const { copy } = useI18n()
  const over = limit != null && spend >= limit
  return (
    <Text
      size={300}
      style={{
        ...mono,
        display: 'block',
        textAlign: 'right',
        whiteSpace: 'nowrap',
        color: over ? tokens.colorPaletteRedForeground1 : tokens.colorNeutralForeground1
      }}>
      {formatUsdSpend(spend)}
      <span
        title={limit == null ? copy('不限', 'No cap') : undefined}
        style={{ color: tokens.colorNeutralForeground4 }}>
        {' / '}
        {limit != null ? formatUsdSpend(limit) : '∞'}
      </span>
    </Text>
  )
}

function SpendPeriodHeader({ zh, en }: { zh: string; en: string }) {
  const { copy } = useI18n()
  return (
    <div
      style={{
        display: 'flex',
        width: '100%',
        flexDirection: 'column',
        alignItems: 'flex-end',
        lineHeight: 1.15
      }}>
      <span>{copy(zh, en)}</span>
      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
        {copy('固定周期 · 详情', 'fixed period · details')}
      </Text>
    </div>
  )
}

function formatSpendLimitAmount(value: string | null, unlimited = false): string {
  if (value == null) return unlimited ? '∞' : '—'
  return formatUsdExact(value) ?? value
}

function FixedPeriodLimitItem({ period }: { period: SpendLimitPeriod }) {
  const { copy } = useI18n()
  return (
    <div className="api-key-detail-limit-item">
      <Text
        className="locale-uppercase"
        size={100}
        weight="semibold"
        style={{
          letterSpacing: '0.14em',
          textTransform: 'uppercase',
          color: tokens.colorNeutralForeground3
        }}>
        {copy(`${period.period_days} 天`, `${period.period_days} days`)}
      </Text>
      <Text size={100} style={{ color: tokens.colorNeutralForeground4 }}>
        {copy('固定周期', 'Fixed period')}
      </Text>
      <Text size={300} weight="semibold" style={mono}>
        {copy('已用 ', 'Used ')}
        {formatSpendLimitAmount(period.spent_usd)}
      </Text>
      <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
        {copy('预留 ', 'Reserved ')}
        {formatSpendLimitAmount(period.reserved_usd)}
      </Text>
      <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
        {copy('剩余 ', 'Remaining ')}
        {formatSpendLimitAmount(period.remaining_usd, true)}
      </Text>
      <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
        {copy('上限 ', 'Limit ')}
        {formatSpendLimitAmount(period.limit_usd, true)}
      </Text>
      <Text size={100} style={{ color: tokens.colorNeutralForeground4 }}>
        {copy('重置 ', 'Resets ')}
        {period.resets_at ? formatBrowserDate(period.resets_at) : '—'}
      </Text>
    </div>
  )
}

type KeyStatusFilter = 'all' | 'active' | 'disabled'

interface ApiKeyFilterState {
  query: string
  status: KeyStatusFilter
}

function apiKeyFiltersFromSearchParams(params: URLSearchParams): ApiKeyFilterState {
  return {
    query: readQueryParam(params, 'q'),
    status: readEnumQueryParam(params, 'status', ['all', 'active', 'disabled'], 'all')
  }
}

function DetailRow({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="api-key-detail-row">
      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
        {label}
      </Text>
      <span style={{ textAlign: 'right' }}>{value}</span>
    </div>
  )
}

// KeyDetailDrawer fetches masked metadata only. Plaintext is requested only
// from explicit reveal/copy actions and lives only in ephemeral component
// state until the user hides it, switches keys, or closes the drawer.
function KeyDetailDrawer({
  workspaceId,
  workspaceType,
  keyId,
  onClose
}: {
  workspaceId: string
  workspaceType: 'personal' | 'enterprise'
  keyId: string | null
  onClose: () => void
}) {
  const { copy } = useI18n()
  const [copied, setCopied] = useState(false)
  const [isCopying, setIsCopying] = useState(false)
  const [isRevealing, setIsRevealing] = useState(false)
  const [revealedSecret, setRevealedSecret] = useState<string | null>(null)
  const [copyError, setCopyError] = useState<string | null>(null)
  const [tokenTrendRange, setTokenTrendRange] = useState<TokenTrendPreset>(
    DEFAULT_MONITORING_TIME_RANGE
  )
  const drawerContentRef = useRef<HTMLDivElement>(null)
  const revealGenerationRef = useRef(0)

  const { data, isLoading, isError, error } = useQuery({
    queryKey: ['apikey/get', workspaceId, keyId],
    queryFn: () => apikeyGet({ workspace_id: workspaceId, key_id: keyId as string }),
    enabled: Boolean(keyId)
  })
  const spendLimitsQuery = useQuery({
    queryKey: ['apikey/spend_limits', workspaceId, keyId],
    queryFn: () => apikeySpendLimits({ workspace_id: workspaceId, apikey_id: keyId as string }),
    enabled: Boolean(keyId)
  })
  const key = data?.key
  const memberSpendLimitsQuery = useQuery({
    queryKey: ['member/spend_limits', workspaceId, key?.member_id],
    queryFn: () =>
      memberSpendLimits({ workspace_id: workspaceId, member_id: key?.member_id as string }),
    enabled: Boolean(key?.member_id)
  })
  const canRevealSecret = canRevealAPIKeySecret(workspaceType, key?.can_reveal)

  useEffect(() => {
    revealGenerationRef.current += 1
    setCopied(false)
    setRevealedSecret(null)
    setCopyError(null)
    setTokenTrendRange(DEFAULT_MONITORING_TIME_RANGE)
  }, [keyId])

  function closeDrawer() {
    revealGenerationRef.current += 1
    setRevealedSecret(null)
    setCopied(false)
    setCopyError(null)
    onClose()
  }

  async function handleReveal() {
    if (!keyId || isRevealing) return
    if (revealedSecret) {
      setRevealedSecret(null)
      setCopied(false)
      return
    }
    setIsRevealing(true)
    setCopyError(null)
    const revealGeneration = ++revealGenerationRef.current
    try {
      const revealed = await apikeyReveal({ workspace_id: workspaceId, key_id: keyId })
      if (!revealed.full_secret) throw new Error('secret unavailable')
      if (revealGeneration !== revealGenerationRef.current) return
      setRevealedSecret(revealed.full_secret)
    } catch (error) {
      if (revealGeneration !== revealGenerationRef.current) return
      setCopyError(
        error instanceof ApiError && error.code === ErrorCode.PERMISSION_DENIED
          ? copy(
              '只有所属成员可以查看完整密钥。',
              'Only the assigned member can view the full key.'
            )
          : error instanceof ApiError && error.code === ErrorCode.API_KEY_REQUIRED
            ? copy(
                '这把密钥无法恢复原文，请先轮换。',
                'This key cannot be recovered. Rotate it first.'
              )
            : copy('无法查看密钥，请重试。', 'Could not reveal the key — try again.')
      )
    } finally {
      setIsRevealing(false)
    }
  }

  async function handleCopy() {
    if (!keyId || isCopying) return
    setIsCopying(true)
    setCopyError(null)
    try {
      const secret =
        revealedSecret ??
        (await apikeyReveal({ workspace_id: workspaceId, key_id: keyId })).full_secret
      if (!secret) throw new Error('secret unavailable')
      const result = await copyTextToClipboard(secret)
      if (!result.ok) throw new Error('clipboard unavailable')
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1600)
    } catch (error) {
      setCopyError(
        error instanceof ApiError && error.code === ErrorCode.PERMISSION_DENIED
          ? copy(
              '只有所属成员可以复制完整密钥。',
              'Only the assigned member can copy the full key.'
            )
          : error instanceof ApiError && error.code === ErrorCode.API_KEY_REQUIRED
            ? copy(
                '这把密钥无法恢复原文，请先轮换后再复制。',
                'This key cannot be recovered. Rotate it before copying.'
              )
            : copy('复制失败，请重试。', 'Copy failed — try again.')
      )
    } finally {
      setIsCopying(false)
    }
  }

  return (
    <OverlayDrawer
      position="end"
      open={Boolean(keyId)}
      aria-label={copy('密钥详情', 'Key detail')}
      onOpenChange={(_, d) => {
        if (!d.open) closeDrawer()
      }}
      style={{ width: 'min(720px, 100vw)', borderRadius: 0 }}>
      <div ref={drawerContentRef} className="api-key-detail-drawer">
        <div className="api-key-detail-header">
          <div className="api-key-detail-heading-copy">
            <Text size={100} weight="semibold" style={{ color: tokens.colorNeutralForeground3 }}>
              {copy('API 密钥', 'API key')}
            </Text>
            <Text size={500} weight="semibold">
              {key?.name ?? copy('密钥详情', 'Key detail')}
            </Text>
          </div>
          <Button
            appearance="subtle"
            icon={<X className="h-4 w-4" />}
            onClick={closeDrawer}
            aria-label={copy('关闭密钥详情', 'Close key detail')}
          />
        </div>

        {isLoading && !data ? (
          <ConsoleDrawerSkeleton label={copy('正在加载 API Key 详情', 'Loading API key details')} />
        ) : isError || !key ? (
          <Text size={300} style={{ color: tokens.colorPaletteRedForeground1, lineHeight: 1.5 }}>
            {error instanceof ApiError && error.code === ErrorCode.PERMISSION_DENIED
              ? copy(
                  '你没有权限查看这把密钥。仅所有者、管理员或经理可查看其他成员的密钥。',
                  'You do not have permission to view this key. Only the owner, an admin, or a manager can view other members’ keys.'
                )
              : copy('加载失败，请重试。', 'Failed to load — try again.')}
          </Text>
        ) : (
          <>
            {canRevealSecret ? (
              <Card appearance="outline" className="api-key-detail-secret">
                <div className="api-key-detail-secret-heading">
                  <div>
                    <Text size={300} weight="semibold" style={{ display: 'block' }}>
                      {copy('完整密钥', 'Full key')}
                    </Text>
                    <Text
                      as="p"
                      size={200}
                      style={{ margin: '3px 0 0', color: tokens.colorNeutralForeground3 }}>
                      {revealedSecret
                        ? copy(
                            '明文仅保留到关闭或隐藏。',
                            'Plaintext is kept only until you hide or close it.'
                          )
                        : copy(
                            '点击查看明文，或直接复制。',
                            'Show the plaintext or copy it directly.'
                          )}
                    </Text>
                  </div>
                  <Badge
                    appearance="tint"
                    color={key.status === 'active' ? 'success' : 'informative'}>
                    {key.status === 'active' ? copy('启用', 'Active') : copy('停用', 'Disabled')}
                  </Badge>
                </div>
                <Input
                  aria-label={copy('API Key 明文', 'API key plaintext')}
                  readOnly
                  value={revealedSecret ?? key.request_prefix}
                  style={{ width: '100%' }}
                  input={{
                    style: {
                      ...mono,
                      fontSize: tokens.fontSizeBase300,
                      letterSpacing: '0.01em'
                    },
                    onFocus: event => {
                      if (revealedSecret) event.currentTarget.select()
                    }
                  }}
                />
                <div className="api-key-detail-secret-actions">
                  <Button
                    appearance="secondary"
                    disabled={isRevealing || key.status !== 'active'}
                    icon={
                      revealedSecret ? (
                        <EyeOff className="h-3.5 w-3.5" />
                      ) : (
                        <Eye className="h-3.5 w-3.5" />
                      )
                    }
                    onClick={() => void handleReveal()}>
                    {isRevealing
                      ? copy('正在读取…', 'Loading…')
                      : revealedSecret
                        ? copy('隐藏明文', 'Hide key')
                        : copy('查看明文', 'Show key')}
                  </Button>
                  <Button
                    appearance="primary"
                    disabled={isCopying || key.status !== 'active'}
                    icon={
                      copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />
                    }
                    onClick={() => void handleCopy()}
                    aria-live="polite">
                    {isCopying
                      ? copy('正在复制…', 'Copying…')
                      : copied
                        ? copy('已复制', 'Copied')
                        : copy('复制密钥', 'Copy key')}
                  </Button>
                </div>
                {copyError ? (
                  <Text
                    role="alert"
                    size={200}
                    style={{ color: tokens.colorPaletteRedForeground1, lineHeight: 1.5 }}>
                    {copyError}
                  </Text>
                ) : null}
              </Card>
            ) : (
              <Card appearance="outline" className="api-key-detail-secret">
                <div className="api-key-detail-secret-heading">
                  <div>
                    <Text size={300} weight="semibold" style={{ display: 'block' }}>
                      {copy('完整密钥仅所属成员可见', 'The full key is visible only to its member')}
                    </Text>
                    <Text
                      as="p"
                      size={200}
                      style={{ margin: '3px 0 0', color: tokens.colorNeutralForeground3 }}>
                      {copy(
                        '管理员和经理可以管理状态、配额与归属，但只能查看或复制分配给自己的完整密钥。',
                        'Admins and managers can manage status, quotas and assignment, but can reveal or copy only keys assigned to themselves.'
                      )}
                    </Text>
                  </div>
                  <Badge
                    appearance="tint"
                    color={key.status === 'active' ? 'success' : 'informative'}>
                    {key.status === 'active' ? copy('启用', 'Active') : copy('停用', 'Disabled')}
                  </Badge>
                </div>
                <Input
                  aria-label={copy('API Key 脱敏值', 'Masked API key')}
                  readOnly
                  value={key.request_prefix}
                  style={{ width: '100%' }}
                  input={{ style: mono }}
                />
              </Card>
            )}

            <div className="api-key-detail-metadata">
              <DetailRow
                label={copy('归属', 'Owner')}
                value={<Text>{key.owner_name || '—'}</Text>}
              />
              <DetailRow label={copy('用途', 'Use')} value={<Text>{key.use || '—'}</Text>} />
              <DetailRow
                label={copy('创建时间', 'Created')}
                value={
                  <Text size={200} style={mono}>
                    {formatBrowserDate(key.created_at)}
                  </Text>
                }
              />
            </div>

            <section
              className="api-key-detail-limits"
              aria-labelledby="api-key-token-trend-heading">
              <div className="api-key-detail-limits-heading">
                <div className="api-key-detail-limits-copy">
                  <Text id="api-key-token-trend-heading" size={300} weight="semibold">
                    {copy('Token 趋势', 'Token trend')}
                  </Text>
                  <Text
                    size={200}
                    style={{ color: tokens.colorNeutralForeground3, lineHeight: 1.5 }}>
                    {copy(
                      '仅展示这把 API Key 在所选时间范围内的可用观测。',
                      'Shows available observations for this API key in the selected time range.'
                    )}
                  </Text>
                </div>
                <DateTimeRangePicker
                  allowCustom={false}
                  maxDurationDays={30}
                  presets={['1h', '1d', '7d', '30d']}
                  value={resolveDateTimeRangePreset(tokenTrendRange)}
                  onChange={value => {
                    if (value.preset !== 'custom') setTokenTrendRange(value.preset)
                  }}
                />
              </div>
              <TokenTrendPanel
                apiKeyId={key.id}
                scopeLabel={key.name}
                range={tokenTrendRange}
                workspaceId={workspaceId}
              />
            </section>

            <section className="api-key-detail-limits" aria-labelledby="api-key-limit-heading">
              <div className="api-key-detail-limits-heading">
                <div className="api-key-detail-limits-copy">
                  <Text id="api-key-limit-heading" size={300} weight="semibold">
                    {copy('固定周期消费状态', 'Fixed-period spending status')}
                  </Text>
                  <Text
                    size={200}
                    style={{ color: tokens.colorNeutralForeground3, lineHeight: 1.5 }}>
                    {copy(
                      '周期从额度首次生效时间开始固定分段；此处显示服务端实时返回的已用、预留、剩余和重置时间。',
                      'Periods are fixed from the initial limit anchor. This view shows server-returned used, reserved, remaining, and reset times.'
                    )}
                  </Text>
                  {spendLimitsQuery.data?.limits_anchor ? (
                    <Text size={100} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
                      {copy('额度生效 ', 'Anchor ')}
                      {formatBrowserDate(spendLimitsQuery.data.limits_anchor)}
                    </Text>
                  ) : null}
                </div>
              </div>
              {spendLimitsQuery.isLoading ? (
                <Text size={200}>
                  {copy('正在读取固定周期状态…', 'Loading fixed-period status…')}
                </Text>
              ) : spendLimitsQuery.isError || !spendLimitsQuery.data ? (
                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                  {copy('固定周期状态暂不可用。', 'Fixed-period status is unavailable.')}
                </Text>
              ) : (
                <div className="api-key-detail-limit-grid">
                  {spendLimitsQuery.data.periods.map(period => (
                    <FixedPeriodLimitItem key={period.period_days} period={period} />
                  ))}
                </div>
              )}
            </section>
            {key.member_id ? (
              <section className="api-key-detail-limits" aria-labelledby="member-limit-heading">
                <div className="api-key-detail-limits-heading">
                  <div className="api-key-detail-limits-copy">
                    <Text id="member-limit-heading" size={300} weight="semibold">
                      {copy('成员固定周期额度', 'Member fixed-period spending status')}
                    </Text>
                    <Text
                      size={200}
                      style={{ color: tokens.colorNeutralForeground3, lineHeight: 1.5 }}>
                      {copy(
                        '此个人 Key 同时受成员额度和 Key 额度限制。',
                        'This personal key is subject to both member and key limits.'
                      )}
                    </Text>
                    {memberSpendLimitsQuery.data?.limits_anchor ? (
                      <Text size={100} style={{ ...mono, color: tokens.colorNeutralForeground3 }}>
                        {copy('额度生效 ', 'Anchor ')}
                        {formatBrowserDate(memberSpendLimitsQuery.data.limits_anchor)}
                      </Text>
                    ) : null}
                  </div>
                </div>
                {memberSpendLimitsQuery.isLoading ? (
                  <Text size={200}>{copy('正在读取成员额度…', 'Loading member limits…')}</Text>
                ) : memberSpendLimitsQuery.isError || !memberSpendLimitsQuery.data ? (
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy('成员额度暂不可用。', 'Member limits are unavailable.')}
                  </Text>
                ) : (
                  <div className="api-key-detail-limit-grid">
                    {memberSpendLimitsQuery.data.periods.map(period => (
                      <FixedPeriodLimitItem key={period.period_days} period={period} />
                    ))}
                  </div>
                )}
              </section>
            ) : null}
          </>
        )}
      </div>
    </OverlayDrawer>
  )
}

export default function ApiKeysView() {
  const { copy } = useI18n()
  const {
    workspace,
    permissions,
    createApiKey,
    setApiKeyStatus,
    deleteApiKey,
    updateApiKeyLimits
  } = useWorkspace({ loadApiKeys: false })
  const canAllocateLimits = permissions.role === 'admin' || permissions.role === 'owner'
  const {
    applied: appliedFilters,
    draft: draftFilters,
    setDraft: setDraftFilters,
    setSearchParams
  } = useUrlFilterState(apiKeyFiltersFromSearchParams)
  const [createOpen, setCreateOpen] = useState(false)
  const [editing, setEditing] = useState<ApiKeyRecord | null>(null)
  const [deleting, setDeleting] = useState<ApiKeyRecord | null>(null)
  const [detailKeyId, setDetailKeyId] = useState<string | null>(null)
  const [copyingKeyId, setCopyingKeyId] = useState<string | null>(null)
  const [copiedKeyId, setCopiedKeyId] = useState<string | null>(null)
  const copyResetTimeoutRef = useRef<number | null>(null)
  const [toast, setToast] = useState<{
    message: string
    visible: boolean
    tone?: 'success' | 'info' | 'danger'
  }>({
    message: '',
    visible: false
  })
  const query = draftFilters.query
  const statusFilter = draftFilters.status
  const appliedQuery = appliedFilters.query
  const appliedStatusFilter = appliedFilters.status
  const [pageState, setPageState] = useState({ workspaceId: workspace.id, page: 1 })
  const [pageSize, setPageSize] = useState(20)
  const page = pageState.workspaceId === workspace.id ? pageState.page : 1
  const keysQuery = useQuery({
    queryKey: [
      'apikey/list',
      workspace.id,
      permissions.scope,
      appliedQuery,
      appliedStatusFilter,
      page,
      pageSize
    ],
    queryFn: () =>
      apikeyList({
        workspace_id: workspace.id,
        q: appliedQuery || undefined,
        status: appliedStatusFilter,
        page,
        page_size: pageSize
      }).then(result => ({ ...result, items: result.items.map(toLegacyKey) })),
    enabled: Boolean(workspace.id)
  })
  const pagedKeys = keysQuery.data?.items ?? []
  const assignableMembers = (workspace.members ?? []).filter(member => member.status === 'active')

  useEffect(
    () => () => {
      if (copyResetTimeoutRef.current != null) {
        window.clearTimeout(copyResetTimeoutRef.current)
      }
    },
    []
  )

  function applyApiKeyFilters(nextQuery = query, nextStatus = statusFilter) {
    const normalizedQuery = nextQuery.trim()
    setDraftFilters({ query: nextQuery, status: nextStatus })
    setPageState({ workspaceId: workspace.id, page: 1 })
    setSearchParams(
      current =>
        replaceManagedQueryParams(current, { q: normalizedQuery, status: nextStatus }, ['all']),
      { replace: true }
    )
  }

  async function handleCopyKeyIdentity(key: ApiKeyRecord) {
    const payload = JSON.stringify({ name: key.name, id: key.id }, null, 2)
    const result = await copyTextToClipboard(payload)
    setToast({
      message: result.ok
        ? copy(`${key.name} 的名称和 ID 已复制`, `${key.name} name and ID copied`)
        : copy('复制失败，请重试', 'Copy failed — try again'),
      visible: true
    })
  }

  async function handleCopyKey(key: ApiKeyRecord) {
    if (key.status !== 'active' || copyingKeyId) return
    setCopyingKeyId(key.id)
    try {
      const revealed = await apikeyReveal({ workspace_id: workspace.id, key_id: key.id })
      if (!revealed.full_secret) throw new Error('secret unavailable')
      const result = await copyTextToClipboard(revealed.full_secret)
      if (!result.ok) throw new Error('clipboard unavailable')
      setCopiedKeyId(key.id)
      setToast({
        message: copy(`${key.name} 的完整密钥已复制`, `${key.name} key copied`),
        visible: true,
        tone: 'success'
      })
      if (copyResetTimeoutRef.current != null) {
        window.clearTimeout(copyResetTimeoutRef.current)
      }
      copyResetTimeoutRef.current = window.setTimeout(() => setCopiedKeyId(null), 1800)
    } catch (error) {
      setToast({
        message:
          error instanceof ApiError && error.code === ErrorCode.PERMISSION_DENIED
            ? copy(
                '只有所属成员可以复制完整密钥。',
                'Only the assigned member can copy the full key.'
              )
            : error instanceof ApiError && error.code === ErrorCode.API_KEY_REQUIRED
              ? copy(
                  '这把密钥无法恢复原文，请先轮换。',
                  'This key cannot be recovered. Rotate it first.'
                )
              : copy('复制失败，请重试。', 'Copy failed — try again.'),
        visible: true,
        tone: 'danger'
      })
    } finally {
      setCopyingKeyId(null)
    }
  }

  const apiKeyFilterTags: QueryFilterTag[] =
    appliedStatusFilter === 'all'
      ? []
      : [
          {
            id: 'status',
            label: copy('状态', 'Status'),
            value:
              appliedStatusFilter === 'active' ? copy('启用', 'Active') : copy('停用', 'Disabled')
          }
        ]

  return (
    <>
      <ConsolePageHeader
        actions={
          permissions.canCreateApiKeys ? (
            <Button
              appearance="primary"
              icon={<Plus className="h-4 w-4" />}
              onClick={() => setCreateOpen(true)}>
              {workspace.type === 'enterprise'
                ? copy('分配 API Key', 'Assign API key')
                : copy('新建 API Key', 'New API key')}
            </Button>
          ) : null
        }
        title={copy('API 密钥', 'API Keys')}
      />
      <ConsoleSection fillViewport>
        <div style={{ ...viewportFillingTablePageStyle, gap: 24 }}>
          <ConsolePanel style={viewportFillingTableCardStyle}>
            <QueryFilterBar
              appliedFiltersLabel={copy('已应用', 'Applied')}
              applyLabel={copy('应用筛选', 'Apply filters')}
              clearAllLabel={copy('清除全部', 'Clear all')}
              closeLabel={copy('关闭筛选', 'Close filters')}
              overflowFiltersLabel={copy('个更多筛选', 'more filters')}
              filterHeading={copy('高级筛选', 'Advanced filters')}
              filterLabel={copy('筛选', 'Filters')}
              loading={keysQuery.isFetching}
              resetLabel={copy('重置', 'Reset')}
              searchLabel={copy('查询', 'Search')}
              searchPlaceholder={copy(
                '搜索名称、归属、用途或前缀',
                'Search name, owner, use or prefix'
              )}
              searchValue={query}
              tags={apiKeyFilterTags}
              onApply={() => applyApiKeyFilters()}
              onCancelFilters={() =>
                setDraftFilters(current => ({ ...current, status: appliedStatusFilter }))
              }
              onClearAll={() => applyApiKeyFilters('', 'all')}
              onFilterOpen={() =>
                setDraftFilters(current => ({ ...current, status: appliedStatusFilter }))
              }
              onRemoveFilter={() => applyApiKeyFilters(appliedQuery, 'all')}
              onResetFilters={() => setDraftFilters(current => ({ ...current, status: 'all' }))}
              onSearchValueChange={value =>
                setDraftFilters(current => ({ ...current, query: value }))
              }
              filterContent={
                <Field label={copy('状态', 'Status')}>
                  <Dropdown
                    selectedOptions={[statusFilter]}
                    value={
                      statusFilter === 'all'
                        ? copy('全部状态', 'All statuses')
                        : statusFilter === 'active'
                          ? copy('启用', 'Active')
                          : copy('停用', 'Disabled')
                    }
                    onOptionSelect={(_, data) =>
                      setDraftFilters(current => ({
                        ...current,
                        status: data.optionValue as KeyStatusFilter
                      }))
                    }>
                    <Option value="all">{copy('全部状态', 'All statuses')}</Option>
                    <Option value="active">{copy('启用', 'Active')}</Option>
                    <Option value="disabled">{copy('停用', 'Disabled')}</Option>
                  </Dropdown>
                </Field>
              }
            />

            <DataTableViewport style={viewportFillingDataTableStyle}>
              <Table
                size="small"
                className={dataTableClassName('api-key-table')}
                style={{ width: '100%', minWidth: 1510 }}>
                <colgroup>
                  <col />
                  <col style={{ width: 170 }} />
                  <col />
                  <col />
                  <col style={{ width: 136 }} />
                  <col style={{ width: 136 }} />
                  <col style={{ width: 144 }} />
                  <col style={{ width: 96 }} />
                  <col style={{ width: 208 }} />
                </colgroup>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell>{copy('名称', 'Name')}</TableHeaderCell>
                    <TableHeaderCell>{copy('API Key（脱敏）', 'API key (masked)')}</TableHeaderCell>
                    <TableHeaderCell>{copy('归属', 'Owner')}</TableHeaderCell>
                    <TableHeaderCell>{copy('活动', 'Activity')}</TableHeaderCell>
                    <TableHeaderCell>
                      <SpendPeriodHeader zh="1天" en="1 Day" />
                    </TableHeaderCell>
                    <TableHeaderCell>
                      <SpendPeriodHeader zh="7天" en="7 Days" />
                    </TableHeaderCell>
                    <TableHeaderCell>
                      <SpendPeriodHeader zh="30天" en="30 Days" />
                    </TableHeaderCell>
                    <TableHeaderCell>{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell>
                      <div style={{ display: 'flex', width: '100%', justifyContent: 'flex-end' }}>
                        {copy('操作', 'Actions')}
                      </div>
                    </TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {keysQuery.isLoading && keysQuery.data == null ? (
                    <TableRow>
                      <TableCell colSpan={9}>
                        <ConsoleTableSkeleton
                          columns={5}
                          label={copy('正在加载 API Key', 'Loading API keys')}
                          rows={6}
                        />
                      </TableCell>
                    </TableRow>
                  ) : keysQuery.isError ? (
                    <TableRow>
                      <TableCell colSpan={9}>
                        <Text
                          size={200}
                          style={{
                            display: 'block',
                            padding: '48px 0',
                            textAlign: 'center',
                            color: tokens.colorPaletteRedForeground1
                          }}>
                          {copy(
                            'API Key 查询失败，请稍后重试。',
                            'Could not load API keys. Try again shortly.'
                          )}
                        </Text>
                      </TableCell>
                    </TableRow>
                  ) : (
                    pagedKeys.map(key => {
                      const isSystemDefault = key.autoCreated && key.name === 'default'
                      const canRevealSecret = canRevealAPIKeySecret(
                        workspace.type,
                        key.canRevealSecret
                      )
                      return (
                        <TableRow key={key.id}>
                          <TableCell>
                            <span style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                              <KeyRound
                                aria-hidden="true"
                                className="h-4 w-4"
                                style={{ flexShrink: 0, color: tokens.colorBrandForeground1 }}
                              />
                              <Button
                                appearance="transparent"
                                size="small"
                                aria-label={copy(
                                  `查看 ${key.name} 的详情`,
                                  `View details for ${key.name}`
                                )}
                                style={{
                                  minWidth: 0,
                                  paddingInline: 0,
                                  justifyContent: 'flex-start',
                                  fontWeight: tokens.fontWeightSemibold
                                }}
                                onClick={() => setDetailKeyId(key.id)}>
                                {key.name}
                              </Button>
                              <Button
                                appearance="transparent"
                                size="small"
                                icon={<Copy className="h-3.5 w-3.5" />}
                                aria-label={copy(
                                  `复制 ${key.name} 的名称和 ID`,
                                  `Copy name and ID for ${key.name}`
                                )}
                                title={copy('复制名称和 ID JSON', 'Copy name and ID as JSON')}
                                onClick={() => void handleCopyKeyIdentity(key)}
                              />
                              {key.autoCreated ? (
                                <Badge appearance="tint" color="brand" size="small">
                                  {copy('自动', 'auto')}
                                </Badge>
                              ) : null}
                            </span>
                          </TableCell>
                          <TableCell>
                            <Text
                              size={300}
                              style={{ ...mono, color: tokens.colorNeutralForeground2 }}>
                              {key.requestPrefix}
                            </Text>
                          </TableCell>
                          <TableCell>{key.ownerName}</TableCell>
                          <TableCell>
                            <div
                              style={{
                                display: 'flex',
                                flexDirection: 'column',
                                gap: 2,
                                lineHeight: 1.25,
                                whiteSpace: 'nowrap'
                              }}>
                              <span
                                style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                                <Text
                                  className="locale-uppercase"
                                  size={200}
                                  style={{
                                    letterSpacing: '0.1em',
                                    textTransform: 'uppercase',
                                    color: tokens.colorNeutralForeground4
                                  }}>
                                  {copy('创建', 'Created')}
                                </Text>
                                <Text
                                  size={300}
                                  style={{
                                    ...mono,
                                    flexShrink: 0,
                                    color: tokens.colorNeutralForeground1
                                  }}>
                                  <time dateTime={key.createdAt}>
                                    {formatBrowserDate(key.createdAt)}
                                  </time>
                                </Text>
                              </span>
                              <span
                                style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                                <Text
                                  className="locale-uppercase"
                                  size={200}
                                  style={{
                                    letterSpacing: '0.1em',
                                    textTransform: 'uppercase',
                                    color: tokens.colorNeutralForeground4
                                  }}>
                                  {copy('最近使用', 'Last used')}
                                </Text>
                                <Text
                                  size={300}
                                  style={{
                                    ...mono,
                                    flexShrink: 0,
                                    color: key.lastUsedAt
                                      ? tokens.colorNeutralForeground2
                                      : tokens.colorNeutralForeground4
                                  }}>
                                  {key.lastUsedAt ? (
                                    <time dateTime={key.lastUsedAt}>
                                      {formatBrowserDate(key.lastUsedAt)}
                                    </time>
                                  ) : (
                                    '—'
                                  )}
                                </Text>
                              </span>
                            </div>
                          </TableCell>
                          <TableCell>
                            <SpendLimitCell limit={key.dayLimitUsd} spend={key.daySpendUsd} />
                          </TableCell>
                          <TableCell>
                            <SpendLimitCell limit={key.d7LimitUsd} spend={key.d7SpendUsd} />
                          </TableCell>
                          <TableCell>
                            <SpendLimitCell limit={key.d30LimitUsd} spend={key.d30SpendUsd} />
                          </TableCell>
                          <TableCell>
                            <Badge
                              appearance="tint"
                              color={key.status === 'active' ? 'success' : 'informative'}>
                              {key.status === 'active'
                                ? copy('启用', 'Active')
                                : copy('停用', 'Disabled')}
                            </Badge>
                          </TableCell>
                          <TableCell>
                            <div
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                justifyContent: 'flex-end',
                                gap: 8,
                                flexWrap: 'nowrap',
                                whiteSpace: 'nowrap'
                              }}>
                              {canRevealSecret ? (
                                <Button
                                  appearance="outline"
                                  aria-label={copy(
                                    `复制 ${key.name} 的完整密钥`,
                                    `Copy the full key for ${key.name}`
                                  )}
                                  disabled={key.status !== 'active' || copyingKeyId != null}
                                  size="small"
                                  icon={
                                    copiedKeyId === key.id ? (
                                      <Check className="h-3.5 w-3.5" />
                                    ) : (
                                      <Copy className="h-3.5 w-3.5" />
                                    )
                                  }
                                  onClick={() => void handleCopyKey(key)}>
                                  {copyingKeyId === key.id
                                    ? copy('正在复制…', 'Copying…')
                                    : copiedKeyId === key.id
                                      ? copy('已复制', 'Copied')
                                      : copy('复制密钥', 'Copy key')}
                                </Button>
                              ) : null}
                              <Menu positioning={{ align: 'end', position: 'below' }}>
                                <MenuTrigger disableButtonEnhancement>
                                  <Button
                                    appearance="outline"
                                    aria-label={copy(
                                      `${key.name} 的更多操作`,
                                      `More actions for ${key.name}`
                                    )}
                                    size="small"
                                    icon={<MoreHorizontal className="h-3.5 w-3.5" />}>
                                    {copy('更多', 'More')}
                                  </Button>
                                </MenuTrigger>
                                <MenuPopover>
                                  <MenuList>
                                    <MenuItem
                                      icon={<Eye className="h-4 w-4" />}
                                      onClick={() => setDetailKeyId(key.id)}>
                                      {copy('查看详情', 'View details')}
                                    </MenuItem>
                                    {canAllocateLimits && (
                                      <MenuItem
                                        icon={<Pencil className="h-4 w-4" />}
                                        onClick={() => setEditing(key)}>
                                        {copy('编辑配额', 'Edit quotas')}
                                      </MenuItem>
                                    )}
                                    {canAllocateLimits ? (
                                      <MenuItem
                                        icon={<Power className="h-4 w-4" />}
                                        onClick={async () => {
                                          const next =
                                            key.status === 'active' ? 'disabled' : 'active'
                                          await setApiKeyStatus(key.id, next)
                                          if (
                                            appliedStatusFilter !== 'all' &&
                                            pagedKeys.length === 1 &&
                                            page > 1
                                          ) {
                                            setPageState({
                                              workspaceId: workspace.id,
                                              page: page - 1
                                            })
                                          }
                                          setToast({
                                            message: copy(
                                              `${key.name} 已${next === 'active' ? '启用' : '停用'}`,
                                              `${key.name} ${next === 'active' ? 'enabled' : 'disabled'}`
                                            ),
                                            visible: true
                                          })
                                        }}>
                                        {key.status === 'active'
                                          ? copy('停用', 'Disable')
                                          : copy('启用', 'Enable')}
                                      </MenuItem>
                                    ) : null}
                                    {canAllocateLimits && !isSystemDefault ? <MenuDivider /> : null}
                                    {canAllocateLimits && !isSystemDefault ? (
                                      <MenuItem
                                        icon={<Trash2 className="h-4 w-4" />}
                                        style={{ color: tokens.colorPaletteRedForeground1 }}
                                        onClick={() => setDeleting(key)}>
                                        {copy('删除', 'Delete')}
                                      </MenuItem>
                                    ) : null}
                                  </MenuList>
                                </MenuPopover>
                              </Menu>
                            </div>
                          </TableCell>
                        </TableRow>
                      )
                    })
                  )}
                  {!keysQuery.isLoading && !keysQuery.isError && pagedKeys.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={9}>
                        <Text
                          size={200}
                          style={{
                            display: 'block',
                            padding: '48px 0',
                            textAlign: 'center',
                            color: tokens.colorNeutralForeground3
                          }}>
                          {(keysQuery.data?.total ?? 0) === 0 &&
                          !appliedQuery &&
                          appliedStatusFilter === 'all'
                            ? copy(
                                '暂无密钥，点击右上角「新建 API Key」开始。',
                                'No keys yet — use New API key to create one.'
                              )
                            : copy(
                                '没有匹配的密钥，试着换个关键词或状态。',
                                'No matching keys — adjust the search or status.'
                              )}
                        </Text>
                      </TableCell>
                    </TableRow>
                  ) : null}
                </TableBody>
              </Table>
            </DataTableViewport>
            <TablePager
              page={page}
              pageSize={pageSize}
              total={keysQuery.data?.total ?? 0}
              unitLabel={{ zh: '把密钥', en: 'keys' }}
              onPage={next => setPageState({ workspaceId: workspace.id, page: next })}
              onPageSize={setPageSize}
              onRefresh={() => void keysQuery.refetch()}
              isRefreshing={keysQuery.isFetching}
            />
          </ConsolePanel>
        </div>
      </ConsoleSection>

      <CreateKeyDialog
        key={createOpen ? 'open' : 'closed'}
        members={assignableMembers}
        open={createOpen}
        requiresMemberAssignment={workspace.type === 'enterprise'}
        onClose={() => setCreateOpen(false)}
        onCreate={async form => {
          const day = parseUsd(form.dayLimit)
          const week = parseUsd(form.d7Limit)
          const month = parseUsd(form.d30Limit)
          const result = await createApiKey({
            name: form.name,
            memberId: form.ownerKind === 'member' ? form.memberId : undefined,
            ownerKind: form.ownerKind,
            dayLimitUsd: form.touchedLimits.dayLimit
              ? day === 'invalid'
                ? undefined
                : (day ?? null)
              : undefined,
            d7LimitUsd: form.touchedLimits.d7Limit
              ? week === 'invalid'
                ? undefined
                : (week ?? null)
              : undefined,
            d30LimitUsd: form.touchedLimits.d30Limit
              ? month === 'invalid'
                ? undefined
                : (month ?? null)
              : undefined
          })
          setToast({
            message:
              workspace.type === 'enterprise'
                ? copy('API Key 已分配', 'API key assigned')
                : copy('密钥已创建', 'Key created'),
            visible: true
          })
          return { fullSecret: result.fullSecret, name: result.key.name }
        }}
      />
      <DeleteKeyDialog
        keyRecord={deleting}
        onClose={() => setDeleting(null)}
        onDelete={async keyId => {
          await deleteApiKey(keyId)
          if (pagedKeys.length === 1 && page > 1) {
            setPageState({ workspaceId: workspace.id, page: page - 1 })
          }
          setDeleting(null)
          setToast({ message: copy('API Key 已删除', 'API key deleted'), visible: true })
        }}
      />
      <EditLimitsDialog
        key={editing?.id ?? 'closed'}
        keyRecord={canAllocateLimits ? editing : null}
        onClose={() => setEditing(null)}
        onSave={async limits => {
          if (!editing || !canAllocateLimits) return
          await updateApiKeyLimits(editing.id, limits)
          setToast({
            message: copy(`${editing.name} 额度已更新`, `${editing.name} limits updated`),
            visible: true
          })
          setEditing(null)
        }}
      />
      <KeyDetailDrawer
        key={detailKeyId ?? 'closed'}
        workspaceId={workspace.id}
        workspaceType={workspace.type}
        keyId={detailKeyId}
        onClose={() => setDetailKeyId(null)}
      />
      <Toast
        message={toast.message}
        visible={toast.visible}
        tone={toast.tone}
        onDismiss={() => setToast({ ...toast, visible: false })}
      />
    </>
  )
}
