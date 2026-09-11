import { useState, type FormEvent } from 'react'
import { Check, Copy, Eye, EyeOff, X } from 'lucide-react'

import { memberCreate } from '@/api/endpoints/workspace'
import { ApiError, errorMessage } from '@/api/errors'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/forms'
import { MessageBar, MessageBarBody } from '@/components/ui/display'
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

export default function CreateMemberDrawer({
  onClose,
  onCreated
}: {
  onClose: () => void
  onCreated: () => void
}) {
  const { copy, locale } = useI18n()
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [visible, setVisible] = useState(false)
  const [saving, setSaving] = useState(false)
  const [created, setCreated] = useState(false)
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState('')

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saving) return
    setError('')
    if (!name.trim() || !email.trim()) {
      setError(copy('请填写姓名和邮箱。', 'Enter a name and email address.'))
      return
    }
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
    setSaving(true)
    try {
      const result = await memberCreate({
        name: name.trim(),
        email: email.trim(),
        password,
        locale: toUserLocale(locale)
      })
      setName(result.member.name)
      setEmail(result.member.email)
      setConfirm('')
      setVisible(false)
      setCreated(true)
      onCreated()
    } catch (caught) {
      setError(
        caught instanceof ApiError
          ? errorMessage(caught.code, toUserLocale(locale))
          : caught instanceof Error
            ? caught.message
            : copy('创建账户失败，请重试。', 'Could not create the account. Please retry.')
      )
    } finally {
      setSaving(false)
    }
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
    setError(
      result.ok
        ? ''
        : copy(
            '复制失败，请手动复制账户和初始密码。',
            'Copy failed. Copy the account and initial password manually.'
          )
    )
  }

  return (
    <OverlayDrawer
      open
      onOpenChange={(_, data) => {
        if (!data.open && !saving) onClose()
      }}>
      <DrawerHeader>
        <div className="flex items-center justify-between gap-4">
          <DrawerHeaderTitle>
            {created ? copy('账户已创建', 'Account created') : copy('创建账户', 'Create account')}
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
          {created
            ? copy(
                '将以下账户信息交给员工，即可直接登录。',
                'Share these account details with the employee so they can sign in.'
              )
            : copy(
                '设置员工的登录账户和初始密码，创建后立即可用。',
                'Set the employee’s account and initial password. The account is ready immediately.'
              )}
        </DialogDescription>
      </DrawerHeader>
      <form className="flex min-h-0 flex-1 flex-col" onSubmit={submit}>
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
          ) : null}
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
                type="password"
                autoComplete="new-password"
                value={confirm}
                disabled={saving}
                onChange={(_, data) => setConfirm(data.value)}
              />
            </Field>
          ) : null}
          <p className="text-xs leading-5 text-ui-muted-foreground">
            {copy(
              '员工登录后可以在“个人信息 → 登录密码”中自行修改密码。',
              'Employees can change their password under Profile → Login password after signing in.'
            )}
          </p>
        </DrawerBody>
        <DrawerFooter className="border-t border-ui-border">
          <Button appearance="secondary" disabled={saving} onClick={onClose}>
            {created ? copy('完成', 'Done') : copy('取消', 'Cancel')}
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
            <Button appearance="primary" type="submit" disabled={saving}>
              {saving ? copy('创建中…', 'Creating…') : copy('创建账户', 'Create account')}
            </Button>
          )}
        </DrawerFooter>
      </form>
    </OverlayDrawer>
  )
}
