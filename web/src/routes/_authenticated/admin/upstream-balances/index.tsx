import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import { ConsumptionPage } from '@/features/billing-reconciliation/consumption-page'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute(
  '/_authenticated/admin/upstream-balances/'
)({
  beforeLoad: () => {
    const { auth } = useAuthStore.getState()
    if (!auth.user || auth.user.role < ROLE.ADMIN) {
      throw redirect({ to: '/403' })
    }
  },
  validateSearch: z.object({
    period: z.enum(['day', 'week', 'month', 'last7', 'last30']).optional(),
    date: z
      .string()
      .regex(/^\d{4}-\d{2}-\d{2}$/)
      .optional(),
    userId: z.number().int().positive().optional(),
  }),
  component: UpstreamRoute,
})
function UpstreamRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <ConsumptionPage
      view='upstream'
      period={search.period ?? 'month'}
      date={search.date}
      customer={search.userId}
      onChange={(period, date) =>
        navigate({ search: { ...search, period, date } })
      }
    />
  )
}
