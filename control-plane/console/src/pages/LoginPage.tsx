import '@/styles/auth.css'
import { Eye, EyeOff } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { Checkbox, Field, Input } from '@/components/ui/forms'
import { SphereBackground } from '@/components/auth/SphereBackground'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { useAuth } from '@/state/AuthContext'
import { useI18n } from '@/i18n/I18nProvider'
import { normalizeSafeRedirect } from '@/lib/safeRedirect'

export default function LoginPage() {
  const { copy } = useI18n()
  const { login } = useAuth()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const redirect = normalizeSafeRedirect(searchParams.get('redirect'))
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [remember, setRemember] = useState(true)
  const [showPassword, setShowPassword] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!email.trim() || !password) { setError(copy('请输入邮箱和密码。', 'Enter your email and password.')); return }
    setSubmitting(true); setError(null)
    try { await login({ email: email.trim(), password, remember }); navigate(redirect, { replace: true }) }
    catch (cause) { setError(cause instanceof Error ? cause.message : String(cause)); setSubmitting(false) }
  }
  return <AppThemeSurface className="auth-page"><SphereBackground /><main className="auth-shell"><section className="auth-card" aria-label={copy('密码登录', 'Password sign in')}><p className="auth-eyebrow">Mars Console</p><h1>{copy('登录', 'Sign in')}</h1><p>{copy('使用管理员创建的账户登录。', 'Use the account created by an administrator.')}</p><form onSubmit={submit} className="auth-form"><Field label={copy('邮箱', 'Email')}><Input autoComplete="email" value={email} onChange={event => setEmail(event.target.value)} type="email" /></Field><Field label={copy('密码', 'Password')}><div className="auth-password"><Input autoComplete="current-password" value={password} onChange={event => setPassword(event.target.value)} type={showPassword ? 'text' : 'password'} /><Button type="button" appearance="subtle" aria-label={copy('显示或隐藏密码', 'Show or hide password')} onClick={() => setShowPassword(value => !value)}>{showPassword ? <EyeOff /> : <Eye />}</Button></div></Field><Checkbox checked={remember} onCheckedChange={value => setRemember(value === true)} label={copy('保持登录', 'Keep me signed in')} />{error ? <p role="alert" className="auth-error">{error}</p> : null}<Button type="submit" appearance="primary" disabled={submitting}>{submitting ? copy('正在登录…', 'Signing in…') : copy('登录', 'Sign in')}</Button></form></section></main></AppThemeSurface>
}
