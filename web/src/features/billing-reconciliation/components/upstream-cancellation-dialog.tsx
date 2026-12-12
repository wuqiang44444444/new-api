import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  reviewUpstreamCancellations,
  type UpstreamCancellationScope,
} from '../upstream-cancellation-api'
import { UpstreamCancellationBindingForm } from './upstream-cancellation-binding-form'
import { UpstreamCancellationReceipts } from './upstream-cancellation-receipts'

export function UpstreamCancellationDialog(props: {
  paused?: boolean
  scope: UpstreamCancellationScope
  onReportRefresh: () => void
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [receiptPage, setReceiptPage] = useState(1)
  const observedPublished = useRef<number | undefined>(undefined)
  const isRoot = useAuthStore(
    (store) => store.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const [waitingForReport, setWaitingForReport] = useState(false)
  const queryClient = useQueryClient()
  const key = [
    'billing-upstream-cancellations',
    props.scope,
    receiptPage,
  ] as const
  const refreshReport = props.onReportRefresh
  const review = useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      reviewUpstreamCancellations(props.scope, { signal, receiptPage }),
    enabled: open || waitingForReport,
    retry: false,
    refetchInterval: (query) => {
      if (props.paused) return false
      if (query.state.data?.rebuild_pending) return 5000
      if (query.state.data?.rebuild_failed) return 15000
      return false
    },
  })
  const sync = useMutation({
    mutationFn: () =>
      reviewUpstreamCancellations(props.scope, { sync: true, receiptPage }),
    onSuccess: (result) => {
      queryClient.setQueryData(key, result)
      setWaitingForReport(result.rebuild_pending)
      if (!result.rebuild_pending) refreshReport()
    },
  })
  const rebuildPending = review.data?.rebuild_pending
  const published = review.data?.published
  useEffect(() => {
    if (published !== undefined) {
      if (
        observedPublished.current !== undefined &&
        published > observedPublished.current
      ) {
        refreshReport()
      }
      observedPublished.current = published
    }
    if (waitingForReport && rebuildPending === false) {
      setWaitingForReport(false)
      refreshReport()
    }
  }, [waitingForReport, rebuildPending, published, refreshReport])

  const state = review.data
  const capability = sync.data?.capability ?? state?.capability
  const reasons = sync.data?.reasons ?? state?.reasons
  const labels: Record<string, string> = {
    missing_call_id: t('Missing upstream call ID'),
    credential_unavailable: t('Original upstream credential unavailable'),
    not_found: t('No final usage found upstream'),
    unauthorized: t('Upstream credential rejected'),
    unsupported: t('Upstream does not support per-call lookup'),
    invalid_response: t('Invalid upstream usage response'),
    query_failed: t('Upstream usage query failed or timed out'),
    save_failed: t('Unable to save upstream usage'),
    source_missing: t('Original usage log unavailable'),
  }
  const capabilityLabels = {
    verified: t('Sub2API per-call usage verified'),
    candidate: t('Sub2API per-call usage awaiting verification'),
    unsupported: t('Upstream does not support per-call lookup'),
    unverified: t('Upstream per-call lookup unverified'),
  }
  const counters = state
    ? ([
        [t('Interrupted requests'), state.total],
        [t('Final usage in local logs'), state.reported],
        [t('Synced from upstream'), state.synced],
        [t('Still pending'), state.pending],
        [t('Eligible for lookup'), state.eligible],
        [t('Usage matches'), state.matching],
        [t('Usage differs'), state.different],
        [t('Comparison incomplete'), state.comparison_incomplete],
        [t('Published upstream usage records'), state.published],
      ] as const)
    : []

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (next && !sync.isPending) sync.reset()
        setOpen(next)
      }}
      title={t('Check interrupted usage')}
      description={t('Counts cover the selected channel and billing period.')}
      trigger={
        <Button variant='outline' size='sm'>
          {t('Check interrupted usage')}
        </Button>
      }
      footer={
        <Button
          type='button'
          disabled={
            props.paused ||
            (!state?.eligible && !state?.can_requeue) ||
            sync.isPending
          }
          onClick={() => sync.mutate()}
        >
          {sync.isPending
            ? t('Syncing upstream usage…')
            : t('Sync upstream usage')}
        </Button>
      }
    >
      {review.isPending && <LoadingState className='min-h-0 py-4' />}
      {review.isError && (
        <ErrorState
          title={t('Unable to check interrupted usage.')}
          onRetry={() => review.refetch()}
        />
      )}
      {sync.isError && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Unable to sync upstream usage.')}
        </p>
      )}
      {state && (
        <div className='space-y-3 text-sm'>
          {capability && <p>{capabilityLabels[capability]}</p>}
          <dl className='grid grid-cols-2 gap-2 tabular-nums sm:grid-cols-3'>
            {counters.map(([label, value]) => (
              <div key={label}>
                <dt className='text-muted-foreground'>{label}</dt>
                <dd className='font-medium'>
                  {value == null ? t('Not recorded') : value.toLocaleString()}
                </dd>
              </div>
            ))}
          </dl>
          {reasons &&
            Object.entries(reasons).some(([, count]) => count > 0) && (
              <ul className='space-y-1'>
                {Object.entries(reasons).map(([reason, count]) =>
                  count > 0 ? (
                    <li key={reason}>
                      {labels[reason] ?? t('Still pending')} ·{' '}
                      {count.toLocaleString()}
                    </li>
                  ) : null
                )}
              </ul>
            )}
          {state.rebuild_failed > 0 && (
            <p role='alert' className='text-destructive'>
              {t('Report recalculation failed for {{count}} saved records.', {
                count: state.rebuild_failed,
              })}
            </p>
          )}
          <UpstreamCancellationReceipts
            review={state}
            fetching={review.isFetching}
            onPageChange={setReceiptPage}
          />
          {!props.paused && isRoot && props.scope.report_version && (
            <UpstreamCancellationBindingForm
              scope={props.scope}
              onSaved={() => {
                if (!sync.isPending) sync.reset()
                void queryClient.invalidateQueries({
                  queryKey: ['billing-upstream-cancellations', props.scope],
                })
              }}
            />
          )}
          {state.rebuild_pending && (
            <p role='status'>
              {t('Usage synced. Upstream report recalculation is pending.')}
            </p>
          )}
        </div>
      )}
    </Dialog>
  )
}
