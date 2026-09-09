import '@/styles/auth.css'
import { useEffect, useRef, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'

import { accountOAuthLinkCallback, oauthCallback } from '@/api/endpoints/auth'
import { ApiError, ErrorCode } from '@/api/errors'
import { useI18n } from '@/i18n/I18nProvider'
import { oauthCallbackErrorMessage } from '@/lib/oauthCallbackError'
import { clearOAuthFlow, readOAuthFlow } from '@/lib/oauthFlow'
import { saveMFAFlow } from '@/lib/mfaFlow'
import { useAuth } from '@/state/AuthContext'
import {
  oauthLinkCompletionPath,
  PROFILE_ACCOUNT_LINKING_PATH
} from '@/features/console/state/profileSecurityRoute'

export default function OAuthCallbackPage() {
  const { copy, locale } = useI18n()
  const { applyOAuthUser, bootstrapping, isAuthenticated } = useAuth()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const started = useRef(false)
  const [flow] = useState(() => readOAuthFlow(window.sessionStorage))
  const callbackMissing = !params.get('code') || !params.get('state')
  const [requestError, setRequestError] = useState<string | null>(null)
  const blockingError = callbackMissing
    ? copy('OAuth 回调缺少 code 或 state。', 'OAuth callback is missing code or state.')
    : flow?.intent === 'link' && !bootstrapping && !isAuthenticated
      ? copy(
          '登录已过期，请重新登录后再关联账户。',
          'Your session expired. Sign in again, then reconnect the account.'
        )
      : null
  const error = requestError ?? blockingError

  useEffect(() => {
    if (started.current || bootstrapping) return

    const code = params.get('code') ?? ''
    const state = params.get('state') ?? ''
    const provider = flow?.provider
    const redirect = flow?.redirect ?? '/workspace/overview'

    if (!code || !state) return

    if (flow?.intent === 'link' && !isAuthenticated) {
      started.current = true
      clearOAuthFlow(window.sessionStorage)
      return
    }

    started.current = true

    const complete = async () => {
      if (flow?.intent === 'link') {
        const result = await accountOAuthLinkCallback({ provider, code, state })
        clearOAuthFlow(window.sessionStorage)
        applyOAuthUser(result.user)
        const query = new URLSearchParams({ oauth: 'linked', provider: flow.provider })
        navigate(oauthLinkCompletionPath(redirect, query), { replace: true })
        return
      }

      const result = await oauthCallback({ provider, code, state })
      clearOAuthFlow(window.sessionStorage)
      if (result.authentication_state === 'mfa_required') {
        saveMFAFlow(window.sessionStorage, {
          challengeToken: result.challenge_token,
          expiresIn: result.expires_in,
          redirect,
          source: 'oauth'
        })
        navigate('/login?mfa=1', { replace: true })
        return
      }
      applyOAuthUser(result.user)
      navigate(redirect, { replace: true })
    }

    void complete().catch(cause => {
      clearOAuthFlow(window.sessionStorage)
      if (cause instanceof ApiError) {
        setRequestError(
          cause.code === ErrorCode.OAUTH_LINK_REQUIRED
            ? copy(
                '该邮箱已有账户。请先使用密码或已关联账户登录，再到「个人信息」的账户关联区域添加新的关联。',
                'An account already uses this email. Sign in with an existing method, then add the new provider under Connected accounts in Profile.'
              )
            : oauthCallbackErrorMessage(cause.code, locale, flow)
        )
        return
      }
      setRequestError(cause instanceof Error ? cause.message : String(cause))
    })
  }, [applyOAuthUser, bootstrapping, copy, flow, isAuthenticated, locale, navigate, params])

  return (
    <div className="oauth-callback-shell">
      <section aria-busy={!error} aria-live="polite" className="oauth-callback-state" role="status">
        <img
          alt="ApiGo"
          className="oauth-callback-logo"
          draggable={false}
          src="/images/brand/apigo-logo.png"
        />
        {error ? (
          <>
            <div aria-hidden="true" className="oauth-callback-error-mark">
              !
            </div>
            <h1 className="oauth-callback-title">
              {copy('无法完成登录方式验证', 'Could not complete sign-in verification')}
            </h1>
            <p className="oauth-callback-copy">{error}</p>
            <button
              className="oauth-callback-action"
              type="button"
              onClick={() =>
                navigate(flow?.intent === 'link' ? PROFILE_ACCOUNT_LINKING_PATH : '/login', {
                  replace: true
                })
              }>
              {flow?.intent === 'link'
                ? copy('返回账户关联', 'Back to connected accounts')
                : copy('返回登录', 'Back to sign in')}
            </button>
          </>
        ) : (
          <>
            <div
              aria-label={copy('登录处理中', 'Sign-in in progress')}
              aria-valuetext={copy('正在验证登录信息', 'Verifying sign-in details')}
              className="oauth-callback-progress"
              role="progressbar">
              <span />
            </div>
            <h1 className="oauth-callback-title">
              {copy('正在安全登录', 'Signing you in securely')}
            </h1>
            <p className="oauth-callback-copy">
              {copy(
                '正在验证身份并进入工作空间，请稍候。',
                'Verifying your identity and opening the workspace.'
              )}
            </p>
          </>
        )}
      </section>
    </div>
  )
}
