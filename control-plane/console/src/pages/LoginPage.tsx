import '@/styles/auth.css'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { apiGet } from '@/api/client'
import { Eye, EyeOff } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { initializeAdministrator } from '@/api/endpoints/bootstrap'
import { requestErrorMessage } from '@/api/errors'
import { Button } from '@/components/ui/button'
import { Alert } from 'tdesign-react'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { Checkbox, Field, Input } from '@/components/ui/forms'
import { SphereBackground } from '@/components/auth/SphereBackground'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { bootstrapStatusKey, useBootstrapRequired } from '@/framework/bootstrap-boundary'
import { useI18n } from '@/i18n/I18nProvider'
import { toUserLocale } from '@/i18n/locale'
import { normalizeSafeRedirect } from '@/lib/safeRedirect'
import { useAuth } from '@/state/AuthContext'

export default function LoginPage() {
  const { copy } = useI18n()
  const required = useBootstrapRequired()
  const [initialized, setInitialized] = useState(false)
  return (
    <AppThemeSurface className="auth-page">
      {/* Desktop-only brand panel; carries the particle sphere. */}
      <aside className="auth-brand">
        <SphereBackground />
      </aside>
      <main className="auth-shell">
        <header className="auth-identity">{copy('Lyra 控制台', 'Lyra Console')}</header>
        <OIDCSignIn />
        {required ? (
          <SetupCard onInitialized={() => setInitialized(true)} />
        ) : (
          <LoginCard initialized={initialized} />
        )}
      </main>
    </AppThemeSurface>
  )
}

function OIDCSignIn() {
  const { copy } = useI18n()
  const config = useQuery({
    queryKey: ['auth', 'oidc-config'],
    queryFn: ({ signal }) => apiGet<{ enabled: boolean }>('/api/v1/auth/oidc/config', {}, { auth: false, signal, cache: 'no-store' }),
    retry: false
  })
  if (!config.data?.enabled) return null
  return <section className="auth-card" aria-label={copy('统一登录', 'Single sign-on')}>
    <h2>{copy('统一登录', 'Single sign-on')}</h2>
    <p>{copy('使用平台身份登录，无需另外设置 MaaS 密码。', 'Use your platform identity without a separate MaaS password.')}</p>
    <Button appearance="primary" onClick={() => window.location.assign('/api/v1/auth/oidc/login')}>{copy('使用平台账号登录', 'Sign in with platform account')}</Button>
  </section>
}

function LoginCard({ initialized }: { initialized: boolean }) {
  const { copy, locale } = useI18n()
  const { login } = useAuth()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const redirect = normalizeSafeRedirect(searchParams.get('redirect'))
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [remember, setRemember] = useState(true)
  const [showPassword, setShowPassword] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [opError, setOpError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!email.trim() || !password) { setError(copy('请输入邮箱和密码。', 'Enter your email and password.')); return }
    setSubmitting(true); setError(null)
    try { await login({ email: email.trim(), password, remember }); navigate(redirect, { replace: true }) }
    catch (cause) { setOpError(requestErrorMessage(cause, toUserLocale(locale), copy('登录失败，请重试。', 'Could not sign in. Try again.'))); setSubmitting(false) }
  }
  return (
    <>
      <ErrorDialog error={opError} onClose={() => setOpError(null)} />
      <section className="auth-card" aria-label={copy('密码登录', 'Password sign in')}>
      <h1>{copy('登录', 'Sign in')}</h1>
      <p>{copy('使用管理员创建的账户登录。', 'Use the account created by an administrator.')}</p>
      {initialized ? (
        <div role="status"><Alert theme="success" message={copy('管理员初始化成功，请登录。', 'Administrator initialized. Please sign in.')} /></div>
      ) : null}
      <form onSubmit={submit} className="auth-form">
        <Field label={copy('邮箱', 'Email')}><Input autoComplete="email" value={email} onChange={event => setEmail(event.target.value)} type="email" /></Field>
        <Field label={copy('密码', 'Password')}><div className="auth-password"><Input autoComplete="current-password" value={password} onChange={event => setPassword(event.target.value)} type={showPassword ? 'text' : 'password'} /><Button type="button" appearance="subtle" aria-label={copy('显示或隐藏密码', 'Show or hide password')} onClick={() => setShowPassword(value => !value)}>{showPassword ? <EyeOff /> : <Eye />}</Button></div></Field>
        <Checkbox checked={remember} onCheckedChange={value => setRemember(value === true)} label={copy('保持登录', 'Keep me signed in')} />
        {error ? <div role="alert"><Alert theme="error" message={error} /></div> : null}
        <Button type="submit" appearance="primary" disabled={submitting}>{submitting ? copy('正在登录…', 'Signing in…') : copy('登录', 'Sign in')}</Button>
      </form>
      </section>
    </>
  )
}

