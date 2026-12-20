import { isAxiosError } from 'axios'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { ReportQuery, ReportRow, ReportScope } from '../consumption'
import type { PanelProps } from '../consumption-page'
import {
  growth,
  primaryKeys,
  measure,
  meterLabels,
  arrow,
  incomplete,
  isMediaDirection,
} from '../measures'
import { narrowScope, daySeconds, reportDay } from '../report-scope'
import { useReport } from '../use-report'
import { MeterCell } from './consumption-cells'
import { BillingLabels, PrimaryUsage } from './primary-usage'
import { ScopeLabel } from './report-actions'
import { PageBar, ReportState, GroupSwitch } from './report-controls'
import { ReportGrid, type ReportColumn } from './report-grid'
import { OverviewPanel, ReportShare } from './report-overview'

export function UsageRanking(
  props: PanelProps & {
    metric: string
    compare: boolean
    total?: number
    reload: () => void
    snapshot?: string
    day?: number
    clearDay: () => void
  }
) {
  const { view, scope, actor, day, metric, compare } = props
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.language)
  const fmt = new Intl.NumberFormat(locale, { maximumFractionDigits: 20 })
  const admin = view === 'admin'
  const overview = props.overview
  const dims: Record<string, string> = {}
  if (admin && !scope.user_id) {
    dims.customer = overview ? t('By customer') : t('Customers')
  }
  if (!scope.model) dims.model = overview ? t('By model') : t('Model')
  if ((!admin || !Object.keys(dims).length) && !scope.token_id) {
    dims.key = overview ? t('By API key') : 'API Key'
  }
  const [group, setGroup] = useState(
    Object.keys(dims)[0] as ReportQuery['group']
  )
  const [page, setPage] = useState<
    Pick<ReportQuery, 'page' | 'page_size' | 'version'>
  >({ page: 1, page_size: 10 })
  const [sort, setSort] = useState<{ order?: 'delta'; asc: boolean }>({
    asc: false,
  })
  const [inspect, setInspect] = useState<{
    scope: ReportScope
    row: ReportRow
  }>()
  const current = day ? { ...scope, start: day, end: day + daySeconds } : scope
  const range = compare
    ? {
        ...scope,
        start: scope.start - (scope.end - scope.start),
        compare_from: scope.start,
      }
    : current
  const params = { ...range, group, metric, ...page, ...sort }
  const result = useReport(actor, view, params, undefined, !!group)
  const detail = useReport(
    actor,
    view,
    { ...(inspect?.scope ?? scope), group: 'total', page: 1, page_size: 25 },
    undefined,
    !!inspect && metric === 'calls'
  )
  if (
    params.page > 1 &&
    isAxiosError(result.query.error) &&
    result.query.error.response?.status === 409
  ) {
    setPage({ page: 1, page_size: page.page_size })
  }
  const data = result.data
  const row = detail.data?.rows[0]
  const selectedValue = measure(inspect?.row, metric)
  const labels = meterLabels(t, false)
  const label = labels[metric]
  const header = (name: string, order?: 'delta') => (
    <Button
      size='sm'
      variant='ghost'
      onClick={() => {
        setPage({ page: 1, page_size: page.page_size })
        setSort({ order, asc: sort.order === order ? !sort.asc : false })
      }}
    >
      {name} {arrow(sort.order === order, !sort.asc)}
    </Button>
  )
  const target = (r: ReportRow, s = scope) => narrowScope(view, s, group, r)
  let shareHeader =
    metric === 'calls' ? t('Call share') : t('Share of recorded usage')
  if (overview) shareHeader = t('Share of usage')
  const columnNames: Record<string, string> = {
    customer: t('Customer'),
    model: t('Model'),
    key: 'API Key',
  }
  const cols: ReportColumn<ReportRow>[] = [
    {
      id: 'name',
      header: overview ? columnNames[group] : dims[group],
      cell: (r) => {
        let name = r.model
        if (group === 'customer') name = `${r.customer ?? ''} #${r.user_id}`
        if (group === 'key') {
          name = `${r.token_name || 'API Key'} #${r.token_id ?? '—'}`
        }
        const next = target(r)
        const link =
          next && (admin ? group !== 'key' : Object.keys(dims).length > 1) ? (
            <Button
              variant='link'
              className={cn(
                'h-auto max-w-full px-0 text-start wrap-anywhere whitespace-normal',
                overview && 'text-foreground'
              )}
              onClick={() => props.change(next, r.customer)}
            >
              {overview ? <strong>{name}</strong> : name}
            </Button>
          ) : (
            name
          )
        return (
          <>
            {link}
            {group === 'model' && <BillingLabels row={r} />}
          </>
        )
      },
    },
    {
      id: 'metric',
      header: header(label),
      cell: (r) => {
        const value = measure(r, metric)
        return <strong>{value == null ? '—' : fmt.format(value)}</strong>
      },
    },
    {
      id: 'share',
      header: shareHeader,
      cell: (r) => (
        <ReportShare
          overview={props.overview}
          value={measure(r, metric)}
          total={props.total}
        />
      ),
    },
  ]
  const prior = (r: ReportRow) =>
    metric === 'seconds_micros' && r.previous != null
      ? r.previous / 1e6
      : r.previous
  if (compare && data && !incomplete(data, metric)) {
    cols.push(
      {
        id: 'before',
        header: t('Previous period'),
        cell: (r) => (r.previous == null ? '—' : fmt.format(prior(r) ?? 0)),
      },
      {
        id: 'delta',
        header: header(t('Change vs previous period'), 'delta'),
        cell: (r) => {
          const current = measure(r, metric),
            before = prior(r)
          return current == null || before == null
            ? '—'
            : fmt.format(current - before)
        },
      },
      {
        id: 'growth',
        header: t('Growth rate'),
        cell: (r) =>
          r.previous === 0 && (measure(r, metric) ?? 0) > 0
            ? t('New')
            : growth(measure(r, metric), prior(r)),
      }
    )
  }
  if (!compare && !overview && metric === 'calls' && data) {
    const auxiliary = ['prompt_tokens', 'completion_tokens']
    for (const key of auxiliary) {
      if (data.rows.some((r) => measure(r, key) != null)) {
        cols.push({
          id: key,
          header: labels[key],
          cell: (r) => {
            const n = measure(r, key)
            return n == null ? '—' : formatNumber(n, locale)
          },
        })
      }
    }
    if (
      data.rows.some((r) =>
        primaryKeys(r, true).some((k) => !auxiliary.includes(k))
      )
    ) {
      cols.push({
        id: 'other',
        header: t('Other usage'),
        cell: (r) => <PrimaryUsage row={r} other exclude={auxiliary} />,
      })
    }
  }
  if (overview && !compare && data) {
    const [metricColumn, shareColumn] = cols.splice(1, 2)
    for (const key of [
      'calls',
      'prompt_tokens',
      'completion_tokens',
      'task_tokens',
    ]) {
      if (key === metric) continue
      if (key !== 'calls' && data.rows.every((r) => measure(r, key) == null)) {
        continue
      }
      cols.push({
        id: key,
        header: labels[key],
        cell: (r) => {
          const n = measure(r, key)
          return n == null ? '—' : formatNumber(n, locale)
        },
      })
    }
    cols.push(metricColumn, shareColumn)
  }
  const focus: Record<string, string> = {
    customer: t('View models'),
    model: t('Analyze model'),
  }
  cols.push({
    id: 'inspect',
    header: t('Actions'),
    cell: (r) => {
      const next = target(r)
      const drill =
        overview && next && focus[group] && Object.keys(dims).length > 1
      return (
        <>
          {drill && (
            <Button
              variant='link'
              size='sm'
              onClick={() => props.change(next, r.customer)}
            >
              {focus[group]}
            </Button>
          )}
          <Button
            variant='link'
            size='sm'
            disabled={!next}
            onClick={() => {
              const narrowed = target(r, current)
              if (narrowed) setInspect({ scope: narrowed, row: r })
            }}
          >
            {overview ? t('Meter breakdown') : t('Usage details')}
          </Button>
        </>
      )
    },
  })
  if (!group) return null
  if (props.snapshot && data && data.snapshot !== props.snapshot) {
    return (
      <Button
        onClick={() => {
          setPage({ page: 1, page_size: page.page_size })
          props.reload()
          void result.query.refetch()
        }}
      >
        {t('Report updated. Reload')}
      </Button>
    )
  }
  const switcher = Object.keys(dims).length > 1 && (
    <GroupSwitch
      labels={dims}
      value={group}
      change={(g) => {
        setGroup(g as typeof group)
        setPage({ page: 1, page_size: 10 })
      }}
    />
  )
  const body = (
    <>
      {day && (
        <Button
          className={props.overview ? 'mx-3 mb-3 self-start' : undefined}
          variant='secondary'
          onClick={props.clearDay}
        >
          {reportDay(day)} · {label}{' '}
          {props.total == null ? '—' : fmt.format(props.total)} ×
        </Button>
      )}
      {group === 'customer' &&
        !overview &&
        page.page === 1 &&
        !sort.asc &&
        !sort.order &&
        data &&
        data.rows.length > 3 &&
        !!props.total && (
          <p
            className={
              props.overview
                ? 'text-muted-foreground px-5 pb-3 text-xs'
                : 'text-muted-foreground text-xs'
            }
          >
            {t('Top three customers account for {{share}} of recorded usage.', {
              share: `${formatNumber(
                (100 *
                  data.rows
                    .slice(0, 3)
                    .reduce((sum, r) => sum + (measure(r, metric) ?? 0), 0)) /
                  props.total,
                locale
              )}%`,
            })}
          </p>
        )}
      <ReportState result={result} title={t('Unable to load ranking')} />
      {data && (
        <>
          <ReportGrid
            overview={props.overview}
            columns={cols}
            rows={data.rows}
          />
          {data.more && page.page === 1 && page.page_size === 10 ? (
            <Button
              variant='ghost'
              onClick={() => setPage({ page: 1, page_size: 50 })}
            >
              {t('Show more')}
            </Button>
          ) : (
            <PageBar
              data={data}
              params={params}
              onPage={({ page, page_size, version }) =>
                setPage({ page, page_size, version })
              }
            />
          )}
        </>
      )}
    </>
  )
  return (
    <section className='space-y-3'>
      {props.overview ? (
        <OverviewPanel
          title={t('Usage ranking')}
          caption={
            data &&
            !data.more &&
            `${day ? reportDay(day) : t('Selected period')} · ${t('{{count}} items', { count: data.rows.length })}`
          }
          controls={switcher}
          footer={t(
            'Shares use the known total for the selected metric. Use Meter breakdown for cache, image and duration.'
          )}
        >
          {body}
        </OverviewPanel>
      ) : (
        <>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <h2 className='font-semibold'>
              {t('Usage ranking')}
              {Object.keys(dims).length === 1 && ` · ${dims[group]}`}
            </h2>
            {switcher}
          </div>
          {body}
        </>
      )}
      {inspect && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setInspect(undefined)
          }}
          title={t('Usage details')}
          description={<ScopeLabel scope={inspect.scope} view={view} />}
        >
          {metric === 'calls' ? (
            <>
              <ReportState result={detail} />
              {row && <BillingLabels row={row} detail />}
              {row && (
                <MeterCell
                  usage={row.usage}
                  chargedImages={row.charge?.charged_images}
                />
              )}
              {detail.data && !row && <p>{t('No published values')}</p>}
            </>
          ) : (
            <div className='space-y-2'>
              <strong className='text-lg tabular-nums'>
                {label}{' '}
                {selectedValue == null ? '—' : fmt.format(selectedValue)}
              </strong>
              {isMediaDirection(metric) && (
                <p className='text-muted-foreground text-xs'>
                  {t('Only records with this usage metric are included.')}
                </p>
              )}
            </div>
          )}
        </Dialog>
      )}
    </section>
  )
}
