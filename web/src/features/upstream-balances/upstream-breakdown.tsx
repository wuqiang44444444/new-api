import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'

import {
  GroupSwitch,
  ReportState,
} from '../billing-reconciliation/components/report-controls'
import {
  ReportGrid,
  type ReportColumn,
} from '../billing-reconciliation/components/report-grid'
import { UsageTrend } from '../billing-reconciliation/components/usage-trend'
import type {
  ReportGroup,
  ReportPage,
  ReportRow,
} from '../billing-reconciliation/consumption'
import type { PanelProps } from '../billing-reconciliation/consumption-page'
import {
  daily,
  measure,
  meterLabels,
  arrow,
} from '../billing-reconciliation/measures'
import { narrowScope, reportDay } from '../billing-reconciliation/report-scope'
import { useReport } from '../billing-reconciliation/use-report'
import { channelSummaries } from './domain'

export function UpstreamBreakdown(
  props: PanelProps & { metrics: string[]; data: ReportPage }
) {
  const { actor, view, scope } = props
  const client = useQueryClient()
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.language)
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 6 })
  const [group, setGroup] = useState<ReportGroup>('channel')
  const [metric, setMetric] = useState('calls')
  const [desc, setDesc] = useState(true)
  const days = useReport(actor, view, {
    ...scope,
    group: 'day',
    page: 1,
    page_size: 31,
  })
  const providers = useReport(
    actor,
    view,
    { ...scope, group: 'host_model', page: 1, page_size: 1000 },
    channelSummaries,
    group === 'host_model'
  )
  let data: ReportPage | undefined = props.data
  if (group === 'day') data = days.data
  if (group === 'host_model') data = providers.data
  const changed = [days.data, data].some(
    (page) => page?.snapshot && page.snapshot !== props.data.snapshot
  )
  if (changed) {
    return (
      <Button
        onClick={() =>
          void client.invalidateQueries({
            queryKey: ['consumption-v2', actor, view],
          })
        }
      >
        {t('Report updated. Reload')}
      </Button>
    )
  }
  const labels = meterLabels(t)
  const groups: Record<string, string> = {
    channel: t('Channel'),
    host_model: t('Provider model'),
    day: t('By day'),
  }
  const cols: ReportColumn<ReportRow>[] = [
    {
      id: 'object',
      header: groups[group],
      cell: ({ day, upstream }) => {
        if (day) return reportDay(day)
        const channelId = upstream?.channel_id ? `#${upstream.channel_id}` : ''
        const label =
          group === 'host_model'
            ? upstream?.provider
            : [upstream?.channel_name, channelId].filter(Boolean).join(' · ')
        return (
          <div className='wrap-anywhere'>
            {label || '—'}
            {upstream?.address?.startsWith('http') && (
              <small className='text-muted-foreground block'>
                {t('Historical address')} · {upstream.address}
              </small>
            )}
          </div>
        )
      },
    },
  ]
  const key = props.metrics.includes(metric) ? metric : 'calls'
  const rows = [...(data?.rows ?? [])]
  if (!scope.pending_only) {
    rows.sort((a, b) => {
      const x = measure(a, key, true),
        y = measure(b, key, true)
      if (x == null || y == null) return Number(x == null) - Number(y == null)
      return desc ? y - x : x - y
    })
    for (const k of props.metrics) {
      cols.push({
        id: k,
        header: (
          <Button
            size='sm'
            variant='ghost'
            onClick={() => {
              setDesc(key !== k || !desc)
              setMetric(k)
            }}
          >
            {labels[k]} {arrow(k === key, desc)}
          </Button>
        ),
        cell: (r) => {
          const n = measure(r, k, true)
          return n == null ? '—' : number.format(n)
        },
      })
    }
  } else {
    cols.push({
      id: 'pending',
      header: t('Upstream receipts not returned'),
      cell: (r) => r.upstream?.usage.pending,
    })
  }
  cols.push({
    id: 'action',
    header: t('Actions'),
    cell: (r) => {
      const target = narrowScope(view, scope, group, r)
      return (
        <Button
          size='sm'
          variant='link'
          disabled={!target}
          onClick={() => target && props.details(target)}
        >
          {t('View details')}
        </Button>
      )
    },
  })
  return (
    <>
      <ReportState result={days} />
      {days.data && !scope.pending_only && (
        <section className='rounded-xl border p-4'>
          <h2>
            {t('Daily trend')} · {labels[key]}
          </h2>
          <UsageTrend series={daily(days.data, key, true)} />
        </section>
      )}
      <div className='flex flex-wrap justify-between gap-2'>
        <h2>{t('Upstream usage')}</h2>
        <GroupSwitch
          labels={groups}
          value={group}
          change={(g) => setGroup(g as ReportGroup)}
        />
      </div>
      {group === 'host_model' && <ReportState result={providers} />}
      {data && <ReportGrid columns={cols} rows={rows} />}
    </>
  )
}
