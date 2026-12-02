import { useTranslation } from 'react-i18next'

import type { UpstreamCancellationReview } from '../upstream-cancellation-api'
import { formatShanghaiTimestamp } from '../upstream-reconciliation-utils'
import { BillingPagination } from './billing-pagination'
import { UpstreamConfirmedUsage } from './upstream-confirmed-usage'

export function UpstreamCancellationReceipts(props: {
  review: UpstreamCancellationReview
  fetching: boolean
  onPageChange: (page: number) => void
}) {
  const { t } = useTranslation()
  const labels: Record<string, string> = {
    resources: t('Waiting for report resources'),
    coverage: t('Report source coverage is incomplete'),
    related_day: t('Waiting for a related report date'),
    timeout: t('Report recalculation timed out'),
    not_queued: t('Recalculation was not queued. Run synchronization again.'),
    source_missing: t('Original usage log unavailable'),
    failed: t('Report recalculation failed'),
  }
  if (!props.review.unpublished) return null
  return (
    <section className='space-y-2'>
      <h3 className='font-medium'>{t('Saved usage awaiting publication')}</h3>
      {(props.review.receipts ?? []).map((row) => (
        <div key={row.log_id} className='space-y-1 border-b py-2'>
          <p className='wrap-anywhere'>
            {row.request_id} · {formatShanghaiTimestamp(row.created_at)}
          </p>
          <p className='text-muted-foreground'>
            {(row.reason && labels[row.reason]) ||
              (row.status === 'pending'
                ? t('Waiting for report recalculation')
                : t('Report recalculation failed'))}
          </p>
          <UpstreamConfirmedUsage
            local={row.detail.local}
            final={row.detail.confirmed}
            delta={row.detail.delta}
            receipt={row.detail.receipt}
          />
        </div>
      ))}
      <BillingPagination
        label={t('Saved usage awaiting publication')}
        page={props.review.receipt_page}
        pageSize={props.review.receipt_page_size}
        pageSizes={[props.review.receipt_page_size]}
        total={props.review.unpublished}
        disabled={props.fetching}
        onChange={props.onPageChange}
      />
    </section>
  )
}
