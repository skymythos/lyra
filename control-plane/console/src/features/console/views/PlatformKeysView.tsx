import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Copy, Settings } from 'lucide-react'

import { apikeyList, apikeyReveal, apikeySetStatus, apikeyUpdateLimits } from '@/api/endpoints/apikey'
import { platformSettingsUpdate } from '@/api/endpoints/platform'
import { memberList } from '@/api/endpoints/workspace'
import { requestErrorMessage } from '@/api/errors'
import type { ApiKey, ApiKeyScopeType, ApiKeyStatus, KeyLimits } from '@/api/types'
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
import { SegmentedOption } from '@/components/ui/segmented'
import MemberFilterCombobox from '@/features/console/components/MemberFilterCombobox'
import { tokens } from '@/components/ui/tokens'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { QueryFilterBar, type QueryFilterTag } from '@/features/console/components/QueryFilterBar'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { TablePager } from '@/features/console/components/TablePager'
import { EditLimitsDialog, KeyDetailDrawer } from '@/features/console/views/ApiKeysView'
import { toLegacyKey } from '@/features/console/state/apiKeyAdapter'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import {
  readEnumQueryParam,
  readQueryParam,
  replaceManagedQueryParams
} from '@/features/console/state/queryFilterUrl'
import { useUrlFilterState } from '@/features/console/state/useUrlFilterState'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatBrowserDate } from '@/lib/dateTime'
import { formatUsd } from '@/lib/formatCurrency'
import { usePlatform } from '@/state/PlatformContext'

const mono: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
}

type KeyStatusFilter = 'all' | ApiKeyStatus
type KeyScopeFilter = 'all' | ApiKeyScopeType

interface PlatformKeyFilterState {
  query: string
  memberId: string
  status: KeyStatusFilter
  scopeType: KeyScopeFilter
}

function platformKeyFiltersFromSearchParams(params: URLSearchParams): PlatformKeyFilterState {
  return {
    query: readQueryParam(params, 'q'),
    memberId: readQueryParam(params, 'user_id'),
    status: readEnumQueryParam(params, 'status', ['all', 'active', 'disabled'], 'all'),
    scopeType: readEnumQueryParam(params, 'scope_type', ['all', 'user', 'project'], 'all')
  }
}

function limitValue(value: number | null): string {
  return value == null ? '∞' : formatUsd(value)
}

function SpendCapCell({
  spend,
  limit,
  remaining
}: {
  spend: number
  limit: number | null
  remaining?: number | null
}) {
  const { copy } = useI18n()
  const overLimit = limit != null && spend >= limit
  const exhausted = remaining != null && remaining <= 0
  return (
    <div className="text-right">
      <Text
        block
        size={200}
        style={{
          ...mono,
          whiteSpace: 'nowrap',
          color: overLimit ? tokens.colorPaletteRedForeground1 : undefined
        }}>
        {formatUsd(spend)} / {limitValue(limit)}
      </Text>
      {remaining != null ? (
        <Text
          block
          size={100}
          style={{
            ...mono,
            whiteSpace: 'nowrap',
            color: exhausted
              ? tokens.colorPaletteRedForeground1
              : tokens.colorNeutralForeground3
          }}>
          {copy('剩余', 'Left')} {formatUsd(remaining)}
        </Text>
      ) : null}
    </div>
  )
}

function DefaultLimitsDialog({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const { copy, locale } = useI18n()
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
      await platformSettingsUpdate({ api_key_default_limits: limits }, { success: false })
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
            ? requestErrorMessage(
                save.error,
                locale === 'zh' ? 'zh-CN' : 'en-US',
                copy('默认额度保存失败。', 'Could not save default limits.')
              )
            : null
        }
        onClose={() => save.reset()}
      />
    </>
  )
}

