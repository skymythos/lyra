import { apiGet, apiPost } from '../client'
import type { Member, Paged, SpendLimits } from '../types'

export async function memberList(input: {
  q?: string
  access_status?: 'all' | 'active' | 'suspended'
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
}): Promise<{ member: Member }> {
  return apiPost('/api/v1/member/create', input)
}

export async function memberUpdate(input: {
  user_id: string
  name?: string
  email?: string
  role?: 'admin' | 'member'
  access_status?: Member['access_status']
}): Promise<Member> {
  return apiPost('/api/v1/member/update', input)
}

export async function memberSpendLimits(input: { user_id: string }): Promise<SpendLimits> {
  return apiGet('/api/v1/member/spend_limits', input)
}

export async function memberSpendLimitsUpdate(input: {
  user_id: string
  day_limit_usd: string | null
  d7_limit_usd: string | null
  d30_limit_usd: string | null
}): Promise<SpendLimits> {
  return apiPost('/api/v1/member/spend_limits', input)
}

export async function memberRemove(input: { user_id: string }): Promise<{ ok: boolean; revoked_key_count: number }> {
  return apiPost('/api/v1/member/remove', input)
}
