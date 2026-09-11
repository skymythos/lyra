import '@/styles/auth.css'
import { useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { Eye, EyeOff, ShieldCheck } from 'lucide-react'

import { initializeAdministrator } from '@/api/endpoints/bootstrap'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/forms'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { bootstrapStatusKey } from '@/framework/bootstrap-boundary'
import { useI18n } from '@/i18n/I18nProvider'
import { toUserLocale } from '@/i18n/locale'
import { normalizeSafeRedirect } from '@/lib/safeRedirect'
import { usePageMeta } from '@/lib/seo'

export default function SetupPage() {
  const { copy, locale } = useI18n()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const queryClient = useQueryClient()
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [visible, setVisible] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  usePageMeta({
    title: copy('初始化管理员 | Mars', 'Initialize administrator | Mars'),
    description: copy(
      '创建平台首个管理员账户。',
      'Create the first platform administrator account.'
    ),
    path: '/setup',
    robots: 'noindex, nofollow'
  })

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting) return
    setError(null)
    if (!name.trim() || !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email.trim())) {
      setError(copy('请填写姓名和有效邮箱。', 'Enter your name and a valid email address.'))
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
      navigate(
        `/login?initialized=success&redirect=${encodeURIComponent(normalizeSafeRedirect(params.get('redirect')))}`,
        { replace: true }
      )
    } catch (caught) {
      setError(
        caught instanceof Error
          ? caught.message
          : copy('初始化失败，请重试。', 'Initialization failed. Please retry.')
      )
      await queryClient.invalidateQueries({ queryKey: bootstrapStatusKey })
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <AppThemeSurface>
      <main className="flex min-h-screen items-center justify-center px-6 py-12">
        <div className="authcard w-full max-w-md">
          <ShieldCheck aria-hidden="true" className="h-8 w-8 text-accent-500" />
          <div>
            <h1 className="font-display text-2xl font-semibold">
              {copy('初始化管理员账户', 'Initialize administrator account')}
            </h1>
            <p className="mt-3 text-sm leading-6 text-ink-500">
              {copy(
                '欢迎使用 Mars。创建首个管理员账户后，即可登录并配置平台。',
                'Welcome to Mars. Create the first administrator account, then sign in to configure the platform.'
              )}
            </p>
          </div>
          <form className="flex flex-col gap-4" noValidate onSubmit={submit}>
            <Field label={copy('管理员姓名', 'Administrator name')}>
              <Input
                autoComplete="name"
                maxLength={64}
                value={name}
                disabled={submitting}
                onChange={(_, data) => setName(data.value)}
              />
            </Field>
            <Field label={copy('邮箱', 'Email')}>
              <Input
                type="email"
                autoComplete="email"
                value={email}
                disabled={submitting}
                onChange={(_, data) => setEmail(data.value)}
              />
            </Field>
            <Field
              label={copy('密码', 'Password')}
              hint={copy(
                '至少 8 位，包含字母和数字。',
                'At least 8 characters, including letters and numbers.'
              )}>
              <Input
                type={visible ? 'text' : 'password'}
                autoComplete="new-password"
                value={password}
                disabled={submitting}
                onChange={(_, data) => setPassword(data.value)}
                contentAfter={
                  <Button
                    type="button"
                    appearance="transparent"
                    aria-label={
                      visible
                        ? copy('隐藏密码', 'Hide password')
                        : copy('显示密码', 'Show password')
                    }
                    icon={visible ? <EyeOff /> : <Eye />}
                    onClick={() => setVisible(value => !value)}
                  />
                }
              />
            </Field>
            <Field label={copy('确认密码', 'Confirm password')}>
              <Input
                type={visible ? 'text' : 'password'}
                autoComplete="new-password"
                value={confirm}
                disabled={submitting}
                onChange={(_, data) => setConfirm(data.value)}
              />
            </Field>
            {error ? (
              <p role="alert" className="text-sm text-red-600">
                {error}
              </p>
            ) : null}
            <Button type="submit" appearance="primary" disabled={submitting}>
              {submitting
                ? copy('正在初始化…', 'Initializing…')
                : copy('创建管理员账户', 'Create administrator account')}
            </Button>
          </form>
          <p className="text-xs leading-5 text-ink-500">
            {copy(
              '初始化仅需完成一次，完成后将返回登录页面。',
              'Initialization is required only once. You will return to the sign-in page when it is complete.'
            )}
          </p>
        </div>
      </main>
    </AppThemeSurface>
  )
}