export default function PlatformKeysView() {
  const { copy, locale } = useI18n()
  const { isAdmin, userId, settings, loading } = usePlatform()
  const ready = Boolean(isAdmin && userId && settings && !loading)
  const client = useQueryClient()
  const {
    applied: appliedFilters,
    draft: draftFilters,
    setDraft: setDraftFilters,
    setSearchParams
  } = useUrlFilterState(platformKeyFiltersFromSearchParams)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [detailKeyId, setDetailKeyId] = useState<string | null>(null)
  const [editing, setEditing] = useState<ApiKey | null>(null)
  const [defaultsOpen, setDefaultsOpen] = useState(false)
  const [defaultsSaved, setDefaultsSaved] = useState(false)
  const [copiedKeyId, setCopiedKeyId] = useState<string | null>(null)
  const [copyError, setCopyError] = useState('')
  const appliedQuery = appliedFilters.query
  const appliedMemberId = appliedFilters.memberId
  const appliedStatus = appliedFilters.status
  const appliedScopeType = appliedFilters.scopeType
  const hasFilters =
    Boolean(appliedQuery.trim()) ||
    Boolean(appliedMemberId) ||
    appliedStatus !== 'all' ||
    appliedScopeType !== 'all'
  const membersQuery = useQuery({
    queryKey: ['member/list', 'platform-apikey-filter'],
    queryFn: () => memberList({ page: 1, page_size: 200 }),
    enabled: ready
  })
  const members = membersQuery.data?.items ?? []
  const query = useQuery({
    queryKey: [
      'platform/apikeys',
      userId,
      appliedQuery,
      appliedMemberId,
      appliedStatus,
      appliedScopeType,
      page,
      pageSize
    ],
    queryFn: () =>
      apikeyList({
        q: appliedQuery.trim() || undefined,
        user_id: appliedMemberId || undefined,
        status: appliedStatus,
        scope_type: appliedScopeType === 'all' ? undefined : appliedScopeType,
        page,
        page_size: pageSize
      }),
    enabled: ready
  })
  const status = useMutation({
    mutationFn: ({ id, next }: { id: string; next: ApiKey['status'] }) =>
      apikeySetStatus({ key_id: id, status: next }),
    onSuccess: () => void client.invalidateQueries({ queryKey: ['platform/apikeys'] })
  })

  function applyKeyFilters(next: PlatformKeyFilterState = draftFilters) {
    const normalized: PlatformKeyFilterState = {
      query: next.query,
      memberId: next.memberId,
      status: next.status,
      scopeType: next.scopeType
    }
    setDraftFilters(normalized)
    setPage(1)
    setSearchParams(
      current =>
        replaceManagedQueryParams(
          current,
          {
            q: normalized.query.trim(),
            user_id: normalized.memberId,
            status: normalized.status,
            scope_type: normalized.scopeType
          },
          ['all']
        ),
      { replace: true }
    )
  }

  function restoreStructuredDraft() {
    setDraftFilters(current => ({
      ...current,
      memberId: appliedMemberId,
      status: appliedStatus,
      scopeType: appliedScopeType
    }))
  }

  function removeKeyFilter(id: string) {
    if (id === 'member') {
      applyKeyFilters({ ...appliedFilters, memberId: '' })
      return
    }
    if (id === 'status') {
      applyKeyFilters({ ...appliedFilters, status: 'all' })
      return
    }
    if (id === 'scopeType') {
      applyKeyFilters({ ...appliedFilters, scopeType: 'all' })
    }
  }

  async function copyKey(key: ApiKey) {
    setCopyError('')
    try {
      const result = await apikeyReveal({ key_id: key.id })
      if (!result.full_secret) throw new Error('secret unavailable')
      const copied = await copyTextToClipboard(result.full_secret)
      if (!copied.ok) throw new Error('clipboard unavailable')
      setCopiedKeyId(key.id)
      setTimeout(() => setCopiedKeyId(current => (current === key.id ? null : current)), 2000)
    } catch (caught) {
      // Only API-returned messages are surfaced; local clipboard/secret
      // failures fall back to the fixed copy.
      setCopyError(
        requestErrorMessage(
          caught,
          locale === 'zh' ? 'zh-CN' : 'en-US',
          copy('复制密钥失败，请重试。', 'Could not copy the key. Try again.')
        )
      )
    }
  }

  const filterTags: QueryFilterTag[] = [
    ...(appliedMemberId
      ? [
          {
            id: 'member',
            label: copy('成员', 'Member'),
            value:
              members.find(member => member.user_id === appliedMemberId)?.name || appliedMemberId
          }
        ]
      : []),
    ...(appliedScopeType !== 'all'
      ? [
          {
            id: 'scopeType',
            label: copy('类型', 'Type'),
            value: appliedScopeType === 'user' ? copy('个人', 'Personal') : copy('项目', 'Project')
          }
        ]
      : []),
    ...(appliedStatus !== 'all'
      ? [
          {
            id: 'status',
            label: copy('状态', 'Status'),
            value: appliedStatus === 'active' ? copy('启用', 'Active') : copy('停用', 'Disabled')
          }
        ]
      : [])
  ]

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
        title={copy('API 密钥', 'API Keys')}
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
        <div className="flex min-h-0 flex-1 flex-col gap-6">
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
              error={requestErrorMessage(
                status.error,
                locale === 'zh' ? 'zh-CN' : 'en-US',
                copy(
                  'API Key 状态更新失败，请刷新后重试。',
                  'Could not update API key status. Refresh and try again.'
                )
              )}
              onClose={() => status.reset()}
            />
          ) : null}
          <ErrorDialog error={copyError || null} onClose={() => setCopyError('')} />
          <QueryFilterBar
            appliedFiltersLabel={copy('已应用', 'Applied')}
            applyLabel={copy('应用筛选', 'Apply filters')}
            clearAllLabel={copy('清除全部', 'Clear all')}
            closeLabel={copy('关闭筛选', 'Close filters')}
            overflowFiltersLabel={copy('个更多筛选', 'more filters')}
            filterHeading={copy('高级筛选', 'Advanced filters')}
            filterLabel={copy('筛选', 'Filters')}
            loading={query.isFetching}
            resetLabel={copy('重置', 'Reset')}
            searchLabel={copy('查询', 'Search')}
            searchPlaceholder={copy('搜索用户名或项目', 'Search username or project')}
            searchValue={draftFilters.query}
            tags={filterTags}
            onApply={() => applyKeyFilters()}
            onCancelFilters={restoreStructuredDraft}
            onClearAll={() =>
              applyKeyFilters({ query: '', memberId: '', status: 'all', scopeType: 'all' })
            }
            onFilterOpen={restoreStructuredDraft}
            onRemoveFilter={removeKeyFilter}
            onResetFilters={() =>
              setDraftFilters(current => ({
                ...current,
                memberId: '',
                status: 'all',
                scopeType: 'all'
              }))
            }
            onSearchValueChange={value =>
              setDraftFilters(current => ({ ...current, query: value }))
            }
            filterContent={
              <>
                <Field label={copy('成员', 'Member')}>
                  <MemberFilterCombobox
                    members={members.map(member => ({
                      id: member.user_id,
                      label: member.name || member.email
                    }))}
                    value={draftFilters.memberId}
                    onChange={memberId => setDraftFilters(current => ({ ...current, memberId }))}
                    copy={copy}
                  />
                </Field>
                <Field label={copy('类型', 'Type')}>
                  <div
                    role="radiogroup"
                    aria-label={copy('类型', 'Type')}
                    className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
                    <SegmentedOption
                      value="all"
                      size="sm"
                      current={draftFilters.scopeType}
                      label={copy('全部', 'All')}
                      onSelect={scopeType =>
                        setDraftFilters(current => ({ ...current, scopeType }))
                      }
                    />
                    <SegmentedOption
                      value="user"
                      size="sm"
                      current={draftFilters.scopeType}
                      label={copy('个人', 'Personal')}
                      onSelect={scopeType =>
                        setDraftFilters(current => ({ ...current, scopeType }))
                      }
                    />
                    <SegmentedOption
                      value="project"
                      size="sm"
                      current={draftFilters.scopeType}
                      label={copy('项目', 'Project')}
                      onSelect={scopeType =>
                        setDraftFilters(current => ({ ...current, scopeType }))
                      }
                    />
                  </div>
                </Field>
                <Field label={copy('状态', 'Status')}>
                  <div
                    role="radiogroup"
                    aria-label={copy('状态', 'Status')}
                    className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
                    <SegmentedOption
                      value="all"
                      size="sm"
                      current={draftFilters.status}
                      label={copy('全部', 'All')}
                      onSelect={status => setDraftFilters(current => ({ ...current, status }))}
                    />
                    <SegmentedOption
                      value="active"
                      size="sm"
                      current={draftFilters.status}
                      label={copy('启用', 'Active')}
                      onSelect={status => setDraftFilters(current => ({ ...current, status }))}
                    />
                    <SegmentedOption
                      value="disabled"
                      size="sm"
                      current={draftFilters.status}
                      label={copy('停用', 'Disabled')}
                      onSelect={status => setDraftFilters(current => ({ ...current, status }))}
                    />
                  </div>
                </Field>
              </>
            }
          />
          <ConsolePanel style={{ minHeight: 0, overflow: 'hidden', padding: 0 }}>
            <DataTableViewport aria-label={copy('API 密钥', 'API Keys')}>
              <Table className="table-fixed" style={{ minWidth: 1320 }}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell className="w-[17%]">API Key</TableHeaderCell>
                    <TableHeaderCell className="w-[7%]">{copy('类型', 'Type')}</TableHeaderCell>
                    <TableHeaderCell className="w-[12%]">{copy('归属', 'Owner')}</TableHeaderCell>
                    <TableHeaderCell
                      className="w-[11%] text-right"
                      title={copy('已用 / 上限', 'Used / cap')}>
                      {copy('日', 'Day')}
                    </TableHeaderCell>
                    <TableHeaderCell
                      className="w-[11%] text-right"
                      title={copy('已用 / 上限', 'Used / cap')}>
                      {copy('7 日', '7 Days')}
                    </TableHeaderCell>
                    <TableHeaderCell
                      className="w-[12%] text-right"
                      title={copy('已用 / 上限', 'Used / cap')}>
                      {copy('30 日', '30 Days')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[7%]">{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell className="w-[10%]">
                      {copy('活动', 'Activity')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[13%]">{copy('操作', 'Actions')}</TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {query.isLoading ? (
                    <TableRow>
                      <TableCell colSpan={9}>
                        <Text>{copy('正在加载…', 'Loading…')}</Text>
                      </TableCell>
                    </TableRow>
                  ) : keys.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={9}>
                        <Text>
                          {hasFilters
                            ? copy(
                                '没有匹配的密钥，试着换个关键词、成员、类型或状态。',
                                'No matching keys — adjust the search, member, type or status.'
                              )
                            : copy('暂无固定 API Key。', 'No fixed API keys yet.')}
                        </Text>
                      </TableCell>
                    </TableRow>
                  ) : (
                    keys.map(key => {
                      const next = key.status === 'active' ? 'disabled' : 'active'
                      return (
                        <TableRow key={key.id}>
                          <TableCell>
                            <div className="flex items-center gap-1.5">
                              <Button
                                appearance="transparent"
                                size="small"
                                onClick={() => setDetailKeyId(key.id)}
                                style={{ paddingInline: 0 }}>
                                <span style={mono}>{key.name}</span>
                              </Button>
                              {key.auto_created ? (
                                <Badge appearance="tint" color="informative">
                                  {copy('自动', 'auto')}
                                </Badge>
                              ) : null}
                            </div>
                            <div className="flex items-center gap-2">
                              <Text
                                size={200}
                                style={{
                                  ...mono,
                                  color: tokens.colorNeutralForeground3
                                }}>
                                {key.request_prefix}
                              </Text>
                              <Button
                                appearance="subtle"
                                size="small"
                                aria-label={copy(
                                  `复制 ${key.name} 的完整密钥`,
                                  `Copy the full key for ${key.name}`
                                )}
                                icon={
                                  copiedKeyId === key.id ? (
                                    <Check className="h-3.5 w-3.5" />
                                  ) : (
                                    <Copy className="h-3.5 w-3.5" />
                                  )
                                }
                                title={copy('复制完整密钥', 'Copy full key')}
                                onClick={() => void copyKey(key)}
                              />
                            </div>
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
                            <Text block truncate weight="semibold">
                              {key.owner_name ?? '—'}
                            </Text>
                            {key.use ? (
                              <Text
                                block
                                truncate
                                size={200}
                                style={{ color: tokens.colorNeutralForeground3 }}>
                                {key.use}
                              </Text>
                            ) : null}
                          </TableCell>
                          <TableCell>
                            <SpendCapCell
                              spend={key.day_spend_usd}
                              limit={key.day_limit_usd}
                              remaining={key.day_remaining_usd}
                            />
                          </TableCell>
                          <TableCell>
                            <SpendCapCell
                              spend={key.d7_spend_usd}
                              limit={key.d7_limit_usd}
                              remaining={key.d7_remaining_usd}
                            />
                          </TableCell>
                          <TableCell>
                            <SpendCapCell
                              spend={key.d30_spend_usd}
                              limit={key.d30_limit_usd}
                              remaining={key.d30_remaining_usd}
                            />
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
                          <TableCell>
                            <Text
                              block
                              size={100}
                              style={{ color: tokens.colorNeutralForeground4 }}>
                              {copy('创建', 'Created')}
                            </Text>
                            <Text block size={200} style={mono}>
                              {formatBrowserDate(key.created_at)}
                            </Text>
                            <Text
                              block
                              size={100}
                              style={{ color: tokens.colorNeutralForeground4 }}>
                              {copy('最近使用', 'Last used')}
                            </Text>
                            <Text
                              block
                              size={200}
                              style={{
                                ...mono,
                                color: key.last_used_at
                                  ? undefined
                                  : tokens.colorNeutralForeground4
                              }}>
                              {key.last_used_at ? formatBrowserDate(key.last_used_at) : '—'}
                            </Text>
                          </TableCell>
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
                              {/* Project keys mirror their project's status; the
                                  toggle lives in project management. */}
                              {key.scope_type === 'project' ? (
                                <Text
                                  size={200}
                                  style={{ color: tokens.colorNeutralForeground3 }}>
                                  {copy('状态随项目', 'Follows project')}
                                </Text>
                              ) : (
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
                              )}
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
