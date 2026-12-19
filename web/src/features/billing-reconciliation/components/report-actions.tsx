import { useMutation, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'

import {
  submitConsumption,
  type ReportScope,
  type ReportView,
} from '../consumption'
import { periodLabel } from '../report-scope'
import { useReport } from '../use-report'
import { ReportState, CoverageNote } from './report-controls'

export function ScopeLabel({
  scope: s,
  view,
}: {
  scope: ReportScope
  view: ReportView
}) {
  const { t } = useTranslation()
  const labels = [periodLabel(s)]
  if (view === 'admin' && !s.user_id) labels.push(t('All authorized customers'))
  if (view === 'upstream') labels.push(s.host || t('All authorized upstreams'))
  if (s.user_id) labels.push(`${t('Customer')} #${s.user_id}`)
  if (s.model) labels.push(s.model)
  if (s.token_id) labels.push(`${s.token_name || 'API Key'} #${s.token_id}`)
  if (s.channel_id) labels.push(`${t('Channel')} #${s.channel_id}`)
  if (s.address_id) labels.push(`${t('Address')} #${s.address_id}`)
  if (s.provider) labels.push(s.provider)
  if (s.protocol) labels.push(s.protocol)
  if (s.pending_only) labels.push(t('Usage pending confirmation'))
  if (s.dispatch) {
    labels.push(
      s.dispatch === 'batch' ? t('Batch requests') : t('Regular requests')
    )
  }
  return <span className='break-all'>{labels.join(' · ')}</span>
}
export function ExportConfirmation(props: {
  scope: ReportScope
  actor: number
  view: ReportView
  close: () => void
  created: (id: string) => void
}) {
  const { scope, view } = props
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const preview = useReport(props.actor, view, {
    ...scope,
    group: 'total',
    page: 1,
    page_size: 25,
  })
  const data = preview.data
  const submit = useMutation({
    mutationFn: () =>
      submitConsumption(
        view,
        {
          ...scope,
          group: 'detail',
          page: 1,
          page_size: 25,
          snapshot: data?.snapshot,
        },
        i18n.language
      ),
    onSuccess: (id) => {
      void client.invalidateQueries({ queryKey: ['customer-export-jobs'] })
      props.created(id)
    },
    onError: (e) => {
      if (isAxiosError(e) && e.response?.status === 409) {
        toast.error(t('Report updated. Check the range again.'))
        void preview.query.refetch()
        return
      }
      toast.error(t('Unable to submit export.'))
    },
  })
  const row = data?.rows[0]
  const up = view === 'upstream'
  const count = up
    ? (row?.upstream?.usage.rows ?? 0) + (row?.upstream?.usage.pending ?? 0)
    : row?.usage?.rows
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !submit.isPending) props.close()
      }}
      title={
        up ? t('Download upstream usage') : t('Export consumption details')
      }
      confirmText={t('Confirm export')}
      handleConfirm={() => submit.mutate()}
      isLoading={submit.isPending}
      disabled={
        preview.query.isFetching ||
        !data?.published ||
        !data.snapshot ||
        !count ||
        data.calendar.some((d) => d.restricted)
      }
      desc={<ScopeLabel view={view} scope={scope} />}
    >
      <ReportState result={preview} />
      {data && <CoverageNote data={data} summary />}
      {!!count && (
        <p>
          {up
            ? t('Reported records: {{rows}} · Pending: {{pending}}', {
                rows: row?.upstream?.usage.rows,
                pending: row?.upstream?.usage.pending,
              })
            : t('{{count}} matching records', { count })}
        </p>
      )}
      {data && !count && <p>{t('No records available for export')}</p>}
      <p className='text-sm'>
        {up
          ? t('Usage only. Customer data, charges and balances are excluded.')
          : t('The CSV includes all matching records across pages.')}
      </p>
    </ConfirmDialog>
  )
}
