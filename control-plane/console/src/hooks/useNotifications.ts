import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import {
  notificationList,
  notificationRead,
  notificationReadAll,
  notificationUnreadCount
} from '@/api/endpoints/features'
import type { AppNotification, Paged } from '@/api/types'

const notificationKeys = {
  all: ['notifications'] as const,
  unread: ['notifications', 'unread-count'] as const,
  list: ['notifications', 'list'] as const
}

export function useNotifications(listEnabled: boolean) {
  const queryClient = useQueryClient()
  const unread = useQuery({
    queryKey: notificationKeys.unread,
    queryFn: notificationUnreadCount,
    refetchInterval: 30_000,
    refetchOnWindowFocus: true
  })
  const list = useQuery({
    queryKey: notificationKeys.list,
    queryFn: () => notificationList({ page: 1, page_size: 20 }),
    enabled: listEnabled,
    refetchOnWindowFocus: true
  })
  const read = useMutation({
    mutationFn: notificationRead,
    onSuccess: (result, notificationID) => {
      queryClient.setQueryData(notificationKeys.unread, { unread: result.unread })
      queryClient.setQueryData<Paged<AppNotification>>(notificationKeys.list, current =>
        current
          ? {
              ...current,
              items: current.items.map(item =>
                item.id === notificationID ? { ...item, is_read: true, read_at: new Date().toISOString() } : item
              )
            }
          : current
      )
    }
  })
  const readAll = useMutation({
    mutationFn: notificationReadAll,
    onSuccess: () => {
      queryClient.setQueryData(notificationKeys.unread, { unread: 0 })
      queryClient.setQueryData<Paged<AppNotification>>(notificationKeys.list, current =>
        current
          ? { ...current, items: current.items.map(item => ({ ...item, is_read: true, read_at: new Date().toISOString() })) }
          : current
      )
    }
  })

  return { unread, list, read, readAll }
}
