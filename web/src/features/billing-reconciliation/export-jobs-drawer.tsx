import {
  skipToken,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { ReportCard } from '@/components/report-card'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleTrigger,
  CollapsibleContent,
} from '@/components/ui/collapsible'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { LOG_TYPES } from '@/features/usage-logs/constants'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestampToDate } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { BillingPagination } from './components/billing-pagination'
import { StatementDownloads } from './components/statement-downloads'
import {
  cancelExport,
  getExport,
  isExportJobActive,
  listSelfExports,
  requestExportDownload,
  startExportDownload,
  type CustomerExportArtifactFileDto,
  resubmitExport,
  type CustomerExportJobView,
} from './export-api'
import { billingModeLabel, formatInteger } from './lib'
import { reportDay } from './report-scope'

type ExportJobsDrawerProps = {
  adminExports?: boolean
  open: boolean
  onOpenChange: (open: boolean) => void
  focusedJobId?: string
  onReviewStatement?: (job: CustomerExportJobView) => void
}

/**
 * 导出记录抽屉：列出当前登录用户发起的导出任务。只轮询任务小表；
 * 进行中的任务每 5 秒刷新，全部终态后停止轮询。
 */
export function ExportJobsDrawer(props: ExportJobsDrawerProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const actor = useAuthStore((state) => state.auth.user?.id)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [activeJobId, setActiveJobId] = useState<string>()
  const [busyJobId, setBusyJobId] = useState<string>()
  const focus = props.open ? props.focusedJobId : undefined
  const [lastFocus, setLastFocus] = useState<string>()
  if (focus !== lastFocus) {
    setLastFocus(focus)
    setActiveJobId(focus)
    setPage(1)
  }
  const focusedQuery = useQuery({
    queryKey: ['customer-export-job', actor, props.adminExports, activeJobId],
    queryFn: activeJobId
      ? () => getExport(activeJobId, props.adminExports)
      : skipToken,
    enabled: props.open && !!activeJobId,
    refetchInterval: (query) =>
      props.open && query.state.data && isExportJobActive(query.state.data)
        ? 5_000
        : false,
  })
  const jobsQuery = useQuery({
    queryKey: [
      'customer-export-jobs',
      actor,
      props.adminExports,
      page,
      pageSize,
    ],
    queryFn: async () => {
      const jobs = await listSelfExports(page, pageSize, props.adminExports)
      return jobs
    },
    enabled: props.open,
    refetchInterval: (query) => {
      const jobs = query.state.data?.items ?? []
      if (!props.open || !jobs.some(isExportJobActive)) return false
      return 5_000
    },
  })

  const jobs = jobsQuery.data?.items ?? []

  const handleCancel = async (job: CustomerExportJobView) => {
    setBusyJobId(job.job_id)
    try {
      await cancelExport(job.job_id, props.adminExports)
      toast.success(t('Export cancellation requested.'))
      await queryClient.invalidateQueries({
        queryKey: ['customer-export-jobs'],
      })
      await queryClient.invalidateQueries({
        queryKey: [
          'customer-export-job',
          actor,
          props.adminExports,
          job.job_id,
        ],
      })
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t('Unable to cancel export.')
      )
    } finally {
      setBusyJobId(undefined)
    }
  }

  const handleResubmit = async (job: CustomerExportJobView) => {
    if (job.filters.statement || job.filters.detail_columns) {
      props.onReviewStatement?.(job)
      return
    }
    setBusyJobId(job.job_id)
    try {
      const submitted = await resubmitExport(job, props.adminExports)
      queryClient.setQueryData(
        ['customer-export-job', actor, props.adminExports, submitted.job_id],
        submitted
      )
      setActiveJobId(submitted.job_id)
      setPage(1)
      toast.success(t('Export submitted. Track it in export jobs.'))
      await queryClient.invalidateQueries({
        queryKey: ['customer-export-jobs'],
      })
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t('Unable to submit export.')
      )
    } finally {
      setBusyJobId(undefined)
    }
  }

  return (
    <Sheet
      open={props.open}
      onOpenChange={(open) => {
        if (!open) {
          setActiveJobId(undefined)
          setPage(1)
        }
        props.onOpenChange(open)
      }}
    >
      <SheetContent
        side='right'
        className='flex w-full flex-col gap-0 sm:max-w-md'
      >
        <SheetHeader>
          <SheetTitle>{t('Export jobs')}</SheetTitle>
          <SheetDescription>
            {t(
              'Jobs you submitted. Files stay downloadable until they expire.'
            )}
          </SheetDescription>
        </SheetHeader>
        <div className='flex-1 space-y-3 overflow-y-auto px-4 pb-6'>
          {activeJobId && focusedQuery.isError && (
            <ErrorState
              title={t('Unable to load export jobs.')}
              onRetry={() => void focusedQuery.refetch()}
            />
          )}
          {activeJobId && focusedQuery.data && (
            <section className='space-y-2' aria-live='polite'>
              <h2 className='text-sm font-medium'>{t('Current export')}</h2>
              <ExportJobCard
                adminExports={props.adminExports}
                job={focusedQuery.data}
                busy={!!busyJobId}
                onCancel={() => handleCancel(focusedQuery.data)}
                onResubmit={() => handleResubmit(focusedQuery.data)}
                reviewStatement={!!props.onReviewStatement}
              />
            </section>
          )}
          {jobsQuery.isPending && <LoadingState />}
          {jobsQuery.isError && (
            <ErrorState
              title={t('Unable to load export jobs.')}
              onRetry={() => void jobsQuery.refetch()}
            />
          )}
          {!jobsQuery.isPending &&
            !jobsQuery.isError &&
            jobs.length === 0 &&
            !focusedQuery.data && (
              <p className='text-muted-foreground py-10 text-center text-sm'>
                {t('No export jobs yet.')}
              </p>
            )}
          {props.open &&
            jobs
              .filter((job) => job.job_id !== focusedQuery.data?.job_id)
              .map((job) => (
                <ExportJobCard
                  adminExports={props.adminExports}
                  key={job.job_id}
                  job={job}
                  busy={!!busyJobId}
                  onCancel={() => handleCancel(job)}
                  onResubmit={() => handleResubmit(job)}
                  reviewStatement={!!props.onReviewStatement}
                />
              ))}
        </div>
        <div className='p-4'>
          <BillingPagination
            label={t('Export job pages')}
            page={page}
            pageSize={pageSize}
            total={jobsQuery.data?.total ?? 0}
            disabled={jobsQuery.isFetching}
            onChange={(p, size) => {
              setPage(p)
              setPageSize(size)
            }}
          />
        </div>
      </SheetContent>
    </Sheet>
  )
}

