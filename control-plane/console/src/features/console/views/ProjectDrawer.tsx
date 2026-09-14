import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Copy, KeyRound, X } from 'lucide-react'

import {
  apikeyList,
  apikeySetStatus,
  apikeyUpdateLimits
} from '@/api/endpoints/apikey'
import {
  projectBindMember,
  projectCreate,
  projectProvisionKey,
  projectUnbindMember,
  projectUpdate
} from '@/api/endpoints/project'
import { memberList } from '@/api/endpoints/workspace'
import { ApiError, ErrorCode, errorMessage } from '@/api/errors'
import type { Member, Project } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Checkbox, Field, Input, SearchBox, Textarea } from '@/components/ui/forms'
import { Badge, MessageBar, MessageBarBody, Text } from '@/components/ui/display'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { tokens } from '@/components/ui/tokens'
import {
  DrawerBody,
  DrawerFooter,
  DrawerHeader,
  DrawerHeaderTitle,
  OverlayDrawer
} from '@/components/ui/dialog'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { MemberAvatar } from '@/features/console/components/MemberAvatar'
import { usePlatform } from '@/state/PlatformContext'

const LIMIT_PATTERN = /^\d+(\.\d{1,2})?$/
const mono: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
}

type TransferMember = Pick<Member, 'user_id' | 'name' | 'email' | 'avatar_url'>

type LimitValues = { day: string; week: string; month: string }

function limitValue(value: number | null | undefined): string {
  if (value == null) return ''
  return String(value)
}

/**
 * One drawer, one form. Creation opens the empty form; management opens the
 * same form prefilled, with the project API key's copy control added on top.
 */
