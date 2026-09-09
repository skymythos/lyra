import '@/styles/auth.css'
import { ArrowRight, Eye, EyeOff, Github } from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type CSSProperties, type FormEvent } from 'react'
import { Link as RouterLink, useNavigate, useSearchParams } from 'react-router-dom'

import { Button } from '@/components/ui/button'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Checkbox, Field, Input } from '@/components/ui/forms'

import { SphereBackground } from '@/components/auth/SphereBackground'
import { TurnstileWidget, TURNSTILE_SITE_KEY, type TurnstileWidgetHandle } from '@/components/auth/TurnstileWidget'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { useAuth } from '@/state/AuthContext'
import { useI18n } from '@/i18n/I18nProvider'
import { getDocumentLanguage, toUserLocale } from '@/i18n/locale'
import { trackEvent } from '@/lib/analytics'
import { passwordStrengthLabels, scorePassword } from '@/lib/passwordStrength'
import { usePageMeta } from '@/lib/seo'
import { useEmailVerification } from '@/hooks/useEmailVerification'
import { oauthStart } from '@/api/endpoints/auth'
import { ApiError, ErrorCode, errorMessage } from '@/api/errors'
import { clearMFAFlow, readMFAFlow, saveMFAFlow, type MFAFlow } from '@/lib/mfaFlow'
import { saveOAuthFlow } from '@/lib/oauthFlow'
import { normalizeSafeRedirect } from '@/lib/safeRedirect'

type Mode = 'signin' | 'register'

interface FormState {
  name: string
  email: string
  password: string
  confirm: string
  code: string
  remember: boolean
  agree: boolean
}

interface Errors {
  name?: string
  email?: string
  password?: string
  confirm?: string
  code?: string
  agree?: string
}

const EMAIL_RE = /^[^@\s]+@[^@\s]+\.[^@\s]+$/

const ENABLE_OAUTH = import.meta.env.VITE_ENABLE_OAUTH === 'true'

function GoogleIcon() {
  return (
    <svg aria-hidden="true" height="18" viewBox="0 0 48 48" width="18">
      <path
        d="M45.12 24.5c0-1.56-.14-3.06-.4-4.5H24v8.51h11.84c-.51 2.75-2.07 5.08-4.4 6.65v5.52h7.11c4.16-3.83 6.57-9.47 6.57-16.18z"
        fill="#4285F4"
      />
      <path
        d="M24 46c5.94 0 10.92-1.97 14.56-5.32l-7.11-5.52c-1.97 1.32-4.5 2.1-7.45 2.1-5.73 0-10.58-3.87-12.31-9.07H4.34v5.7C7.96 41.07 15.4 46 24 46z"
        fill="#34A853"
      />
      <path
        d="M11.69 28.18a13.9 13.9 0 0 1 0-8.36v-5.7H4.34a22.02 22.02 0 0 0 0 19.76l7.35-5.7z"
        fill="#FBBC05"
      />
      <path
        d="M24 9.5c3.23 0 6.13 1.11 8.42 3.29l6.31-6.31C34.91 2.96 29.94 1 24 1 15.4 1 7.96 5.93 4.34 13.12l7.35 5.7C13.42 13.37 18.27 9.5 24 9.5z"
        fill="#EA4335"
      />
    </svg>
  )
}

