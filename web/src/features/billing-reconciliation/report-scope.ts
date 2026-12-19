import type { UsagePeriodKind } from '@/features/usage-analytics/types'
import {
  shanghaiToday,
  shiftMonth,
  shiftDate,
} from '@/features/usage-analytics/utils'

import type {
  ReportRow,
  ReportScope,
  ReportView,
  ReportGroup,
} from './consumption'
import { formatShanghaiTimestamp } from './upstream-reconciliation-utils'

export const daySeconds = 86400
export function reportPeriod(period: UsagePeriodKind, input?: string) {
  const today = shanghaiToday()
  const yesterday = shiftDate(today, -1)
  const rolling = period === 'last30' || period === 'last7'
  const fallback = period === 'month' ? today : yesterday
  const date =
    !rolling &&
    input &&
    Number.isFinite(Date.parse(input)) &&
    shiftDate(input, 0) === input
      ? input
      : fallback
  let start = date,
    end = shiftDate(date, 1)
  if (period === 'month') {
    start = shiftMonth(date, 0)
    end = shiftMonth(start, 1)
  }
  if (period === 'week') {
    start = shiftDate(
      date,
      -((new Date(`${date}T00:00:00Z`).getUTCDay() + 6) % 7)
    )
    end = shiftDate(start, 7)
  }
  if (rolling) start = shiftDate(end, period === 'last30' ? -30 : -7)
  return {
    date,
    start: Date.parse(`${start}T00:00:00+08:00`) / 1000,
    end: Date.parse(`${end}T00:00:00+08:00`) / 1000,
  }
}
export const reportDay = (day: number) =>
  formatShanghaiTimestamp(day).slice(0, 10)
export function periodLabel(s: ReportScope) {
  const first = reportDay(s.start)
  if (s.end - s.start === daySeconds) return first
  return `${first} – ${reportDay(s.end - daySeconds)}`
}
export function narrowScope(
  view: ReportView,
  s: ReportScope,
  group: ReportGroup,
  row: ReportRow
): ReportScope | undefined {
  switch (group) {
    case 'rank':
    case 'customer':
      if (view !== 'self' && row.user_id) return { ...s, user_id: row.user_id }
      break
    case 'day':
      if (row.day && row.day >= s.start && row.day < s.end) {
        return { ...s, start: row.day, end: row.day + daySeconds }
      }
      break
    case 'model':
      if (row.model) return { ...s, model: row.model }
      break
    case 'key':
      if (
        row.token_id &&
        row.app_id &&
        row.user_id &&
        (view === 'self' || row.user_id === s.user_id)
      ) {
        return {
          ...s,
          token_id: row.token_id,
          token_name: row.token_name || undefined,
          unnamed_key: row.token_name ? undefined : true,
          app_id: row.app_id,
        }
      }
      break
    case 'host_model':
      if (view === 'upstream' && s.host && row.upstream?.provider) {
        return { ...s, provider: row.upstream.provider }
      }
      break
    case 'provider':
    case 'channel': {
      const u = row.upstream
      if (view !== 'upstream' || !u?.channel_id || !u.address_id) return
      const channel = {
        ...s,
        channel_id: u.channel_id,
        address_id: u.address_id,
      }
      if (group === 'channel') return channel
      if (u.provider && u.protocol) {
        return { ...channel, provider: u.provider, protocol: u.protocol }
      }
    }
  }
}
