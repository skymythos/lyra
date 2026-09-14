import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Check, Copy, Eye, EyeOff, KeyRound, Pencil } from 'lucide-react'

import { Avatar, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/forms'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogSurface,
  DialogTitle
} from '@/components/ui/dialog'
import { Tooltip } from '@/components/ui/tooltip'
import { tokens } from '@/components/ui/tokens'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { Toast } from '@/features/console/components/Toast'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { useAuth } from '@/state/AuthContext'
import {
  accountEmailChange,
  accountPasswordChange,
  accountUpdate
} from '@/api/endpoints/auth'
import { ApiError, ErrorCode, errorMessage } from '@/api/errors'
import { copyTextToClipboard } from '@/lib/clipboard'

const EMAIL_PATTERN = /^[^@\s]+@[^@\s]+\.[^@\s]+$/
const normalizeEmail = (email: string) => email.trim().toLowerCase()

// The profile page stays intentionally minimal: read-only identity with an
// edit entry, plus a password entry point. Admin account management lives in
// the members view.
export default function ProfileView() {
  const { copy } = useI18n()
  const { user } = useAuth()
  const [editOpen, setEditOpen] = useState(false)
  const [passwordOpen, setPasswordOpen] = useState(false)
  const [emailCopied, setEmailCopied] = useState(false)
  const [toast, setToast] = useState('')
  const [opError, setOpError] = useState('')
  const copiedTimer = useRef<number | null>(null)
  useEffect(() => () => {
    if (copiedTimer.current !== null) window.clearTimeout(copiedTimer.current)
  }, [])

  async function handleCopyEmail() {
    if (!user?.email) return
    try {
      await copyTextToClipboard(user.email)
      setEmailCopied(true)
      if (copiedTimer.current !== null) window.clearTimeout(copiedTimer.current)
      copiedTimer.current = window.setTimeout(() => setEmailCopied(false), 2000)
    } catch {
      setOpError(copy('复制失败。', 'Could not copy email.'))
    }
  }

  return <>
    <ConsolePageHeader title={copy('个人信息', 'Profile')} />
    <ConsoleSection><div className="workspace-canvas" style={{ maxWidth: 760 }}>
      <ConsolePanel>
        <div className="flex items-center gap-4">
          <Avatar name={user?.name ?? 'Me'} color="colorful" size={56} style={{ flexShrink: 0 }} />
          <div className="min-w-0 flex-1">
            <Text size={400} weight="semibold" as="div" className="truncate" title={user?.name ?? undefined}>
              {user?.name ?? '—'}
            </Text>
            <div className="mt-1 flex items-center gap-1">
              <Text size={300} as="span" className="truncate" style={{ color: tokens.colorNeutralForeground3 }} title={user?.email ?? undefined}>
                {user?.email ?? ''}
              </Text>
              {user?.email ? (
                <Tooltip content={copy(emailCopied ? '已复制' : '复制邮箱', emailCopied ? 'Copied' : 'Copy email')} relationship="label">
                  <Button
                    appearance="subtle"
                    size="small"
                    aria-label={copy('复制邮箱', 'Copy email')}
                    icon={emailCopied ? <Check className="h-4 w-4" /> : <Copy className="h-4 w-4" />}
                    onClick={handleCopyEmail}
                  />
                </Tooltip>
              ) : null}
            </div>
          </div>
          <Tooltip content={copy('编辑资料', 'Edit details')} relationship="label">
            <Button
              appearance="secondary"
              size="small"
              aria-label={copy('编辑资料', 'Edit details')}
              icon={<Pencil className="h-4 w-4" />}
              onClick={() => setEditOpen(true)}
            />
          </Tooltip>
        </div>
      </ConsolePanel>
      <ConsolePanel className="mt-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0">
            <Text size={300} weight="semibold">{copy('账号安全', 'Account security')}</Text>
            <Text size={200} as="div" className="mt-1" style={{ color: tokens.colorNeutralForeground3 }}>
              {copy('定期更换密码有助于保护账号安全。', 'Change your password regularly to keep your account safe.')}
            </Text>
          </div>
          <Button appearance="primary" icon={<KeyRound className="h-4 w-4" />} onClick={() => setPasswordOpen(true)}>
            {copy('修改密码', 'Change password')}
          </Button>
        </div>
      </ConsolePanel>
    </div></ConsoleSection>
    <EditAccountDialog
      open={editOpen}
      onClose={() => setEditOpen(false)}
      onSaved={() => setToast(copy('资料已更新。', 'Profile updated.'))}
    />
    <ChangePasswordDialog
      open={passwordOpen}
      onClose={() => setPasswordOpen(false)}
      onSaved={() => setToast(copy('密码已更新。', 'Password updated.'))}
    />
    <Toast message={toast} visible={Boolean(toast)} onDismiss={() => setToast('')} />
    <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
  </>
}

