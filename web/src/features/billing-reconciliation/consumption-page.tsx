import { Download01Icon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { UsagePeriodPicker } from '@/features/usage-analytics/period-picker'
import type { UsagePeriodKind } from '@/features/usage-analytics/types'
import { ROLE } from '@/lib/roles'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { UpstreamReport } from '../upstream-balances'
import {
  RefreshBalances,
  UpstreamFilter,
} from '../upstream-balances/upstream-actions'
import { ConsumptionReport } from './components/consumption-report'
import {
  ExportConfirmation,
  ScopeLabel,
  TodayUsageLogsLink,
} from './components/report-actions'
import { ReportFilter } from './components/report-filter'
import { Statement } from './components/statement'
import { UsageReport } from './components/usage-report'
import type { ReportScope, ReportView, ReportQuery } from './consumption'
import { ExportJobsDrawer } from './export-jobs-drawer'
import { reportPeriod } from './report-scope'
import {
  defaultStatementColumns,
  type StatementColumns,
} from './statement-columns'
import { useReport } from './use-report'

function DispatchPicker({ actor, view, scope, change }: PanelProps) {
  const { t } = useTranslation()
  const { data } = useReport(actor, view, {
    ...scope,
    dispatch: undefined,
    group: 'dispatch',
    page: 1,
    page_size: 1,
  })
  const counts = data?.dispatches
  if (!scope.dispatch && (!counts?.batch || !counts.regular)) {
    if (!counts?.batch) return null
    return (
      <span>
        {t('{{batches}} batches · {{requests}} requests', {
          batches: counts.batches,
          requests: counts.batch,
        })}
      </span>
    )
  }
  return (
    <div className='flex flex-wrap items-center gap-1'>
      {(['regular', 'batch'] as const).map((k) => {
        if (scope.dispatch && scope.dispatch !== k) return null
        return (
          <Button
            key={k}
            size='sm'
            variant={scope.dispatch ? 'secondary' : 'outline'}
            onClick={() =>
              change({ ...scope, dispatch: scope.dispatch ? undefined : k })
            }
          >
            {k === 'regular' ? t('Regular requests') : t('Batch requests')}{' '}
            {counts?.[k]} {scope.dispatch && '×'}
          </Button>
        )
      })}
      {scope.dispatch === 'batch' && counts?.batches != null && (
        <span>
          {t('{{batches}} batches · {{requests}} requests', {
            batches: counts.batches,
            requests: counts.batch,
          })}
        </span>
      )}
    </div>
  )
}

type PageProps = {
  view: ReportView
  usage?: boolean
  period: UsagePeriodKind
  date?: string
  customer?: number
  token?: number
  onChange: (period: UsagePeriodKind, date: string, view: ReportView) => void
}
export type PanelProps = {
  overview?: boolean
  rebuildActor?: number
  actor: number
  view: ReportView
  scope: ReportScope
  change: (s: ReportScope, label?: string) => void
  details: (s: ReportScope) => void
  download: (s: ReportScope) => void
}
export function ConsumptionPage(props: PageProps) {
  const actor = useAuthStore((s) => s.auth.user?.id)
  if (!actor) return null
  return (
    <Workspace
      key={JSON.stringify([
        actor,
        props.view,
        props.usage,
        props.customer,
        props.token,
      ])}
      {...props}
      actor={actor}
    />
  )
}
function Workspace(props: PageProps & { actor: number }) {
  const { actor, view, period, usage } = props
  const { t } = useTranslation()
  const { start, end, date } = reportPeriod(period, props.date)
  const [selection, setSelection] = useState<ReportScope>({
    start,
    end,
    user_id: props.customer,
    token_id: props.token || undefined,
  })
  const scope = { ...selection, start, end }
  const main = useRef<HTMLElement>(null)
  const [customerList, setCustomerList] = useState<{
    params: ReportQuery
    offset: number
  }>()
  const [name, setName] = useState('')
  const [detail, setDetail] = useState<ReportScope>()
  const [download, setDownload] = useState<ReportScope>()
  const [statementOptions, setStatementOptions] = useState<StatementColumns>()
  const [statementView, setStatementView] = useState<ReportView>()
  const [jobs, setJobs] = useState(false)
  const [job, setJob] = useState<string>()
  const up = view === 'upstream'
  const admin = view === 'admin'
  const titles = {
    self: usage ? t('My usage') : t('My billing'),
    admin: usage ? t('Customer usage') : t('Customer statements'),
    upstream: t('Upstream statements'),
  }
  const change = (next: ReportScope, label?: string) => {
    if (next.user_id !== scope.user_id) setName(label ?? '')
    if (admin && !usage && next.user_id && main.current) {
      main.current.scrollTop = 0
    }
    setSelection(next)
  }
  const overview =
    !scope.host && !scope.token_id && !scope.model && !(admin && scope.user_id)
  let exportLabel =
    admin && !scope.user_id && !overview
      ? t('Export all customer details')
      : t('Export details')
  if (view === 'self' || (admin && scope.user_id)) {
    exportLabel = t('Export customer statement')
  }
  if (up && !overview) {
    exportLabel =
      scope.host || scope.pending_only || scope.user_id
        ? t('Download upstream usage')
        : t('Download all upstream usage')
  }
  let description = t(
    'Review published consumption by billing date and export line items for the selected period.'
  )
  if (usage) {
    description = t(
      'Choose a usage metric to update the daily trend and ranking together.'
    )
  }
  if (up) description = ''
  const root = useAuthStore((s) => s.auth.user?.role === ROLE.SUPER_ADMIN)
  const panel: PanelProps = {
    rebuildActor: root && overview && view !== 'self' ? actor : undefined,
    overview,
    view,
    actor,
    scope,
    change,
    details: setDetail,
    download: setDownload,
  }
  const key = JSON.stringify(scope)
  const single = admin && scope.user_id
  return (
    <main
      ref={main}
      className={cn(
        'flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-4 md:p-6 [&>*]:shrink-0',
        overview &&
          'min-w-0 md:gap-4 md:px-7 md:pb-12 [&>*]:mx-auto [&>*]:w-full [&>*]:max-w-[1460px]'
      )}
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div>
          <h1 className='text-xl font-semibold tracking-tight md:text-2xl'>
            {titles[view]}{' '}
            {single && !usage && (
              <span className='text-muted-foreground text-base'>
                {name} #{single}
              </span>
            )}
          </h1>
          {overview && description && (
            <p className='text-muted-foreground mt-1 text-[13px]'>
              {description}
            </p>
          )}
        </div>
        {!usage && (
          <div
            className={
              overview
                ? 'flex flex-wrap items-center gap-2'
                : 'flex items-center gap-1'
            }
          >
            {!overview && (
              <Button onClick={() => setDownload(scope)}>{exportLabel}</Button>
            )}
            {(view === 'self' || (!!scope.user_id && view === 'admin')) && (
              <Button
                variant='outline'
                onClick={() => {
                  setStatementOptions({
                    ...defaultStatementColumns,
                    detail_columns: [],
                    summary_only: true,
                  })
                  setDownload(scope)
                }}
              >
                {t('Download summary only')}
              </Button>
            )}
            {up && overview && <RefreshBalances actor={actor} />}
            <Button
              variant={overview ? 'outline' : 'ghost'}
              size={overview ? 'lg' : 'default'}
              aria-label={t('Export history')}
              title={t('Export history')}
              onClick={() => {
                setJob(undefined)
                setJobs(true)
              }}
            >
              {overview ? t('Export history') : '•••'}
            </Button>
            {overview && (
              <Button size='lg' onClick={() => setDownload(scope)}>
                <HugeiconsIcon icon={Download01Icon} aria-hidden />
                {exportLabel}
              </Button>
            )}
          </div>
        )}
      </div>
      <div className='flex flex-wrap items-center gap-2'>
        <UsagePeriodPicker
          period={period}
          rolling={usage || period === 'last7' || period === 'last30'}
          date={date}
          onDateChange={(d) => props.onChange(period, d, view)}
          onPeriodChange={(p) => props.onChange(p, date, view)}
        />
        {admin && (
          <ReportFilter {...panel} group='customer' customerName={name} />
        )}
        {!up && <ReportFilter {...panel} group='model' />}
        {(view === 'self' || !!single) && (
          <ReportFilter {...panel} group='key' />
        )}
        {!!single && !usage && (
          <Button
            variant='secondary'
            size='sm'
            onClick={() => change({ start, end })}
          >
            {t('Back to customers')}
          </Button>
        )}
        {up && !!scope.user_id && (
          <span>
            {t('Customer')} #{scope.user_id}
          </span>
        )}
        {up && <UpstreamFilter {...panel} />}
        {(scope.host || scope.model || !!scope.token_id) && (
          <DispatchPicker {...panel} />
        )}
        {scope.pending_only && (
          <Button
            variant='secondary'
            onClick={() => change({ ...scope, pending_only: undefined })}
          >
            {t('Upstream receipts not returned')} ×
          </Button>
        )}
        {!overview && !up && !usage && (view === 'self' || !!single) && (
          <span className='text-muted-foreground inline-flex flex-wrap items-center gap-2 text-xs'>
            {t('Daily aggregation starts at 03:00 Beijing time the next day.')}
            {view === 'self' && <TodayUsageLogsLink />}
          </span>
        )}
      </div>
      {up && <UpstreamReport {...panel} date={date} />}
      {!up && usage && (
        <UsageReport key={JSON.stringify([period, start, end])} {...panel} />
      )}
      {!up && !usage && (
        <Statement
          key={key}
          {...panel}
          list={customerList}
          remember={(params) =>
            setCustomerList({ params, offset: main.current?.scrollTop ?? 0 })
          }
          restore={(offset) => {
            if (main.current) main.current.scrollTop = offset
            setCustomerList(undefined)
          }}
        />
      )}
      {!usage && detail && (
        <Dialog
          title={t('Consumption details')}
          description={<ScopeLabel view={view} scope={detail} />}
          open
          onOpenChange={(open) => {
            if (!open) setDetail(undefined)
          }}
          contentClassName='sm:max-w-6xl'
        >
          <ConsumptionReport
            actor={actor}
            view={view}
            scope={detail}
            onExport={(s) => {
              setDetail(undefined)
              setDownload(s)
            }}
          />
        </Dialog>
      )}
      {!usage && download && (
        <ExportConfirmation
          actor={actor}
          view={statementView ?? view}
          scope={download}
          options={statementOptions}
          close={() => {
            setDownload(undefined)
            setStatementOptions(undefined)
            setStatementView(undefined)
          }}
          created={(id) => {
            setDownload(undefined)
            setStatementOptions(undefined)
            setStatementView(undefined)
            setJob(id)
            setJobs(true)
          }}
        />
      )}
      {!usage && (
        <ExportJobsDrawer
          adminExports={view !== 'self'}
          open={jobs}
          onOpenChange={setJobs}
          focusedJobId={job}
          onReviewStatement={(previous) => {
            const report = previous.report
            const { statement, detail_columns } = previous.filters
            if (!report || (!statement && !detail_columns)) return
            setJobs(false)
            setStatementOptions(
              statement ?? {
                summary_columns: [],
                detail_columns: detail_columns ?? [],
              }
            )
            setStatementView(report.view)
            setDownload({
              start: previous.filters.start_timestamp,
              end: previous.filters.end_timestamp,
              user_id:
                report.view !== 'self'
                  ? previous.target_user_id || undefined
                  : undefined,
              app_id: report.statement_scope?.app_id,
              unnamed_key: report.statement_scope?.unnamed_key,
              model: report.model,
              dispatch: report.dispatch,
              token_id: report.token_id,
              token_name: report.token_name,
              channel_id: report.channel_id,
              address_id: report.address_id,
              provider: report.provider,
              host: report.host,
              pending_only: report.pending_only,
              protocol: report.protocol,
            })
          }}
        />
      )}
    </main>
  )
}
