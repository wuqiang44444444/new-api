import { useQuery } from '@tanstack/react-query'

import { hasPermission } from '@/lib/admin-permissions'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

export function useHostNames(actor: number) {
  return useQuery({
    queryKey: ['billing-hosts', actor],
    retry: false,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<{
        success: boolean
        data: Record<string, string>
      }>('/api/billing/admin/host-names', { signal, disableDuplicate: true })
      if (!data.success) throw new Error()
      return data.data
    },
  })
}

export function useBalancePermission() {
  const user = useAuthStore((s) => s.auth.user)
  return (
    hasPermission(user, 'channel', 'read') &&
    hasPermission(user, 'channel', 'operate')
  )
}