export default function LoginPage() {
  const { copy, locale } = useI18n()
  const { login, register, verifyMFA } = useAuth()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const redirect = normalizeSafeRedirect(searchParams.get('redirect'))
  const resetSucceeded = searchParams.get('reset') === 'success'

  const [mode, setMode] = useState<Mode>('signin')
  const [form, setForm] = useState<FormState>({
    name: '',
    email: '',
    password: '',
    confirm: '',
    code: '',
    remember: true,
    agree: false
  })
  const [errors, setErrors] = useState<Errors>({})
  const [showPw, setShowPw] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [oauthBusy, setOauthBusy] = useState<string | null>(null)
  const [toast, setToast] = useState<string | null>(null)
  const [sendingCode, setSendingCode] = useState(false)
  const [sendingReset, setSendingReset] = useState(false)
  const [turnstileToken, setTurnstileToken] = useState<string | null>(null)
  const [resendVerificationRequested, setResendVerificationRequested] = useState(false)
  const turnstileRef = useRef<TurnstileWidgetHandle>(null)
  const [mfaFlow, setMFAFlow] = useState<MFAFlow | null>(() => typeof window === 'undefined' ? null : readMFAFlow(window.sessionStorage))
  const [mfaCode, setMFACode] = useState('')
  const [mfaError, setMFAError] = useState<string | null>(null)
  const {
    activeEmail: verificationEmail,
    resendIn: verificationResendIn,
    validForSeconds: verificationValidForSeconds,
    reset: resetVerification,
    start: startVerification
  } = useEmailVerification()
  const verificationValidMinutes = Math.max(1, Math.ceil(verificationValidForSeconds / 60))

  useEffect(() => {
    if (!resetSucceeded) return
    setToast(
      copy('密码已重置，请使用新密码登录。', 'Password reset. Sign in with your new password.')
    )
    const id = window.setTimeout(() => setToast(null), 3200)
    return () => window.clearTimeout(id)
  }, [copy, resetSucceeded])

  useEffect(() => {
    if (!mfaFlow) return
    const timeoutID = window.setTimeout(
      () => {
        clearMFAFlow(window.sessionStorage)
        setMFAFlow(null)
        setMFACode('')
        setMFAError(null)
      },
      Math.max(0, mfaFlow.expiresAt - Date.now())
    )
    return () => window.clearTimeout(timeoutID)
  }, [mfaFlow])

  usePageMeta({
    title: copy('登录 · 注册 | ApiGo', 'Sign in · Register | ApiGo'),
    description: copy(
      '登录 ApiGo 工作空间管理 API Key、路由、用量与账单。',
      'Sign in to manage API keys, routing, usage and billing.'
    ),
    path: '/login',
    robots: 'noindex, nofollow'
  })

  const pwScore = useMemo(() => scorePassword(form.password), [form.password])
  const isRegister = mode === 'register'

  function switchMode(next: Mode) {
    if (next === mode) return
    setMode(next)
    setErrors({})
    turnstileRef.current?.reset()
  }

  function requireTurnstile(): string | null {
    if (!TURNSTILE_SITE_KEY) return null
    if (turnstileToken) return turnstileToken
    setToast(copy('请先完成人机验证。', 'Complete the human verification before continuing.'))
    return null
  }

  function resetTurnstile() {
    setTurnstileToken(null)
    turnstileRef.current?.reset()
  }

  function set<K extends keyof FormState>(key: K, value: FormState[K]) {
    const emailChanged =
      key === 'email' &&
      verificationEmail !== null &&
      String(value).trim().toLowerCase() !== verificationEmail
    if (emailChanged) {
      resetVerification()
      setResendVerificationRequested(false)
    }
    setForm(prev => ({ ...prev, [key]: value, ...(emailChanged ? { code: '' } : {}) }))
    if (errors[key as keyof Errors]) {
      setErrors(prev => ({ ...prev, [key as keyof Errors]: undefined }))
    }
  }

  function validate(): Errors {
    const next: Errors = {}
    if (isRegister && !form.name.trim()) next.name = copy('请填写姓名。', 'Please enter your name.')
    if (!form.email.trim()) next.email = copy('请填写邮箱。', 'Please enter your email.')
    else if (!EMAIL_RE.test(form.email.trim()))
      next.email = copy('邮箱格式不正确。', 'Email format looks invalid.')
    if (!form.password) next.password = copy('请填写密码。', 'Please enter your password.')
    else if (form.password.length < 8)
      next.password = copy('密码至少 8 位。', 'Password must be at least 8 characters.')
    else if (isRegister && !(/[A-Za-z]/.test(form.password) && /\d/.test(form.password)))
      next.password = copy(
        '密码需同时包含字母和数字。',
        'Password must contain both letters and digits.'
      )
    if (isRegister && form.password !== form.confirm)
      next.confirm = copy('两次输入的密码不一致。', 'Passwords do not match.')
    if (isRegister && !/^\d{6}$/.test(form.code.trim()))
      next.code = copy('请输入 6 位邮箱验证码。', 'Enter the 6-digit email code.')
    if (isRegister && !form.agree)
      next.agree = copy(
        '请阅读并同意服务条款与隐私政策。',
        'Please accept the Terms and Privacy Policy.'
      )
    return next
  }

  async function handleSendCode() {
    if (sendingCode || verificationResendIn > 0) return
    const email = form.email.trim()
    if (!EMAIL_RE.test(email)) {
      setErrors(prev => ({
        ...prev,
        email: copy('请先填写有效邮箱。', 'Enter a valid email first.')
      }))
      return
    }
    if (verificationEmail && !resendVerificationRequested) {
      setResendVerificationRequested(true)
      setToast(
        copy(
          '重新发送前，请先完成人机验证。',
          'Complete the human verification before resending the code.'
        )
      )
      return
    }
    const verificationToken = requireTurnstile()
    if (TURNSTILE_SITE_KEY && !verificationToken) return
    setSendingCode(true)
    setTurnstileToken(null)
    try {
      const { sendRegisterCode } = await import('@/api/endpoints/auth')
      const timing = await sendRegisterCode(email, verificationToken ?? '')
      if (!timing.queued)
        throw new Error(
          copy(
            '验证码邮件发送请求未能提交，请重试。',
            'The verification email request could not be submitted. Try again.'
          )
        )
      startVerification(email, timing)
      setResendVerificationRequested(false)
      setToast(
        copy(`验证码邮件正在发送至 ${email}`, `The verification email is being sent to ${email}`)
      )
      window.setTimeout(() => setToast(null), 2200)
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e)
      setToast(copy(`发送失败：${msg}`, `Send failed: ${msg}`))
      window.setTimeout(() => setToast(null), 2600)
      resetTurnstile()
    } finally {
      setSendingCode(false)
    }
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const next = validate()
    if (Object.keys(next).length > 0) {
      setErrors(next)
      return
    }
    setSubmitting(true)
    setToast(
      isRegister
        ? copy('正在创建账户…', 'Creating your account…')
        : copy('正在登录…', 'Signing you in…')
    )
    trackEvent('login_submit', { method: isRegister ? 'register' : 'signin' })
    try {
      if (isRegister) {
        await register({
          name: form.name.trim(),
          email: form.email.trim(),
          password: form.password,
          code: form.code.trim(),
          agree_terms: form.agree,
          locale: toUserLocale(locale)
        })
      } else {
        const result = await login({
          email: form.email.trim(),
          password: form.password,
          remember: form.remember
        })
        if (result.authentication_state === 'mfa_required') {
          const pending = saveMFAFlow(window.sessionStorage, {
            challengeToken: result.challenge_token,
            expiresIn: result.expires_in,
            redirect,
            source: 'password'
          })
          setForm(prev => ({ ...prev, password: '', confirm: '' }))
          setMFAFlow(pending)
          setMFACode('')
          setMFAError(null)
          setToast(null)
          setSubmitting(false)
          return
        }
      }
      navigate(redirect, { replace: true })
    } catch (e) {
      if (isRegister) resetTurnstile()
      const msg = e instanceof Error ? e.message : String(e)
      setToast(copy(`失败：${msg}`, `Failed: ${msg}`))
      setSubmitting(false)
    }
  }

  async function handleMFASubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!mfaFlow) return
    const code = mfaCode.trim()
    if (!code) {
      setMFAError(
        copy('请输入身份验证器验证码或恢复码。', 'Enter an authenticator or recovery code.')
      )
      return
    }
    setMFACode('')
    setSubmitting(true)
    setMFAError(null)
    try {
      await verifyMFA({ challengeToken: mfaFlow.challengeToken, code })
      clearMFAFlow(window.sessionStorage)
      navigate(mfaFlow.redirect, { replace: true })
    } catch (error) {
      if (error instanceof ApiError) {
        setMFAError(errorMessage(error.code, locale === 'zh' ? 'zh-CN' : 'en-US'))
        if (error.code === ErrorCode.MFA_CHALLENGE_INVALID) {
          clearMFAFlow(window.sessionStorage)
          setMFAFlow(null)
        }
      } else {
        setMFAError(error instanceof Error ? error.message : String(error))
      }
      setSubmitting(false)
    }
  }

  function cancelMFA() {
    clearMFAFlow(window.sessionStorage)
    setMFAFlow(null)
    setMFACode('')
    setMFAError(null)
  }

  async function handleOauth(provider: 'google' | 'github') {
    if (oauthBusy || submitting) return
    const verificationToken = requireTurnstile()
    if (TURNSTILE_SITE_KEY && !verificationToken) return
    const labels: Record<string, string> = {
      google: copy('正在跳转到 Google 授权…', 'Redirecting to Google…'),
      github: copy('正在跳转到 GitHub 授权…', 'Redirecting to GitHub…')
    }
    setOauthBusy(provider)
    setTurnstileToken(null)
    setToast(labels[provider])
    trackEvent('login_submit', { method: `oauth_${provider}` })
    try {
      const result = await oauthStart({
        provider,
        redirect,
        locale: toUserLocale(locale),
        turnstile_token: verificationToken ?? ''
      })
      saveOAuthFlow(window.sessionStorage, { intent: 'login', provider, redirect })
      window.location.assign(result.authorize_url)
    } catch (e) {
      resetTurnstile()
      const msg = e instanceof Error ? e.message : String(e)
      setToast(copy(`失败：${msg}`, `Failed: ${msg}`))
      setOauthBusy(null)
    }
  }

  async function handleForgot() {
    if (sendingReset) return
    const email = form.email.trim()
    if (!EMAIL_RE.test(email)) {
      setErrors(prev => ({
        ...prev,
        email: copy('请先填写邮箱后再重置。', 'Enter your email first, then reset.')
      }))
      return
    }
    setSendingReset(true)
    try {
      const { passwordForgot } = await import('@/api/endpoints/auth')
      await passwordForgot(email)
      setToast(
        copy(
          '如果该邮箱已注册，我们会发送一封重置邮件。链接 30 分钟内有效且只能使用一次。',
          'If the email is registered, we will send a reset email. The link is valid for 30 minutes and can only be used once.'
        )
      )
      window.setTimeout(() => setToast(null), 5200)
    } catch {
      setToast(
        copy(
          '请求未完成，请稍后重试。',
          'The request could not be completed. Please try again later.'
        )
      )
      window.setTimeout(() => setToast(null), 3200)
    } finally {
      setSendingReset(false)
    }
  }

  const pwLabels = passwordStrengthLabels(copy)

  return (
    <div className="auth-shell">
      {/* Left brand panel */}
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

      {/* Right form area */}
      <main className="formside">
        <div className="fs-top">
          <RouterLink
            className="text-sm font-semibold text-ink-500 transition hover:text-accent-500"
            to="/">
            {copy('返回首页', 'Back home')}
          </RouterLink>
        </div>

        <div className="fs-body">
          <div className="authcard">
            {!mfaFlow ? (
              <Tabs
                value={mode}
                onValueChange={value => switchMode(value as 'signin' | 'register')}>
                <TabsList aria-label={copy('账户访问方式', 'Account access')}>
                  <TabsTrigger value="signin">{copy('登录', 'Sign in')}</TabsTrigger>
                  <TabsTrigger value="register">{copy('注册', 'Register')}</TabsTrigger>
                </TabsList>
              </Tabs>
            ) : null}

            <div>
              <h1 className="font-display text-2xl font-semibold text-ink-900">
                {mfaFlow
                  ? copy('完成 2FA', 'Complete two-factor verification')
                  : isRegister
                    ? copy('创建你的 ApiGo 账户', 'Create your ApiGo account')
                    : copy('欢迎回来', 'Welcome back')}
              </h1>
              {mfaFlow || !isRegister ? (
                <p className="mt-1.5 text-sm leading-6 text-ink-500">
                  {mfaFlow
                    ? copy(
                        '输入身份验证器中的 6 位验证码，或使用一枚恢复码。',
                        'Enter the 6-digit code from your authenticator, or use a recovery code.'
                      )
                    : copy(
                        '登录 ApiGo 工作空间，管理 API Key、路由、用量与账单。',
                        'Sign in to manage API keys, routing, usage and billing.'
                      )}
                </p>
              ) : null}
            </div>

            {TURNSTILE_SITE_KEY && !mfaFlow && (!isRegister || !verificationEmail || resendVerificationRequested) ? (
              <TurnstileWidget
                ref={turnstileRef}
                language={getDocumentLanguage(locale)}
                label={
                  isRegister
                    ? resendVerificationRequested
                      ? copy(
                          '完成人机验证后重新发送邮箱验证码。',
                          'Complete verification to resend the email code.'
                        )
                      : copy(
                          '完成人机验证后发送邮箱验证码；创建账户无需再次验证。',
                          'Complete verification to send the email code; account creation needs no second verification.'
                        )
                    : copy(
                        '使用 Google 或 GitHub 登录前请完成人机验证。',
                        'Complete verification before continuing with Google or GitHub.'
                      )
                }
                onError={() =>
                  setToast(
                    copy(
                      '人机验证加载失败，请刷新页面后重试。',
                      'Human verification failed to load. Refresh the page and try again.'
                    )
                  )
                }
                onToken={setTurnstileToken}
              />
            ) : null}

            {ENABLE_OAUTH && !mfaFlow && (!isRegister || !verificationEmail) ? (
              <>
                <div className="oauth-row">
                  <Button
                    variant="outline"
                    className="w-full"
                    disabled={submitting || Boolean(oauthBusy) || (Boolean(TURNSTILE_SITE_KEY) && !turnstileToken)}
                    type="button"
                    onClick={() => handleOauth('google')}>
                    {oauthBusy === 'google' ? (
                      <span className="auth-spinner-dark" />
                    ) : (
                      <GoogleIcon />
                    )}
                    Google
                  </Button>
                  <Button
                    variant="outline"
                    className="w-full"
                    disabled={submitting || Boolean(oauthBusy) || (Boolean(TURNSTILE_SITE_KEY) && !turnstileToken)}
                    type="button"
                    onClick={() => handleOauth('github')}>
                    {oauthBusy === 'github' ? (
                      <span className="auth-spinner-dark" />
                    ) : (
                      <Github className="h-4 w-4" />
                    )}
                    GitHub
                  </Button>
                </div>

                <div className="auth-divider">{copy('或使用邮箱', 'Or use email')}</div>
              </>
            ) : null}

            {mfaFlow ? (
              <AppThemeSurface style={{ background: 'transparent' }}>
                <form className="flex flex-col gap-4" noValidate onSubmit={handleMFASubmit}>
                  <Field
                    label={copy('验证码或恢复码', 'Verification or recovery code')}
                    validationState={mfaError ? 'error' : 'none'}
                    validationMessage={mfaError ?? undefined}>
                    <Input
                      autoFocus
                      autoComplete="one-time-code"
                      value={mfaCode}
                      onChange={(_, data) => {
                        setMFACode(data.value)
                        if (mfaError) setMFAError(null)
                      }}
                    />
                  </Field>
                  <Button
                    appearance="primary"
                    className="w-full"
                    disabled={submitting}
                    type="submit">
                    {submitting
                      ? copy('正在验证…', 'Verifying…')
                      : copy('验证并登录', 'Verify and sign in')}
                  </Button>
                  <Button
                    appearance="secondary"
                    disabled={submitting}
                    type="button"
                    onClick={cancelMFA}>
                    {copy('返回登录', 'Back to sign in')}
                  </Button>
                </form>
              </AppThemeSurface>
            ) : null}

            <AppThemeSurface
              style={{ background: 'transparent', display: mfaFlow ? 'none' : undefined }}>
              <form className="flex flex-col gap-4" noValidate onSubmit={handleSubmit}>
                {isRegister ? (
                  <Field
                    label={copy('姓名', 'Name')}
                    validationState={errors.name ? 'error' : 'none'}
                    validationMessage={errors.name}>
                    <Input
                      autoComplete="name"
                      placeholder={copy('张三 / Alex', 'Alex')}
                      value={form.name}
                      onChange={(_, d) => set('name', d.value)}
                    />
                  </Field>
                ) : null}

                <Field
                  label={copy('邮箱', 'Email')}
                  validationState={errors.email ? 'error' : 'none'}
                  validationMessage={errors.email}>
                  <Input
                    type="email"
                    autoComplete="email"
                    placeholder="you@company.com"
                    value={form.email}
                    onChange={(_, d) => set('email', d.value)}
                  />
                </Field>

                <Field
                  label={copy('密码', 'Password')}
                  validationState={errors.password ? 'error' : 'none'}
                  validationMessage={errors.password}>
                  <Input
                    type={showPw ? 'text' : 'password'}
                    autoComplete={isRegister ? 'new-password' : 'current-password'}
                    placeholder={copy('至少 8 位', 'At least 8 characters')}
                    value={form.password}
                    onChange={(_, d) => set('password', d.value)}
                    contentAfter={
                      <Button
                        appearance="transparent"
                        size="small"
                        aria-label={
                          showPw
                            ? copy('隐藏密码', 'Hide password')
                            : copy('显示密码', 'Show password')
                        }
                        icon={showPw ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                        onClick={() => setShowPw(v => !v)}
                      />
                    }
                  />
                </Field>

                {isRegister ? (
                  <>
                    <Field
                      label={copy('确认密码', 'Confirm password')}
                      validationState={errors.confirm ? 'error' : 'none'}
                      validationMessage={errors.confirm}>
                      <Input
                        type={showPw ? 'text' : 'password'}
                        autoComplete="new-password"
                        placeholder={copy('再次输入密码', 'Re-enter your password')}
                        value={form.confirm}
                        onChange={(_, d) => set('confirm', d.value)}
                      />
                    </Field>

                    <div className="strength" data-level={pwScore}>
                      <div className="strength-bars" aria-hidden="true">
                        <span className="strength-bar" />
                        <span className="strength-bar" />
                        <span className="strength-bar" />
                        <span className="strength-bar" />
                      </div>
                      <div className="strength-label">
                        {copy('密码强度', 'Password strength')} ·{' '}
                        <strong>{pwLabels[pwScore]}</strong>
                      </div>
                    </div>

                    <Field
                      label={copy('邮箱验证码', 'Email code')}
                      validationState={errors.code ? 'error' : 'none'}
                      validationMessage={errors.code}>
                      <div style={{ display: 'flex', gap: 8 }}>
                        <Input
                          style={{ flex: 1 }}
                          inputMode="numeric"
                          maxLength={6}
                          autoComplete="one-time-code"
                          placeholder={copy('6 位验证码', '6-digit code')}
                          value={form.code}
                          onChange={(_, d) => set('code', d.value.replace(/\D/g, ''))}
                        />
                        <Button
                          appearance="secondary"
                          disabled={
                            sendingCode ||
                            verificationResendIn > 0 ||
                            submitting ||
                            ((!verificationEmail || resendVerificationRequested) && !turnstileToken)
                          }
                          onClick={handleSendCode}>
                          {verificationResendIn > 0
                            ? copy(
                                `${verificationResendIn}s 后重发`,
                                `Resend ${verificationResendIn}s`
                              )
                            : sendingCode
                              ? copy('发送中…', 'Sending…')
                              : verificationEmail
                                ? copy('重新发送', 'Resend code')
                                : copy('发送验证码', 'Send code')}
                        </Button>
                      </div>
                      {verificationEmail ? (
                        <span className="text-xs text-ink-500">
                          {copy(
                            `邮件可能需要短暂投递；验证码自邮件送达后 ${verificationValidMinutes} 分钟内有效，且只能使用一次。`,
                            `Delivery may take a moment. The code is valid for ${verificationValidMinutes} minutes after the email arrives and can only be used once.`
                          )}
                        </span>
                      ) : null}
                    </Field>
                  </>
                ) : null}

                {isRegister ? (
                  <Checkbox
                    checked={form.agree}
                    onChange={(_, d) => set('agree', Boolean(d.checked))}
                    label={
                      <span>
                        {copy('我已阅读并同意 ', 'I have read and agree to the ')}
                        <RouterLink
                          className="font-semibold text-accent-500"
                          to="https://www.apigo.ai/legal/terms-of-service">
                          {copy('服务条款', 'Terms')}
                        </RouterLink>
                        {copy(' 与 ', ' and ')}
                        <RouterLink
                          className="font-semibold text-accent-500"
                          to="https://www.apigo.ai/legal/privacy-policy">
                          {copy('隐私政策', 'Privacy Policy')}
                        </RouterLink>
                        。
                      </span>
                    }
                  />
                ) : (
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between'
                    }}>
                    <Checkbox
                      checked={form.remember}
                      onChange={(_, d) => set('remember', Boolean(d.checked))}
                      label={copy('记住我', 'Remember me')}
                    />
                    <Button
                      appearance="transparent"
                      disabled={sendingReset || submitting}
                      size="small"
                      onClick={handleForgot}>
                      {sendingReset
                        ? copy('发送中…', 'Sending…')
                        : copy('忘记密码？', 'Forgot password?')}
                    </Button>
                  </div>
                )}
                {isRegister && errors.agree ? (
                  <span className="err show -mt-2">{errors.agree}</span>
                ) : null}

                <Button
                  appearance="primary"
                  className="w-full"
                  type="submit"
                  disabled={submitting || Boolean(oauthBusy)}
                  icon={<ArrowRight className="h-4 w-4" />}
                  iconPosition="after">
                  {isRegister ? copy('创建账户', 'Create account') : copy('登录', 'Sign in')}
                </Button>
              </form>
            </AppThemeSurface>

            {!mfaFlow ? (
              <div className="swap text-center text-sm text-ink-500">
                {isRegister ? (
                  <>
                    {copy('已经有账户？', 'Already have an account? ')}
                    <button
                      className="font-semibold text-accent-500 hover:text-accent-600"
                      type="button"
                      onClick={() => switchMode('signin')}>
                      {copy('去登录', 'Sign in')}
                    </button>
                  </>
                ) : (
                  <>
                    {copy('还没有账户？', 'New to ApiGo? ')}
                    <button
                      className="font-semibold text-accent-500 hover:text-accent-600"
                      type="button"
                      onClick={() => switchMode('register')}>
                      {copy('去注册', 'Create an account')}
                    </button>
                  </>
                )}
              </div>
            ) : null}
          </div>
        </div>
      </main>

      {toast ? (
        <div
          className="auth-toast"
          role="status"
          style={{ '--ease-entrance': 'cubic-bezier(.2,.7,.2,1)' } as CSSProperties}>
          <span className="auth-spinner" aria-hidden="true" />
          <span>{toast}</span>
        </div>
      ) : null}
    </div>
  )
}
