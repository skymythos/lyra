import { apiGet, apiPost } from '../client'
import type { ApiKey, Project, ProjectStatus } from '../types'

export async function projectList(): Promise<{ projects: Project[] }> {
  return apiGet('/api/v1/project/list', {}, {})
}

export async function projectCreate(input: {
  name: string
  description?: string
}): Promise<{ project: Project; key: ApiKey; full_secret: string }> {
  return apiPost('/api/v1/project/create', input, { cache: 'no-store' })
}

export async function projectUpdate(input: {
  project_id: string
  name?: string
  description?: string
}): Promise<Project> {
  return apiPost('/api/v1/project/update', input, {})
}

export async function projectSetStatus(input: {
  project_id: string
  status: ProjectStatus
}): Promise<Project> {
  return apiPost('/api/v1/project/set_status', input, {})
}

export async function projectBindMember(input: {
  project_id: string
  user_id: string
}): Promise<Project> {
  return apiPost('/api/v1/project/member/bind', input, {})
}

export async function projectUnbindMember(input: {
  project_id: string
  user_id: string
}): Promise<Project> {
  return apiPost('/api/v1/project/member/unbind', input, {})
}

/** The plaintext secret is returned exactly once, on creation only. */
export async function projectProvisionKey(input: {
  project_id: string
}): Promise<{ key: ApiKey; created: boolean; full_secret?: string }> {
  return apiPost('/api/v1/project/apikey/create', input, { cache: 'no-store' })
}