function exportStatusVariant(status: CustomerExportJobView['status']) {
  if (status === 'succeeded') return 'secondary' as const
  if (status === 'failed') return 'destructive' as const
  return 'outline' as const
}

function exportStatusLabel(
  job: CustomerExportJobView,
  translate: (key: string) => string
) {
  if (isExportJobActive(job) && job.cancel_requested) {
    return translate('Cancelling')
  }
  switch (job.status) {
    case 'queued':
    case 'running':
      if (job.progress.waiting_for_resources) {
        return translate('Waiting for resources')
      }
      if (job.status === 'queued') {
        return translate('Queued')
      }
      return translate('Generating')
    case 'succeeded':
      return translate('Ready to download')
    case 'failed':
      return translate('Failed')
    case 'cancelled':
      return translate('Cancelled')
    case 'expired':
      return translate('Expired')
    case 'cancelling':
      return translate('Cancelling')
    default:
      return job.status
  }
}

function ExportJobCard(props: {
  adminExports?: boolean
  job: CustomerExportJobView
  onCancel: () => void
  onResubmit: () => void
  busy: boolean
  reviewStatement: boolean
}) {
  const { t, i18n } = useTranslation()
  const { job } = props
  const { status } = job
  const usageRecords = job.job_type === 'usage_logs'
  const statement = job.filters.statement
  const hasExportColumns =
    statement != null || job.filters.detail_columns != null
  const report = job.report
  const upstream = report?.view === 'upstream'
  let title = usageRecords ? t('Usage records') : t('Consumption details')
  if (upstream) title = t('Upstream usage')
  if (statement) {
    title = statement.summary_only
      ? t('Download statement summary')
      : t('Export customer statement')
  }
  let audience = job.target_user_id
    ? t('Customer #{{id}}', { id: job.target_user_id })
    : t('All customers')
  if (upstream) {
    audience = [
      report.host || t('All authorized upstreams'),
      job.target_user_id ? audience : '',
    ]
      .filter(Boolean)
      .join(' · ')
  }
  const statusLabel = exportStatusLabel(job, t)
  const files = job.artifact?.files
  const cancelling = status === 'cancelling' || job.cancel_requested
  const dateFormat = new Intl.DateTimeFormat(toIntlLocale(i18n.language), {
    dateStyle: 'medium',
    timeStyle: 'short',
    timeZone: job.filters.timezone,
  })
  return (
    <ReportCard role='article' className='block' aria-label={audience}>
      <div className='flex items-center justify-between gap-2'>
        <h3 className='text-sm font-medium'>{title}</h3>
        <Badge variant={exportStatusVariant(status)} className='shrink-0'>
          {statusLabel}
        </Badge>
      </div>
      <div className='text-muted-foreground mt-1 space-y-0.5 text-xs'>
        <p className='font-medium'>{audience}</p>
        {report && (
          <p className='break-all'>
            {[
              report.model,
              report.provider,
              report.token_id &&
                `${report.token_name || 'API Key'} #${report.token_id}`,
              report.channel_id && `${t('Channel')} #${report.channel_id}`,
              report.address_id && `${t('Address')} #${report.address_id}`,
              report.dispatch &&
                (report.dispatch === 'batch'
                  ? t('Batch requests')
                  : t('Regular requests')),
              report.pending_only && t('Upstream receipts not returned'),
            ]
              .filter(Boolean)
              .join(' · ')}
          </p>
        )}
        <p>
          {dateFormat.format(job.filters.start_timestamp * 1000)} ~{' '}
          {dateFormat.format((job.filters.end_timestamp - 1) * 1000)} ·{' '}
          {job.filters.timezone}
        </p>
        <p>
          {t('Created {{time}}', {
            time: formatTimestampToDate(job.created_at),
          })}
        </p>
        {report?.statement_scope && (
          <details>
            <summary className='cursor-pointer'>
              {t('Included dates: {{count}}', {
                count: report.statement_scope.calendar.filter(
                  (day) => day.status === 'published'
                ).length,
              })}
            </summary>
            <ul>
              {report.statement_scope.calendar.map((day) => {
                let label = t('Not started')
                if (day.status === 'published') {
                  label = day.gap
                    ? t(
                        'Published coverage has gaps. Only available records are included.'
                      )
                    : t('Published')
                } else if (day.failed) {
                  label = t('Failed')
                } else if (day.status === 'building') {
                  label = t('Calculating')
                }
                return (
                  <li key={day.day}>
                    {reportDay(day.day)} · {label}
                    {day.status === 'published' &&
                      !day.gap &&
                      !day.source_complete && (
                        <> · {t('Source coverage is unconfirmed')}</>
                      )}
                  </li>
                )
              })}
            </ul>
          </details>
        )}
        <ExportScope job={job} />{' '}
        {!usageRecords && isExportJobActive(job) && job.progress.files > 0 ? (
          <p>
            {t('{{rows}} exported rows · {{parts}} CSV files', {
              rows: formatInteger(job.progress.written),
              parts: formatInteger(job.progress.files),
            })}
            {job.progress.last_committed_at
              ? ` · ${t('Last updated')} ${formatTimestampToDate(job.progress.last_committed_at)}`
              : ''}
          </p>
        ) : (
          (job.status === 'running' || job.status === 'cancelling') && (
            <p>
              {t('Scanned {{scanned}} records · {{matched}} matched', {
                scanned: formatInteger(job.progress.scanned),
                matched: formatInteger(job.progress.matched),
              })}
            </p>
          )
        )}
        {job.filters.request_id && job.artifact?.request_net_amount && (
          <p>
            {t('Net amount')} {job.artifact.request_net_amount}{' '}
            {job.filters.currency}
          </p>
        )}{' '}
        {status === 'succeeded' && job.artifact && !!files?.length && (
          <p>
            {t('Historical export generated {{time}} · {{count}} records', {
              time: formatTimestampToDate(job.artifact.generated_at),
              count: formatInteger(job.artifact.line_count),
            })}
          </p>
        )}
        {status === 'succeeded' && !files?.length && (
          <p>{t('No records matched this export scope.')}</p>
        )}{' '}
        {status === 'failed' && (
          <p>{t(exportFailureMessage(job.error_code))}</p>
        )}
      </div>
      <div className='mt-2 flex justify-end gap-2 empty:hidden'>
        {isExportJobActive(job) && (
          <Button
            variant='outline'
            size='sm'
            disabled={cancelling || props.busy}
            onClick={props.onCancel}
          >
            {cancelling ? t('Cancelling') : t('Cancel')}
          </Button>
        )}
        {(usageRecords || (hasExportColumns && props.reviewStatement)) &&
          (status === 'failed' || status === 'expired') && (
            <Button
              size='sm'
              variant='outline'
              disabled={props.busy}
              onClick={props.onResubmit}
            >
              {hasExportColumns
                ? t('Review and export again')
                : t('Regenerate with original filters')}
            </Button>
          )}
      </div>
      {status === 'succeeded' &&
        !!files?.length &&
        (statement ? (
          <StatementDownloads
            adminExports={props.adminExports}
            job={job}
            onReview={props.reviewStatement ? props.onResubmit : undefined}
          />
        ) : (
          <ExportFiles
            adminExports={props.adminExports}
            jobId={job.job_id}
            files={files}
          />
        ))}
    </ReportCard>
  )
}

