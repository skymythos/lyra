import { apiGet, apiPost, resolveToast, type ToastControl } from '../client'
import type { ApiKey, Project, ProjectStatus } from '../types'

export async function projectList(input: {
  q?: string
  description?: string
  status?: 'all' | ProjectStatus
} = {}): Promise<{ projects: Project[] }> {
  return apiGet('/api/v1/project/list', input, {})
}

export async function projectCreate(input: {
  name: string
  description?: string
}, toast?: ToastControl): Promise<{ project: Project; key: ApiKey; full_secret: string }> {
  return apiPost('/api/v1/project/create', input, {
    cache: 'no-store',
    toast: resolveToast(toast, { success: { zh: '项目已创建', en: 'Project created' } })
  })
}

export async function projectUpdate(input: {
  project_id: string
  name?: string
  description?: string
}, toast?: ToastControl): Promise<Project> {
  return apiPost('/api/v1/project/update', input, {
    toast: resolveToast(toast, { success: { zh: '项目已保存', en: 'Project saved' } })
  })
}

export async function projectSetStatus(input: {
  project_id: string
  status: ProjectStatus
}, toast?: ToastControl): Promise<Project> {
  return apiPost('/api/v1/project/set_status', input, {
    toast: resolveToast(toast, {
      success:
        input.status === 'active'
          ? { zh: '项目已启用', en: 'Project enabled' }
          : { zh: '项目已停用', en: 'Project disabled' }
    })
  })
}

export async function projectBindMember(input: {
  project_id: string
  user_id: string
}, toast?: ToastControl): Promise<Project> {
  return apiPost('/api/v1/project/member/bind', input, {
    toast: resolveToast(toast, { success: { zh: '成员已加入项目', en: 'Member added to project' } })
  })
}

export async function projectUnbindMember(input: {
  project_id: string
  user_id: string
}, toast?: ToastControl): Promise<Project> {
  return apiPost('/api/v1/project/member/unbind', input, {
    toast: resolveToast(toast, {
      success: { zh: '成员已移出项目', en: 'Member removed from project' }
    })
  })
}

/** The plaintext secret is returned exactly once, on creation only. */
export async function projectProvisionKey(input: {
  project_id: string
}, toast?: ToastControl): Promise<{ key: ApiKey; created: boolean; full_secret?: string }> {
  return apiPost('/api/v1/project/apikey/create', input, {
    cache: 'no-store',
    toast: resolveToast(toast, { success: { zh: '项目密钥已生成', en: 'Project key provisioned' } })
  })
}
