import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Ban, Check, Copy, Eye, EyeOff, KeyRound, Play, RefreshCw, X } from 'lucide-react'

import { apikeyList, apikeyReassign, apikeySetStatus } from '@/api/endpoints/apikey'
import {
  memberCreate,
  memberSpendLimits,
  memberSpendLimitsUpdate,
  memberUpdate
} from '@/api/endpoints/workspace'
import { requestErrorMessage } from '@/api/errors'
import type { ApiKey, Member } from '@/api/types'
import { Button } from '@/components/ui/button'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { Field, Input } from '@/components/ui/forms'
import { SegmentedOption } from '@/components/ui/segmented'
import { Badge, MessageBar, MessageBarBody, Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle,
  DrawerBody,
  DrawerFooter,
  DrawerHeader,
  DrawerHeaderTitle,
  OverlayDrawer
} from '@/components/ui/dialog'
import { useI18n } from '@/i18n/I18nProvider'
import { toUserLocale } from '@/i18n/locale'
import { copyTextToClipboard } from '@/lib/clipboard'
import { usePlatform } from '@/state/PlatformContext'

import {
  editorValuesToLimitPayload,
  limitsToEditorValues,
  type LimitEditorValues
} from './keyMembersViewModel'

const LIMIT_PATTERN = /^\d+(\.\d{1,2})?$/
const mono: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
}

