import { ConsolePanel } from './ConsolePanel'
import './AccountLinkingSection.styles.css'
import { Github, Link2, Mail, Unlink, type LucideIcon } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'

import { Button } from '@/components/ui/button'
import { Text } from '@/components/ui/display'
import { Dialog, DialogActions, DialogBody, DialogSurface, DialogTitle } from '@/components/ui/dialog'
import { tokens } from '@/components/ui/tokens'

import { accountOAuthLinkStart, accountOAuthUnlink } from '@/api/endpoints/auth'
import { ApiError, errorMessage } from '@/api/errors'
import type { OAuthProvider } from '@/api/types'
import { Toast } from '@/features/console/components/Toast'
import { canUnlinkProvider, providerBinding } from '@/features/console/state/loginMethods'
import {
  PROFILE_ACCOUNT_LINKING_PATH,
  PROFILE_PATH
} from '@/features/console/state/profileSecurityRoute'
import { useI18n } from '@/i18n/I18nProvider'
import { saveOAuthFlow } from '@/lib/oauthFlow'
import { useAuth } from '@/state/AuthContext'

const providerRegistry = {
  google: { name: 'Google', icon: Mail },
  github: { name: 'GitHub', icon: Github }
} satisfies Record<
  OAuthProvider,
  {
    name: string
    icon: LucideIcon
  }
>

const providerDefinitions = Object.entries(providerRegistry) as Array<
  [OAuthProvider, (typeof providerRegistry)[OAuthProvider]]
>

function isOAuthProvider(value: string | null): value is OAuthProvider {
  return value !== null && Object.hasOwn(providerRegistry, value)
}

const useStyles = () => ({
  "card": "apigo-features-console-components-accountlinkingsection-0-card",
  "providerRow": "apigo-features-console-components-accountlinkingsection-1-providerRow",
  "providerSummary": "apigo-features-console-components-accountlinkingsection-2-providerSummary",
  "providerTitle": "apigo-features-console-components-accountlinkingsection-3-providerTitle",
  "providerMetadata": "apigo-features-console-components-accountlinkingsection-4-providerMetadata",
  "providerEmail": "apigo-features-console-components-accountlinkingsection-5-providerEmail",
  "action": "apigo-features-console-components-accountlinkingsection-6-action"
} as const)

