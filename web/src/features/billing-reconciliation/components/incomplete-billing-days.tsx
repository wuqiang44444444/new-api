import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'

import { getIncompleteBillingDay } from '../api'
import { formatCustomerStatementQuota, formatInteger } from '../lib'
import { formatShanghaiTimestamp } from '../upstream-reconciliation-utils'
import { BillingPagination } from './billing-pagination'

export function IncompleteBillingDays({
  period,
  version,
  dates,
}: {
  period: { start_timestamp: number; end_timestamp: number }
  version: string
  dates: string[]
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [date, setDate] = useState(dates[0])
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: ['billing-incomplete-day', period, version, date, page],
    enabled: open,
    retry: false,
    gcTime: 0,
    queryFn: async () => {
      const response = await getIncompleteBillingDay({
        ...period,
        report_version: version,
        date,
        page,
      })
      if (!response.success || !response.data) {
        throw new Error(
          response.message || t('Unable to load incomplete entries')
        )
      }
      return response.data
    },
  })
  const events: Record<string, string> = {
    create: t('Task creation'),
    adjustment: t('Adjustment'),
    refund: t('Refund'),
    customer_refund: t('Customer refund'),
    complete: t('Task completion'),
  }
  const day = query.data
  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      trigger={
        <Button variant='outline' size='sm'>
          {t('View incomplete entries')}
        </Button>
      }
      title={t('Incomplete billing days')}
      description={t(
        'The daily totals include published entries for all customers. Unmatched deliveries are shown for offline review only and do not change balances or confirmed statements.'
      )}
      contentClassName='sm:max-w-4xl'
      bodyClassName='flex flex-col gap-4'
    >
      <div className='flex flex-wrap gap-1'>
        {dates.map((value) => (
          <Button
            key={value}
            size='sm'
            variant={date === value ? 'secondary' : 'outline'}
            aria-pressed={date === value}
            onClick={() => {
              setDate(value)
              setPage(1)
            }}
          >
            {value}
          </Button>
        ))}
      </div>
      {query.isError && (
        <ErrorState
          title={t('Unable to load incomplete entries')}
          description={query.error.message}
          onRetry={() => query.refetch()}
        />
      )}
      {query.isFetching && <p role='status'>{t('Loading...')}</p>}
      {query.isSuccess && !query.isFetching && day?.summary_only && (
        <p role='status'>
          {t(
            'Only a summary is available for this day. Individual deliveries cannot be verified.'
          )}
        </p>
      )}
      {query.isSuccess && !query.isFetching && day && !day.summary_only && (
        <>
          <div className='flex flex-wrap justify-between gap-2 text-sm font-medium tabular-nums'>
            <span>
              {t('Published customer entries · {{rows}}', {
                rows: formatInteger(day.customer_rows),
              })}
            </span>
            <span>
              {t('Daily net amount · {{amount}}', {
                amount: formatCustomerStatementQuota(day.net_quota),
              })}
            </span>
            <span>
              {t('Unmatched deliveries · {{total}}', {
                total: formatInteger(day.total),
              })}
            </span>
          </div>
          <StaticDataTable
            data={day.items}
            getRowKey={(row) => row.task_row_id + row.event}
            columns={[
              {
                id: 'time',
                header: t('Event time (Shanghai)'),
                cell: (row) => formatShanghaiTimestamp(row.created_at),
              },
              {
                id: 'user',
                header: t('Customer ID'),
                cell: (row) => row.user_id || t('Unknown'),
              },
              {
                id: 'task',
                header: t('Task record ID'),
                cell: (row) => row.task_row_id,
              },
              {
                id: 'event',
                header: t('Event'),
                cell: (row) => events[row.event] ?? t('Unknown'),
              },
              {
                id: 'before',
                header: t('Quota before event'),
                cell: (row) => formatInteger(row.before_quota),
              },
              {
                id: 'after',
                header: t('Quota after event'),
                cell: (row) => formatInteger(row.after_quota),
              },
            ]}
            emptyContent={t(
              'No unmatched deliveries were found. Full coverage is still unverified.'
            )}
          />
          {day.total > day.page_size && (
            <BillingPagination
              page={page}
              pageSize={day.page_size}
              pageSizes={[day.page_size]}
              total={day.total}
              onChange={setPage}
              label={t('Incomplete billing days')}
            />
          )}
        </>
      )}
    </Dialog>
  )
}
