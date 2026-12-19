import { useMutation, useQuery } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'

import {
  syncConsumptionReceipts,
  type ReportGroup,
  type ReportLoader,
  type ReportPage,
  type ReportQuery,
  type ReportRow,
  type ReportScope,
  type ReportView,
} from '../consumption'
import { formatShanghaiTimestamp } from '../upstream-reconciliation-utils'
import { BillingPagination } from './billing-pagination'
import { ConsumptionTable } from './consumption-table'

type Props = {
  actor: number
  view: ReportView
  scope: ReportScope
  load: ReportLoader
  onExport?: (query: ReportQuery) => void
  exporting?: boolean
}

function isTemporaryReportError(error: unknown) {
  if (!isAxiosError(error)) return false
  const status = error.response?.status
  return !status || status === 408 || status === 409 || status >= 500
}

export function ConsumptionReport(props: Props) {
  return (
    <Report
      key={JSON.stringify([props.actor, props.view, props.scope])}
      {...props}
    />
  )
}

function Report({ actor, view, scope, load, onExport, exporting }: Props) {
  const { t } = useTranslation()
  const [params, setParams] = useState<ReportQuery>({
    ...scope,
    group: 'total',
    page: 1,
    page_size: 25,
  })
  const query = useQuery<ReportPage>({
    queryKey: ['consumption-v2', actor, view, params],
    gcTime: 0,
    meta: { errorToast: false, redirectOnInternalServerError: false },
    refetchInterval: ({ state }) => {
      if (state.error) {
        return isTemporaryReportError(state.error) ? 60_000 : false
      }
      const calendar = state.data?.calendar
      if (!calendar) return false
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
          row.charge?.final,
          row.charge?.original,

          ...Object.values(row.upstream?.usage.values ?? {}),
        ]
        if (
          values.some((n) => n != null && !Number.isSafeInteger(n)) ||
          Object.values(row.usage?.values ?? {}).some(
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
  const receipts = useMutation({
    mutationFn: syncConsumptionReceipts,
    onSuccess: (count) => {
      toast.success(
        t(
          'Receipts recorded: {{count}}. Pending usage follows the normal schedule.',
          { count }
        )
      )
      void query.refetch()
    },
    onError: () => toast.error(t('Unable to sync receipts.')),
  })
  if (
    params.page > 1 &&
    isAxiosError(query.error) &&
    query.error.response?.status === 409
  ) {
    setParams({ ...params, page: 1, version: undefined })
  }
  const groups: Partial<Record<ReportGroup, string>> = {
    total: t('Summary'),
    day: t('Daily'),
    model: t('Model'),
    key: t('Key'),
    detail: t('Consumption details'),
  }
  if (view !== 'self') {
    groups.customer = t('Customers')
    groups.rank = t('Ranking')
  }
  if (view === 'upstream') {
    groups.channel = t('Channel')
    groups.provider = t('Provider model')
  }
  const open = (group: ReportGroup, row: ReportRow = {}) => {
    const next = {
      ...params,
      group,
      version: undefined,
      page: 1,
    }
    if (row.day) {
      next.start = row.day
      next.end = row.day + 86400
    }
    if (row.user_id && view !== 'self') next.user_id = row.user_id
    if (row.app_id) next.app_id = row.app_id
    if (row.token_id) next.token_id = row.token_id
    if (row.token_name) next.token_name = row.token_name
    if (row.model) next.model = row.model
    if (view === 'upstream' && row.upstream) {
      if (row.upstream.channel_id) next.channel_id = row.upstream.channel_id
      if (row.upstream.address_id) next.address_id = row.upstream.address_id
      if (row.upstream.provider) next.provider = row.upstream.provider
      if (row.upstream.protocol) next.protocol = row.upstream.protocol
    }
    setParams(next)
  }
  const data = query.isSuccess ? query.data : undefined
  let errorDescription = t('Please try again later.')
  if (isTemporaryReportError(query.error)) {
    errorDescription = t(
      'The report is temporarily unavailable. Retrying in one minute.'
    )
  } else if (
    isAxiosError(query.error) &&
    [400, 401, 403].includes(query.error.response?.status ?? 0)
  ) {
    errorDescription = t('Check the selected range and access permissions.')
  } else if (query.error instanceof RangeError) {
    errorDescription = t('This bill exceeds the precise amount display range.')
  }
  return (
    <section className='space-y-4'>
      <div className='flex flex-wrap gap-2'>
        {Object.entries(groups).map(([key, label]) => (
          <Button
            key={key}
            variant={params.group === key ? 'default' : 'outline'}
            onClick={() =>
              setParams({
                ...scope,
                group: key as ReportGroup,
                page: 1,
                page_size: params.page_size,
              })
            }
          >
            {label}
          </Button>
        ))}
        {view === 'upstream' &&
          params.group === 'detail' &&
          !!params.channel_id &&
          !!params.address_id &&
          params.end - params.start === 86400 &&
          query.data?.rows.some(
            (row) => row.upstream?.receipt_status === 'pending'
          ) && (
            <Button
              variant='outline'
              disabled={receipts.isPending || query.isFetching}
              onClick={() => receipts.mutate({ ...params, version: undefined })}
            >
              {t('Sync receipts for this day and channel')}
            </Button>
          )}
        {onExport && (
          <Button
            className='ms-auto'
            variant='outline'
            disabled={
              exporting ||
              query.isFetching ||
              !query.isSuccess ||
              !data?.published
            }
            onClick={() => onExport({ ...params, version: undefined })}
          >
            {t('Export CSV')}
          </Button>
        )}
      </div>
      {query.isFetching && !query.isSuccess && (
        <p role='status'>{t('Loading...')}</p>
      )}
      {query.isError && !query.isFetching && (
        <ErrorState
          title={t('Unable to load consumption')}
          description={errorDescription}
          onRetry={() => query.refetch()}
        />
      )}
      {data && data.calendar.length === 0 && (
        <p role='status'>{t('Waiting for calculation')}</p>
      )}
      {data && data.calendar.length > 0 && (
        <>
          <div role='status' className='space-y-1'>
            <p>
              {t('Published days')} {data.published}/{data.calendar.length}
            </p>
            {data.active != null && view !== 'self' && (
              <p>
                {t('Active customers')} {data.active}
              </p>
            )}
            {data.calendar.some((d) => d.source_gap === 'partial') && (
              <p>
                {t('Source records for the affected month are incomplete.')}
              </p>
            )}
            {data.published < data.calendar.length && (
              <p>{t('Totals include published days only.')}</p>
            )}
          </div>
          <div className='flex max-h-56 flex-wrap gap-2 overflow-auto'>
            {data.calendar.map((d) => {
              let status = t('Published')
              if (d.status === 'not_started' && d.source_gap === 'partial') {
                status = t('Waiting for calculation')
              } else if (d.status === 'not_started') {
                status = d.gap ? t('Not started') : t('Queued')
              } else if (d.status === 'building') {
                status = d.failed ? t('Waiting to retry') : t('Calculating')
              }
              return (
                <Button
                  key={d.day}
                  variant='outline'
                  disabled={d.restricted || d.status !== 'published'}
                  onClick={() => open('detail', { day: d.day })}
                >
                  {formatShanghaiTimestamp(d.day).slice(0, 10)} {status}{' '}
                  {(d.gap || d.restricted) && t('Incomplete coverage')}
                  {Boolean(d.unassigned) && (
                    <span>
                      {t('Pending settlement: {{count}}', {
                        count: d.unassigned,
                      })}
                    </span>
                  )}
                </Button>
              )
            })}
          </div>
          {data.published > 0 && (
            <ConsumptionTable
              rows={data.rows}
              group={params.group}
              view={view}
              open={open}
            />
          )}
          {(data.more || params.page > 1) && (
            <BillingPagination
              label={t('Consumption details')}
              page={params.page}
              pageSize={params.page_size}
              total={(params.page - 1) * params.page_size + data.rows.length}
              onChange={(page, page_size) =>
                setParams({
                  ...params,
                  page,
                  page_size,
                  version: page > 1 ? data.version : undefined,
                })
              }
              allowPageJump={false}
              pendingTotal={{
                hasMore: data.more,
                busy: false,
                failed: false,
                onRequest: () => query.refetch(),
              }}
            />
          )}
        </>
      )}
    </section>
  )
}
