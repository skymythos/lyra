import '@/styles/auth.css'
import { ArrowRight, Eye, EyeOff, KeyRound } from 'lucide-react'
import { useMemo, useState, type FormEvent } from 'react'
import { Link as RouterLink, useNavigate, useSearchParams } from 'react-router-dom'

import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/forms'

import { ApiError, ErrorCode } from '@/api/errors'
import { SphereBackground } from '@/components/auth/SphereBackground'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { useI18n } from '@/i18n/I18nProvider'
import { apigoButtonLayoutClass } from '@/lib/button-shapes'
import { passwordStrengthLabels, scorePassword } from '@/lib/passwordStrength'
import { usePageMeta } from '@/lib/seo'

export default function PasswordResetPage() {
  const { copy } = useI18n()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const token = searchParams.get('token')?.trim() ?? ''
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const passwordScore = useMemo(() => scorePassword(password), [password])

  usePageMeta({
    title: copy('重置密码 | ApiGo', 'Reset password | ApiGo'),
    description: copy(
      '通过一次性邮件链接安全重置 ApiGo 密码。',
      'Reset your ApiGo password with a one-time email link.'
    ),
    path: '/auth/reset',
    robots: 'noindex, nofollow'
  })

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setError(null)
    if (!token) {
      setError(
        copy('重置链接错误、已过期或已使用。', 'Reset link is invalid, expired, or already used.')
      )
      return
    }
    if (password.length < 8 || !(/[A-Za-z]/.test(password) && /\d/.test(password))) {
      setError(
        copy(
          '新密码至少 8 位，并同时包含字母和数字。',
          'Use at least 8 characters with letters and numbers.'
        )
      )
      return
    }
    if (password !== confirm) {
      setError(copy('两次输入的新密码不一致。', 'The new passwords do not match.'))
      return
    }

    setSubmitting(true)
    try {
      const { passwordReset } = await import('@/api/endpoints/auth')
      await passwordReset({ token, new_password: password })
      // replace removes the single-use credential from browser history before returning to login.
      navigate('/login?reset=success', { replace: true })
    } catch (caught) {
      if (
        caught instanceof ApiError &&
        (caught.is(ErrorCode.CONFIRM_TOKEN_INVALID) ||
          caught.is(ErrorCode.INVITE_TOKEN_INVALID) ||
          caught.is(ErrorCode.VERIFICATION_CODE_INVALID))
      ) {
        setError(
          copy('重置链接错误、已过期或已使用。', 'Reset link is invalid, expired, or already used.')
        )
      } else {
        setError(caught instanceof Error ? caught.message : String(caught))
      }
      setSubmitting(false)
    }
  }

  const passwordLabels = passwordStrengthLabels(copy)

  return (
    <div className="auth-shell">
      <aside className="brandside">
        <div aria-hidden="true" className="bs-aurora">
          <b />
          <b />
          <b />
        </div>
        <div aria-hidden="true" className="bs-grid" />
        <SphereBackground />
        <RouterLink aria-label="ApiGo" className="bs-logo" to="/">
          <img
            alt="ApiGo"
            className="h-8 w-auto select-none"
            draggable={false}
            src="/images/brand/apigo-wordmark.png"
          />
        </RouterLink>
      </aside>

      <main className="formside">
        <div className="fs-top">
          <RouterLink
            className="text-sm font-semibold text-ink-500 transition hover:text-accent-500"
            to="/login">
            {copy('返回登录', 'Back to sign in')}
          </RouterLink>
        </div>
        <div className="fs-body">
          <div className="authcard">
            <div className="mb-2 flex h-11 w-11 items-center justify-center rounded-full bg-accent-50 text-accent-600">
              <KeyRound aria-hidden="true" className="h-5 w-5" />
            </div>
            <div>
              <h1 className="font-display text-2xl font-semibold text-ink-900">
                {copy('设置新密码', 'Set a new password')}
              </h1>
              <p className="mt-1.5 text-sm leading-6 text-ink-500">
                {copy(
                  '邮件重置链接 30 分钟内有效且只能使用一次。完成后请使用新密码登录。',
                  'The email reset link is valid for 30 minutes and can only be used once. Sign in with your new password afterward.'
                )}
              </p>
            </div>

            {!token ? (
              <div className="flex flex-col gap-4">
                <div
                  className="border-l-2 border-red-500 bg-red-50 px-4 py-3 text-sm leading-6 text-red-700"
                  role="alert">
                  {copy(
                    '重置链接错误、已过期或已使用，请返回登录页重新发送。',
                    'This reset link is invalid, expired, or already used. Request a new one from the sign-in page.'
                  )}
                </div>
                <Button
                  appearance="primary"
                  className={apigoButtonLayoutClass}
                  onClick={() => navigate('/login', { replace: true })}>
                  {copy('返回登录', 'Back to sign in')}
                </Button>
              </div>
            ) : (
              <AppThemeSurface style={{ background: 'transparent' }}>
                <form className="flex flex-col gap-4" noValidate onSubmit={handleSubmit}>
                  <Field label={copy('新密码', 'New password')}>
                    <Input
                      autoComplete="new-password"
                      contentAfter={
                        <Button
                          appearance="transparent"
                          aria-label={
                            showPassword
                              ? copy('隐藏密码', 'Hide password')
                              : copy('显示密码', 'Show password')
                          }
                          icon={
                            showPassword ? (
                              <EyeOff className="h-4 w-4" />
                            ) : (
                              <Eye className="h-4 w-4" />
                            )
                          }
                          size="small"
                          type="button"
                          onClick={() => setShowPassword(value => !value)}
                        />
                      }
                      placeholder={copy(
                        '至少 8 位，包含字母和数字',
                        'At least 8 characters with letters and numbers'
                      )}
                      type={showPassword ? 'text' : 'password'}
                      value={password}
                      onChange={(_, data) => {
                        setPassword(data.value)
                        setError(null)
                      }}
                    />
                  </Field>

                  <div className="strength" data-level={passwordScore}>
                    <div aria-hidden="true" className="strength-bars">
                      <span className="strength-bar" />
                      <span className="strength-bar" />
                      <span className="strength-bar" />
                      <span className="strength-bar" />
                    </div>
                    <div className="strength-label">
                      {copy('密码强度', 'Password strength')} ·{' '}
                      <strong>{passwordLabels[passwordScore]}</strong>
                    </div>
                  </div>

                  <Field label={copy('确认新密码', 'Confirm new password')}>
                    <Input
                      autoComplete="new-password"
                      placeholder={copy('再次输入新密码', 'Enter the new password again')}
                      type={showPassword ? 'text' : 'password'}
                      value={confirm}
                      onChange={(_, data) => {
                        setConfirm(data.value)
                        setError(null)
                      }}
                    />
                  </Field>

                  {error ? (
                    <div
                      className="border-l-2 border-red-500 bg-red-50 px-4 py-3 text-sm leading-6 text-red-700"
                      role="alert">
                      {error}
                    </div>
                  ) : null}

                  <Button
                    appearance="primary"
                    className={apigoButtonLayoutClass}
                    disabled={submitting}
                    icon={submitting ? undefined : <ArrowRight className="h-4 w-4" />}
                    iconPosition="after"
                    type="submit">
                    {submitting
                      ? copy('正在重置…', 'Resetting…')
                      : copy('重置密码', 'Reset password')}
                  </Button>
                </form>
              </AppThemeSurface>
            )}
          </div>
        </div>
      </main>
    </div>
  )
}
