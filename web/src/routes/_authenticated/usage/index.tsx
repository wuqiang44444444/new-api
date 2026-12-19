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
import { createFileRoute } from '@tanstack/react-router'
import { z } from 'zod'

import { ConsumptionPage } from '@/features/billing-reconciliation/consumption-page'

const usageSearchSchema = z.object({
  period: z
    .enum(['day', 'week', 'month', 'last7', 'last30'])
    .optional()
    .catch('last30'),
  date: z
    .string()
    .regex(/^\d{4}-\d{2}-\d{2}$/)
    .optional(),
})

export const Route = createFileRoute('/_authenticated/usage/')({
  validateSearch: usageSearchSchema,
  component: UsageRoute,
})

function UsageRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()

  return (
    <ConsumptionPage
      usage
      view='self'
      period={search.period ?? 'last30'}
      date={search.date}
      onChange={(period, date) =>
        navigate({ search: (current) => ({ ...current, period, date }) })
      }
    />
  )
}