function describeError(error: unknown, locale: 'zh' | 'en'): string {
  if (error instanceof ApiError) {
    if (error.is(ErrorCode.INVALID_CREDENTIALS)) {
      return locale === 'zh' ? '当前密码不正确' : 'The current password is incorrect'
    }
    return errorMessage(error.code, locale === 'zh' ? 'zh-CN' : 'en-US')
  }
  if (error instanceof Error && error.message) return error.message
  return locale === 'zh' ? '操作失败，请重试。' : 'Operation failed. Please try again.'
}

type PasswordVisibilityToggle = (
  checked: boolean,
  setChecked: (next: boolean) => void,
  label: string
) => React.ReactNode

function usePasswordVisibilityToggle(): PasswordVisibilityToggle {
  return (checked, setChecked, label) => (
    <Tooltip content={label} relationship="label">
      <Button
        appearance="subtle"
        size="small"
        type="button"
        tabIndex={-1}
        aria-label={label}
        aria-pressed={checked}
        icon={checked ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
        onClick={() => setChecked(!checked)}
      />
    </Tooltip>
  )
}

function EditAccountDialog({ open, onClose, onSaved }: { open: boolean; onClose: () => void; onSaved: () => void }) {
  const { copy, locale } = useI18n()
  const { user, refreshMe } = useAuth()
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [currentPassword, setCurrentPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [fieldErrors, setFieldErrors] = useState<{ name?: string; email?: string; current?: string }>({})
  const [formError, setFormError] = useState('')
  const [opError, setOpError] = useState('')
  const [saving, setSaving] = useState(false)
  const renderToggle = usePasswordVisibilityToggle()

  // Reopening restocks the form from the current account; saving blocks the
  // outside-click close.
  useEffect(() => {
    if (open) {
      setName(user?.name ?? '')
      setEmail(user?.email ?? '')
      setCurrentPassword(''); setShowPassword(false)
      setFieldErrors({}); setFormError(''); setOpError('')
    }
  }, [open, user?.name, user?.email])

  const emailChanged = normalizeEmail(email) !== normalizeEmail(user?.email ?? '')
  const nameChanged = name.trim() !== (user?.name ?? '')

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const errors: typeof fieldErrors = {}
    const trimmedName = name.trim()
    if (!trimmedName) errors.name = copy('姓名不能为空。', 'Name is required.')
    else if (trimmedName.length > 64) errors.name = copy('姓名不能超过 64 个字符。', 'Name must be 64 characters or fewer.')
    if (!EMAIL_PATTERN.test(email.trim())) errors.email = copy('邮箱格式不正确。', 'Enter a valid email address.')
    if (emailChanged && !currentPassword) {
      errors.current = copy('修改邮箱需要输入当前密码确认。', 'Enter your current password to change the email.')
    }
    if (Object.keys(errors).length > 0) {
      setFieldErrors(errors)
      return
    }
    setFieldErrors({}); setFormError(''); setSaving(true)
    try {
      if (nameChanged) await accountUpdate({ name: trimmedName })
      if (emailChanged) await accountEmailChange({ email: email.trim(), current: currentPassword })
      await refreshMe()
      setSaving(false)
      onSaved()
      onClose()
    } catch (error) {
      setSaving(false)
      if (error instanceof ApiError && error.is(ErrorCode.CONFLICT)) {
        setFieldErrors({ email: copy('该邮箱已被其他账号使用。', 'This email is already used by another account.') })
        return
      }
      // A wrong current password is field-level guidance on the password
      // input; every other request failure opens the shared error dialog.
      if (error instanceof ApiError && error.is(ErrorCode.INVALID_CREDENTIALS)) {
        setFormError(describeError(error, locale))
        return
      }
      setOpError(describeError(error, locale))
    }
  }

  return (
    <>
      <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
      <Dialog
        open={open}
        onOpenChange={(_, data) => {
          if (!data.open && saving) return
          onClose()
        }}>
        <DialogSurface className="sm:max-w-md">
          <DialogBody>
            <DialogTitle>{copy('编辑资料', 'Edit details')}</DialogTitle>
          <DialogDescription>
            {copy('修改登录邮箱需要通过当前密码验证。', 'Changing the login email requires your current password.')}
          </DialogDescription>
          <form onSubmit={handleSubmit} noValidate>
            <DialogContent className="flex flex-col gap-4">
              <Field
                label={copy('用户名', 'Name')}
                required
                validationState={fieldErrors.name ? 'error' : 'none'}
                validationMessage={fieldErrors.name}>
                <Input
                  required
                  maxLength={64}
                  value={name}
                  onChange={event => setName(event.currentTarget.value)}
                />
              </Field>
              <Field
                label={copy('邮箱', 'Email')}
                required
                validationState={fieldErrors.email ? 'error' : 'none'}
                validationMessage={fieldErrors.email}>
                <Input
                  required
                  type="email"
                  autoComplete="email"
                  value={email}
                  onChange={event => setEmail(event.currentTarget.value)}
                />
              </Field>
              {emailChanged ? (
                <Field
                  label={copy('当前密码', 'Current password')}
                  required
                  validationState={fieldErrors.current || formError ? 'error' : 'none'}
                  validationMessage={fieldErrors.current || formError}>
                  <Input
                    required
                    type={showPassword ? 'text' : 'password'}
                    autoComplete="current-password"
                    value={currentPassword}
                    onChange={event => setCurrentPassword(event.currentTarget.value)}
                    contentAfter={renderToggle(showPassword, setShowPassword, copy(showPassword ? '隐藏密码' : '显示密码', showPassword ? 'Hide password' : 'Show password'))}
                  />
                </Field>
              ) : null}
            </DialogContent>
            <DialogActions className="mt-5">
              <Button appearance="secondary" type="button" disabled={saving} onClick={onClose}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={saving || (!nameChanged && !emailChanged)}>
                {saving ? copy('正在保存…', 'Saving…') : copy('保存', 'Save')}
              </Button>
            </DialogActions>
          </form>
        </DialogBody>
      </DialogSurface>
      </Dialog>
    </>
  )
}

function ChangePasswordDialog({ open, onClose, onSaved }: { open: boolean; onClose: () => void; onSaved: () => void }) {
  const { copy, locale } = useI18n()
  const [currentPassword, setCurrentPassword] = useState('')
  const [nextPassword, setNextPassword] = useState('')
  const [confirmPassword, setConfirmPassword] = useState('')
  const [showCurrent, setShowCurrent] = useState(false)
  const [showNext, setShowNext] = useState(false)
  const [confirmError, setConfirmError] = useState('')
  const [formError, setFormError] = useState('')
  const [opError, setOpError] = useState('')
  const [saving, setSaving] = useState(false)
  const renderToggle = usePasswordVisibilityToggle()

  // Reopening starts from a clean form; saving blocks the outside-click close.
  useEffect(() => {
    if (open) {
      setCurrentPassword(''); setNextPassword(''); setConfirmPassword('')
      setShowCurrent(false); setShowNext(false)
      setConfirmError(''); setFormError(''); setOpError('')
    }
  }, [open])

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (nextPassword !== confirmPassword) {
      setConfirmError(copy('两次输入的新密码不一致。', 'Passwords do not match.'))
      return
    }
    setConfirmError(''); setFormError(''); setSaving(true)
    try {
      await accountPasswordChange({ current: currentPassword, next: nextPassword })
      setSaving(false)
      onSaved()
      onClose()
    } catch (error) {
      setSaving(false)
      // A wrong current password is field-level guidance; every other request
      // failure opens the shared error dialog.
      if (error instanceof ApiError && error.is(ErrorCode.INVALID_CREDENTIALS)) {
        setFormError(describeError(error, locale))
        return
      }
      setOpError(describeError(error, locale))
    }
  }

  return (
    <>
      <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
      <Dialog
        open={open}
        onOpenChange={(_, data) => {
          if (!data.open && saving) return
          onClose()
        }}>
        <DialogSurface className="sm:max-w-md">
          <DialogBody>
            <DialogTitle>{copy('修改密码', 'Change password')}</DialogTitle>
          <DialogDescription>{copy('新密码至少 8 个字符，更新后请在其他设备重新登录。', 'Use at least 8 characters. Sign in again on other devices afterwards.')}</DialogDescription>
          <form onSubmit={handleSubmit} noValidate>
            <DialogContent className="flex flex-col gap-4">
              <Field label={copy('当前密码', 'Current password')} required validationState={formError ? 'error' : 'none'} validationMessage={formError}>
                <Input
                  required
                  type={showCurrent ? 'text' : 'password'}
                  autoComplete="current-password"
                  value={currentPassword}
                  onChange={event => setCurrentPassword(event.currentTarget.value)}
                  contentAfter={renderToggle(showCurrent, setShowCurrent, copy(showCurrent ? '隐藏密码' : '显示密码', showCurrent ? 'Hide password' : 'Show password'))}
                />
              </Field>
              <Field label={copy('新密码', 'New password')} required hint={copy('至少 8 个字符。', 'At least 8 characters.')}>
                <Input
                  required
                  minLength={8}
                  type={showNext ? 'text' : 'password'}
                  autoComplete="new-password"
                  value={nextPassword}
                  onChange={event => setNextPassword(event.currentTarget.value)}
                  contentAfter={renderToggle(showNext, setShowNext, copy(showNext ? '隐藏密码' : '显示密码', showNext ? 'Hide password' : 'Show password'))}
                />
              </Field>
              <Field
                label={copy('确认新密码', 'Confirm new password')}
                required
                validationState={confirmError ? 'error' : 'none'}
                validationMessage={confirmError}>
                <Input
                  required
                  minLength={8}
                  type={showNext ? 'text' : 'password'}
                  autoComplete="new-password"
                  value={confirmPassword}
                  onChange={event => setConfirmPassword(event.currentTarget.value)}
                />
              </Field>
            </DialogContent>
            <DialogActions className="mt-5">
              <Button appearance="secondary" type="button" disabled={saving} onClick={onClose}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={saving}>
                {saving ? copy('正在保存…', 'Saving…') : copy('确认修改', 'Update password')}
              </Button>
            </DialogActions>
          </form>
        </DialogBody>
      </DialogSurface>
      </Dialog>
    </>
  )
}