export default function AccountLinkingSection() {
  const styles = useStyles()
  const { copy, locale } = useI18n()
  const { user, applyOAuthUser } = useAuth()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const [unlinkProvider, setUnlinkProvider] = useState<OAuthProvider | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [providerBusy, setProviderBusy] = useState<OAuthProvider | null>(null)
  const [toast, setToast] = useState<{ message: string; visible: boolean }>({
    message: '',
    visible: false
  })

  useEffect(() => {
    if (searchParams.get('oauth') !== 'linked') return
    const provider = searchParams.get('provider')
    const providerName = isOAuthProvider(provider) ? providerRegistry[provider].name : ''
    setToast({
      message: copy(
        `${providerName || 'OAuth'} 账户已关联`,
        `${providerName || 'OAuth'} account connected`
      ),
      visible: true
    })
    navigate(PROFILE_ACCOUNT_LINKING_PATH, { replace: true })
  }, [copy, navigate, searchParams])

  function localizedError(error: unknown): string {
    if (error instanceof ApiError) {
      return errorMessage(error.code, locale === 'zh' ? 'zh-CN' : 'en-US')
    }
    return error instanceof Error ? error.message : String(error)
  }

  async function handleLink(provider: OAuthProvider) {
    if (providerBusy) return
    setProviderBusy(provider)
    try {
      const redirect = PROFILE_PATH
      const result = await accountOAuthLinkStart({ provider, redirect })
      saveOAuthFlow(window.sessionStorage, { intent: 'link', provider, redirect })
      window.location.assign(result.authorize_url)
    } catch (error) {
      setToast({ message: localizedError(error), visible: true })
      setProviderBusy(null)
    }
  }

  async function handleUnlink() {
    if (!unlinkProvider || submitting) return
    setSubmitting(true)
    try {
      const result = await accountOAuthUnlink(unlinkProvider)
      applyOAuthUser(result.user)
      const providerName = providerRegistry[unlinkProvider].name
      setUnlinkProvider(null)
      setToast({
        message: copy(`${providerName} 账户已解除关联`, `${providerName} account disconnected`),
        visible: true
      })
    } catch (error) {
      setToast({ message: localizedError(error), visible: true })
      setUnlinkProvider(null)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <>
      <ConsolePanel className={styles.card}>
        {providerDefinitions.map(([id, { name, icon: ProviderIcon }]) => {
          const binding = user ? providerBinding(user, id) : undefined
          const canUnlink = user ? canUnlinkProvider(user, id) : false
          return (
            <div className={styles.providerRow} key={id}>
              <div className={styles.providerSummary}>
                <div className={styles.providerTitle}>
                  <ProviderIcon
                    className="h-4 w-4"
                    style={{
                      color:
                        id === 'github'
                          ? tokens.colorNeutralForeground1
                          : tokens.colorBrandForeground1
                    }}
                  />
                  <Text size={300} weight="semibold">
                    {name}
                  </Text>
                </div>
                <div className={styles.providerMetadata}>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy('关联状态', 'Connection status')}:{' '}
                    <Text size={200} style={{ color: tokens.colorNeutralForeground2 }}>
                      {binding ? copy('已关联', 'Connected') : copy('未关联', 'Not connected')}
                    </Text>
                  </Text>
                  {binding ? (
                    <>
                      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy('关联邮箱', 'Connected email')}:{' '}
                        <Text className={styles.providerEmail} size={200}>
                          {binding.provider_email || '—'}
                        </Text>
                      </Text>
                      <Text size={100} style={{ color: tokens.colorNeutralForeground3 }}>
                        {binding.provider_email_verified === true
                          ? copy('已验证', 'Verified')
                          : copy(
                              '验证状态将在下次登录后更新',
                              'Verification status will update after the next sign-in'
                            )}
                      </Text>
                    </>
                  ) : null}
                </div>
              </div>
              {binding ? (
                <Button
                  appearance="secondary"
                  className={styles.action}
                  disabled={!canUnlink || submitting}
                  icon={<Unlink className="h-4 w-4" />}
                  onClick={() => setUnlinkProvider(id)}>
                  {canUnlink
                    ? copy('解除关联', 'Disconnect')
                    : copy('最后一种登录方式', 'Last sign-in method')}
                </Button>
              ) : (
                <Button
                  appearance="primary"
                  className={styles.action}
                  disabled={providerBusy !== null}
                  icon={<Link2 className="h-4 w-4" />}
                  onClick={() => void handleLink(id)}>
                  {providerBusy === id
                    ? copy('正在跳转…', 'Redirecting…')
                    : copy('关联账户', 'Connect')}
                </Button>
              )}
            </div>
          )
        })}
      </ConsolePanel>

      <Dialog
        open={unlinkProvider !== null}
        onOpenChange={(_, data) => {
          if (!data.open && !submitting) setUnlinkProvider(null)
        }}>
        <DialogSurface style={{ maxWidth: 480 }}>
          <DialogBody>
            <DialogTitle>{copy('确认解除账户关联', 'Confirm account disconnection')}</DialogTitle>
            <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
              {copy(
                `解除关联后将无法再使用 ${unlinkProvider ? providerRegistry[unlinkProvider].name : ''} 登录，但不会改变账户主邮箱。`,
                `After disconnecting, you can no longer sign in with ${unlinkProvider ? providerRegistry[unlinkProvider].name : ''}. Your account primary email will not change.`
              )}
            </Text>
            <DialogActions>
              <Button appearance="secondary" type="button" onClick={() => setUnlinkProvider(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                appearance="primary"
                disabled={submitting}
                icon={<Unlink className="h-4 w-4" />}
                onClick={() => void handleUnlink()}>
                {submitting ? copy('解除中…', 'Disconnecting…') : copy('确认解除', 'Disconnect')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>

      <Toast
        message={toast.message}
        visible={toast.visible}
        onDismiss={() => setToast(current => ({ ...current, visible: false }))}
      />
    </>
  )
}
