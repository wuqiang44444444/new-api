import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

import type { ReportPage, ReportQuery, ReportView } from '../consumption'
import { pendingSettlements } from '../measures'
import { daySeconds, periodLabel, reportDay } from '../report-scope'
import type { useReport } from '../use-report'
import { BillingPagination } from './billing-pagination'
import { RebuildDay } from './rebuild-day'

export function ReportState({
  result,
  title,
}: {
  title?: string
  result: ReturnType<typeof useReport>
}) {
  const { t } = useTranslation()
  if (result.query.isError) {
    return (
      <ErrorState
        title={title ?? t('Unable to load consumption')}
        description={result.errorDescription}
        onRetry={() => result.query.refetch()}
      />
    )
  }
  if (!result.data) return <LoadingState />
  return null
}
export function SummaryValue(props: {
  label: string
  value: string
  primary?: boolean
}) {
  return (
    <span className='inline-flex items-baseline gap-1 whitespace-nowrap tabular-nums'>
      {props.label}{' '}
      <strong
        className={
          props.primary
            ? 'text-foreground text-lg font-semibold'
            : 'text-foreground font-medium'
        }
      >
        {props.value}
      </strong>
    </span>
  )
}

function CoverageDates(props: {
  onRebuild?: (date: string) => void
  overview: boolean
  complete?: boolean
  incomplete?: boolean
  open?: boolean
  label: React.ReactNode
  days: ReportPage['calendar']
  status: (day: ReportPage['calendar'][number]) => string
}) {
  const { t } = useTranslation()
  return (
    <details
      className={cn(
        props.overview && 'group/coverage w-fit max-w-full',
        !props.overview &&
          props.incomplete &&
          'text-amber-700 dark:text-amber-400'
      )}
      open={props.open}
    >
      {props.overview ? (
        <summary className='flex cursor-pointer list-none items-center gap-1.5 leading-5'>
          <span
            aria-hidden
            className={cn(
              'bg-muted-foreground size-2 shrink-0 rounded-full',
              props.complete && 'bg-primary',
              props.incomplete && 'bg-warning'
            )}
          />
          <span>{props.label}</span>
          <span aria-hidden className='group-open/coverage:rotate-180'>
            ⌄
          </span>
        </summary>
      ) : (
        <summary className='cursor-pointer'>{props.label}</summary>
      )}
      <div className={props.overview ? 'flex flex-wrap gap-1 pt-2' : undefined}>
        {props.days.map((day) =>
          props.onRebuild ? (
            <button
              key={day.day}
              type='button'
              className='bg-muted hover:bg-accent hover:text-accent-foreground focus-visible:ring-ring cursor-pointer rounded px-2 py-1 whitespace-nowrap focus-visible:ring-2'
              title={t('Rebuild daily reports')}
              onClick={() => props.onRebuild?.(reportDay(day.day))}
            >
              {reportDay(day.day)} · {props.status(day)}
            </button>
          ) : (
            <div
              key={day.day}
              className={
                props.overview
                  ? 'bg-muted rounded px-2 py-1 whitespace-nowrap'
                  : undefined
              }
            >
              {reportDay(day.day)} · {props.status(day)}
            </div>
          )
        )}
      </div>
    </details>
  )
}

