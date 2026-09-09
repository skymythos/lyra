// AuthContext — talks to /api/v1/auth/* + /api/v1/account/me. Replaces old
// src/auth/AuthProvider.tsx (the previous localStorage-only auth provider).

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode
} from 'react'
import { useQueryClient } from '@tanstack/react-query'

import * as authApi from '@/api/endpoints/auth'
import { ApiError, ErrorCode } from '@/api/errors'
import {
  clearAuthToken,
  getAccessToken,
  restoreAccessTokenFromCookie,
  SESSION_EXPIRED_EVENT
} from '@/api/client'
import type { AuthenticationResult, AuthUser, UserLocale } from '@/api/types'
import { useI18n } from '@/i18n/I18nProvider'
import { fromUserLocale } from '@/i18n/locale'
import { createLatestRequestGate } from '@/state/authRequestGate'

interface AuthContextValue {
  user: AuthUser | null
  isAuthenticated: boolean
  bootstrapping: boolean
  login: (input: {
    email: string
    password: string
    remember?: boolean
  }) => Promise<AuthenticationResult>
  verifyMFA: (input: { challengeToken: string; code: string }) => Promise<AuthUser>
  register: (input: {
    name: string
    email: string
    password: string
    code: string
    agree_terms: boolean
    locale: UserLocale
  }) => Promise<AuthUser>
  logout: () => Promise<void>
  refreshMe: () => Promise<AuthUser | null>
  applyOAuthUser: (user: AuthUser) => void
  updateLocale: (locale: UserLocale) => Promise<AuthUser>
  clearSession: () => void
}

const AuthContext = createContext<AuthContextValue | null>(null)

export function AuthProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient()
  const [user, setUser] = useState<AuthUser | null>(null)
  const [bootstrapping, setBootstrapping] = useState(true)
  const authRequestGate = useMemo(() => createLatestRequestGate(), [])
  const { setLocale } = useI18n()

  const applyUser = useCallback(
    (nextUser: AuthUser) => {
      setUser(nextUser)
      if (
        nextUser.locale_confirmed &&
        /^\/(?:workspace|login|auth|invite)(?:\/|$)/.test(window.location.pathname)
      ) {
        setLocale(fromUserLocale(nextUser.locale))
      }
    },
    [setLocale]
  )

  const refreshMe = useCallback(async (): Promise<AuthUser | null> => {
    if (!getAccessToken()) return null
    const requestVersion = authRequestGate.start()
    try {
      const u = await authApi.accountMe()
      if (!authRequestGate.isCurrent(requestVersion)) return null
      applyUser(u)
      return u
    } catch (e) {
      if (!authRequestGate.isCurrent(requestVersion)) return null
      if (
        e instanceof ApiError &&
        (e.code === ErrorCode.UNAUTHENTICATED || e.code === ErrorCode.INVALID_TOKEN)
      ) {
        clearAuthToken()
        setUser(null)
      }
      return null
    }
  }, [applyUser, authRequestGate])

  useEffect(() => {
    let cancelled = false
    const bootstrap = async () => {
      if (await restoreAccessTokenFromCookie()) await refreshMe()
      if (!cancelled) setBootstrapping(false)
    }
    void bootstrap()
    return () => {
      cancelled = true
    }
  }, [refreshMe])

  useEffect(() => {
    const handleSessionExpired = () => {
      authRequestGate.invalidate()
      setUser(null)
      qc.clear()
    }
    window.addEventListener(SESSION_EXPIRED_EVENT, handleSessionExpired)
    return () => window.removeEventListener(SESSION_EXPIRED_EVENT, handleSessionExpired)
  }, [authRequestGate, qc])

  const login = useCallback<AuthContextValue['login']>(
    async input => {
      authRequestGate.invalidate()
      const result = await authApi.login(input)
      if (result.authentication_state === 'mfa_required') {
        setUser(null)
        qc.clear()
        return result
      }
      authRequestGate.invalidate()
      applyUser(result.user)
      qc.clear()
      return result
    },
    [applyUser, authRequestGate, qc]
  )

  const verifyMFA = useCallback(
    async (input: { challengeToken: string; code: string }) => {
      authRequestGate.invalidate()
      const pair = await authApi.verifyMFAChallenge({
        challenge_token: input.challengeToken,
        code: input.code
      })
      authRequestGate.invalidate()
      applyUser(pair.user)
      qc.clear()
      return pair.user
    },
    [applyUser, authRequestGate, qc]
  )

  const register = useCallback<AuthContextValue['register']>(
    async input => {
      authRequestGate.invalidate()
      const t = await authApi.register(input)
      authRequestGate.invalidate()
      applyUser(t.user)
      qc.clear()
      return t.user
    },
    [applyUser, authRequestGate, qc]
  )

  const logout = useCallback(async () => {
    authRequestGate.invalidate()
    try {
      await authApi.logout()
    } catch {
      /* ignore */
    }
    authRequestGate.invalidate()
    clearAuthToken()
    setUser(null)
    qc.clear()
  }, [authRequestGate, qc])

  const applyOAuthUser = useCallback(
    (u: AuthUser) => {
      authRequestGate.invalidate()
      applyUser(u)
      qc.clear()
    },
    [applyUser, authRequestGate, qc]
  )

  const updateLocale = useCallback(
    async (locale: UserLocale) => {
      const nextUser = await authApi.accountUpdateLocale(locale)
      applyUser(nextUser)
      return nextUser
    },
    [applyUser]
  )

  const clearSession = useCallback(() => {
    authRequestGate.invalidate()
    clearAuthToken()
    setUser(null)
    qc.clear()
  }, [authRequestGate, qc])

  const value = useMemo<AuthContextValue>(
    () => ({
      user,
      isAuthenticated: Boolean(user),
      bootstrapping,
      login,
      verifyMFA,
      register,
      logout,
      refreshMe,
      applyOAuthUser,
      updateLocale,
      clearSession
    }),
    [
      user,
      bootstrapping,
      login,
      verifyMFA,
      register,
      logout,
      refreshMe,
      applyOAuthUser,
      updateLocale,
      clearSession
    ]
  )

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAuth() {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('useAuth must be used within AuthProvider')
  return ctx
}

export function getUserPrimaryIdentifier(user: Pick<AuthUser, 'email'>) {
  return user.email || '-'
}