function exportFailureMessage(code?: string): string {
  switch (code) {
    case 'format_changed':
      return 'Export format changed. Generate a new file using the current format.'
    case 'report_changed':
      return 'The report changed while exporting. Review the scope and export again.'
    case 'budget_exceeded':
      return 'Export exceeded the processing limit. Try a smaller scope.'
    case 'queue_timeout':
      return 'Queue wait budget exceeded.'
    case 'storage_unavailable':
      return 'Export storage is unavailable. Contact an administrator before retrying.'
    case 'authorization_or_lease':
      return 'Export access or execution expired. Check your permissions before retrying.'
    default:
      return 'Export failed. You can submit it again later.'
  }
}

function ExportScope({ job }: { job: CustomerExportJobView }) {
  const { t } = useTranslation()
  const f = job.filters
  const fields = [
    [t('Username'), f.username],
    [t('Channel ID'), f.channel_id],
    [t('API Key'), f.token_name],
    [t('Model'), f.model_name],
    [
      t('Billing Mode'),
      f.billing_mode ? t(billingModeLabel(f.billing_mode)) : undefined,
    ],
    [t('Group'), f.group],
    [t('Request ID'), f.request_id],
    [t('Upstream Request ID'), f.upstream_request_id],
    [
      t('Log Types'),
      f.log_types
        ?.map((type) =>
          t(LOG_TYPES.find((item) => item.value === type)?.label ?? 'Unknown')
        )
        .join(', '),
    ],
    [t('Language'), f.language],
    [t('Currency'), job.report?.view === 'upstream' ? undefined : f.currency],
  ].filter(([, value]) => value != null && value !== '')
  return (
    <Collapsible>
      <CollapsibleTrigger
        render={<Button variant='ghost' size='sm' className='group' />}
      >
        {t('Export scope')}
      </CollapsibleTrigger>
      <CollapsibleContent>
        {f.token_id != null && (
          <p>{t('API Key ID: {{id}}', { id: f.token_id })}</p>
        )}
        <dl className='space-y-1 break-all'>
          {fields.map(([label, value]) => (
            <div key={label}>
              <dt className='inline'>{label}: </dt>
              <dd className='inline'>{value}</dd>
            </div>
          ))}
        </dl>
      </CollapsibleContent>
    </Collapsible>
  )
}