export function CoverageNote({
  overview = false,
  rebuildActor,
  data,
  view,
  summary = false,
  showRange = false,
  children,
}: {
  data: ReportPage
  view: ReportView
  rebuildActor?: number
  overview?: boolean
  summary?: boolean
  showRange?: boolean
  children?: React.ReactNode
}) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<string>()
  const rebuilds =
    overview && rebuildActor
      ? data.calendar.filter(
          (day) => day.rebuild_status && day.rebuild_status !== 'published'
        )
      : []
  if (!data.calendar.length) {
    return <p role='status'>{t('Waiting for calculation')}</p>
  }
  const valid = data.calendar.filter(
    (d) => d.status === 'published' && !d.restricted
  )
  const status = (d: ReportPage['calendar'][number]) => {
    if (d.failed) return t('Waiting to retry')
    if (d.status === 'building') return t('Calculating')
    if (d.status === 'not_started') {
      if (d.source_gap) return t('Waiting for calculation')
      return d.gap ? t('Not started') : t('Queued')
    }
    return d.source_gap && !d.restricted
      ? t('Known subtotal')
      : t('Incomplete coverage')
  }
  // The server already excludes dates not yet due. Historical days can be
  // queued behind yesterday's report without any missing source records.
  const hasGap = (d: ReportPage['calendar'][number]) =>
    d.failed || d.gap || d.source_gap || d.restricted
  const gaps = data.calendar.filter((d) => hasGap(d) && !rebuilds.includes(d))
  const waiting = data.calendar.filter(
    (d) => d.status !== 'published' && !hasGap(d) && !rebuilds.includes(d)
  )
  const last = valid.at(-1)
  let coverage = ''
  if (last) {
    const date = reportDay(last.day)
    coverage =
      showRange || overview
        ? `${periodLabel({ start: valid[0].day, end: last.day + daySeconds })} · ${t('Beijing time')}`
        : t('Data through {{date}} (Beijing time)', { date })
    if (valid.length < data.calendar.length) {
      coverage =
        valid.length === 1
          ? t('Only {{date}} included (Beijing time)', { date })
          : t('{{days}} days included through {{date}} (Beijing time)', {
              days: valid.length,
              date,
            })
    }
  }
  let pending = 0
  if (view !== 'upstream') {
    pending = summary
      ? pendingSettlements(data)
      : data.calendar.reduce((a, d) => a + (d.unassigned ?? 0), 0)
  }
  const months = [
    ...new Set(
      gaps.filter((d) => d.source_gap).map((d) => reportDay(d.day).slice(0, 7))
    ),
  ]
  return (
    <div className='text-muted-foreground space-y-1 text-xs' role='status'>
      <div
        className={
          children
            ? 'flex flex-wrap items-baseline gap-x-3 gap-y-1 text-sm'
            : 'space-y-1'
        }
      >
        {overview && coverage ? (
          <CoverageDates
            overview
            onRebuild={rebuildActor ? setSelected : undefined}
            complete={
              !gaps.length && !waiting.length && !rebuilds.length && !pending
            }
            days={valid}
            status={(d) => (hasGap(d) ? status(d) : t('Published'))}
            label={
              <>
                {t('Published')} {valid.length} / {data.calendar.length}{' '}
                {t('Days')} · {coverage}
              </>
            }
          />
        ) : (
          coverage && <span>{coverage}</span>
        )}
        {children}
        {waiting.length > 0 && (
          <CoverageDates
            overview={overview}
            open={!valid.length && waiting.length === 1}
            days={waiting}
            status={status}
            label={
              waiting.length === 1
                ? t('1 day awaiting aggregation')
                : t('{{days}} days awaiting aggregation', {
                    days: waiting.length,
                  })
            }
          />
        )}
      </div>
      {rebuilds.length > 0 && (
        <div className='flex flex-wrap gap-1 pt-1'>
          {rebuilds.map((day) =>
            day.rebuild_status === 'failed' ? (
              <button
                type='button'
                key={day.day}
                className='bg-muted text-destructive hover:bg-accent cursor-pointer rounded px-2 py-1'
                onClick={() => setSelected(reportDay(day.day))}
              >
                {reportDay(day.day)} ·{' '}
                {day.rebuild_failure === 'coverage'
                  ? t('Rebuild failed due to incomplete records. Retry')
                  : t('Rebuild failed. Retry')}
              </button>
            ) : (
              <span
                key={day.day}
                className='bg-muted rounded px-2 py-1 whitespace-nowrap'
              >
                {reportDay(day.day)} ·{' '}
                {day.rebuild_status === 'queued'
                  ? t('Rebuild queued')
                  : t('Rebuilding')}
              </span>
            )
          )}
        </div>
      )}
      {overview && rebuildActor && selected && (
        <RebuildDay
          actor={rebuildActor}
          date={selected}
          close={() => setSelected(undefined)}
        />
      )}
      {months.length > 0 && (
        <p>
          {t(
            'Incomplete source records for {{months}}. The exact days affected are unknown.',
            { months: months.join(', ') }
          )}
        </p>
      )}
      {gaps.length > 0 && (
        <CoverageDates
          overview={overview}
          incomplete
          open={!valid.length && (!overview || gaps.length === 1)}
          days={gaps}
          status={status}
          label={
            <>
              {t('Incomplete coverage')} · {gaps.length} {t('Days')} ·{' '}
              {t('Only available records are included.')}
            </>
          }
        />
      )}
      {data.rows.length === 0 &&
        valid.some((day) => !day.gap && !day.source_complete) && (
          <p>
            {t(
              'No records were found in the available sources. Coverage is unconfirmed.'
            )}
          </p>
        )}
      {pending > 0 && (
        <p>{t('Awaiting billing results: {{count}}', { count: pending })}</p>
      )}
    </div>
  )
}
export function PageBar(props: {
  params: ReportQuery
  data: ReportPage
  onPage: (p: ReportQuery) => void
}) {
  const { params, data } = props
  const { t } = useTranslation()
  if (!data.more && params.page === 1) return null
  return (
    <BillingPagination
      label={t('Consumption details')}
      page={params.page}
      pageSize={params.page_size}
      total={(params.page - 1) * params.page_size + data.rows.length}
      onChange={(page, page_size) =>
        props.onPage({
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
        onRequest: () =>
          props.onPage({ ...params, page: 1, version: undefined }),
      }}
    />
  )
}
export function GroupSwitch(props: {
  labels: Record<string, string>
  value: string
  change: (v: string) => void
}) {
  return (
    <div className='bg-muted flex flex-wrap gap-0.5 rounded-xl p-1'>
      {Object.entries(props.labels).map(([k, label]) => (
        <Button
          size='sm'
          key={k}
          aria-pressed={props.value === k}
          variant={props.value === k ? 'outline' : 'ghost'}
          onClick={() => props.change(k)}
        >
          {label}
        </Button>
      ))}
    </div>
  )
}