function SetupCard({ onInitialized }: { onInitialized: () => void }) {
  const { copy, locale } = useI18n()
  const queryClient = useQueryClient()
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [visible, setVisible] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [opError, setOpError] = useState<string | null>(null)

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting) return
    setError(null)
    if (!name.trim() || !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email.trim())) {
      setError(copy('请填写姓名和有效邮箱。', 'Enter your name and a valid email address.'))
      return
    }
    if (password.length < 8 || !/[A-Za-z]/.test(password) || !/\d/.test(password)) {
      setError(copy('密码至少 8 位，并同时包含字母和数字。', 'Use at least 8 characters with letters and numbers.'))
      return
    }
    if (password !== confirm) {
      setError(copy('两次输入的密码不一致。', 'Passwords do not match.'))
      return
    }
    setSubmitting(true)
    try {
      await initializeAdministrator({
        name: name.trim(),
        email: email.trim(),
        password,
        locale: toUserLocale(locale)
      })
      setPassword('')
      setConfirm('')
      onInitialized()
    } catch (caught) {
      setOpError(
        requestErrorMessage(
          caught,
          toUserLocale(locale),
          copy('初始化失败，请重试。', 'Initialization failed. Please retry.')
        )
      )
    } finally {
      await queryClient.invalidateQueries({ queryKey: bootstrapStatusKey })
      setSubmitting(false)
    }
  }

  return (
    <>
      <ErrorDialog error={opError} onClose={() => setOpError(null)} />
      <section className="auth-card" aria-label={copy('初始化账号密码', 'Initialize account password')}>
      <h1>{copy('初始化账号密码', 'Initialize account password')}</h1>
      <p>{copy('欢迎使用 Lyra。创建首个管理员账户后，即可登录并配置平台。', 'Welcome to Lyra. Create the first administrator account, then sign in to configure the platform.')}</p>
      <form onSubmit={submit} className="auth-form" noValidate>
        <Field label={copy('管理员姓名', 'Administrator name')}>
          <Input autoComplete="name" maxLength={64} value={name} disabled={submitting} onChange={event => setName(event.target.value)} type="text" />
        </Field>
        <Field label={copy('邮箱', 'Email')}>
          <Input autoComplete="email" value={email} disabled={submitting} onChange={event => setEmail(event.target.value)} type="email" />
        </Field>
        <Field label={copy('密码', 'Password')} hint={copy('至少 8 位，包含字母和数字。', 'At least 8 characters, including letters and numbers.')}>
          <div className="auth-password">
            <Input autoComplete="new-password" value={password} disabled={submitting} onChange={event => setPassword(event.target.value)} type={visible ? 'text' : 'password'} />
            <Button type="button" appearance="subtle" aria-label={copy('显示或隐藏密码', 'Show or hide password')} onClick={() => setVisible(value => !value)}>{visible ? <EyeOff /> : <Eye />}</Button>
          </div>
        </Field>
        <Field label={copy('确认密码', 'Confirm password')}>
          <div className="auth-password">
            <Input autoComplete="new-password" value={confirm} disabled={submitting} onChange={event => setConfirm(event.target.value)} type={visible ? 'text' : 'password'} />
            <Button type="button" appearance="subtle" aria-label={copy('显示或隐藏密码', 'Show or hide password')} onClick={() => setVisible(value => !value)}>{visible ? <EyeOff /> : <Eye />}</Button>
          </div>
        </Field>
        {error ? <div role="alert"><Alert theme="error" message={error} /></div> : null}
        <Button type="submit" appearance="primary" disabled={submitting}>{submitting ? copy('正在初始化…', 'Initializing…') : copy('创建管理员账户', 'Create administrator account')}</Button>
      </form>
      <p>{copy('初始化仅需完成一次，完成后即可登录。', 'Initialization is required only once. You can sign in as soon as it completes.')}</p>
      </section>
    </>
  )
}
