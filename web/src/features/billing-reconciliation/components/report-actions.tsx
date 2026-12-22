import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { isAxiosError } from 'axios'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { shanghaiToday } from '@/features/usage-analytics/utils'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  submitConsumption,
  type ReportScope,
  type ReportView,
} from '../consumption'
import {
  daySeconds,
  periodLabel,
  reportDay,
  reportPeriod,
} from '../report-scope'
import {
  defaultStatementColumns,
  type StatementColumns,
} from '../statement-columns'
import { useReport } from '../use-report'
import { ReportState, CoverageNote } from './report-controls'
import { StatementColumnPicker } from './statement-column-picker'

export function TodayUsageLogsLink() {
  const { t } = useTranslation()
  const { start, end } = reportPeriod('day', shanghaiToday())
  return (
    <Link
      className='text-primary'
      to='/usage-logs/$section'
      params={{ section: 'common' }}
      search={{
        scope: 'self',
        startTime: start * 1000,
        endTime: (end - 1) * 1000,
      }}
    >
      {t("Today's usage logs")} ↗
    </Link>
  )
}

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
  if (s.pending_only) labels.push(t('Upstream receipts not returned'))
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
  options?: StatementColumns
  close: () => void
  created: (id: string) => void
}) {
  const { scope, view } = props
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const statement = view === 'self' || (view === 'admin' && !!scope.user_id)
  const up = view === 'upstream'
  let columnVariant: 'statement' | 'upstream' | 'all-customers' =
    'all-customers'
  if (up) columnVariant = 'upstream'
  if (statement) columnVariant = 'statement'
  const [columns, setColumns] = useState(
    props.options ??
      (up
        ? { ...defaultStatementColumns, detail_columns: ['request_type'] }
        : defaultStatementColumns)
  )
  const preview = useReport(props.actor, view, {
    ...scope,
    group: 'total',
    page: 1,
    page_size: 25,
  })
  const data = preview.data
  const publishedDays =
    data?.calendar.filter((day) => day.status === 'published') ?? []
  const partial =
    publishedDays.length < (scope.end - scope.start) / daySeconds ||
    !!data?.calendar.some((day) => day.gap)
  let confirmText = t('Confirm export')
  if (statement && partial && publishedDays.length) {
    confirmText =
      publishedDays.length === 1
        ? t('Export {{date}}', { date: reportDay(publishedDays[0].day) })
        : t('Export {{count}} published days', { count: publishedDays.length })
  }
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
        i18n.language,
        statement
          ? { ...columns, coverage: partial ? 'published' : 'complete' }
          : { detail_columns: columns.detail_columns }
      ),
    onSuccess: (id) => {
      void client.invalidateQueries({ queryKey: ['customer-export-jobs'] })
      props.created(id)
    },
    onError: (e) => {
      if (isAxiosError<{ code?: string }>(e) && e.response?.status === 409) {
        if (e.response.data?.code === 'export_user_busy') {
          toast.error(
            t(
              'You already have an active export job. Wait for it to finish or cancel it.'
            )
          )
          return
        }
        toast.error(t('Report updated. Check the range again.'))
        void preview.query.refetch()
        return
      }
      toast.error(t('Unable to submit export.'))
    },
  })
  const row = data?.rows[0]
  const reported = row?.upstream?.usage.rows ?? 0
  const pending = row?.upstream?.usage.pending ?? 0
  let title = t('Export consumption details')
  let note = t('The CSV includes all matching records across pages.')
  if (up) {
    title = t('Download upstream usage')
    note = pending
      ? t(
          'Exports include reported upstream usage and pending receipts. Dates use Beijing time.'
        )
      : t('Exports include reported upstream usage. Dates use Beijing time.')
  } else if (statement && columns.summary_only) {
    title = t('Download statement summary')
    note = ''
  } else if (statement) {
    title = t('Export customer statement')
    note = t('Details are gzip CSV files.')
  }
  const count = up ? reported + pending : row?.usage?.rows
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !submit.isPending) props.close()
      }}
      title={title}
      confirmText={confirmText}
      handleConfirm={() => submit.mutate()}
      isLoading={submit.isPending}
      disabled={
        preview.query.isFetching ||
        preview.query.isError ||
        !data?.published ||
        !data.snapshot ||
        (!statement && !count) ||
        data.calendar.some((d) => d.restricted)
      }
      desc={<ScopeLabel view={view} scope={scope} />}
    >
      <ReportState result={preview} />
      {data && <CoverageNote data={data} view={view} summary />}
      {data && (
        <StatementColumnPicker
          value={columns}
          onChange={setColumns}
          variant={columnVariant}
        />
      )}
      {up && !!count && (
        <p>
          {t('Reported records')}
          {' · '}
          {formatNumber(reported, locale)}
        </p>
      )}
      {up && pending > 0 && (
        <p>
          {t('Upstream receipts not returned: {{count}}', {
            count: formatNumber(pending, locale),
          })}
        </p>
      )}
      {!up && count != null && (
        <p>
          {t('Statement line items')}
          {' · '}
          {formatNumber(count, locale)}
        </p>
      )}
      {data && !count && !statement && (
        <p>{t('No records available for export')}</p>
      )}
      {!up && (
        <p className='text-sm'>
          {t(
            'If the before-discount amount was not recorded, the recorded consumption amount is shown in its place.'
          )}
        </p>
      )}
      {note && <p className='text-sm'>{note}</p>}
    </ConfirmDialog>
  )
}
