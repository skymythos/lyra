import './SecuritySettingsSection.styles.css'
import { Lock, Mail } from 'lucide-react'
import { useState, type FormEvent, type ReactNode } from 'react'

import { Button } from '@/components/ui/button'
import { Card, Text } from '@/components/ui/display'
import { Dialog, DialogActions, DialogBody, DialogSurface, DialogTitle } from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'

import { accountPasswordChange, accountPasswordSetupRequest } from '@/api/endpoints/auth'
import { ApiError, errorMessage } from '@/api/errors'
import { Toast } from '@/features/console/components/Toast'
import { accountHasPassword } from '@/features/console/state/loginMethods'
import { useI18n } from '@/i18n/I18nProvider'
import { formatBrowserDateTime } from '@/lib/dateTime'
import { useAuth } from '@/state/AuthContext'
import MFASettingsCard from '@/features/console/components/MFASettingsCard'

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: tokens.fontFamilyMonospace,
  overflowWrap: 'anywhere'
}

const useStyles = () => ({
  "securityGrid": "apigo-features-console-components-securitysettingssection-0-securityGrid",
  "methodCard": "apigo-features-console-components-securitysettingssection-1-methodCard",
  "methodAction": "apigo-features-console-components-securitysettingssection-2-methodAction"
} as const)

function DialogShell({
  open,
  onClose,
  title,
  description,
  children
}: {
  open: boolean
  onClose: () => void
  title: string
  description?: string
  children: ReactNode
}) {
  return (
    <Dialog
      open={open}
      onOpenChange={(_, data) => {
        if (!data.open) onClose()
      }}>
      <DialogSurface style={{ maxWidth: 480 }}>
        <DialogBody>
          <DialogTitle>{title}</DialogTitle>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
            {description ? (
              <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {description}
              </Text>
            ) : null}
            {children}
          </div>
        </DialogBody>
      </DialogSurface>
    </Dialog>
  )
}

