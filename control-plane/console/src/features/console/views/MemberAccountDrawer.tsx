import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Check, Copy, Eye, EyeOff, X } from 'lucide-react'

import {
  memberCreate,
  memberSpendLimits,
  memberSpendLimitsUpdate,
  memberUpdate
} from '@/api/endpoints/workspace'
import { ApiError, errorMessage } from '@/api/errors'
import type { Member } from '@/api/types'
import { Button } from '@/components/ui/button'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { Field, Input } from '@/components/ui/forms'
import { MessageBar, MessageBarBody, Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import {
  DialogDescription,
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

  // Edit mode reads the member's current limits; saving stays disabled until
  // they load so an unread limit is never overwritten with "unlimited".
  const limitsQuery = useQuery({
    queryKey: ['member/spend_limits', member?.user_id],
    queryFn: () => memberSpendLimits({ user_id: member!.user_id }),
    enabled: !isCreate && Boolean(member?.user_id)
  })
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
        const result = await memberCreate({
          name: name.trim(),
          email: email.trim(),
          password,
          locale: toUserLocale(locale),
          role,
          access_status: accessStatus,
          ...editorValuesToLimitPayload(limitValues)
        })
        setName(result.member.name)
        setEmail(result.member.email)
        setConfirm('')
        setVisible(false)
        setCreated(true)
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
        caught instanceof ApiError
          ? errorMessage(caught.code, toUserLocale(locale))
          : caught instanceof Error
            ? caught.message
            : copy('保存失败，请重试。', 'Could not save. Please retry.')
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
          <DialogDescription className="mt-2">
            {isCreate
              ? created
                ? copy(
                    '将以下账户信息交给员工，即可直接登录。',
                    'Share these account details with the employee so they can sign in.'
                  )
                : copy(
                    '设置员工的登录账户、额度与初始密码，创建后立即可用。',
                    'Set the employee’s account, spending limits and initial password. The account is ready immediately.'
                  )
              : copy(
                  '更新成员的资料、角色、状态与金额额度。',
                  'Update the member’s profile, role, status and spending limits.'
                )}
          </DialogDescription>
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
                <p className="text-xs leading-5 text-ui-muted-foreground">
                  {copy(
                    '员工登录后可以在“个人信息 → 登录密码”中自行修改密码。',
                    'Employees can change their password under Profile → Login password after signing in.'
                  )}
                </p>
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
              <p className="mt-2 text-xs leading-5 text-ui-muted-foreground">
                {copy('留空表示不限额度。', 'Leave a field empty for no limit.')}
              </p>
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

function SegmentedOption<T extends string>({
  value,
  current,
  label,
  disabled,
  onSelect
}: {
  value: T
  current: T
  label: string
  disabled?: boolean
  onSelect: (value: T) => void
}) {
  const selected = value === current
  return (
    <button
      type="button"
      role="radio"
      aria-checked={selected}
      disabled={disabled}
      onClick={() => onSelect(value)}
      className={`h-9 flex-1 rounded-ui-md text-sm font-medium transition-all focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ui-ring disabled:pointer-events-none ${
        selected
          ? 'bg-ui-primary text-ui-primary-foreground shadow-xs'
          : 'text-ui-muted-foreground hover:bg-ui-accent/60 hover:text-ui-foreground'
      }`}>
      {label}
    </button>
  )
}
