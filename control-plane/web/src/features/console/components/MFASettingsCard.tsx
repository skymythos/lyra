import { Check, Clipboard, Download, KeyRound, ShieldCheck, ShieldOff } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { QRCodeSVG } from 'qrcode.react'

import { Button } from '@/components/ui/button'
import { Card, Text } from '@/components/ui/display'
import { Checkbox, Field, Input } from '@/components/ui/forms'
import { Dialog, DialogActions, DialogBody, DialogContent, DialogSurface, DialogTitle } from '@/components/ui/dialog'
import { tokens } from '@/components/ui/tokens'

import {
  accountMFADisable,
  accountMFAEnrollmentConfirm,
  accountMFAEnrollmentStart,
  accountMFARecoveryCodesRegenerate
} from '@/api/endpoints/auth'
import { ApiError, errorMessage } from '@/api/errors'
import type { MFAEnrollment } from '@/api/types'
import { accountHasPassword } from '@/features/console/state/loginMethods'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { useAuth } from '@/state/AuthContext'

type DialogStep = 'reauth' | 'enroll' | 'recovery' | 'disable' | 'regenerate' | null

const codeStyle: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
}

export default function MFASettingsCard({ className }: { className?: string }) {
  const { copy, locale } = useI18n()
  const { user, clearSession } = useAuth()
  const navigate = useNavigate()
  const [step, setStep] = useState<DialogStep>(null)
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [enrollment, setEnrollment] = useState<MFAEnrollment | null>(null)
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>([])
  const [acknowledged, setAcknowledged] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const hasPassword = user ? accountHasPassword(user) : true
  const enabled = Boolean(user?.mfa_enabled)
  const remaining = user?.mfa_recovery_codes_remaining ?? 0

  function localizedError(cause: unknown) {
    if (cause instanceof ApiError) {
      return errorMessage(cause.code, locale === 'zh' ? 'zh-CN' : 'en-US')
    }
    return cause instanceof Error ? cause.message : String(cause)
  }

  function resetDialog() {
    setStep(null)
    setPassword('')
    setCode('')
    setEnrollment(null)
    setRecoveryCodes([])
    setAcknowledged(false)
    setError(null)
  }

  async function startEnrollment(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (hasPassword && !password) {
      setError(copy('请输入当前密码。', 'Enter your current password.'))
      return
    }
    const currentPassword = password
    setPassword('')
    setBusy(true)
    setError(null)
    try {
      setEnrollment(await accountMFAEnrollmentStart(currentPassword))
      setCode('')
      setStep('enroll')
    } catch (cause) {
      setError(localizedError(cause))
    } finally {
      setBusy(false)
    }
  }

  async function confirmEnrollment(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!/^\d{6}$/.test(code.trim())) {
      setError(copy('请输入身份验证器中的 6 位验证码。', 'Enter the 6-digit authenticator code.'))
      return
    }
    const verificationCode = code.trim()
    setCode('')
    setBusy(true)
    setError(null)
    try {
      const result = await accountMFAEnrollmentConfirm(verificationCode)
      setRecoveryCodes(result.recovery_codes)
      setEnrollment(null)
      setStep('recovery')
    } catch (cause) {
      setError(localizedError(cause))
    } finally {
      setBusy(false)
    }
  }

  async function submitActiveAction(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!code.trim()) {
      setError(copy('请输入身份验证器验证码或恢复码。', 'Enter an authenticator or recovery code.'))
      return
    }
    const action = step
    const verificationCode = code.trim()
    setCode('')
    setBusy(true)
    setError(null)
    try {
      if (action === 'disable') {
        await accountMFADisable(verificationCode)
        clearSession()
        navigate('/login?security=mfa-disabled', { replace: true })
        return
      }
      const result = await accountMFARecoveryCodesRegenerate(verificationCode)
      setRecoveryCodes(result.recovery_codes)
      setStep('recovery')
    } catch (cause) {
      setError(localizedError(cause))
    } finally {
      setBusy(false)
    }
  }

  async function copyRecoveryCodes() {
    const result = await copyTextToClipboard(recoveryCodes.join('\n'))
    if (!result.ok) setError(copy('复制失败，请手动保存。', 'Copy failed. Save them manually.'))
  }

  function downloadRecoveryCodes() {
    const blob = new Blob([`${recoveryCodes.join('\n')}\n`], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = 'apigo-recovery-codes.txt'
    anchor.click()
    URL.revokeObjectURL(url)
  }

  function finishRecovery() {
    if (!acknowledged) return
    resetDialog()
    clearSession()
    navigate('/login?security=mfa-updated', { replace: true })
  }

  const recoveryLocked = step === 'recovery'

  return (
    <>
      <Card className={className}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <ShieldCheck className="h-4 w-4" style={{ color: tokens.colorBrandForeground1 }} />
          <Text size={300} weight="semibold">
            {copy('2FA', 'Two-factor authentication (2FA)')}
          </Text>
        </div>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 4, marginTop: 12 }}>
          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
            {copy('状态', 'Status')}:{' '}
            <Text size={200} style={{ color: tokens.colorNeutralForeground1 }}>
              {enabled ? copy('已启用', 'Enabled') : copy('未启用', 'Not enabled')}
            </Text>
          </Text>
          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
            {copy(
              '跟随你的用户账户，在所有 Workspace 登录时生效。',
              'Applies to your user account when signing in to any workspace.'
            )}
          </Text>
          {enabled ? (
            <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
              {copy('剩余恢复码', 'Recovery codes remaining')}: {remaining}
            </Text>
          ) : null}
        </div>
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            gap: 8,
            marginTop: 'auto',
            paddingTop: 16
          }}>
          {enabled ? (
            <>
              <Button
                appearance="secondary"
                icon={<KeyRound className="h-4 w-4" />}
                onClick={() => setStep('regenerate')}>
                {copy('重新生成恢复码', 'Regenerate recovery codes')}
              </Button>
              <Button
                appearance="secondary"
                icon={<ShieldOff className="h-4 w-4" />}
                onClick={() => setStep('disable')}>
                {copy('关闭 2FA', 'Disable 2FA')}
              </Button>
            </>
          ) : (
            <Button
              appearance="primary"
              icon={<ShieldCheck className="h-4 w-4" />}
              onClick={() => setStep('reauth')}>
              {copy('启用 2FA', 'Enable 2FA')}
            </Button>
          )}
        </div>
      </Card>

      <Dialog
        open={step !== null}
        onOpenChange={(_, data) => {
          if (!data.open && !recoveryLocked && !busy) resetDialog()
        }}>
        <DialogSurface style={{ maxWidth: 520 }}>
          <DialogBody>
            <DialogTitle>
              {step === 'reauth'
                ? copy('验证账户', 'Verify your account')
                : step === 'enroll'
                  ? copy('绑定身份验证器', 'Connect an authenticator')
                  : step === 'recovery'
                    ? copy('保存恢复码', 'Save recovery codes')
                    : step === 'disable'
                      ? copy('关闭 2FA', 'Disable 2FA')
                      : copy('重新生成恢复码', 'Regenerate recovery codes')}
            </DialogTitle>

            <DialogContent>
              {step === 'reauth' ? (
                <form
                  style={{ display: 'flex', flexDirection: 'column', gap: 16 }}
                  onSubmit={startEnrollment}>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {hasPassword
                      ? copy(
                          '先输入当前密码，再使用身份验证器完成绑定。',
                          'Enter your current password before connecting an authenticator.'
                        )
                      : copy(
                          '你的账户没有密码。请在刚完成 OAuth 登录后的 10 分钟内继续；无需输入密码。',
                          'Your account has no password. Continue within 10 minutes of a fresh OAuth sign-in; no password is required.'
                        )}
                  </Text>
                  {hasPassword ? (
                    <Field
                      label={copy('当前密码', 'Current password')}
                      validationState={error ? 'error' : undefined}
                      validationMessage={error ?? undefined}>
                      <Input
                        autoComplete="current-password"
                        type="password"
                        value={password}
                        onChange={(_, data) => {
                          setPassword(data.value)
                          setError(null)
                        }}
                      />
                    </Field>
                  ) : error ? (
                    <Text style={{ color: tokens.colorPaletteRedForeground1 }}>{error}</Text>
                  ) : null}
                  <DialogActions>
                    <Button
                      appearance="secondary"
                      disabled={busy}
                      type="button"
                      onClick={resetDialog}>
                      {copy('取消', 'Cancel')}
                    </Button>
                    <Button appearance="primary" disabled={busy} type="submit">
                      {busy ? copy('验证中…', 'Verifying…') : copy('继续', 'Continue')}
                    </Button>
                  </DialogActions>
                </form>
              ) : null}

              {step === 'enroll' && enrollment ? (
                <form
                  style={{ display: 'flex', flexDirection: 'column', gap: 16 }}
                  onSubmit={confirmEnrollment}>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy(
                      '使用身份验证器扫描二维码。无法扫描时，可手动输入下方密钥。',
                      'Scan the QR code with your authenticator. If needed, enter the secret manually.'
                    )}
                  </Text>
                  <div style={{ alignSelf: 'center', background: '#fff', padding: 12 }}>
                    <QRCodeSVG level="M" size={184} value={enrollment.otpauth_uri} />
                  </div>
                  <Text
                    size={200}
                    style={{ ...codeStyle, overflowWrap: 'anywhere', textAlign: 'center' }}>
                    {enrollment.secret}
                  </Text>
                  <Field
                    label={copy('6 位验证码', '6-digit code')}
                    validationState={error ? 'error' : undefined}
                    validationMessage={error ?? undefined}>
                    <Input
                      autoComplete="one-time-code"
                      inputMode="numeric"
                      maxLength={6}
                      value={code}
                      onChange={(_, data) => {
                        setCode(data.value.replace(/\D/g, ''))
                        setError(null)
                      }}
                    />
                  </Field>
                  <DialogActions>
                    <Button
                      appearance="secondary"
                      disabled={busy}
                      type="button"
                      onClick={resetDialog}>
                      {copy('取消', 'Cancel')}
                    </Button>
                    <Button appearance="primary" disabled={busy} type="submit">
                      {busy ? copy('启用中…', 'Enabling…') : copy('确认启用', 'Enable')}
                    </Button>
                  </DialogActions>
                </form>
              ) : null}

              {step === 'recovery' ? (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy(
                      '每枚恢复码只能使用一次。离开后将无法再次查看；此操作已注销你在所有 Workspace 的会话。',
                      'Each code works once. You cannot view them again after leaving; this action signed you out across all workspaces.'
                    )}
                  </Text>
                  <div
                    style={{
                      background: tokens.colorNeutralBackground2,
                      display: 'grid',
                      gap: 8,
                      gridTemplateColumns: 'minmax(0, 1fr)',
                      padding: 16,
                      width: '100%',
                      boxSizing: 'border-box'
                    }}>
                    {recoveryCodes.map(recoveryCode => (
                      <Text
                        key={recoveryCode}
                        style={{ ...codeStyle, minWidth: 0, overflowWrap: 'anywhere' }}>
                        {recoveryCode}
                      </Text>
                    ))}
                  </div>
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
                    <Button
                      appearance="secondary"
                      icon={<Clipboard className="h-4 w-4" />}
                      onClick={() => void copyRecoveryCodes()}>
                      {copy('复制', 'Copy')}
                    </Button>
                    <Button
                      appearance="secondary"
                      icon={<Download className="h-4 w-4" />}
                      onClick={downloadRecoveryCodes}>
                      {copy('下载 TXT', 'Download TXT')}
                    </Button>
                  </div>
                  {error ? (
                    <Text style={{ color: tokens.colorPaletteRedForeground1 }}>{error}</Text>
                  ) : null}
                  <Checkbox
                    checked={acknowledged}
                    label={copy(
                      '我已将恢复码保存到安全位置',
                      'I saved the recovery codes in a secure place'
                    )}
                    onChange={(_, data) => setAcknowledged(Boolean(data.checked))}
                  />
                  <DialogActions>
                    <Button
                      appearance="primary"
                      disabled={!acknowledged}
                      icon={<Check className="h-4 w-4" />}
                      onClick={finishRecovery}>
                      {copy('完成并重新登录', 'Finish and sign in again')}
                    </Button>
                  </DialogActions>
                </div>
              ) : null}

              {step === 'disable' || step === 'regenerate' ? (
                <form
                  style={{ display: 'flex', flexDirection: 'column', gap: 16 }}
                  onSubmit={submitActiveAction}>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {step === 'disable'
                      ? copy(
                          '关闭后，登录将不再要求 2FA。完成后会注销所有 Workspace 会话。',
                          'Sign-in will no longer require a second factor. All workspace sessions will be signed out.'
                        )
                      : copy(
                          '旧恢复码会立即失效。完成后会注销所有 Workspace 会话。',
                          'Old recovery codes become invalid immediately. All workspace sessions will be signed out.'
                        )}
                  </Text>
                  <Field
                    label={copy('验证码或恢复码', 'Verification or recovery code')}
                    validationState={error ? 'error' : undefined}
                    validationMessage={error ?? undefined}>
                    <Input
                      autoComplete="one-time-code"
                      value={code}
                      onChange={(_, data) => {
                        setCode(data.value)
                        setError(null)
                      }}
                    />
                  </Field>
                  <DialogActions>
                    <Button
                      appearance="secondary"
                      disabled={busy}
                      type="button"
                      onClick={resetDialog}>
                      {copy('取消', 'Cancel')}
                    </Button>
                    <Button appearance="primary" disabled={busy} type="submit">
                      {busy
                        ? copy('处理中…', 'Processing…')
                        : step === 'disable'
                          ? copy('确认关闭', 'Disable')
                          : copy('确认重新生成', 'Regenerate')}
                    </Button>
                  </DialogActions>
                </form>
              ) : null}
            </DialogContent>
          </DialogBody>
        </DialogSurface>
      </Dialog>
    </>
  )
}
