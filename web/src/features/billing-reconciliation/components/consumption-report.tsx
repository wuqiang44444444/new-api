import { useMutation } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'

import {
  syncConsumptionReceipts,
  type ReportLoader,
  type ReportQuery,
  type ReportScope,
  type ReportView,
} from '../consumption'
import { useReport } from '../use-report'
import { ConsumptionTable } from './consumption-table'
import { CoverageNote, PageBar, ReportState } from './report-controls'

type Props = {
  actor: number
  view: ReportView
  scope: ReportScope
  load?: ReportLoader
  onExport?: (scope: ReportScope) => void
}
export function ConsumptionReport(props: Props) {
  return (
    <Report
      key={JSON.stringify([props.actor, props.scope, props.view])}
      {...props}
    />
  )
}
function Report({ actor, view, scope, load, onExport }: Props) {
  const { t } = useTranslation()
  const [params, setParams] = useState<ReportQuery>({
    ...scope,
    group: 'detail',
    page: 1,
    page_size: 25,
  })
  const result = useReport(actor, view, params, load)
  const { query, data } = result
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

  return (
    <section className='space-y-3'>
      <div className='flex flex-wrap gap-2'>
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
            disabled={!data?.rows.length || query.isFetching}
            onClick={() => onExport(scope)}
          >
            {t('Export these details')}
          </Button>
        )}
      </div>
      <ReportState result={result} />
      {data && (
        <>
          <CoverageNote data={data} view={view} />
          {data.published > 0 && (
            <ConsumptionTable rows={data.rows} view={view} />
          )}
          <PageBar params={params} data={data} onPage={setParams} />
        </>
      )}
    </section>
  )
}
