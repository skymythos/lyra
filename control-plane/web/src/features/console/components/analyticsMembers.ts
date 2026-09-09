import { memberList } from '@/api/endpoints/workspace'
import type { Member } from '@/api/types'

export async function listAllAnalyticsMembers(workspaceId: string): Promise<Member[]> {
  const members: Member[] = []
  let page = 1
  while (true) {
    const result = await memberList({ workspace_id: workspaceId, page, page_size: 100 })
    members.push(...result.items)
    if (!result.has_next || result.items.length === 0) return members
    page += 1
  }
}
