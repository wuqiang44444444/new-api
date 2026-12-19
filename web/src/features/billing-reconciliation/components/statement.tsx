import { Link } from '@tanstack/react-router'
import { isAxiosError } from 'axios'
import { useLayoutEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ReportCard } from '@/components/report-card'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { ReportGroup, ReportQuery, ReportRow } from '../consumption'
import type { PanelProps } from '../consumption-page'
import { formatCharge, incomplete, pendingSettlements } from '../measures'
import { narrowScope, reportDay } from '../report-scope'
import { useReport } from '../use-report'
import { ContractDiscount } from './consumption-cells'
import { BillingLabels, PrimaryUsage } from './primary-usage'
import {
  PageBar,
  CoverageNote,
  GroupSwitch,
  SummaryValue,
  ReportState,
} from './report-controls'
import { ReportGrid, type ReportColumn } from './report-grid'
import { OverviewMetrics, OverviewPanel, ReportShare } from './report-overview'

export function Statement(
  props: PanelProps & {
    list?: { params: ReportQuery; offset: number }
    remember: (params: ReportQuery) => void
    restore: (offset: number) => void
  }
) {
  const { actor, view, scope, overview } = props
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.language)
  const all = view === 'admin' && !scope.user_id
  const labels: Record<string, string> = {}
  if (all) labels.rank = t('By customer')
  if (!scope.model) labels.model = t('By model')
  if (!all && !scope.token_id) labels.key = t('By API key')
  labels.day = t('By day')
  const initial = (group: ReportGroup): ReportQuery => ({
    ...scope,
    group,
    page: 1,
    page_size: 25,
    order: all ? undefined : 'amount',
  })
  const saved = props.list
  const returning =
    all &&
    saved &&
    saved.params.start === scope.start &&
    saved.params.end === scope.end &&
    saved.params.model === scope.model
  const [params, setParams] = useState(() =>
    returning
      ? saved.params
      : initial(all ? 'rank' : (Object.keys(labels)[0] as ReportGroup))
  )
  const group = params.group
  const summary = useReport(actor, view, {
    ...scope,
    group: 'total',
    page: 1,
    page_size: 25,
  })
  const result = useReport(actor, view, params)
  if (
    params.page > 1 &&
    isAxiosError(result.query.error) &&
    result.query.error.response?.status === 409
  ) {
    setParams({ ...params, page: 1, version: undefined })
  }
  const data = result.data
  const total = summary.data?.rows[0]
  const { restore } = props
  useLayoutEffect(() => {
    if (all && saved && summary.data && data) {
      restore(returning && saved.params.page === params.page ? saved.offset : 0)
    }
  }, [all, saved, returning, restore, params.page, summary.data, data])
  const drill = (row: ReportRow) => {
    const target = narrowScope(view, scope, group, row)
    if (!target) return
    if (group === 'rank') props.remember(params)
    props.change(target, row.customer)
  }
  const storage = (row: ReportRow, inline = false) => {
    const fee = formatCharge(row.charge?.amounts, 'storage')
    const hours = row.usage?.values.token_hours
    if (fee === '—' && hours == null) return null
    return (
      <small
        className={inline ? 'inline-flex flex-wrap gap-x-2 text-xs' : 'block'}
      >
        {fee !== '—' && (
          <span>
            {t('Includes cache storage')} {fee}
          </span>
        )}
        {hours != null && (
          <span className='block'>
            {t('Token hours')} {formatNumber(hours, locale)}
          </span>
        )}
      </small>
    )
  }
  const stored = total && storage(total, true)
  const totalAmounts = total?.charge?.amounts?.filter(
    (amount) => amount.final != null
  )
  const comparable = totalAmounts?.length === 1 ? totalAmounts[0] : undefined
  const missingAmount = total?.charge?.missing_amount ?? 0
  const missingOriginal = total?.charge?.missing_original ?? 0
  const partial = summary.data && incomplete(summary.data)
  const amountCaption = (missing: number) => {
    if (missing > 0) {
      return t('Excluded {{records}} records with no amount', {
        records: formatNumber(missing, locale),
      })
    }
    return partial && t('Known subtotal')
  }
  const beforeDiscount = {
    label: all
      ? t('Customer charges before discount')
      : t('Amount before discount'),
    value: formatCharge(total?.charge?.amounts, 'original'),
    caption: amountCaption(missingOriginal),
  }
  const actual = {
    label: all ? t('Actual customer charges') : t('Amount paid'),
    value: formatCharge(total?.charge?.amounts, 'final'),
    caption: amountCaption(missingAmount),
  }
  const calls = {
    label: t('Calls'),
    value: formatNumber(total?.usage?.calls, locale),
  }
  const customers = {
    label: t('Active customers'),
    value: formatNumber(summary.data?.active, locale),
  }
  const next = (row: ReportRow) => narrowScope(view, scope, group, row)
  const names: Record<string, string> = {
    rank: t('Customer'),
    model: t('Model'),
    key: 'API Key',
    day: t('Date'),
  }
  const columns: ReportColumn<ReportRow>[] = [
    {
      id: 'name',
      header: names[group],
      cell: (r) => {
        if (group === 'day') return r.day ? reportDay(r.day) : '—'
        let name = r.model
        if (group === 'rank') name = `${r.customer ?? ''} #${r.user_id}`
        if (group === 'key') {
          name = `${r.token_name || 'API Key'} #${r.token_id ?? '—'}`
        }
        const target = next(r)
        const link = target ? (
          <Button
            variant='link'
            className='h-auto max-w-full px-0 text-start wrap-anywhere whitespace-normal'
            onClick={() => drill(r)}
          >
            {name}
          </Button>
        ) : (
          name || '—'
        )
        if (all && !!r.usage?.pending) {
          return (
            <div>
              {link}
              <small className='text-muted-foreground block'>
                {t('Awaiting billing results: {{count}}', {
                  count: r.usage.pending,
                })}
              </small>
            </div>
          )
        }
        if (group !== 'model' || (!r.mode && !r.unit)) return link
        return (
          <div>
            {link}
            <BillingLabels row={r} />
          </div>
        )
      },
    },
    {
      id: 'paid',
      header: (
        <>
          {t('Amount paid')}
          {comparable &&
            overview &&
            (group === 'rank' || (!all && group !== 'day')) &&
            ' ↓'}
        </>
      ),
      cell: (r) => (
        <strong>
          {formatCharge(r.charge?.amounts, 'final')}
          {storage(r)}
          {!!r.charge?.missing_amount && (
            <small className='block'>
              {t('Amount unavailable')} {r.charge.missing_amount}
            </small>
          )}
        </strong>
      ),
    },
    {
      id: 'share',
      header: overview ? t('Share of amount paid') : t('Share'),
      cell: (r) => {
        const amount = r.charge?.amounts?.find(
          (entry) => entry.currency === comparable?.currency
        )?.final
        return (
          <ReportShare
            overview={overview}
            value={amount == null ? undefined : Number(amount)}
            total={
              comparable?.final == null ? undefined : Number(comparable.final)
            }
          />
        )
      },
    },
    {
      id: 'calls',
      header: t('Calls'),
      cell: (r) => formatNumber(r.usage?.calls, locale),
    },
    {
      id: 'original',
      header: t('Amount before discount'),
      cell: (r) => (
        <>
          {formatCharge(r.charge?.amounts, 'original')}
          {!!r.charge?.missing_original && (
            <small className='block'>
              {t('Not recorded')} · {r.charge.missing_original}
            </small>
          )}
        </>
      ),
    },
  ]
  if (overview) {
    const [paid, share] = columns.splice(1, 2)
    columns.push(paid, share)
  }
  if (!overview && !all && (scope.model || group === 'model')) {
    columns.push({
      id: 'discount',
      header: (
        <Dialog
          title={t('Contract discount')}
          trigger={
            <Button variant='ghost' size='sm'>
              {t('Contract discount')} ⓘ
            </Button>
          }
        >
          {t(
            'Each request uses its recorded model discount. Different keys or contract changes may produce several discounts. Tool fees are excluded.'
          )}
        </Dialog>
      ),
      cell: (r) => <ContractDiscount charge={r.charge} />,
    })
  }
  if (!overview && !all) {
    columns.push({
      id: 'primary',
      header: t('Primary usage'),
      cell: (r) => <PrimaryUsage row={r} />,
    })
  }
  columns.push({
    id: 'actions',
    header: t('Actions'),
    cell: (r) => {
      const target = next(r)
      return (
        <>
          {group === 'rank' && target && (
            <Button size='sm' variant='link' onClick={() => drill(r)}>
              {t('View statement')}
            </Button>
          )}
          {overview && group === 'model' && target && (
            <Button size='sm' variant='link' onClick={() => drill(r)}>
              {t('Filter by model')}
            </Button>
          )}
          <Button
            size='sm'
            variant='link'
            disabled={!target}
            onClick={() => {
              if (target) {
                ;(group === 'rank' ? props.download : props.details)(target)
              }
            }}
          >
            {group === 'rank' ? t('Export') : t('View details')}
          </Button>
        </>
      )
    },
  })
  const help = (
    <Dialog
      title={t('Why does the balance change differ?')}
      trigger={
        <Button variant='link' size='sm' className='h-auto px-0'>
          {t('Billing help')}
        </Button>
      }
    >
      <p>
        {t(
          'Generation may reserve funds before completion. Charges appear on the completion day. Top-ups, releases and refunds affect the balance separately.'
        )}
      </p>
      {view === 'self' && (
        <Link
          className='text-primary'
          to='/wallet'
          search={{ show_history: true }}
        >
          {t('View wallet history')} ↗
        </Link>
      )}
    </Dialog>
  )
  const changed =
    summary.data?.snapshot &&
    data?.snapshot &&
    summary.data.snapshot !== data.snapshot
  const switcher = Object.keys(labels).length > 1 && (
    <GroupSwitch
      value={group}
      labels={labels}
      change={(g) => setParams(initial(g as ReportGroup))}
    />
  )
  const table = (
    <>
      <ReportState result={result} />
      {changed ? (
        <Button
          onClick={() => {
            setParams(initial(group))
            void summary.query.refetch()
            void result.query.refetch()
          }}
        >
          {t('Report updated. Reload')}
        </Button>
      ) : (
        data && (
          <>
            <ReportGrid
              overview={overview}
              rows={data.rows}
              columns={columns}
            />
            {!overview && !all && (
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Recorded usage may differ from billed quantities. Subtotals include recorded amounts only.'
                )}
              </p>
            )}
            <PageBar params={params} data={data} onPage={setParams} />
          </>
        )
      )}
    </>
  )
  return (
    <>
      <ReportState result={summary} />
      {summary.data && (
        <CoverageNote
          data={summary.data}
          rebuildActor={props.rebuildActor}
          summary
          overview={overview}
          pendingInMetrics={overview && !all}
        >
          {!overview && !!summary.data.published && (
            <>
              {all && <SummaryValue {...beforeDiscount} />}
              <SummaryValue primary {...actual} />
              {partial && (
                <span className='text-xs'>{t('Known subtotal')}</span>
              )}
              {!all && <SummaryValue {...beforeDiscount} />}
              <SummaryValue {...calls} />
              {all && <SummaryValue {...customers} />}
              {stored}
              {!all && help}
            </>
          )}
        </CoverageNote>
      )}
      {!!summary.data?.published && (
        <>
          {overview && (
            <ReportCard
              role='region'
              aria-label={t('Billing summary')}
              className='gap-0 rounded-[11px] p-0'
            >
              <OverviewMetrics
                items={
                  all
                    ? [beforeDiscount, actual, calls, customers]
                    : [
                        actual,
                        beforeDiscount,
                        calls,
                        {
                          label: t('Awaiting billing results'),
                          value: formatNumber(
                            pendingSettlements(summary.data),
                            locale
                          ),
                        },
                      ]
                }
              />
              {stored && (
                <div className='text-muted-foreground border-t px-5 py-2'>
                  {stored}
                </div>
              )}
            </ReportCard>
          )}
          {!overview && missingOriginal > 0 && (
            <p role='status' className='text-muted-foreground text-xs'>
              {t('Amount before discount')} · {beforeDiscount.caption}
            </p>
          )}
          {!overview && missingAmount > 0 && (
            <p role='status' className='text-muted-foreground text-xs'>
              {t('Amount paid')} · {actual.caption}
            </p>
          )}
          {overview ? (
            <OverviewPanel
              title={t('Charge breakdown')}
              controls={switcher}
              footer={
                <>
                  <span>
                    {t(
                      'Daily aggregation starts at 03:00 Beijing time the next day.'
                    )}
                  </span>
                  {view === 'self' && (
                    <div className='flex items-center gap-3'>
                      <Link
                        className='text-primary'
                        to='/usage-logs/$section'
                        params={{ section: 'common' }}
                        search={{ scope: 'self' }}
                      >
                        {t("Today's usage logs")} ↗
                      </Link>
                      {help}
                    </div>
                  )}
                </>
              }
            >
              {table}
            </OverviewPanel>
          ) : (
            <>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <h2 className='font-semibold'>
                  {all ? t('Customer ranking') : t('Charge breakdown')}
                </h2>
                {!all && switcher}
              </div>
              {table}
            </>
          )}
        </>
      )}
    </>
  )
}
