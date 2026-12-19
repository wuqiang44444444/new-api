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
import { hashKey, useQuery, useQueryClient } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatLogQuota,
  formatNumber,
  formatTimestampToDate,
} from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getLogStats, getUsageLogRate, getUserLogStats } from '../api'
import { buildApiParams } from '../lib/utils'
import type { GetLogStatsParams } from '../types'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

function StatBadge(props: {
  label: string
  value: string | number
  accent: string
}) {
  return (
    <span className='border-border/60 bg-muted/25 inline-flex h-7 items-center gap-2 rounded-md border px-2.5 text-xs shadow-xs'>
      <span className={cn('h-3.5 w-0.5 rounded-full', props.accent)} />
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='text-foreground/85 font-mono font-semibold tabular-nums'>
        {props.value}
      </span>
    </span>
  )
}

export function CommonLogsStats(props: {
  window?: { start: number; end: number }
  windowPending?: boolean
}) {
  const {
    page: _page,
    pageSize: _pageSize,
    ...searchParams
  } = route.useSearch()
  const { viewAccess, isAdminView } = useLogsViewScope()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const scope = hashKey([userId, viewAccess, searchParams, props.window])
  const rateScope = hashKey([userId, viewAccess, searchParams])
  return (
    <>
      <LiveRates
        key={rateScope}
        scope={rateScope}
        isAdmin={isAdminView}
        searchParams={searchParams}
      />
      <RangeStatistics
        key={scope}
        scope={scope}
        isAdmin={isAdminView}
        searchParams={searchParams}
        window={props.window}
        windowPending={props.windowPending}
      />
    </>
  )
}

type StatisticsScope = {
  scope: string
  isAdmin: boolean
  searchParams: Omit<ReturnType<typeof route.useSearch>, 'page' | 'pageSize'>
}

function LiveRates(props: StatisticsScope) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { data, isFetching, isError, refetch, isFetchedAfterMount } = useQuery({
    queryKey: ['usage-logs-rate', props.scope],
    enabled: false,
    retry: false,
    gcTime: 0,
    queryFn: ({ signal }) =>
      getUsageLogRate(
        buildApiParams({
          page: 1,
          pageSize: 1,
          searchParams: props.searchParams,
          isAdmin: props.isAdmin,
        }),
        props.isAdmin,
        signal
      ),
  })
  const rate = isFetchedAfterMount ? data : undefined

  return (
    <div className='flex flex-wrap items-center gap-2' aria-live='polite'>
      <StatBadge
        label={t('RPM')}
        value={rate ? formatNumber(rate.rpm, locale) : '—'}
        accent='bg-rose-500/65'
      />
      <StatBadge
        label={t('TPM')}
        value={rate ? formatNumber(rate.tpm, locale) : '—'}
        accent='bg-slate-400/70'
      />
      <Button
        type='button'
        variant='outline'
        size='sm'
        disabled={isFetching}
        aria-busy={isFetching}
        onClick={() => void refetch({ cancelRefetch: false })}
      >
        {t('Refresh rates')}
      </Button>
      {rate && (
        <span className='text-muted-foreground text-xs tabular-nums'>
          {t('Last 60 seconds · {{time}}', {
            time: formatTimestampToDate(rate.end_timestamp),
          })}
        </span>
      )}
      {isError && !isFetching && (
        <span role='alert' className='text-destructive text-xs'>
          {t('Could not refresh rates.')}
        </span>
      )}
    </div>
  )
}

function RangeStatistics({
  scope,
  isAdmin,
  searchParams,
  window,
  windowPending,
}: StatisticsScope & {
  window?: { start: number; end: number }
  windowPending?: boolean
}) {
  const { t } = useTranslation()
  const { sensitiveVisible } = useUsageLogsContext()
  const client = useQueryClient()
  const queryKey = ['usage-logs-stats', scope]
  const [requested, setRequested] = useState(false)
  const {
    data: stats,
    isFetching,
    isError,
    refetch,
  } = useQuery({
    enabled: false,
    retry: false,
    gcTime: 0,
    queryKey,
    queryFn: async ({ signal }) => {
      const params: GetLogStatsParams = buildApiParams({
        page: 1,
        pageSize: 1,
        searchParams,
        columnFilters: [],
        isAdmin,
      })

      if (!window) throw new Error('Missing usage log statistics window')
      params.mode = 'summary'
      params.start_timestamp = window.start
      params.end_timestamp = window.end
      params.resolved_log_range = true
      const result = isAdmin
        ? requireServerSuccess(await getLogStats(params, signal))
        : requireServerSuccess(await getUserLogStats(params, signal))

      if (
        !result.data ||
        typeof result.data.total !== 'number' ||
        typeof result.data.quota !== 'number'
      ) {
        throw new Error('Missing usage log summary')
      }
      return { total: result.data.total, quota: result.data.quota }
    },
  })

  const showRetry = requested && isError && !isFetching
  if (!requested || showRetry) {
    return (
      <div className='flex flex-wrap items-center gap-2'>
        <Button
          variant='outline'
          size='sm'
          disabled={windowPending || !window}
          onClick={() => {
            setRequested(true)
            void refetch({ cancelRefetch: false })
          }}
        >
          {showRetry ? t('Retry') : t('View range statistics')}
        </Button>
        {showRetry && (
          <span role='alert' className='text-destructive text-xs'>
            {t('Range statistics are temporarily unavailable.')}
          </span>
        )}
      </div>
    )
  }

  if (isFetching || !stats) {
    return (
      <div className='flex items-center gap-2'>
        <RangeStatisticsProgress />
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() => {
            setRequested(false)
            void client.cancelQueries({ queryKey, exact: true })
          }}
        >
          {t('Cancel')}
        </Button>
      </div>
    )
  }

  return (
    <div className='flex flex-wrap items-center gap-2'>
      <StatBadge
        label={t('Usage')}
        value={sensitiveVisible ? formatLogQuota(stats.quota) : '••••'}
        accent='bg-sky-500/70'
      />
      <StatBadge
        label={t('Total Count')}
        value={stats.total}
        accent='bg-slate-400/70'
      />
    </div>
  )
}

function RangeStatisticsProgress() {
  const { t } = useTranslation()
  const [seconds, setSeconds] = useState(0)
  useEffect(() => {
    const start = Date.now()
    const timer = setInterval(() => {
      setSeconds(Math.floor((Date.now() - start) / 1000))
    }, 1000)
    return () => clearInterval(timer)
  }, [])

  return (
    <LoadingState
      inline
      size='sm'
      className='tabular-nums'
      message={`${t('Calculating...')} ${t('{{seconds}} s', { seconds })}`}
    />
  )
}
