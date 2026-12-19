/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import { ConsumptionPage } from '@/features/billing-reconciliation/consumption-page'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

// section 兼容旧地址中的 upstream_url：路由层仍解析它，页面组件将其并入
// 统一的上游对账视图。
const adminBillingSearchSchema = z.object({
  period: z.enum(['day', 'week', 'month']).optional(),
  date: z
    .string()
    .regex(/^\d{4}-\d{2}-\d{2}$/)
    .optional(),

  section: z
    .enum(['customer', 'upstream', 'upstream_url'])
    .optional()
    .catch('customer'),
  month: z
    .string()
    .regex(/^\d{4}-\d{2}$/)
    .optional(),
  userId: z.number().positive().optional(),
})

export const Route = createFileRoute('/_authenticated/admin/billing/')({
  beforeLoad: () => {
    const { auth } = useAuthStore.getState()

    if (!auth.user || auth.user.role < ROLE.ADMIN) {
      throw redirect({ to: '/403' })
    }
  },
  validateSearch: adminBillingSearchSchema,
  component: AdminBillingRoute,
})

function AdminBillingRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()

  return (
    <ConsumptionPage
      view={
        search.section === 'upstream' || search.section === 'upstream_url'
          ? 'upstream'
          : 'admin'
      }
      period={search.period ?? 'month'}
      date={search.date ?? (search.month ? `${search.month}-01` : undefined)}
      customer={search.userId}
      onChange={(period, date, view) =>
        navigate({
          search: (current) => ({
            ...current,
            period,
            date,
            section: view === 'upstream' ? 'upstream' : 'customer',
          }),
        })
      }
    />
  )
}