export default function MemberAccountDrawer({
  mode,
  member,
  onClose,
  onSaved
}: {
  mode: 'create' | 'edit'
  member?: Member | null
  onClose: () => void
  onSaved: () => void
}) {
  const isCreate = mode === 'create'
  const { copy, locale } = useI18n()
  const { settings, loading: settingsLoading } = usePlatform()
  const queryClient = useQueryClient()
  const [name, setName] = useState(member?.name ?? '')
  const [email, setEmail] = useState(member?.email ?? '')
  const [role, setRole] = useState<'admin' | 'member'>(member?.role === 'admin' ? 'admin' : 'member')
  const [accessStatus, setAccessStatus] = useState<'active' | 'suspended'>(
    member?.access_status === 'suspended' ? 'suspended' : 'active'
  )
  const [limitValues, setLimitValues] = useState<LimitEditorValues | null>(null)
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [visible, setVisible] = useState(false)
  const [confirmVisible, setConfirmVisible] = useState(false)
  const [saving, setSaving] = useState(false)
  const [created, setCreated] = useState(false)
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState('')
  const [opError, setOpError] = useState('')
  const [notice, setNotice] = useState('')
  const [issuedSecret, setIssuedSecret] = useState<string | null>(null)
  const [confirmReassign, setConfirmReassign] = useState(false)

  // Edit mode reads the member's current limits; saving stays disabled until
  // they load so an unread limit is never overwritten with "unlimited".
  const limitsQuery = useQuery({
    queryKey: ['member/spend_limits', member?.user_id],
    queryFn: () => memberSpendLimits({ user_id: member!.user_id }),
    enabled: !isCreate && Boolean(member?.user_id)
  })
  const personalKeyQuery = useQuery({
    queryKey: ['member/personal-apikey', member?.user_id],
    queryFn: () =>
      apikeyList({
        user_id: member!.user_id,
        scope_type: 'user',
        page: 1,
        page_size: 1
      }),
    enabled: !isCreate && Boolean(member?.user_id)
  })
  const personalKey = personalKeyQuery.data?.items[0] ?? null

  const reassignKey = useMutation({
    mutationFn: () => apikeyReassign({ user_id: member!.user_id }, { success: false }),
    onSuccess: result => {
      setIssuedSecret(result.full_secret ?? null)
      setConfirmReassign(false)
      setNotice(
        personalKey
          ? copy('个人 API Key 已重新分配。', 'Personal API key reassigned.')
          : copy('个人 API Key 已分配。', 'Personal API key assigned.')
      )
      void queryClient.invalidateQueries({ queryKey: ['member/personal-apikey', member?.user_id] })
      void queryClient.invalidateQueries({ queryKey: ['platform/apikeys'] })
      // Keep the drawer open so the issued-secret dialog and notice stay visible.
    },
    onError: caught => {
      setConfirmReassign(false)
      setOpError(
        requestErrorMessage(
          caught,
          toUserLocale(locale),
          copy('分配失败，请重试。', 'Could not assign the key. Please retry.')
        )
      )
    }
  })

  const toggleKeyStatus = useMutation({
    mutationFn: (next: ApiKey['status']) =>
      apikeySetStatus({ key_id: personalKey!.id, status: next }, { success: false }),
    onSuccess: (_, next) => {
      setNotice(
        next === 'active'
          ? copy('个人 API Key 已启用。', 'Personal API key enabled.')
          : copy('个人 API Key 已停用。', 'Personal API key disabled.')
      )
      void queryClient.invalidateQueries({ queryKey: ['member/personal-apikey', member?.user_id] })
      void queryClient.invalidateQueries({ queryKey: ['platform/apikeys'] })
      // Keep the drawer open so the status change and notice stay visible.
    },
    onError: caught => {
      setOpError(
        requestErrorMessage(
          caught,
          toUserLocale(locale),
          copy('更新密钥状态失败，请重试。', 'Could not update key status. Please retry.')
        )
      )
    }
  })

  const keyBusy = reassignKey.isPending || toggleKeyStatus.isPending
  const memberDisabled = accessStatus !== 'active'

  useEffect(() => {
    if (!isCreate && limitsQuery.data) setLimitValues(limitsToEditorValues(limitsQuery.data))
  }, [isCreate, limitsQuery.data])

  // Create mode prefills the platform default limits as concrete values once
  // the settings query settles; the admin can still clear or change them.
  useEffect(() => {
    if (!isCreate || limitValues || settingsLoading) return
    const defaults = settings?.api_key_default_limits
    setLimitValues({
      day: defaults?.day_limit_usd == null ? '' : String(defaults.day_limit_usd),
      week: defaults?.d7_limit_usd == null ? '' : String(defaults.d7_limit_usd),
      month: defaults?.d30_limit_usd == null ? '' : String(defaults.d30_limit_usd)
    })
  }, [isCreate, limitValues, settings, settingsLoading])

  const limitsReady = limitValues !== null && (isCreate || !limitsQuery.isError)

  async function submit() {
    if (saving) return
    setError('')
    setNotice('')
    if (!name.trim() || !email.trim()) {
      setError(copy('请填写姓名和邮箱。', 'Enter a name and email address.'))
      return
    }
    if (!limitValues) return
    for (const value of [limitValues.day, limitValues.week, limitValues.month]) {
      if (value.trim() && !LIMIT_PATTERN.test(value.trim())) {
        setError(
          copy(
            '额度需为不小于 0 的数字，最多两位小数；留空表示不限。',
            'Limits must be non-negative numbers with at most two decimals; leave empty for unlimited.'
          )
        )
        return
      }
    }
    if (isCreate) {
      if (password.length < 8 || !/[A-Za-z]/.test(password) || !/\d/.test(password)) {
        setError(
          copy(
            '密码至少 8 位，并同时包含字母和数字。',
            'Use at least 8 characters with letters and numbers.'
          )
        )
        return
      }
      if (password !== confirm) {
        setError(copy('两次输入的密码不一致。', 'Passwords do not match.'))
        return
      }
    }
    setSaving(true)
    try {
      if (isCreate) {
        const result = await memberCreate(
          {
            name: name.trim(),
            email: email.trim(),
            password,
            locale: toUserLocale(locale),
            role,
            access_status: accessStatus,
            ...editorValuesToLimitPayload(limitValues)
          }
        )
        setName(result.member.name)
        setEmail(result.member.email)
        setConfirm('')
        setVisible(false)
        setCreated(true)
        onSaved()
        onClose()
      } else if (member) {
        await memberUpdate({
          user_id: member.user_id,
          name: name.trim(),
          email: email.trim(),
          role,
          access_status: accessStatus
        })
        await memberSpendLimitsUpdate({
          user_id: member.user_id,
          ...editorValuesToLimitPayload(limitValues)
        })
        setNotice(copy('成员信息已保存。', 'Member details saved.'))
      }
      onSaved()
    } catch (caught) {
      setOpError(
        requestErrorMessage(
          caught,
          toUserLocale(locale),
          copy('保存失败，请重试。', 'Could not save. Please retry.')
        )
      )
    } finally {
      setSaving(false)
    }
  }

  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    void submit()
  }

  async function copyCredentials() {
    const text = [
      `${copy('登录地址', 'Sign-in URL')}: ${new URL('/login', window.location.origin).href}`,
      `${copy('账户', 'Account')}: ${email}`,
      `${copy('初始密码', 'Initial password')}: ${password}`,
      copy(
        '登录后可在“个人信息”中修改密码。',
        'You can change your password in Profile after signing in.'
      )
    ].join('\n')
    const result = await copyTextToClipboard(text)
    setCopied(result.ok)
    setOpError(
      result.ok
        ? ''
        : copy(
            '复制失败，请手动复制账户和初始密码。',
            'Copy failed. Copy the account and initial password manually.'
          )
    )
  }

  return (
    <>
      <OverlayDrawer
        open
        onOpenChange={(_, data) => {
          if (!data.open && !saving) onClose()
        }}>
        <DrawerHeader>
          <div className="flex items-center justify-between gap-4">
            <DrawerHeaderTitle>
              {isCreate
                ? created
                  ? copy('账户已创建', 'Account created')
                  : copy('创建账户', 'Create account')
                : copy('编辑成员', 'Edit member')}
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
        <form className="flex min-h-0 flex-1 flex-col" onSubmit={onSubmit}>
          <DrawerBody className="space-y-5 pt-1">
            {error ? (
              <MessageBar intent="error">
                <MessageBarBody>{error}</MessageBarBody>
              </MessageBar>
            ) : null}
            {created ? (
              <MessageBar intent="success">
                <MessageBarBody>
                  {copy(
                    '账户已启用，并已创建固定个人 API Key。',
                    'The account is active and its fixed personal API key has been created.'
                  )}
                </MessageBarBody>
              </MessageBar>
            ) : notice ? (
              <MessageBar intent="success">
                <MessageBarBody>{notice}</MessageBarBody>
              </MessageBar>
            ) : null}
            <SectionTitle>{copy('基本信息', 'Basic information')}</SectionTitle>
            <Field label={copy('姓名', 'Name')} required={!created}>
              <Input
                autoComplete="off"
                value={name}
                readOnly={created}
                disabled={saving}
                onChange={(_, data) => setName(data.value)}
              />
            </Field>
            <Field label={copy('邮箱（登录账户）', 'Email (sign-in account)')} required={!created}>
              <Input
                type="email"
                autoComplete="off"
                value={email}
                readOnly={created}
                disabled={saving}
                onChange={(_, data) => setEmail(data.value)}
              />
            </Field>
            {isCreate ? (
              <>
                <Field
                  label={copy('初始密码', 'Initial password')}
                  required={!created}
                  hint={
                    created
                      ? copy(
                          '关闭后不再显示初始密码。',
                          'The initial password will no longer be shown after closing.'
                        )
                      : copy(
                          '至少 8 位，同时包含字母和数字。',
                          'At least 8 characters with letters and numbers.'
                        )
                  }>
                  <Input
                    type={visible ? 'text' : 'password'}
                    autoComplete="new-password"
                    value={password}
                    readOnly={created}
                    disabled={saving}
                    onChange={(_, data) => setPassword(data.value)}
                    contentAfter={
                      <Button
                        appearance="subtle"
                        size="small"
                        icon={visible ? <EyeOff /> : <Eye />}
                        aria-label={
                          visible
                            ? copy('隐藏初始密码', 'Hide initial password')
                            : copy('显示初始密码', 'Show initial password')
                        }
                        aria-pressed={visible}
                        disabled={saving}
                        onClick={() => setVisible(value => !value)}
                      />
                    }
                  />
                </Field>
                {!created ? (
                  <Field label={copy('确认初始密码', 'Confirm initial password')} required>
                    <Input
                      type={confirmVisible ? 'text' : 'password'}
                      autoComplete="new-password"
                      value={confirm}
                      disabled={saving}
                      onChange={(_, data) => setConfirm(data.value)}
                      contentAfter={
                        <Button
                          appearance="subtle"
                          size="small"
                          icon={confirmVisible ? <EyeOff /> : <Eye />}
                          aria-label={
                            confirmVisible
                              ? copy('隐藏确认密码', 'Hide password confirmation')
                              : copy('显示确认密码', 'Show password confirmation')
                          }
                          aria-pressed={confirmVisible}
                          disabled={saving}
                          onClick={() => setConfirmVisible(value => !value)}
                        />
                      }
                    />
                  </Field>
                ) : null}
              </>
            ) : null}
            <SectionTitle>{copy('角色与状态', 'Role & status')}</SectionTitle>
            <Field
              label={copy('角色', 'Role')}
              required={!created}
              hint={
                created
                  ? undefined
                  : copy(
                      '管理员可管理成员、供应商与平台设置。',
                      'Administrators manage members, providers and platform settings.'
                    )
              }>
              <div
                role="radiogroup"
                aria-label={copy('角色', 'Role')}
                className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
                <SegmentedOption
                  value="member"
                  current={role}
                  label={copy('普通成员', 'Member')}
                  disabled={saving || created}
                  onSelect={setRole}
                />
                <SegmentedOption
                  value="admin"
                  current={role}
                  label={copy('管理员', 'Administrator')}
                  disabled={saving || created}
                  onSelect={setRole}
                />
              </div>
            </Field>
            <Field
              label={copy('状态', 'Status')}
              required={!created}
              hint={
                created ? undefined : copy('停用后该账户将无法登录。', 'Suspended accounts cannot sign in.')
              }>
              <div
                role="radiogroup"
                aria-label={copy('状态', 'Status')}
                className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
                <SegmentedOption
                  value="active"
                  current={accessStatus}
                  label={copy('开启', 'Enabled')}
                  disabled={saving || created}
                  onSelect={setAccessStatus}
                />
                <SegmentedOption
                  value="suspended"
                  current={accessStatus}
                  label={copy('停用', 'Disabled')}
                  disabled={saving || created}
                  onSelect={setAccessStatus}
                />
              </div>
            </Field>
            {!isCreate && !created ? (
              <div>
                <SectionTitle>{copy('个人 API Key', 'Personal API key')}</SectionTitle>
                <Text
                  size={200}
                  style={{
                    display: 'block',
                    marginTop: 8,
                    color: tokens.colorNeutralForeground3
                  }}>
                  {copy(
                    '每位成员最多一把个人密钥。重新分配会使旧密钥立即失效。',
                    'Each member has at most one personal key. Reassigning immediately invalidates the previous secret.'
                  )}
                </Text>
                {personalKeyQuery.isLoading ? (
                  <Text size={200} style={{ display: 'block', marginTop: 12 }}>
                    {copy('正在读取个人密钥…', 'Loading personal key…')}
                  </Text>
                ) : personalKeyQuery.isError ? (
                  <Text
                    size={200}
                    style={{
                      display: 'block',
                      marginTop: 12,
                      color: tokens.colorPaletteRedForeground1
                    }}>
                    {copy('个人密钥加载失败。', 'Could not load the personal key.')}
                  </Text>
                ) : personalKey ? (
                  <div
                    className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2 rounded-ui-md border border-ui-border p-3"
                    style={{ background: tokens.colorNeutralBackground2 }}>
                    <Badge
                      appearance="tint"
                      color={personalKey.status === 'active' ? 'success' : 'danger'}>
                      {personalKey.status === 'active'
                        ? copy('启用', 'Active')
                        : copy('停用', 'Disabled')}
                    </Badge>
                    <Text
                      size={200}
                      style={{ ...mono, color: tokens.colorNeutralForeground3 }}
                      className="min-w-0 flex-1 truncate">
                      {personalKey.request_prefix}
                    </Text>
                    <div className="ml-auto flex flex-wrap items-center gap-3">
                      <Button
                        variant="link"
                        size="small"
                        className="h-auto px-0 hover:no-underline hover:opacity-80"
                        icon={<RefreshCw className="h-3.5 w-3.5" />}
                        disabled={saving || keyBusy || memberDisabled}
                        title={
                          memberDisabled
                            ? copy('成员已停用，无法重新分配密钥。', 'The member is disabled, so the key cannot be reassigned.')
                            : copy('重新分配会使旧密钥立即失效。', 'Reassigning immediately invalidates the previous secret.')
                        }
                        onClick={() => setConfirmReassign(true)}>
                        {copy('重新分配', 'Reassign')}
                      </Button>
                      <Button
                        variant="link"
                        size="small"
                        className="h-auto px-0 hover:no-underline hover:opacity-80"
                        icon={
                          personalKey.status === 'active' ? (
                            <Ban className="h-3.5 w-3.5" />
                          ) : (
                            <Play className="h-3.5 w-3.5" />
                          )
                        }
                        disabled={
                          saving ||
                          keyBusy ||
                          (personalKey.status === 'disabled' && memberDisabled)
                        }
                        title={
                          personalKey.status === 'disabled' && memberDisabled
                            ? copy('成员已停用，无法启用密钥。', 'The member is disabled, so the key cannot be enabled.')
                            : undefined
                        }
                        onClick={() =>
                          toggleKeyStatus.mutate(
                            personalKey.status === 'active' ? 'disabled' : 'active'
                          )
                        }>
                        {personalKey.status === 'active'
                          ? copy('停用', 'Disable')
                          : copy('启用', 'Enable')}
                      </Button>
                      <Button
                        variant="link"
                        size="small"
                        className="h-auto px-0 hover:no-underline hover:opacity-80"
                        icon={<Copy className="h-3.5 w-3.5" />}
                        title={copy('复制密钥前缀', 'Copy key prefix')}
                        onClick={() => {
                          void (async () => {
                            const result = await copyTextToClipboard(personalKey.request_prefix)
                            setNotice(
                              result.ok
                                ? copy('密钥前缀已复制。', 'Key prefix copied.')
                                : copy('复制失败，请手动复制。', 'Copy failed. Copy it manually.')
                            )
                          })()
                        }}>
                        {copy('复制前缀', 'Copy prefix')}
                      </Button>
                    </div>
                  </div>
                ) : (
                  <div className="mt-3">
                    <Button
                      appearance="primary"
                      size="small"
                      icon={<KeyRound className="h-4 w-4" />}
                      disabled={
                        saving ||
                        reassignKey.isPending ||
                        accessStatus !== 'active'
                      }
                      onClick={() => reassignKey.mutate()}>
                      {copy('分配 API Key', 'Assign API key')}
                    </Button>
                  </div>
                )}
              </div>
            ) : null}
            <div>
              <SectionTitle>{copy('金额额度', 'Spending limits')}</SectionTitle>
              {!limitsReady ? (
                <Text
                  role={limitsQuery.isError ? 'alert' : undefined}
                  size={200}
                  style={{
                    display: 'block',
                    marginTop: 8,
                    color: limitsQuery.isError ? tokens.colorPaletteRedForeground1 : undefined
                  }}>
                  {limitsQuery.isError
                    ? copy(
                        '无法读取现有额度；为避免意外改为不限，已禁止保存。',
                        'Current limits could not be read; saving is disabled to avoid accidentally making them unlimited.'
                      )
                    : copy(
                        '正在读取额度；读取完成前不能保存。',
                        'Reading limits; saving is disabled until it completes.'
                      )}
                </Text>
              ) : null}
              <div className="mt-4 grid gap-3 sm:grid-cols-3">
                <Field label={copy('日额度 USD', 'Daily USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={limitValues?.day ?? ''}
                    disabled={!limitsReady || saving || created}
                    onChange={(_, data) =>
                      setLimitValues(current =>
                        current ? { ...current, day: data.value } : current
                      )
                    }
                  />
                </Field>
                <Field label={copy('7 日额度 USD', '7-day USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={limitValues?.week ?? ''}
                    disabled={!limitsReady || saving || created}
                    onChange={(_, data) =>
                      setLimitValues(current =>
                        current ? { ...current, week: data.value } : current
                      )
                    }
                  />
                </Field>
                <Field label={copy('30 日额度 USD', '30-day USD')}>
                  <Input
                    inputMode="decimal"
                    placeholder={copy('不限', 'Unlimited')}
                    value={limitValues?.month ?? ''}
                    disabled={!limitsReady || saving || created}
                    onChange={(_, data) =>
                      setLimitValues(current =>
                        current ? { ...current, month: data.value } : current
                      )
                    }
                  />
                </Field>
              </div>
            </div>
          </DrawerBody>
          <DrawerFooter className="border-t border-ui-border">
            <Button appearance="secondary" disabled={saving} onClick={onClose}>
              {created ? copy('完成', 'Done') : isCreate ? copy('取消', 'Cancel') : copy('关闭', 'Close')}
            </Button>
            {created ? (
              <Button
                appearance="primary"
                icon={copied ? <Check /> : <Copy />}
                onClick={() => void copyCredentials()}>
                {copied
                  ? copy('已复制账户信息', 'Account details copied')
                  : copy('复制账户信息', 'Copy account details')}
              </Button>
            ) : (
              <Button appearance="primary" type="submit" disabled={saving || !limitsReady}>
                {saving
                  ? copy('保存中…', 'Saving…')
                  : isCreate
                    ? copy('创建账户', 'Create account')
                    : copy('保存更改', 'Save changes')}
              </Button>
            )}
          </DrawerFooter>
        </form>
      </OverlayDrawer>
      <Dialog
        open={confirmReassign}
        onOpenChange={(_, data) => {
          if (!data.open && !reassignKey.isPending) setConfirmReassign(false)
        }}>
        <DialogSurface style={{ maxWidth: 440 }}>
          <DialogBody>
            <DialogTitle>{copy('重新分配个人 API Key？', 'Reassign personal API key?')}</DialogTitle>
            <DialogContent>
              <Text as="p" size={200} style={{ margin: 0, color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '将签发新的密钥，旧密钥立即失效。请确认该成员已准备好更新客户端配置。',
                  'A new secret will be issued and the previous one stops working immediately. Confirm the member is ready to update client credentials.'
                )}
              </Text>
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                disabled={reassignKey.isPending}
                onClick={() => setConfirmReassign(false)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                appearance="primary"
                disabled={reassignKey.isPending}
                onClick={() => reassignKey.mutate()}>
                {reassignKey.isPending
                  ? copy('分配中…', 'Assigning…')
                  : copy('确认重新分配', 'Confirm reassign')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>
      <Dialog
        open={Boolean(issuedSecret)}
        onOpenChange={(_, data) => {
          if (!data.open) setIssuedSecret(null)
        }}>
        <DialogSurface style={{ maxWidth: 520 }}>
          <DialogBody>
            <DialogTitle>{copy('新的个人 API Key', 'New personal API key')}</DialogTitle>
            <DialogContent>
              <Text as="p" size={200} style={{ margin: '0 0 12px', color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '请立即复制完整密钥。关闭后管理员无法再次查看明文，需由成员本人在个人密钥页查看。',
                  'Copy the full secret now. After closing, admins cannot view the plaintext again; the member can reveal it on their personal key page.'
                )}
              </Text>
              <Input readOnly value={issuedSecret ?? ''} style={mono} />
            </DialogContent>
            <DialogActions>
              <Button appearance="secondary" onClick={() => setIssuedSecret(null)}>
                {copy('关闭', 'Close')}
              </Button>
              <Button
                appearance="primary"
                icon={<Copy className="h-4 w-4" />}
                onClick={() => {
                  void (async () => {
                    if (!issuedSecret) return
                    const result = await copyTextToClipboard(issuedSecret)
                    if (!result.ok) {
                      setOpError(
                        copy('复制失败，请手动复制密钥。', 'Copy failed. Copy the secret manually.')
                      )
                      return
                    }
                    setNotice(copy('完整密钥已复制。', 'Full secret copied.'))
                  })()
                }}>
                {copy('复制密钥', 'Copy secret')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>
      <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
    </>
  )
}

function SectionTitle({ children }: { children: ReactNode }) {
  return (
    <div className="pt-2">
      <div aria-hidden className="h-px w-full bg-ui-border" />
      <Text size={300} weight="semibold" style={{ display: 'block', marginTop: 12 }}>
        {children}
      </Text>
    </div>
  )
}