function ExportFiles(props: {
  adminExports?: boolean
  jobId: string
  files: CustomerExportArtifactFileDto[]
}) {
  const { t } = useTranslation()
  const download = useMutation({
    meta: { errorToast: false },
    mutationFn: async (part: number) => {
      const { files } = await requestExportDownload(
        props.jobId,
        props.adminExports,
        part
      )
      startExportDownload(files[0])
    },
  })
  return (
    <div className='mt-2 space-y-2' aria-live='polite'>
      {props.files.map((file, index) => {
        const label =
          props.files.length === 1
            ? t('Download')
            : t('Download {{file}}', { file: file.file_name })
        return (
          <div key={file.file_name}>
            <Button
              variant={props.files.length === 1 ? 'default' : 'outline'}
              size='sm'
              disabled={download.isPending}
              onClick={() => download.mutate(index)}
            >
              {download.isPending && download.variables === index
                ? t('Loading...')
                : label}
            </Button>
            <p className='text-muted-foreground text-xs'>
              {t('{{count}} records · {{bytes}} bytes', {
                count: formatInteger(file.line_count),
                bytes: formatInteger(file.size_bytes),
              })}
            </p>
          </div>
        )
      })}
      {download.isError && (
        <p className='text-destructive text-sm' role='alert'>
          {t('Unable to download export.')}
        </p>
      )}
    </div>
  )
}
