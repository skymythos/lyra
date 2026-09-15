import { apiGet, apiPost, resolveToast, type ToastControl } from '../client'
import type { Member, Paged, SpendLimits } from '../types'

export async function memberList(input: {
  q?: string
  role?: 'all' | 'admin' | 'member'
  access_status?: 'all' | 'active' | 'suspended'
  sort?: 'month_spend_usd'
  order?: 'asc' | 'desc'
  page?: number
  page_size?: number
} = {}): Promise<Paged<Member>> {
  return apiGet('/api/v1/member/list', input)
}

export async function memberCreate(input: {
  name: string
  email: string
  password: string
  locale: 'zh-CN' | 'en-US'
  role?: 'admin' | 'member'
  access_status?: 'active' | 'suspended'
  day_limit_usd?: string | null
  d7_limit_usd?: string | null
  d30_limit_usd?: string | null
}, toast?: ToastControl): Promise<{ member: Member }> {
  return apiPost('/api/v1/member/create', input, {
    toast: resolveToast(toast, { success: { zh: '成员已创建', en: 'Member created' } })
  })
}

export async function memberUpdate(input: {
  user_id: string
  name?: string
  email?: string
  role?: 'admin' | 'member'
  access_status?: Member['access_status']
}, toast?: ToastControl): Promise<Member> {
  const success =
    input.access_status === 'active'
      ? { zh: '成员已启用', en: 'Member enabled' }
      : input.access_status === 'suspended'
        ? { zh: '成员已停用', en: 'Member suspended' }
        : { zh: '成员已更新', en: 'Member updated' }
  return apiPost('/api/v1/member/update', input, { toast: resolveToast(toast, { success }) })
}

export async function memberSpendLimits(input: { user_id: string }): Promise<SpendLimits> {
  return apiGet('/api/v1/member/spend_limits', input)
}

export async function memberSpendLimitsUpdate(input: {
  user_id: string
  day_limit_usd: string | null
  d7_limit_usd: string | null
  d30_limit_usd: string | null
}, toast?: ToastControl): Promise<SpendLimits> {
  return apiPost('/api/v1/member/spend_limits', input, {
    toast: resolveToast(toast, { success: { zh: '额度已更新', en: 'Spending limits updated' } })
  })
}

export async function memberRemove(
  input: { user_id: string },
  toast?: ToastControl
): Promise<{ ok: boolean; revoked_key_count: number }> {
  return apiPost('/api/v1/member/remove', input, {
    toast: resolveToast(toast, { success: { zh: '成员已移除', en: 'Member removed' } })
  })
}
