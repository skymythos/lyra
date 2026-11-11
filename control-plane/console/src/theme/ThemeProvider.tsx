import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode
} from 'react'

export type ThemeMode = 'light' | 'dark' | 'auto'
export type EffectiveTheme = 'light' | 'dark'

const STORAGE_KEY = 'apigo.theme'
const SCALAR_STORAGE_KEY = 'colorMode'
const AUTO_DARK_START_HOUR = 19 // inclusive — 19:00 local switches to dark
const AUTO_DARK_END_HOUR = 7 // exclusive — before 07:00 local is still dark

function isValidMode(value: unknown): value is ThemeMode {
  return value === 'light' || value === 'dark' || value === 'auto'
}

function readStoredMode(): ThemeMode {
  if (typeof window === 'undefined') return 'auto'
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY)
    if (raw && isValidMode(raw)) return raw
  } catch {
    // ignore storage errors
  }
  return 'auto'
}

/**
 * Auto mode resolves to dark from 19:00 to 06:59 in the user's local time
 * (which naturally reflects their timezone since JS Date is timezone-aware).
 */
export function resolveEffectiveTheme(mode: ThemeMode, now: Date = new Date()): EffectiveTheme {
  if (mode === 'light') return 'light'
  if (mode === 'dark') return 'dark'
  const hour = now.getHours()
  return hour >= AUTO_DARK_START_HOUR || hour < AUTO_DARK_END_HOUR ? 'dark' : 'light'
}

function applyTheme(effective: EffectiveTheme) {
  if (typeof document === 'undefined') return
  const root = document.documentElement
  const isDark = effective === 'dark'
  root.classList.toggle('dark', isDark)
  root.dataset.theme = effective
  root.setAttribute('theme-mode', effective)
  root.style.colorScheme = effective

  // Scalar Docs owns its content theme through body classes and a separate
  // storage key. Keep both projections derived from the Website preference so
  // the injected navigation and the Docs content never render different modes.
  document.body.classList.toggle('dark-mode', isDark)
  document.body.classList.toggle('light-mode', !isDark)
  try {
    window.localStorage.setItem(SCALAR_STORAGE_KEY, effective)
  } catch {
    // ignore storage errors; the current document still receives the theme
  }
}

interface ThemeContextValue {
  mode: ThemeMode
  setMode: (mode: ThemeMode) => void
  effective: EffectiveTheme
}

const ThemeContext = createContext<ThemeContextValue | null>(null)

interface ThemeProviderProps {
  children: ReactNode
}

export function ThemeProvider({ children }: ThemeProviderProps) {
  const [mode, setModeState] = useState<ThemeMode>('auto')
  const [autoEffective, setAutoEffective] = useState<EffectiveTheme>('light')

  useEffect(() => {
    setModeState(readStoredMode())
    setAutoEffective(resolveEffectiveTheme('auto'))
  }, [])
  const effective = mode === 'auto' ? autoEffective : mode

  const setMode = useCallback((next: ThemeMode) => {
    if (next === 'auto') setAutoEffective(resolveEffectiveTheme('auto'))
    setModeState(next)
    try {
      window.localStorage.setItem(STORAGE_KEY, next)
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    applyTheme(effective)
  }, [effective])

  // For auto mode, re-check every minute so the theme flips at 19:00 / 07:00 boundaries.
  useEffect(() => {
    if (mode !== 'auto') return
    const timer = window.setInterval(() => {
      const next = resolveEffectiveTheme('auto')
      setAutoEffective(current => (current === next ? current : next))
    }, 60_000)
    return () => window.clearInterval(timer)
  }, [mode])

  const value = useMemo<ThemeContextValue>(
    () => ({ mode, setMode, effective }),
    [mode, setMode, effective]
  )

  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
}

export function useTheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext)
  if (!ctx) throw new Error('useTheme must be used within ThemeProvider')
  return ctx
}
