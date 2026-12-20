import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  NativeSelect,
  NativeSelectOption,
  NativeSelectOptGroup,
} from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'
import { formatCompactNumber, formatNumber } from '@/lib/format'

import type { PanelProps } from '../consumption-page'
import {
  billedLabels,
  hasRecordedMeter,
  isMediaDirection,
  meterLabels,
  daily,
  growth,
  measure,
  incomplete,
} from '../measures'
import { reportDay, periodLabel, daySeconds } from '../report-scope'
import { useReport } from '../use-report'
import { BillingLabels } from './primary-usage'
import { CoverageNote, ReportState, SummaryValue } from './report-controls'
import { OverviewMetrics, OverviewPanel } from './report-overview'
import { UsageRanking } from './usage-ranking'
import { UsageTrend } from './usage-trend'

const resources: Record<string, string[]> = {
  all: ['calls'],
  text: ['prompt_tokens', 'completion_tokens'],
  image: [
    'image_output_tokens',
    'image_input_tokens',
    'charged_images',
    'images',
  ],
  video: ['task_tokens', 'seconds_micros'],
  audio: ['audio_input_tokens', 'audio_output_tokens'],
  cache: [
    'cache_read_tokens',
    'cache_write_tokens',
    'write_5m',
    'write_30m',
    'cache_write_1h_tokens',
    'cache_write_12h_tokens',
    'token_hours',
  ],
}
export function UsageReport(props: PanelProps) {
  const { scope, actor, view, overview } = props
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.language)
  const fmt = new Intl.NumberFormat(locale, { maximumFractionDigits: 20 })
  const labels = meterLabels(t, false)
  const tabs: Record<string, string> = {
    all: t('All usage'),
    text: t('Input and output'),
    image: t('Image'),
    video: t('Video'),
    audio: t('Audio'),
    cache: t('Cache and storage'),
  }
  const [resource, setResource] = useState<string>()
  const [indicator, setIndicator] = useState('')
  const [compare, setCompare] = useState(false)
  const [selected, setSelected] = useState<{ day: number; scope: string }>()
  const summary = useReport(actor, view, {
    ...scope,
    group: 'total',
    page: 1,
    page_size: 25,
  })
  const trend = useReport(actor, view, {
    ...scope,
    group: 'day',
    page: 1,
    page_size: 31,
  })
  const data = summary.data
  const total = data?.rows[0]
  const storageOnly =
    total?.usage?.calls === 0 && measure(total, 'token_hours') != null
  const options = (id: string) =>
    resources[id].filter((k) => {
      if (storageOnly) return k === 'token_hours'
      if (k === 'calls') return true
      const value = measure(total, k)
      return (
        value != null && (value > 0 || (!isMediaDirection(k) && id !== 'cache'))
      )
    })
  const defaultResource = storageOnly ? 'cache' : 'all'
  const active =
    resource && options(resource).length ? resource : defaultResource
  const metrics = options(active)
  const metric = metrics.includes(indicator) ? indicator : metrics[0]
  const selectedScope = JSON.stringify([scope, active, metric])
  const day = selected?.scope === selectedScope ? selected.day : undefined
  const admin = view === 'admin'
  const valid = data && !incomplete(data, metric)
  const end = valid ? (data.calendar.at(-1)?.day ?? 0) + daySeconds : scope.end
  const previous = {
    ...scope,
    start: scope.start - (end - scope.start),
    end: scope.start,
  }
  const request = Boolean(admin && compare && valid)
  const old = useReport(
    actor,
    view,
    { ...previous, group: 'day', page: 1, page_size: 31 },
    undefined,
    request
  )
  const oldTotal = useReport(
    actor,
    view,
    { ...previous, group: 'total', page: 1, page_size: 25 },
    undefined,
    request
  )
  if (!data) return <ReportState result={summary} />
  if (!data.published || !total) {
    return (
      <>
        <CoverageNote
          rebuildActor={props.rebuildActor}
          data={data}
          view={view}
          summary={metric !== 'calls'}
          overview={overview}
        />
        <p>{t('No published values')}</p>
      </>
    )
  }
  if (trend.data && data.snapshot !== trend.data.snapshot) {
    return (
      <Button
        onClick={() => {
          void summary.query.refetch()
          void trend.query.refetch()
        }}
      >
        {t('Report updated. Reload')}
      </Button>
    )
  }
  const series = trend.data ? daily(trend.data, metric) : []
  const high = series.reduce<(typeof series)[number] | undefined>(
    (a, b) => (b.value != null && (!a || b.value > (a.value ?? -1)) ? b : a),
    undefined
  )
  const value = measure(total, metric)
  const prior = measure(oldTotal.data?.rows[0], metric)
  const enabled = Boolean(
    request &&
    old.data &&
    oldTotal.data &&
    prior != null &&
    !incomplete(old.data, metric) &&
    !incomplete(oldTotal.data, metric) &&
    old.data.snapshot === oldTotal.data.snapshot &&
    old.data.calendar.length === series.length
  )
  const onlyBilled =
    total.charge?.charged_images == null &&
    !hasRecordedMeter(total.usage, labels) &&
    hasRecordedMeter(total.usage, billedLabels(t))
  const showUsageNotes =
    !storageOnly &&
    ['image', 'audio', 'cache'].some((id) => options(id).length > 0)
  const sections: Record<string, string[]> = {}
  if (overview) {
    for (const [id, label] of Object.entries(tabs)) {
      const choices = options(id)
      if (choices.length) sections[label] = choices
    }
  } else {
    for (const k of metrics) {
      let section = t('Token usage')
      if (k === 'charged_images') section = t('Billed by image')
      if (k === 'images') section = t('Output quantity')
      if (k === 'seconds_micros') section = t('Duration')
      if (k === 'cache_write_tokens' || k === 'cache_read_tokens') {
        section = t('Cache totals')
      }
      if (
        [
          'write_5m',
          'write_30m',
          'cache_write_1h_tokens',
          'cache_write_12h_tokens',
        ].includes(k)
      ) {
        section = t('Cache writes by duration')
      }
      if (k === 'token_hours') section = t('Storage')
      ;(sections[section] ??= []).push(k)
    }
  }
  const statistics = (
    <>
      {!valid && <span className='text-xs'>{t('Known subtotal')}</span>}
      {enabled && (
        <SummaryValue
          label={t('vs. previous period')}
          value={
            prior === 0 && (value ?? 0) > 0 ? t('New') : growth(value, prior)
          }
        />
      )}
      {admin &&
        !overview &&
        valid &&
        series.length > 0 &&
        value != null &&
        series.every((p) => p.value != null) && (
          <SummaryValue
            label={t('Daily average')}
            value={formatNumber(value / series.length, locale)}
          />
        )}
      {valid && high?.value != null && overview && (
        <span className='inline-flex items-baseline gap-3 whitespace-nowrap tabular-nums'>
          {t('Peak published day')}
          <span>{reportDay(high.day).slice(5)}</span>
          <strong className='text-foreground font-semibold'>
            {fmt.format(high.value)}
          </strong>
        </span>
      )}
      {valid && high?.value != null && !overview && (
        <SummaryValue
          label={t('Peak day ({{date}})', {
            date: reportDay(high.day).slice(5),
          })}
          value={fmt.format(high.value)}
        />
      )}
    </>
  )
  const notes = showUsageNotes && (
    <Dialog
      title={t('Usage notes')}
      trigger={
        <Button variant='link' size='sm' className='h-auto px-0'>
          {t('Usage notes')}
        </Button>
      }
    >
      <p>
        {t(
          'Recorded usage only. Media and cache counts can overlap with other totals.'
        )}
      </p>
    </Dialog>
  )
  const comparison = admin && valid && (
    <Button
      variant='ghost'
      aria-pressed={compare}
      onClick={() => setCompare(!compare)}
    >
      <span className='w-6 border-b-2 border-dashed' />
      {t('Compare previous period')} {compare && periodLabel(previous)}
    </Button>
  )
  const available = Object.values(sections).flat()
  const quick = [
    ...new Set([
      'calls',
      'prompt_tokens',
      'completion_tokens',
      'task_tokens',
      ...available,
    ]),
  ]
    .filter((k) => available.includes(k))
    .slice(0, 4)
  if (!quick.includes(metric)) quick[quick.length - 1] = metric
  const select = (key: string) => {
    setResource(
      Object.keys(resources).find((id) => resources[id].includes(key))
    )
    setIndicator(key)
    setSelected(undefined)
  }
  const picker =
    available.length > 1 ? (
      <NativeSelect
        aria-label={t('Usage metric')}
        value={metric}
        onChange={(e) => {
          select(e.target.value)
        }}
      >
        {Object.entries(sections).map(([name, keys]) => (
          <NativeSelectOptGroup key={name} label={name}>
            {keys.map((k) => (
              <NativeSelectOption value={k} key={k}>
                {labels[k]}
              </NativeSelectOption>
            ))}
          </NativeSelectOptGroup>
        ))}
      </NativeSelect>
    ) : null

  const chart = (
    <>
      {isMediaDirection(metric) && (
        <p className='text-muted-foreground text-xs'>
          {t('Only records with this usage metric are included.')}
        </p>
      )}
      {metric === 'token_hours' && (
        <p className='text-muted-foreground text-xs'>
          {t('Storage is measured in token hours and does not count as calls.')}
        </p>
      )}
      {active === 'cache' && metric.includes('write') && (
        <p className='text-muted-foreground text-xs'>
          {t('Cache writes by duration may be included in total writes.')}
        </p>
      )}
      {active === 'text' && (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Input and output may include multiple media types. Image and audio metrics count only separately recorded usage.'
          )}
        </p>
      )}
      <ReportState result={trend} />
      {request && !enabled && (
        <p role='status'>
          {old.query.isLoading || oldTotal.query.isLoading
            ? t('Loading...')
            : t('Incomplete comparison period')}
        </p>
      )}
      {trend.data && (
        <UsageTrend
          series={series}
          bars={overview}
          peak={high?.day}
          before={enabled && old.data ? daily(old.data, metric) : undefined}
          selected={day}
          onDay={(d) =>
            setSelected(d ? { day: d, scope: selectedScope } : undefined)
          }
        />
      )}
    </>
  )
  return (
    <>
      <CoverageNote
        rebuildActor={props.rebuildActor}
        data={data}
        view={view}
        summary={metric !== 'calls'}
        showRange
        overview={overview}
      >
        {!overview && (
          <>
            <SummaryValue
              primary
              label={labels[metric]}
              value={value == null ? '—' : fmt.format(value)}
            />
            {statistics}
            <BillingLabels row={total} />
            {notes}
          </>
        )}
      </CoverageNote>
      {onlyBilled && (
        <p role='status' className='text-muted-foreground text-sm'>
          {t('Consumption quantities not recorded')}
        </p>
      )}
      {total.mode === 'per_call' && total.charge?.charged_images == null && (
        <p className='text-muted-foreground text-xs'>
          {t('Only calls are counted for per-call billing.')}
        </p>
      )}
      {metric !== 'calls' &&
        total.mode !== 'per_call' &&
        !!total.usage?.missing_usage && (
          <p className='text-muted-foreground text-xs'>
            {t('Only call counts were recorded for {{rows}} records.', {
              rows: fmt.format(total.usage.missing_usage),
            })}
          </p>
        )}
      {!overview &&
        Object.keys(tabs).some(
          (id) => id !== 'all' && options(id).length > 0
        ) && (
          <div className='grid grid-cols-3 gap-1 border-b md:flex md:flex-wrap md:gap-3'>
            {Object.keys(tabs).map((id) => {
              const values = options(id)
              const key = id === active ? metric : values[0]
              if (!key) return null
              const n = measure(total, key)
              const quantity = n == null ? '—' : formatCompactNumber(n, locale)
              return (
                <Button
                  key={id}
                  aria-pressed={id === active}
                  variant='ghost'
                  className='aria-pressed:border-primary aria-pressed:text-primary h-auto flex-col items-start justify-start gap-1 rounded-none border-b-2 border-transparent px-1 py-2 text-start whitespace-normal'
                  onClick={() => {
                    setResource(id)
                    setIndicator('')
                    setSelected(undefined)
                  }}
                >
                  {tabs[id]}
                  <small className='text-muted-foreground text-xs'>
                    {key === 'calls'
                      ? t('Calls: {{value}}', { value: quantity })
                      : `${quantity} ${labels[key]}`}
                  </small>
                </Button>
              )
            })}
          </div>
        )}
      {overview ? (
        <OverviewPanel
          title={t('Usage trend')}
          metrics={
            <OverviewMetrics
              items={quick.map((k) => {
                const amount = measure(total, k)
                return {
                  label: labels[k],
                  value: amount == null ? '—' : fmt.format(amount),
                  selected: k === metric,
                  select: () => select(k),
                }
              })}
            />
          }
          caption={picker}
          controls={
            <div className='text-muted-foreground flex flex-wrap items-center gap-x-4 gap-y-1 text-[13px]'>
              {statistics}
              {comparison}
            </div>
          }
          footer={
            <>
              <span>
                {t(
                  'Select a day to see its ranking. A dash means no value was recorded. Daily usage does not show minute-level peaks.'
                )}
              </span>
              <BillingLabels row={total} />
              {notes}
            </>
          }
        >
          <div className='space-y-1 px-3 pb-4 md:px-5'>{chart}</div>
        </OverviewPanel>
      ) : (
        <section className='space-y-3 rounded-xl border p-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            {picker ?? <h2 className='font-semibold'>{t('Daily trend')}</h2>}
            {comparison}
          </div>
          {chart}
        </section>
      )}
      <UsageRanking
        key={JSON.stringify([selectedScope, day, enabled])}
        {...props}
        scope={enabled && !day ? { ...scope, end } : scope}
        reload={() => {
          void summary.query.refetch()
          void trend.query.refetch()
        }}
        snapshot={!day && !enabled ? data.snapshot : undefined}
        metric={metric}
        total={day ? series.find((p) => p.day === day)?.value : value}
        day={day}
        clearDay={() => setSelected(undefined)}
        compare={enabled && !day}
      />
      {admin && !overview && (
        <details className='text-muted-foreground text-sm'>
          <summary>{t('Capacity planning')}</summary>
          {t(
            'Use minute-level throughput, latency and concurrency alongside daily consumption.'
          )}
        </details>
      )}
    </>
  )
}
