import { useEffect, useState, type FormEvent } from 'react'
import { Save } from 'lucide-react'

import { Button } from '@/components/ui/button'
import { Text } from '@/components/ui/display'
import { Field, Input } from '@/components/ui/forms'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { Toast } from '@/features/console/components/Toast'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { useAuth } from '@/state/AuthContext'
import { accountPasswordChange, accountUpdate } from '@/api/endpoints/auth'

export default function ProfileView() {
  const { copy } = useI18n()
  const { user, refreshMe } = useAuth()
  const [name, setName] = useState(user?.name ?? '')
  const [currentPassword, setCurrentPassword] = useState('')
  const [nextPassword, setNextPassword] = useState('')
  const [toast, setToast] = useState('')
  useEffect(() => setName(user?.name ?? ''), [user?.name])
  async function saveProfile(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    try { await accountUpdate({ name }); await refreshMe(); setToast(copy('个人资料已保存。', 'Profile saved.')) }
    catch (error) { setToast(error instanceof Error ? error.message : copy('保存失败。', 'Could not save profile.')) }
  }
  async function changePassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    try { await accountPasswordChange({ current: currentPassword, next: nextPassword }); setCurrentPassword(''); setNextPassword(''); setToast(copy('密码已更新。', 'Password updated.')) }
    catch (error) { setToast(error instanceof Error ? error.message : copy('密码更新失败。', 'Could not update password.')) }
  }
  return <>
    <ConsolePageHeader title={copy('个人信息', 'Profile')} />
    <ConsoleSection><div className="workspace-canvas" style={{ maxWidth: 760 }}>
      <form onSubmit={saveProfile}><ConsolePanel>
        <Text size={300} weight="semibold">{copy('基础资料', 'Basic profile')}</Text>
        <div className="mt-4 grid gap-4 sm:grid-cols-2">
          <Field label={copy('姓名', 'Name')}><Input value={name} onChange={event => setName(event.currentTarget.value)} /></Field>
          <Field label={copy('邮箱', 'Email')}><Input readOnly type="email" value={user?.email ?? ''} /></Field>
        </div>
        <div className="mt-4 flex justify-end"><Button appearance="primary" icon={<Save className="h-4 w-4" />} type="submit">{copy('保存资料', 'Save profile')}</Button></div>
      </ConsolePanel></form>
      <form className="mt-5" onSubmit={changePassword}><ConsolePanel>
        <Text size={300} weight="semibold">{copy('修改密码', 'Change password')}</Text>
        <div className="mt-4 grid gap-4 sm:grid-cols-2">
          <Field label={copy('当前密码', 'Current password')}><Input required type="password" value={currentPassword} onChange={event => setCurrentPassword(event.currentTarget.value)} /></Field>
          <Field label={copy('新密码', 'New password')}><Input required minLength={8} type="password" value={nextPassword} onChange={event => setNextPassword(event.currentTarget.value)} /></Field>
        </div>
        <div className="mt-4 flex justify-end"><Button appearance="primary" type="submit">{copy('更新密码', 'Update password')}</Button></div>
      </ConsolePanel></form>
    </div></ConsoleSection>
    <Toast message={toast} visible={Boolean(toast)} onDismiss={() => setToast('')} />
  </>
}
