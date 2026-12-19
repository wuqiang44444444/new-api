import { useQuery, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  loadConsumption,
  type ReportLoader,
  type ReportPage,
  type ReportView,
  type ReportQuery,
} from './consumption'

function isTemporaryReportError(error: unknown) {
  if (!isAxiosError(error)) return false
  const status = error.response?.status
  return !status || status === 408 || status === 409 || status >= 500
}

export function useReport(
  actor: number,
  view: ReportView,
  params: ReportQuery,
  load: ReportLoader = loadConsumption,
  enabled = true
) {
  const { t } = useTranslation()
  const currency = useSystemConfigStore((state) =>
    view === 'upstream' ? undefined : state.config.currency
  )
  const query = useQuery<ReportPage>({
    queryKey: ['consumption-v2', actor, view, params, currency],
    enabled,
    gcTime: 0,
    refetchOnWindowFocus: false,
    meta: { errorToast: false, redirectOnInternalServerError: false },
    refetchInterval: ({ state }) => {
      if (state.error) {
        return isTemporaryReportError(state.error) ? 60_000 : false
      }
      const calendar = state.data?.calendar
      if (!calendar) return false
      if (
        calendar.some(
          (day) =>
            day.rebuild_status === 'queued' || day.rebuild_status === 'running'
        )
      ) {
        return 5000
      }
      // The server omits days that are not due yet.
      if (!calendar.length) return 60_000
      // A partial source month marks every day as a gap, including pending days.
      return calendar.some(
        (day) =>
          day.status === 'building' ||
          (day.status === 'not_started' &&
            (!day.gap || day.source_gap === 'partial'))
      )
        ? 60_000
        : false
    },
    retry: false,
    queryFn: async ({ signal }) => {
      const result = await load(view, params, signal)
      for (const row of result.rows) {
        const values = [
          row.charge?.charged_images,
          row.usage?.calls,
          row.upstream?.usage.calls,
          ...Object.values(row.upstream?.usage.values ?? {}),
        ]
        if (
          values.some((n) => n != null && !Number.isSafeInteger(n)) ||
          [
            ...Object.values(row.usage?.values ?? {}),
            ...(row.previous == null ? [] : [row.previous]),
          ].some(
            (n) => !Number.isFinite(n) || Math.abs(n) > Number.MAX_SAFE_INTEGER
          )
        ) {
          throw new RangeError(
            t('This bill exceeds the precise amount display range.')
          )
        }
      }
      return result
    },
  })
  const data = query.isSuccess ? query.data : undefined
  const client = useQueryClient()
  const rebuilding = useRef<number[]>([])
  useEffect(() => {
    if (!data) return
    const active = data.calendar
      .filter(
        (day) =>
          day.rebuild_status === 'queued' || day.rebuild_status === 'running'
      )
      .map((day) => day.day)
    if (rebuilding.current.some((day) => !active.includes(day))) {
      void client.invalidateQueries({ queryKey: ['consumption-v2', actor] })
    }
    rebuilding.current = active
  }, [actor, client, data])
  let errorDescription = t('Please try again later.')
  if (isTemporaryReportError(query.error)) {
    errorDescription = t(
      'The report is temporarily unavailable. Retrying in one minute.'
    )
  } else if (
    isAxiosError(query.error) &&
    query.error.response?.status === 400
  ) {
    errorDescription = t(
      'Invalid report filters. Check the date range and metric.'
    )
  } else if (
    isAxiosError(query.error) &&
    [401, 403].includes(query.error.response?.status ?? 0)
  ) {
    errorDescription = t('You do not have access to this report.')
  } else if (query.error instanceof RangeError) {
    errorDescription = t('This bill exceeds the precise amount display range.')
  }
  return { query, data, errorDescription }
}
