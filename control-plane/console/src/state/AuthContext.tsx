import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'

import * as authApi from '@/api/endpoints/auth'
import { ApiError, ErrorCode } from '@/api/errors'
import { clearAuthToken, getAccessToken, restoreAccessTokenFromCookie, SESSION_EXPIRED_EVENT } from '@/api/client'
import type { AuthenticationResult, AuthUser, UserLocale } from '@/api/types'
import { useI18n } from '@/i18n/I18nProvider'
import { fromUserLocale } from '@/i18n/locale'
import { createLatestRequestGate } from '@/state/authRequestGate'

interface AuthContextValue {
  user: AuthUser | null
  isAuthenticated: boolean
  bootstrapping: boolean
  login: (input: { email: string; password: string; remember?: boolean }) => Promise<AuthenticationResult>
  logout: () => Promise<void>
  refreshMe: () => Promise<AuthUser | null>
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
  const applyUser = useCallback((nextUser: AuthUser) => {
    setUser(nextUser)
    if (nextUser.locale_confirmed && /^\/(?:workspace|login|auth)(?:\/|$)/.test(window.location.pathname)) {
      setLocale(fromUserLocale(nextUser.locale))
    }
  }, [setLocale])
  const refreshMe = useCallback(async (): Promise<AuthUser | null> => {
    if (!getAccessToken()) return null
    const version = authRequestGate.start()
    try {
      const nextUser = await authApi.accountMe()
      if (!authRequestGate.isCurrent(version)) return null
      applyUser(nextUser)
      return nextUser
    } catch (error) {
      if (!authRequestGate.isCurrent(version)) return null
      if (error instanceof ApiError && (error.code === ErrorCode.UNAUTHENTICATED || error.code === ErrorCode.INVALID_TOKEN)) {
        clearAuthToken()
        setUser(null)
      }
      return null
    }
  }, [applyUser, authRequestGate])
  useEffect(() => {
    let cancelled = false
    void (async () => {
      if (await restoreAccessTokenFromCookie()) await refreshMe()
      if (!cancelled) setBootstrapping(false)
    })()
    return () => { cancelled = true }
  }, [refreshMe])
  useEffect(() => {
    const handleExpired = () => { authRequestGate.invalidate(); setUser(null); qc.clear() }
    window.addEventListener(SESSION_EXPIRED_EVENT, handleExpired)
    return () => window.removeEventListener(SESSION_EXPIRED_EVENT, handleExpired)
  }, [authRequestGate, qc])
  const login = useCallback<AuthContextValue['login']>(async input => {
    authRequestGate.invalidate()
    const result = await authApi.login(input)
    applyUser(result.user)
    qc.clear()
    return result
  }, [applyUser, authRequestGate, qc])
  const logout = useCallback(async () => {
    authRequestGate.invalidate()
    try { await authApi.logout() } catch { /* Logout is locally idempotent. */ }
    clearAuthToken(); setUser(null); qc.clear()
  }, [authRequestGate, qc])
  const updateLocale = useCallback(async (locale: UserLocale) => {
    const nextUser = await authApi.accountUpdateLocale(locale)
    applyUser(nextUser)
    return nextUser
  }, [applyUser])
  const clearSession = useCallback(() => { authRequestGate.invalidate(); clearAuthToken(); setUser(null); qc.clear() }, [authRequestGate, qc])
  const value = useMemo(() => ({ user, isAuthenticated: Boolean(user), bootstrapping, login, logout, refreshMe, updateLocale, clearSession }), [user, bootstrapping, login, logout, refreshMe, updateLocale, clearSession])
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}
export function useAuth() { const context = useContext(AuthContext); if (!context) throw new Error('useAuth must be used within AuthProvider'); return context }
export function getUserPrimaryIdentifier(user: Pick<AuthUser, 'email'>) { return user.email || '-' }