export default function SecuritySettingsSection() {
  const styles = useStyles()
  const { copy, locale } = useI18n()
  const { user, refreshMe } = useAuth()
  const [passwordDialogOpen, setPasswordDialogOpen] = useState(false)
  const [toast, setToast] = useState<{ message: string; visible: boolean }>({
    message: '',
    visible: false
  })
  const [submitting, setSubmitting] = useState(false)
  const [passwordForm, setPasswordForm] = useState({ current: '', next: '', confirm: '' })
  const [passwordError, setPasswordError] = useState<string | null>(null)

  const hasPassword = user ? accountHasPassword(user) : true

  function localizedError(error: unknown): string {
    if (error instanceof ApiError) {
      return errorMessage(error.code, locale === 'zh' ? 'zh-CN' : 'en-US')
    }
    return error instanceof Error ? error.message : String(error)
  }

  function closePasswordDialog() {
    setPasswordDialogOpen(false)
    setPasswordForm({ current: '', next: '', confirm: '' })
    setPasswordError(null)
  }

  async function handlePasswordSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!passwordForm.current || !passwordForm.next || !passwordForm.confirm) {
      setPasswordError(copy('请填写完整密码字段', 'Fill in all password fields'))
      return
    }
    if (passwordForm.next.length < 8) {
      setPasswordError(copy('新密码至少 8 位字符', 'New password must be at least 8 characters'))
      return
    }
    if (passwordForm.next !== passwordForm.confirm) {
      setPasswordError(copy('两次输入的新密码不一致', 'New passwords do not match'))
      return
    }
    setSubmitting(true)
    try {
      await accountPasswordChange({ current: passwordForm.current, next: passwordForm.next })
      await refreshMe()
      closePasswordDialog()
      setToast({ message: copy('密码已更新', 'Password updated'), visible: true })
    } catch (error) {
      setPasswordError(localizedError(error))
    } finally {
      setSubmitting(false)
    }
  }

  async function handlePasswordSetup() {
    if (submitting) return
    setSubmitting(true)
    try {
      await accountPasswordSetupRequest()
      setToast({
        message: copy(
          `设置密码邮件已发送至 ${user?.email ?? ''}，链接 30 分钟内有效`,
          `Password setup email sent to ${user?.email ?? ''}. The link is valid for 30 minutes.`
        ),
        visible: true
      })
    } catch (error) {
      setToast({ message: localizedError(error), visible: true })
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <>
      <div className={styles.securityGrid}>
        <Card className={styles.methodCard}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <Lock className="h-4 w-4" style={{ color: tokens.colorBrandForeground1 }} />
            <Text size={300} weight="semibold">
              {copy('登录密码', 'Login password')}
            </Text>
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 4, marginTop: 12 }}>
            <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
              {copy('主邮箱', 'Primary email')}:{' '}
              <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground1 }}>
                {user?.email ?? '—'}
              </Text>
            </Text>
            <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
              {copy('状态', 'Status')}:{' '}
              <Text size={200} style={{ color: tokens.colorNeutralForeground2 }}>
                {hasPassword ? copy('已设置', 'Configured') : copy('未设置', 'Not configured')}
              </Text>
            </Text>
            {hasPassword ? (
              <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy('密码上次修改', 'Password last changed')}:{' '}
                <Text size={200} style={{ color: tokens.colorNeutralForeground2 }}>
                  {user?.password_changed_at
                    ? formatBrowserDateTime(user.password_changed_at)
                    : '—'}
                </Text>
              </Text>
            ) : null}
          </div>
          <div className={styles.methodAction}>
            <Button
              appearance="primary"
              disabled={submitting}
              icon={hasPassword ? <Lock className="h-4 w-4" /> : <Mail className="h-4 w-4" />}
              onClick={() =>
                hasPassword ? setPasswordDialogOpen(true) : void handlePasswordSetup()
              }>
              {hasPassword ? copy('修改密码', 'Change password') : copy('设置密码', 'Set password')}
            </Button>
          </div>
        </Card>
        <MFASettingsCard className={styles.methodCard} />
      </div>

      <DialogShell
        description={copy(
          '修改密码后会立即生效，下次登录需使用新密码。',
          'New password takes effect immediately and is required on next sign-in.'
        )}
        open={passwordDialogOpen}
        title={copy('修改登录密码', 'Change login password')}
        onClose={closePasswordDialog}>
        <form
          style={{ display: 'flex', flexDirection: 'column', gap: 12 }}
          onSubmit={handlePasswordSubmit}>
          <Field label={copy('当前密码', 'Current password')}>
            <Input
              autoComplete="current-password"
              type="password"
              value={passwordForm.current}
              onChange={(_, data) => setPasswordForm(prev => ({ ...prev, current: data.value }))}
            />
          </Field>
          <Field label={copy('新密码 (≥ 8 位)', 'New password (≥ 8 chars)')}>
            <Input
              autoComplete="new-password"
              type="password"
              value={passwordForm.next}
              onChange={(_, data) => setPasswordForm(prev => ({ ...prev, next: data.value }))}
            />
          </Field>
          <Field
            label={copy('确认新密码', 'Confirm new password')}
            validationState={passwordError ? 'error' : undefined}
            validationMessage={passwordError ?? undefined}>
            <Input
              autoComplete="new-password"
              type="password"
              value={passwordForm.confirm}
              onChange={(_, data) => setPasswordForm(prev => ({ ...prev, confirm: data.value }))}
            />
          </Field>
          <DialogActions>
            <Button appearance="secondary" type="button" onClick={closePasswordDialog}>
              {copy('取消', 'Cancel')}
            </Button>
            <Button
              appearance="primary"
              disabled={submitting}
              icon={<Lock className="h-4 w-4" />}
              type="submit">
              {submitting ? copy('保存中…', 'Saving…') : copy('保存', 'Save')}
            </Button>
          </DialogActions>
        </form>
      </DialogShell>

      <Toast
        message={toast.message}
        visible={toast.visible}
        onDismiss={() => setToast(current => ({ ...current, visible: false }))}
      />
    </>
  )
}
