import { ClipboardCopy, Link2, MonitorSmartphone, Save, ShieldCheck } from 'lucide-react'
import { useEffect, useState, type FormEvent } from 'react'
import { useLocation } from 'react-router-dom'

import { Button } from '@/components/ui/button'
import { Text } from '@/components/ui/display'
import { Dropdown, Option } from '@/components/ui/select'
import { Field, Input } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'

import { useAuth } from '@/state/AuthContext'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { Toast } from '@/features/console/components/Toast'
import { useWorkspace } from '@/features/console/state/legacyWorkspace'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import AccountLinkingSection from '@/features/console/components/AccountLinkingSection'
import LoginDevicesSection from '@/features/console/components/LoginDevicesSection'
import SecuritySettingsSection from '@/features/console/components/SecuritySettingsSection'
import { WorkspaceTimeZoneSetting } from '@/features/console/components/WorkspaceTimeZoneSetting'
import { ConsolePageSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import {
  workspaceDisplayLabel,
  workspaceSwitcherSecondaryLabel
} from '@/components/layout/currentWorkspacePresentation'

export default function ProfileView() {
  const { copy, locale } = useI18n()
  const location = useLocation()
  const { user, refreshMe } = useAuth()
  const { workspaces, workspace, setActiveWorkspace, loading } = useWorkspace()
  const [name, setName] = useState(user?.name ?? '')
  const [email, setEmail] = useState(user?.email ?? '')
  const [accountContact, setAccountContact] = useState(user?.email ?? '')
  const [billingContact, setBillingContact] = useState(workspace.billing.billingEmail)
  const [defaultWorkspaceId, setDefaultWorkspaceId] = useState(workspace.id)
  const [toast, setToast] = useState<{ message: string; visible: boolean }>({
    message: '',
    visible: false
  })

  useEffect(() => {
    const sectionId = location.hash.slice(1)
    if (!['security', 'account-linking', 'login-devices'].includes(sectionId)) return
    const frame = window.requestAnimationFrame(() => {
      document.getElementById(sectionId)?.scrollIntoView({ block: 'start' })
    })
    return () => window.cancelAnimationFrame(frame)
  }, [location.hash, location.search])

  const workspaceLabel = (ws: (typeof workspaces)[number] | undefined) => {
    if (!ws) return copy('正在加载 Workspace…', 'Loading workspace…')
    const displayLabel = workspaceDisplayLabel(ws, locale)
    const secondaryLabel = workspaceSwitcherSecondaryLabel(ws, locale)
    return secondaryLabel ? `${displayLabel} · ${secondaryLabel}` : displayLabel
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!email.trim() || !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email.trim())) {
      setToast({ message: copy('请填写正确的邮箱', 'Please provide a valid email'), visible: true })
      return
    }
    try {
      const { accountUpdate } = await import('@/api/endpoints/auth')
      await accountUpdate({
        workspace_id: workspace.id,
        name,
        account_contact: accountContact,
        billing_contact: billingContact,
        default_workspace_id: defaultWorkspaceId
      })
      await refreshMe()
      if (defaultWorkspaceId !== workspace.id) {
        setActiveWorkspace(defaultWorkspaceId)
      }
      setToast({ message: copy('个人资料已保存', 'Profile saved'), visible: true })
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e)
      setToast({ message: copy(`保存失败：${msg}`, `Save failed: ${msg}`), visible: true })
    }
  }

  async function handleCopyProfile() {
    const lines = [
      `Name: ${name}`,
      `Email: ${email}`,
      `Default workspace: ${workspaceLabel(
        workspaces.find(ws => ws.id === defaultWorkspaceId) ?? workspaces[0]
      )}`,
      `Account contact: ${accountContact}`,
      `Billing contact: ${billingContact}`
    ]
    const result = await copyTextToClipboard(lines.join('\n'))
    setToast({
      message: result.ok ? copy('资料已复制', 'Profile copied') : copy('复制失败', 'Copy failed'),
      visible: true
    })
  }

  return (
    <>
      <ConsolePageHeader
        actions={
          <Button
            appearance="secondary"
            icon={<ClipboardCopy className="h-4 w-4" />}
            onClick={handleCopyProfile}>
            {copy('复制资料', 'Copy profile')}
          </Button>
        }
        title={copy('个人信息', 'Profile')}
      />
      <ConsoleSection>
        {loading ? (
          <ConsolePageSkeleton
            label={copy('正在加载个人资料', 'Loading profile')}
            variant="settings"
          />
        ) : (
          <div className="workspace-canvas" style={{ maxWidth: 1040 }}>
            <form style={{ maxWidth: 760 }} onSubmit={handleSubmit}>
              <ConsolePanel>
                <Text size={300} weight="semibold">
                  {copy('基础资料', 'Basic profile')}
                </Text>
                <div
                  style={{
                    display: 'grid',
                    gap: 16,
                    gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))',
                    marginTop: 8
                  }}>
                  <Field label={copy('姓名', 'Name')}>
                    <Input
                      type="text"
                      value={name}
                      onChange={event => setName(event.currentTarget.value)}
                    />
                  </Field>
                  <Field label={copy('邮箱', 'Email')}>
                    <Input
                      type="email"
                      value={email}
                      onChange={event => setEmail(event.currentTarget.value)}
                    />
                  </Field>
                  <Field
                    style={{ gridColumn: '1 / -1' }}
                    label={copy('默认 Workspace', 'Default workspace')}
                    hint={copy(
                      '保存后默认进入该 Workspace。',
                      'After saving, this workspace opens by default.'
                    )}>
                    <Dropdown
                      value={workspaceLabel(
                        workspaces.find(ws => ws.id === defaultWorkspaceId) ?? workspaces[0]
                      )}
                      selectedOptions={[defaultWorkspaceId]}
                      onOptionSelect={(_, data) => {
                        if (data.optionValue) setDefaultWorkspaceId(data.optionValue)
                      }}>
                      {workspaces.map(ws => (
                        <Option key={ws.id} value={ws.id} text={workspaceLabel(ws)}>
                          {workspaceLabel(ws)}
                        </Option>
                      ))}
                    </Dropdown>
                  </Field>
                  <Field label={copy('账户联系人', 'Account contact')}>
                    <Input
                      type="email"
                      value={accountContact}
                      onChange={event => setAccountContact(event.currentTarget.value)}
                    />
                  </Field>
                  <Field label={copy('账单联系人', 'Billing contact')}>
                    <Input
                      type="email"
                      value={billingContact}
                      onChange={event => setBillingContact(event.currentTarget.value)}
                    />
                  </Field>
                </div>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'flex-end',
                    gap: 8,
                    marginTop: 16
                  }}>
                  <Button appearance="primary" icon={<Save className="h-4 w-4" />} type="submit">
                    {copy('保存资料', 'Save profile')}
                  </Button>
                </div>
              </ConsolePanel>
            </form>

            {workspace.type === 'personal' ? (
              <WorkspaceTimeZoneSetting workspace={workspace} />
            ) : null}

            <section id="security" style={{ scrollMarginTop: 24 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <ShieldCheck className="h-5 w-5" />
                <Text size={500} weight="semibold">
                  {copy('登录与安全', 'Sign-in & security')}
                </Text>
              </div>
              <Text
                size={200}
                style={{ display: 'block', marginTop: 6, color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '管理登录密码和账户级 2FA。',
                  'Manage your password and account-level two-factor authentication.'
                )}
              </Text>
              <div style={{ marginTop: 16 }}>
                <SecuritySettingsSection />
              </div>
            </section>

            <section id="account-linking" style={{ scrollMarginTop: 24 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <Link2 className="h-5 w-5" />
                <Text size={500} weight="semibold">
                  {copy('账户关联', 'Connected accounts')}
                </Text>
              </div>
              <Text
                size={200}
                style={{ display: 'block', marginTop: 6, color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '关联并管理可用于登录 ApiGo 的第三方账户。',
                  'Connect and manage third-party accounts you can use to sign in to ApiGo.'
                )}
              </Text>
              <div style={{ marginTop: 16 }}>
                <AccountLinkingSection />
              </div>
            </section>

            <section id="login-devices" style={{ scrollMarginTop: 24 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <MonitorSmartphone className="h-5 w-5" />
                <Text size={500} weight="semibold">
                  {copy('登录设备', 'Sign-in devices')}
                </Text>
              </div>
              <Text
                size={200}
                style={{ display: 'block', marginTop: 6, color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '查看最近 5 台登录设备和最近登录时间。',
                  'Review your five most recent sign-in devices and their last sign-in times.'
                )}
              </Text>
              <div style={{ marginTop: 16 }}>
                <LoginDevicesSection />
              </div>
            </section>
          </div>
        )}
      </ConsoleSection>
      <Toast
        message={toast.message}
        visible={toast.visible}
        onDismiss={() => setToast({ ...toast, visible: false })}
      />
    </>
  )
}
