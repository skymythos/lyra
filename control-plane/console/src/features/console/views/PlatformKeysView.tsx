import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Settings } from 'lucide-react'

import { apikeyList, apikeySetStatus, apikeyUpdateLimits } from '@/api/endpoints/apikey'
import { platformSettingsUpdate } from '@/api/endpoints/platform'
import type { ApiKey, KeyLimits } from '@/api/types'
import { Button } from '@/components/ui/button'
import { DataTableViewport } from '@/components/table/DataTable'
import { Field, Input } from '@/components/ui/forms'
import {
  Badge,
  MessageBar,
  MessageBarBody,
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableHeaderCell,
  TableRow,
  Text
} from '@/components/ui/display'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle
} from '@/components/ui/dialog'
import { tokens } from '@/components/ui/tokens'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { TablePager } from '@/features/console/components/TablePager'
import { EditLimitsDialog, KeyDetailDrawer } from '@/features/console/views/ApiKeysView'
import { toLegacyKey } from '@/features/console/state/apiKeyAdapter'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { formatUsd } from '@/lib/formatCurrency'
import { usePlatform } from '@/state/PlatformContext'

const mono: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
}

function limitValue(value: number | null): string {
  return value == null ? '∞' : formatUsd(value)
}

function DefaultLimitsDialog({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const { copy } = useI18n()
  const { settings, refetchSettings } = usePlatform()
  const apiKeyDefaultLimits = settings?.api_key_default_limits ?? {}
  const [day, setDay] = useState(() => apiKeyDefaultLimits.day_limit_usd?.toString() ?? '')
  const [week, setWeek] = useState(() => apiKeyDefaultLimits.d7_limit_usd?.toString() ?? '')
  const [month, setMonth] = useState(() => apiKeyDefaultLimits.d30_limit_usd?.toString() ?? '')
  const [validationError, setValidationError] = useState('')
  const save = useMutation({
    mutationFn: async () => {
      const limits: KeyLimits = {
        day_limit_usd: day.trim() ? Number(day) : null,
        d7_limit_usd: week.trim() ? Number(week) : null,
        d30_limit_usd: month.trim() ? Number(month) : null
      }
      await platformSettingsUpdate({ api_key_default_limits: limits })
      await refetchSettings()
    },
    onSuccess: () => {
      onSaved()
      onClose()
    }
  })

  function submit() {
    const values = [day, week, month]
    if (
      values.some(value => value.trim() && (!Number.isFinite(Number(value)) || Number(value) < 0))
    ) {
      setValidationError(copy('金额必须是非负数。', 'Amounts must be non-negative.'))
      return
    }
    setValidationError('')
    save.mutate()
  }

  return (
    <>
      <Dialog
        open
        onOpenChange={(_, data) => {
          if (!data.open) onClose()
        }}>
      <DialogSurface style={{ maxWidth: 560 }}>
        <form
          onSubmit={(event: FormEvent<HTMLFormElement>) => {
            event.preventDefault()
            submit()
          }}>
          <DialogBody>
            <DialogTitle>
              {copy('新成员默认金额额度', 'Default spending limits for new members')}
            </DialogTitle>
            <DialogContent>
              <Text
                as="p"
                size={200}
                style={{
                  display: 'block',
                  margin: '0 0 16px',
                  color: tokens.colorNeutralForeground3
                }}>
                {copy(
                  '仅在新成员的固定 API Key 创建时复制，已存在的成员不受影响。',
                  'Copied only when a new member receives a fixed API key. Existing members are unchanged.'
                )}
              </Text>
              <div
                style={{
                  display: 'grid',
                  gap: 12,
                  gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))'
                }}>
                <Field label={copy('日额度 USD', 'Daily USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={day}
                    onChange={(_, data) => setDay(data.value)}
                  />
                </Field>
                <Field label={copy('7 日额度 USD', '7-day USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={week}
                    onChange={(_, data) => setWeek(data.value)}
                  />
                </Field>
                <Field label={copy('30 日额度 USD', '30-day USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={month}
                    onChange={(_, data) => setMonth(data.value)}
                  />
                </Field>
              </div>
              <Text
                size={200}
                style={{ color: tokens.colorNeutralForeground3, display: 'block', marginTop: 8 }}>
                {copy('留空表示不限额度。', 'Leave blank for no limit.')}
              </Text>
              {validationError ? (
                <Text
                  role="alert"
                  size={200}
                  style={{
                    color: tokens.colorPaletteRedForeground1,
                    display: 'block',
                    marginTop: 12
                  }}>
                  {validationError}
                </Text>
              ) : null}
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                type="button"
                disabled={save.isPending}
                onClick={onClose}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={save.isPending}>
                {save.isPending ? copy('保存中…', 'Saving…') : copy('保存', 'Save')}
              </Button>
            </DialogActions>
          </DialogBody>
        </form>
      </DialogSurface>
      </Dialog>
      <ErrorDialog
        error={
          save.isError
            ? save.error instanceof Error
              ? save.error.message
              : copy('默认额度保存失败。', 'Could not save default limits.')
            : null
        }
        onClose={() => save.reset()}
      />
    </>
  )
}

export default function PlatformKeysView() {
  const { copy } = useI18n()
  const { isAdmin, userId, settings, loading } = usePlatform()
  const ready = Boolean(isAdmin && userId && settings && !loading)
  const client = useQueryClient()
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [detailKeyId, setDetailKeyId] = useState<string | null>(null)
  const [editing, setEditing] = useState<ApiKey | null>(null)
  const [defaultsOpen, setDefaultsOpen] = useState(false)
  const [defaultsSaved, setDefaultsSaved] = useState(false)
  const query = useQuery({
    queryKey: ['platform/apikeys', userId, page, pageSize],
    queryFn: () => apikeyList({ page, page_size: pageSize }),
    enabled: ready
  })
  const status = useMutation({
    mutationFn: ({ id, next }: { id: string; next: ApiKey['status'] }) =>
      apikeySetStatus({ key_id: id, status: next }),
    onSuccess: () => void client.invalidateQueries({ queryKey: ['platform/apikeys'] })
  })

  if (loading) return <Text>{copy('正在读取权限…', 'Loading permissions…')}</Text>
  if (!isAdmin)
    return (
      <MessageBar intent="error">
        <MessageBarBody>
          {copy('只有管理员可以管理平台 API Key。', 'Only admins can manage platform API keys.')}
        </MessageBarBody>
      </MessageBar>
    )

  const keys = query.data?.items ?? []
  return (
    <>
      <ConsolePageHeader
        title={copy('全部 API 密钥', 'All API keys')}
        actions={
          <Button
            appearance="subtle"
            icon={<Settings className="h-4 w-4" />}
            onClick={() => {
              setDefaultsSaved(false)
              setDefaultsOpen(true)
            }}>
            {copy('默认额度', 'Default limits')}
          </Button>
        }
      />
      <ConsoleSection fillViewport>
        <div className="flex min-h-0 flex-col gap-4">
          {defaultsSaved ? (
            <MessageBar intent="success">
              <MessageBarBody>
                {copy('默认额度已保存。', 'Default limits saved.')}
              </MessageBarBody>
            </MessageBar>
          ) : null}
          {query.isError ? (
            <MessageBar intent="error">
              <MessageBarBody>
                {copy(
                  'API Key 列表加载失败，请刷新后重试。',
                  'Could not load API keys. Refresh and try again.'
                )}
              </MessageBarBody>
            </MessageBar>
          ) : null}
          {status.isError ? (
            <ErrorDialog
              error={copy(
                'API Key 状态更新失败，请刷新后重试。',
                'Could not update API key status. Refresh and try again.'
              )}
              onClose={() => status.reset()}
            />
          ) : null}
          <ConsolePanel style={{ minHeight: 0, overflow: 'hidden', padding: 0 }}>
            <DataTableViewport aria-label={copy('全部 API Key', 'All API keys')}>
              <Table className="table-fixed" style={{ minWidth: 980 }}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell className="w-[14%]">{copy('成员', 'Member')}</TableHeaderCell>
                    <TableHeaderCell className="w-[10%]">{copy('类型', 'Type')}</TableHeaderCell>
                    <TableHeaderCell className="w-[22%]">API Key</TableHeaderCell>
                    <TableHeaderCell className="w-[16%]">
                      {copy('日 / 7 日 / 30 日', 'Day / 7d / 30d')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[10%]">{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell className="w-[12%]">
                      {copy('最近使用', 'Last used')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[16%]">{copy('操作', 'Actions')}</TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {query.isLoading ? (
                    <TableRow>
                      <TableCell colSpan={7}>
                        <Text>{copy('正在加载…', 'Loading…')}</Text>
                      </TableCell>
                    </TableRow>
                  ) : keys.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={7}>
                        <Text>{copy('暂无固定 API Key。', 'No fixed API keys yet.')}</Text>
                      </TableCell>
                    </TableRow>
                  ) : (
                    keys.map(key => {
                      const next = key.status === 'active' ? 'disabled' : 'active'
                      return (
                        <TableRow key={key.id}>
                          <TableCell>
                            <Text weight="semibold">{key.owner_name ?? '—'}</Text>
                          </TableCell>
                          <TableCell>
                            <Badge
                              appearance="tint"
                              color={key.scope_type === 'project' ? 'brand' : 'informative'}>
                              {key.scope_type === 'project'
                                ? copy('项目', 'Project')
                                : copy('个人', 'Personal')}
                            </Badge>
                          </TableCell>
                          <TableCell>
                            <Button
                              appearance="transparent"
                              size="small"
                              onClick={() => setDetailKeyId(key.id)}
                              style={{ paddingInline: 0 }}>
                              <span style={mono}>{key.name}</span>
                            </Button>
                            <Text
                              size={200}
                              style={{
                                ...mono,
                                color: tokens.colorNeutralForeground3,
                                display: 'block'
                              }}>
                              {key.request_prefix}
                            </Text>
                          </TableCell>
                          <TableCell style={mono}>
                            {limitValue(key.day_limit_usd)} / {limitValue(key.d7_limit_usd)} /{' '}
                            {limitValue(key.d30_limit_usd)}
                          </TableCell>
                          <TableCell>
                            <Badge
                              appearance="tint"
                              color={key.status === 'active' ? 'success' : 'danger'}>
                              {key.status === 'active'
                                ? copy('启用', 'Active')
                                : copy('停用', 'Disabled')}
                            </Badge>
                          </TableCell>
                          <TableCell style={mono}>{key.last_used_at ?? '—'}</TableCell>
                          <TableCell>
                            <div className="flex items-center gap-3 whitespace-nowrap">
                              <Button
                                variant="link"
                                size="small"
                                className="h-auto px-0 hover:no-underline hover:opacity-80"
                                onClick={() => setDetailKeyId(key.id)}>
                                {copy('详情', 'Details')}
                              </Button>
                              <Button
                                variant="link"
                                size="small"
                                className="h-auto px-0 hover:no-underline hover:opacity-80"
                                onClick={() => setEditing(key)}>
                                {copy('配额', 'Quotas')}
                              </Button>
                              <Button
                                variant="link"
                                size="small"
                                className="h-auto px-0 hover:no-underline hover:opacity-80"
                                disabled={status.isPending}
                                onClick={() => status.mutate({ id: key.id, next })}>
                                {next === 'active'
                                  ? copy('启用', 'Enable')
                                  : copy('停用', 'Disable')}
                              </Button>
                            </div>
                          </TableCell>
                        </TableRow>
                      )
                    })
                  )}
                </TableBody>
              </Table>
            </DataTableViewport>
            <TablePager
              page={page}
              pageSize={pageSize}
              total={query.data?.total ?? 0}
              unitLabel={{ zh: '把密钥', en: 'keys' }}
              onPage={setPage}
              onPageSize={setPageSize}
              onRefresh={() => void query.refetch()}
              isRefreshing={query.isFetching}
            />
          </ConsolePanel>
        </div>
      </ConsoleSection>
      {defaultsOpen ? (
        <DefaultLimitsDialog
          onClose={() => setDefaultsOpen(false)}
          onSaved={() => setDefaultsSaved(true)}
        />
      ) : null}
      <EditLimitsDialog
        key={editing?.id ?? 'closed'}
        keyRecord={editing ? toLegacyKey(editing) : null}
        onClose={() => setEditing(null)}
        onSave={async limits => {
          if (!editing) return
          await apikeyUpdateLimits({
            key_id: editing.id,
            limits: {
              day_limit_usd: limits.dayLimitUsd ?? null,
              d7_limit_usd: limits.d7LimitUsd ?? null,
              d30_limit_usd: limits.d30LimitUsd ?? null
            }
          })
          await client.invalidateQueries({ queryKey: ['platform/apikeys'] })
          setEditing(null)
        }}
      />
      <KeyDetailDrawer
        platformScope={ready ? (userId ?? undefined) : undefined}
        isAdmin
        keyId={detailKeyId}
        showTokenTrend={false}
        onClose={() => setDetailKeyId(null)}
      />
    </>
  )
}