export default function ProjectDrawer({
  mode,
  project: managed,
  onClose,
  onSaved
}: {
  mode: 'create' | 'manage'
  project?: Project | null
  onClose: () => void
  onSaved: () => void
}) {
  const isCreate = mode === 'create'
  const { copy, locale } = useI18n()
  const { settings } = usePlatform()
  const client = useQueryClient()
  const stage: 'form' | 'ready' = isCreate ? 'form' : 'ready'
  const [justIssuedSecret, setJustIssuedSecret] = useState('')
  const project = managed ?? null

  // Form fields (create) and their prefilled counterparts (manage).
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [selectedMembers, setSelectedMembers] = useState<Set<string>>(new Set())
  const [limitValues, setLimitValues] = useState<LimitValues | null>(null)
  const [saving, setSaving] = useState(false)
  const [phase, setPhase] = useState('')
  const [formError, setFormError] = useState('')
  const [actionError, setActionError] = useState('')
  // Failed requests/operations surface in a centered dialog, never inline.
  const [opError, setOpError] = useState('')

  // Ready-stage form state.
  const [profileName, setProfileName] = useState('')
  const [profileDescription, setProfileDescription] = useState('')
  const [profileInitialized, setProfileInitialized] = useState<string | null>(null)
  const [keyLimits, setKeyLimits] = useState<LimitValues | null>(null)
  const [stagedMembers, setStagedMembers] = useState<Set<string> | null>(null)
  const [copied, setCopied] = useState(false)

  const keysQuery = useQuery({
    queryKey: ['apikey/list'],
    queryFn: () => apikeyList({ page: 1, page_size: 200 }),
    enabled: stage === 'ready' && Boolean(project?.id)
  })
  const projectKey =
    keysQuery.data?.items.find(
      key => key.scope_type === 'project' && key.project_id === project?.id
    ) ?? null

  // Prefill creation limits with the platform defaults once.
  useEffect(() => {
    if (stage !== 'form' || limitValues) return
    const defaults = settings?.api_key_default_limits
    setLimitValues({
      day: defaults?.day_limit_usd == null ? '' : String(defaults.day_limit_usd),
      week: defaults?.d7_limit_usd == null ? '' : String(defaults.d7_limit_usd),
      month: defaults?.d30_limit_usd == null ? '' : String(defaults.d30_limit_usd)
    })
  }, [stage, limitValues, settings])

  // Prefill the ready-stage profile fields whenever a new project opens.
  useEffect(() => {
    if (!project || profileInitialized === project.id) return
    setProfileName(project.name)
    setProfileDescription(project.description)
    setProfileInitialized(project.id)
  }, [project, profileInitialized])

  // Prefill the ready-stage key limit fields from the live key record.
  useEffect(() => {
    if (stage !== 'ready' || keyLimits) return
    setKeyLimits({
      day: limitValue(projectKey?.day_limit_usd),
      week: limitValue(projectKey?.d7_limit_usd),
      month: limitValue(projectKey?.d30_limit_usd)
    })
  }, [stage, keyLimits, projectKey])

  // Initialize the staged member set once per ready-stage project.
  useEffect(() => {
    if (stage !== 'ready' || !project || stagedMembers !== null) return
    setStagedMembers(new Set(project.members.map(member => member.user_id)))
  }, [stage, project, stagedMembers])

  const currentMemberIDs = useMemo(
    () => new Set(project?.members.map(member => member.user_id) ?? []),
    [project]
  )
  const memberAdds = stagedMembers
    ? [...stagedMembers].filter(id => !currentMemberIDs.has(id))
    : []
  const memberRemoves = stagedMembers
    ? [...currentMemberIDs].filter(id => !stagedMembers.has(id))
    : []
  const memberDirty = memberAdds.length > 0 || memberRemoves.length > 0
  const profileDirty = Boolean(
    project && (profileName.trim() !== project.name || profileDescription !== project.description)
  )
  const limitsDirty = Boolean(
    projectKey &&
      keyLimits &&
      (keyLimits.day !== limitValue(projectKey.day_limit_usd) ||
        keyLimits.week !== limitValue(projectKey.d7_limit_usd) ||
        keyLimits.month !== limitValue(projectKey.d30_limit_usd))
  )
  const readyDirty = profileDirty || limitsDirty || memberDirty

  function describeError(caught: unknown, fallback: string) {
    return caught instanceof ApiError
      ? errorMessage(caught.code, locale === 'zh' ? 'zh-CN' : 'en-US')
      : fallback
  }

  function refresh() {
    void client.invalidateQueries({ queryKey: ['projects'] })
    void client.invalidateQueries({ queryKey: ['apikey/list'] })
    onSaved()
  }

  function validLimits(values: LimitValues) {
    return [values.day, values.week, values.month].every(
      value => !value.trim() || LIMIT_PATTERN.test(value.trim())
    )
  }

  function limitsPayload(values: LimitValues) {
    return {
      day_limit_usd: values.day.trim() ? Number(values.day) : null,
      d7_limit_usd: values.week.trim() ? Number(values.week) : null,
      d30_limit_usd: values.month.trim() ? Number(values.month) : null
    }
  }

  const limitFormatError = copy(
    '额度需为不小于 0 的数字，最多两位小数；留空表示不限。',
    'Limits must be non-negative numbers with at most two decimals; leave empty for unlimited.'
  )

  async function applyMemberChanges(notices: string[]) {
    if (!project) return
    for (const userID of memberAdds) {
      try {
        await projectBindMember({ project_id: project.id, user_id: userID })
      } catch {
        notices.push(copy('部分成员绑定失败，请重试。', 'Some members could not be bound; try again.'))
      }
    }
    for (const userID of memberRemoves) {
      try {
        await projectUnbindMember({ project_id: project.id, user_id: userID })
      } catch {
        notices.push(copy('部分成员解绑失败，请重试。', 'Some members could not be unbound; try again.'))
      }
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saving) return
    setFormError('')
    if (!name.trim()) {
      setFormError(copy('请填写项目名称。', 'Enter a project name.'))
      return
    }
    if (limitValues && !validLimits(limitValues)) {
      setFormError(limitFormatError)
      return
    }
    setSaving(true)
    try {
      setPhase(copy('正在创建项目…', 'Creating the project…'))
      const createResult = await projectCreate({
        name: name.trim(),
        description: description.trim()
      })
      // The API key is issued with the project; the full secret is never shown.
      if (selectedMembers.size) {
        setPhase(copy('正在绑定成员…', 'Binding members…'))
        for (const userID of selectedMembers) {
          try {
            await projectBindMember({ project_id: createResult.project.id, user_id: userID })
          } catch {
            // Member binding can be retried from the project drawer later.
          }
        }
      }
      if (limitValues && validLimits(limitValues)) {
        try {
          await apikeyUpdateLimits({
            key_id: createResult.key.id,
            limits: limitsPayload(limitValues)
          })
        } catch {
          // Limits can be adjusted from the project drawer later.
        }
      }
      refresh()
      onClose()
    } catch (caught) {
      setOpError(describeError(caught, copy('创建失败，请重试。', 'Could not create. Try again.')))
    } finally {
      setPhase('')
      setSaving(false)
    }
  }

  async function saveAll(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saving || !project) return
    setActionError('')
    if (!profileName.trim()) {
      setActionError(copy('请填写项目名称。', 'Enter a project name.'))
      return
    }
    if (limitsDirty && keyLimits && !validLimits(keyLimits)) {
      setActionError(limitFormatError)
      return
    }
    setSaving(true)
    const notices: string[] = []
    try {
      if (profileDirty) {
        try {
          await projectUpdate({
            project_id: project.id,
            name: profileName.trim() || undefined,
            description: profileDescription
          })
        } catch {
          notices.push(copy('项目资料保存失败，请重试。', 'Could not save the profile; try again.'))
        }
      }
      if (limitsDirty && projectKey && keyLimits) {
        try {
          await apikeyUpdateLimits({ key_id: projectKey.id, limits: limitsPayload(keyLimits) })
          setKeyLimits(null)
        } catch {
          notices.push(copy('限额保存失败，请重试。', 'Could not save the limits; try again.'))
        }
      }
      await applyMemberChanges(notices)
    } finally {
      setSaving(false)
    }
    if (notices.length) {
      setOpError([...new Set(notices)].join(' '))
      setStagedMembers(null)
      refresh()
      return
    }
    refresh()
    onClose()
  }

  async function provisionKey() {
    if (!project) return
    setActionError('')
    try {
      const result = await projectProvisionKey({ project_id: project.id })
      if (result.created && result.full_secret) {
        setJustIssuedSecret(result.full_secret)
        setCopied(false)
        refresh()
      }
    } catch (caught) {
      setOpError(
        describeError(caught, copy('配发失败，请重试。', 'Could not issue the key. Try again.'))
      )
    }
  }

  async function toggleKeyStatus() {
    if (!projectKey) return
    setActionError('')
    try {
      await apikeySetStatus({
        key_id: projectKey.id,
        status: projectKey.status === 'active' ? 'disabled' : 'active'
      })
      refresh()
    } catch (caught) {
      // Enabling the key of a disabled project is rejected with a generic
      // conflict code; explain the actual precondition instead.
      const ownerInactive =
        caught instanceof ApiError &&
        caught.code === ErrorCode.CONFLICT &&
        project?.status !== 'active'
      setOpError(
        ownerInactive
          ? copy(
              '项目已停用，无法启用其 API Key；请先在项目列表中启用该项目。',
              'The project is disabled, so its API key cannot be enabled. Enable the project from the project list first.'
            )
          : describeError(
              caught,
              copy('状态更新失败，请重试。', 'Could not update the status. Try again.')
            )
      )
    }
  }

  async function copyIssuedSecret(secret: string) {
    const copiedResult = await copyTextToClipboard(secret)
    if (copiedResult.ok) setCopied(true)
  }

  return (
    <OverlayDrawer
      open
      style={{ width: '50vw', minWidth: 'min(24rem, 100vw)', maxWidth: '100vw' }}
      onOpenChange={(_, data) => {
        if (!data.open && !saving) onClose()
      }}>
      <DrawerHeader>
        <div className="flex items-center justify-between gap-4">
          <DrawerHeaderTitle>
            {stage === 'form'
              ? copy('创建项目', 'Create project')
              : copy(`项目：${project?.name ?? ''}`, `Project: ${project?.name ?? ''}`)}
          </DrawerHeaderTitle>
          <Button
            appearance="subtle"
            icon={<X />}
            aria-label={copy('关闭', 'Close')}
            disabled={saving}
            onClick={onClose}
          />
        </div>
      </DrawerHeader>
      {stage === 'form' ? (
        <form className="flex min-h-0 flex-1 flex-col" onSubmit={submit}>
          <DrawerBody className="space-y-5 pt-1">
            <Field label={copy('项目名称', 'Project name')} required>
              <Input
                value={name}
                placeholder={copy('例如：数据平台', 'For example: Data platform')}
                disabled={saving}
                onChange={(_, data) => setName(data.value)}
              />
            </Field>
            <Field label={copy('项目描述', 'Description')}>
              <Textarea
                rows={3}
                value={description}
                placeholder={copy('这个项目的用途…', 'What this project is for…')}
                disabled={saving}
                onChange={event => setDescription(event.target.value)}
              />
            </Field>
            <Field label={copy('绑定成员', 'Bind members')}>
              <MemberTransfer
                boundMembers={NO_BOUND_MEMBERS}
                selected={selectedMembers}
                onChange={setSelectedMembers}
                disabled={saving}
                copy={copy}
              />
            </Field>
            <Field label={copy('API Key', 'API key')}>
              <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '创建项目时自动配发（每项目仅一把），限额在下方设置。',
                  'Issued automatically with the project (one per project); set the limits below.'
                )}
              </Text>
            </Field>
            {limitValues ? (
              <div className="grid gap-3 sm:grid-cols-3">
                <Field label={copy('日额度 USD', 'Daily USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={limitValues.day}
                    disabled={saving}
                    onChange={(_, data) =>
                      setLimitValues(current => (current ? { ...current, day: data.value } : current))
                    }
                  />
                </Field>
                <Field label={copy('7 日额度 USD', '7-day USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={limitValues.week}
                    disabled={saving}
                    onChange={(_, data) =>
                      setLimitValues(current => (current ? { ...current, week: data.value } : current))
                    }
                  />
                </Field>
                <Field label={copy('30 日额度 USD', '30-day USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={limitValues.month}
                    disabled={saving}
                    onChange={(_, data) =>
                      setLimitValues(current =>
                        current ? { ...current, month: data.value } : current
                      )
                    }
                  />
                </Field>
              </div>
            ) : null}
            {formError ? (
              <MessageBar intent="error">
                <MessageBarBody>{formError}</MessageBarBody>
              </MessageBar>
            ) : null}
          </DrawerBody>
          <DrawerFooter className="border-t border-ui-border">
            <Button appearance="secondary" disabled={saving} onClick={onClose}>
              {copy('取消', 'Cancel')}
            </Button>
            <Button appearance="primary" type="submit" disabled={saving || !limitValues}>
              {saving && phase ? phase : copy('创建项目', 'Create project')}
            </Button>
          </DrawerFooter>
        </form>
      ) : (
        <form className="flex min-h-0 flex-1 flex-col" onSubmit={saveAll}>
          <DrawerBody className="space-y-5 pt-1">
            {justIssuedSecret ? (
              <MessageBar intent="warning">
                <MessageBarBody>
                  <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                    {copy(
                      '项目 Key 已创建，完整密钥仅此一次展示，请立即复制分发。',
                      'The project key was created. The full secret is shown exactly once; copy and distribute it now.'
                    )}
                  </Text>
                  <div className="mt-2 flex flex-wrap items-center gap-2">
                    <code className="rounded-ui-md border border-ui-border bg-ui-muted px-3 py-2 font-mono text-sm break-all">
                      {justIssuedSecret}
                    </code>
                    <Button
                      appearance="secondary"
                      icon={copied ? <Check /> : <Copy />}
                      onClick={() => void copyIssuedSecret(justIssuedSecret)}>
                      {copied ? copy('已复制', 'Copied') : copy('复制密钥', 'Copy key')}
                    </Button>
                  </div>
                </MessageBarBody>
              </MessageBar>
            ) : null}
            {actionError ? (
              <MessageBar intent="error">
                <MessageBarBody>{actionError}</MessageBarBody>
              </MessageBar>
            ) : null}

            <Field label={copy('项目名称', 'Project name')} required>
              <Input
                value={profileName}
                placeholder={copy('例如：数据平台', 'For example: Data platform')}
                disabled={saving}
                onChange={(_, data) => setProfileName(data.value)}
              />
            </Field>
            <Field label={copy('项目描述', 'Description')}>
              <Textarea
                rows={3}
                value={profileDescription}
                placeholder={copy('这个项目的用途…', 'What this project is for…')}
                disabled={saving}
                onChange={event => setProfileDescription(event.target.value)}
              />
            </Field>
            <Field label={copy('绑定成员', 'Bind members')}>
              {stagedMembers ? (
                <MemberTransfer
                  boundMembers={project?.members ?? NO_BOUND_MEMBERS}
                  selected={stagedMembers}
                  onChange={setStagedMembers}
                  disabled={saving}
                  copy={copy}
                />
              ) : (
                <Text size={200}>{copy('正在读取成员…', 'Loading members…')}</Text>
              )}
            </Field>

            <Field label={copy('API Key', 'API key')}>
              {keysQuery.isLoading ? (
                <Text size={200}>{copy('正在读取 Key…', 'Loading the key…')}</Text>
              ) : projectKey ? (
                <div>
                  <div className="border-ui-border bg-ui-background flex items-center gap-3 rounded-ui-md border px-3 py-2.5">
                    <Text size={200} style={mono} className="flex-1 truncate">
                      {projectKey.request_prefix}
                    </Text>
                    <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap">
                      <span
                        className="h-2 w-2 rounded-full"
                        style={{
                          backgroundColor:
                            projectKey.status === 'active'
                              ? tokens.colorPaletteGreenForeground1
                              : tokens.colorNeutralForeground3
                        }}
                      />
                      <Text size={200}>
                        {projectKey.status === 'active'
                          ? copy('已启用', 'Enabled')
                          : copy('已停用', 'Disabled')}
                      </Text>
                    </span>
                    <Button
                      appearance="subtle"
                      size="small"
                      style={{
                        color:
                          projectKey.status === 'active'
                            ? tokens.colorPaletteRedForeground1
                            : tokens.colorPaletteGreenForeground1
                      }}
                      disabled={
                        saving || (projectKey.status !== 'active' && project?.status !== 'active')
                      }
                      onClick={() => void toggleKeyStatus()}>
                      {projectKey.status === 'active' ? copy('停用', 'Disable') : copy('启用', 'Enable')}
                    </Button>
                  </div>
                  {project?.status !== 'active' && projectKey.status !== 'active' ? (
                    <Text
                      size={200}
                      style={{ color: tokens.colorNeutralForeground3, marginTop: 6 }}>
                      {copy(
                        '项目已停用；请先在项目列表中启用该项目，再启用此 Key。',
                        'The project is disabled; enable it from the project list before enabling this key.'
                      )}
                    </Text>
                  ) : null}
                </div>
              ) : (
                <div className="flex flex-wrap items-center gap-3">
                  <Badge appearance="tint" color="warning">
                    {copy('未配 Key', 'No key')}
                  </Badge>
                  <Button
                    appearance="primary"
                    icon={<KeyRound className="h-4 w-4" />}
                    disabled={saving}
                    onClick={() => void provisionKey()}>
                    {copy('配发 Key', 'Issue key')}
                  </Button>
                </div>
              )}
            </Field>
            {projectKey && keyLimits ? (
              <div className="grid gap-3 sm:grid-cols-3">
                <Field label={copy('日额度 USD', 'Daily USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={keyLimits.day}
                    disabled={saving}
                    onChange={(_, data) =>
                      setKeyLimits(current => (current ? { ...current, day: data.value } : current))
                    }
                  />
                </Field>
                <Field label={copy('7 日额度 USD', '7-day USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={keyLimits.week}
                    disabled={saving}
                    onChange={(_, data) =>
                      setKeyLimits(current => (current ? { ...current, week: data.value } : current))
                    }
                  />
                </Field>
                <Field label={copy('30 日额度 USD', '30-day USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={keyLimits.month}
                    disabled={saving}
                    onChange={(_, data) =>
                      setKeyLimits(current => (current ? { ...current, month: data.value } : current))
                    }
                  />
                </Field>
              </div>
            ) : null}
            {readyDirty ? (
              <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy(
                  `待保存：${[
                    profileDirty ? copy('资料', 'profile') : '',
                    limitsDirty ? copy('限额', 'limits') : '',
                    memberDirty
                      ? copy(
                          `成员 +${memberAdds.length}/-${memberRemoves.length}`,
                          `members +${memberAdds.length}/-${memberRemoves.length}`
                        )
                      : ''
                  ]
                    .filter(Boolean)
                    .join('、')}`,
                  `Pending: ${[
                    profileDirty ? 'profile' : '',
                    limitsDirty ? 'limits' : '',
                    memberDirty ? `members +${memberAdds.length}/-${memberRemoves.length}` : ''
                  ]
                    .filter(Boolean)
                    .join(', ')}`
                )}
              </Text>
            ) : null}
          </DrawerBody>
          <DrawerFooter className="border-t border-ui-border">
            <Button appearance="secondary" disabled={saving} onClick={onClose}>
              {copy('关闭', 'Close')}
            </Button>
            <Button appearance="primary" type="submit" disabled={saving || !readyDirty}>
              {saving ? copy('保存中…', 'Saving…') : copy('保存修改', 'Save changes')}
            </Button>
          </DrawerFooter>
        </form>
      )}
      <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
    </OverlayDrawer>
  )
}

const TRANSFER_PAGE_SIZE = 20
const NO_BOUND_MEMBERS: TransferMember[] = []

/**
 * Dual-panel member transfer. The left panel searches platform members on the
 * server (debounced keyword) and appends the next page as it scrolls; the
 * header checkbox toggles the loaded rows. The right panel mirrors the
 * selection with per-row removal and reveals more rows as it scrolls. Both
 * panels scroll independently.
 */
function MemberTransfer({
  boundMembers,
  selected,
  onChange,
  disabled,
  copy
}: {
  boundMembers: TransferMember[]
  selected: Set<string>
  onChange: (next: Set<string>) => void
  disabled?: boolean
  copy: (zh: string, en: string) => string
}) {
  const [query, setQuery] = useState('')
  const [search, setSearch] = useState('')
  const [visibleCount, setVisibleCount] = useState(TRANSFER_PAGE_SIZE)

  // Debounce the keyword so typing does not fire a request per keystroke.
  useEffect(() => {
    const timer = setTimeout(() => setSearch(query.trim()), 300)
    return () => clearTimeout(timer)
  }, [query])

  const candidatesQuery = useInfiniteQuery({
    queryKey: ['members', 'transfer', search],
    queryFn: ({ pageParam }) =>
      memberList({
        q: search || undefined,
        access_status: 'active',
        page: pageParam,
        page_size: TRANSFER_PAGE_SIZE
      }),
    initialPageParam: 1,
    getNextPageParam: lastPage => (lastPage.has_next ? lastPage.page + 1 : undefined)
  })

  const loaded = useMemo(
    () => candidatesQuery.data?.pages.flatMap(page => page.items) ?? [],
    [candidatesQuery.data]
  )
  // Member details accumulate across pages; bound members are seeded so the
  // right panel can render selections that are not on the current left page.
  const details = useMemo(() => {
    const map = new Map<string, TransferMember>()
    for (const member of boundMembers) map.set(member.user_id, member)
    for (const member of loaded) map.set(member.user_id, member)
    return map
  }, [boundMembers, loaded])

  const selectedMembers = useMemo(
    () =>
      [...selected]
        .map(userID => details.get(userID))
        .filter((member): member is TransferMember => Boolean(member)),
    [selected, details]
  )
  const visibleSelected = selectedMembers.slice(0, visibleCount)

  const total = candidatesQuery.data?.pages[0]?.total ?? 0
  const loadedUnselected = loaded.filter(member => !selected.has(member.user_id))
  const allLoadedSelected = loaded.length > 0 && loadedUnselected.length === 0
  const someLoadedSelected = loaded.some(member => selected.has(member.user_id))
  const headerState: boolean | 'mixed' = allLoadedSelected
    ? true
    : someLoadedSelected
      ? 'mixed'
      : false

  function toggle(userID: string) {
    const next = new Set(selected)
    if (next.has(userID)) next.delete(userID)
    else next.add(userID)
    onChange(next)
  }

  function toggleAllLoaded() {
    const next = new Set(selected)
    if (allLoadedSelected) {
      for (const member of loaded) next.delete(member.user_id)
    } else {
      for (const member of loaded) next.add(member.user_id)
    }
    onChange(next)
  }

  function clearAll() {
    onChange(new Set())
  }

  function handleCandidateScroll(event: React.UIEvent<HTMLDivElement>) {
    const element = event.currentTarget
    if (
      element.scrollTop + element.clientHeight >= element.scrollHeight - 32 &&
      candidatesQuery.hasNextPage &&
      !candidatesQuery.isFetchingNextPage
    ) {
      void candidatesQuery.fetchNextPage()
    }
  }

  function handleSelectedScroll(event: React.UIEvent<HTMLDivElement>) {
    const element = event.currentTarget
    if (
      element.scrollTop + element.clientHeight >= element.scrollHeight - 32 &&
      visibleCount < selectedMembers.length
    ) {
      setVisibleCount(count => count + TRANSFER_PAGE_SIZE)
    }
  }

  const panelClass =
    'bg-ui-background border-ui-border flex h-80 flex-col overflow-hidden rounded-ui-md border'
  const headerClass = 'border-ui-border flex h-12 items-center gap-2 border-b px-3'

  return (
    <div className="grid grid-cols-2 gap-3">
      <div className={panelClass}>
        <div className={headerClass}>
          <Checkbox
            aria-label={copy('全选当前已加载的成员', 'Select all loaded members')}
            checked={headerState}
            disabled={disabled || loaded.length === 0}
            onChange={() => toggleAllLoaded()}
          />
          <div className="min-w-0 flex-1">
            <SearchBox
              aria-label={copy('搜索可选成员', 'Search members')}
              placeholder={copy('搜索可选成员', 'Search members')}
              value={query}
              onChange={(_, data) => setQuery(data.value)}
            />
          </div>
          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
            {total}
          </Text>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-1.5" onScroll={handleCandidateScroll}>
          {candidatesQuery.isLoading ? (
            <Text size={200} style={{ color: tokens.colorNeutralForeground3, padding: 8 }}>
              {copy('正在读取成员…', 'Loading members…')}
            </Text>
          ) : candidatesQuery.isError ? (
            <Text size={200} style={{ color: tokens.colorPaletteRedForeground1, padding: 8 }}>
              {copy('成员加载失败，请重试', 'Could not load members; retry')}
            </Text>
          ) : loaded.length ? (
            <div className="flex flex-col">
              {loaded.map(member => {
                const isSelected = selected.has(member.user_id)
                return (
                  <button
                    key={member.user_id}
                    type="button"
                    disabled={disabled}
                    onClick={() => toggle(member.user_id)}
                    className={`flex w-full items-center gap-2.5 rounded-ui-sm px-2 py-1.5 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
                      isSelected ? 'bg-ui-accent' : 'hover:bg-ui-accent/50'
                    }`}>
                    <span className="pointer-events-none shrink-0">
                      <Checkbox aria-hidden checked={isSelected} tabIndex={-1} />
                    </span>
                    <MemberAvatar member={member} />
                    <span className="flex min-w-0 flex-col">
                      <span className="truncate text-sm text-ui-foreground">{member.name}</span>
                      {member.email ? (
                        <span className="truncate text-xs text-ui-muted-foreground">
                          {member.email}
                        </span>
                      ) : null}
                    </span>
                  </button>
                )
              })}
              {candidatesQuery.isFetchingNextPage ? (
                <Text
                  size={200}
                  style={{ color: tokens.colorNeutralForeground3, padding: 8, textAlign: 'center' }}>
                  {copy('加载中…', 'Loading…')}
                </Text>
              ) : null}
            </div>
          ) : (
            <Text size={200} style={{ color: tokens.colorNeutralForeground3, padding: 8 }}>
              {search ? copy('未找到匹配的成员', 'No matching members') : copy('暂无可选成员', 'No candidates')}
            </Text>
          )}
        </div>
      </div>
      <div className={panelClass}>
        <div className={`${headerClass} justify-between`}>
          <Text size={200} weight="semibold">
            {copy('已选成员', 'Selected')}
          </Text>
          <div className="flex items-center gap-2">
            <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
              {selected.size}
            </Text>
            {selected.size ? (
              <Button
                variant="link"
                size="small"
                className="h-auto px-0 hover:no-underline hover:opacity-80"
                disabled={disabled}
                onClick={clearAll}>
                {copy('清空', 'Clear')}
              </Button>
            ) : null}
          </div>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-1.5" onScroll={handleSelectedScroll}>
          {selectedMembers.length ? (
            <ul className="flex flex-col">
              {visibleSelected.map(member => (
                <li
                  key={member.user_id}
                  className="flex items-center gap-2.5 rounded-ui-sm px-2 py-1.5 transition-colors hover:bg-ui-accent/50">
                  <MemberAvatar member={member} />
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate text-sm text-ui-foreground">{member.name}</span>
                    {member.email ? (
                      <span className="truncate text-xs text-ui-muted-foreground">
                        {member.email}
                      </span>
                    ) : null}
                  </span>
                  <button
                    type="button"
                    aria-label={copy('移除', 'Remove')}
                    disabled={disabled}
                    className="text-ui-muted-foreground shrink-0 rounded-ui-sm p-1 transition-colors hover:text-ui-foreground disabled:cursor-not-allowed disabled:opacity-50"
                    onClick={() => toggle(member.user_id)}>
                    <X className="h-3.5 w-3.5" />
                  </button>
                </li>
              ))}
              {visibleCount < selectedMembers.length ? (
                <li
                  className="px-2 py-1.5 text-center text-xs"
                  style={{ color: tokens.colorNeutralForeground3 }}>
                  {copy(
                    `已显示 ${visibleSelected.length}/${selectedMembers.length}，下滑加载更多`,
                    `Showing ${visibleSelected.length}/${selectedMembers.length}; scroll for more`
                  )}
                </li>
              ) : null}
            </ul>
          ) : (
            <Text size={200} style={{ color: tokens.colorNeutralForeground3, padding: 8 }}>
              {copy('尚未选择成员', 'Nothing selected yet')}
            </Text>
          )}
        </div>
      </div>
    </div>
  )
}
