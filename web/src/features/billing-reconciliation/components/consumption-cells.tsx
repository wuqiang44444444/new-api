import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'

import type { Meters, ReportRow } from '../consumption'
import {
  billedLabels,
  hasRecordedMeter,
  isMediaDirection,
  meterLabels,
} from '../measures'
import { formatShanghaiTimestamp } from '../upstream-reconciliation-utils'
import { BillingLabels } from './primary-usage'

export function MeterCell({
  usage,
  upstream = false,
  present = true,
  chargedImages,
  receipt = false,
}: {
  usage?: Meters
  upstream?: boolean
  present?: boolean
  chargedImages?: number | null
  receipt?: boolean
}) {
  const { t, i18n } = useTranslation()
  if (!usage) return <>—</>
  const number = new Intl.NumberFormat(toIntlLocale(i18n.language), {
    maximumFractionDigits: 20,
  })
  const labels = meterLabels(t, upstream)
  const billed = billedLabels(t)
  const hasBilled = !upstream && hasRecordedMeter(usage, billed)
  const hasUsage = chargedImages != null || hasRecordedMeter(usage, labels)
  const hasMedia =
    !upstream &&
    Object.keys(usage.values).some(
      (k) => isMediaDirection(k) && usage.values[k] != null
    )
  const hasCacheDurations =
    !upstream &&
    [
      'write_5m',
      'write_30m',
      'cache_write_1h_tokens',
      'cache_write_12h_tokens',
    ].some((k) => usage.values[k] != null)
  const components = hasBilled && (
    <>
      {Object.entries(billed).map(([key, label]) =>
        usage.values[key] == null ? null : (
          <div key={key}>
            {label} {number.format(usage.values[key])}
          </div>
        )
      )}
      <p className='text-muted-foreground text-xs'>
        {t(
          'Only recorded billing components are shown. They may overlap or be weighted. Do not add them together.'
        )}
      </p>
    </>
  )
  return (
    <>
      <section
        className={
          upstream
            ? 'min-w-44 space-y-1 text-start whitespace-normal tabular-nums'
            : 'min-w-0 space-y-2 rounded-lg border p-3 text-start break-words tabular-nums'
        }
      >
        {!upstream && <h3 className='font-semibold'>{t('Recorded usage')}</h3>}
        {usage.calls === 0 && usage.values.token_hours != null && !upstream ? (
          <p className='text-muted-foreground text-xs'>
            {t(
              'Storage is measured in token hours and does not count as calls.'
            )}
          </p>
        ) : (
          <div>
            {t('Calls')} {present ? number.format(usage.calls) : '—'}
          </div>
        )}
        {usage.pending > 0 && (
          <div>
            {upstream
              ? t('Upstream receipts not returned')
              : t('Awaiting billing results')}{' '}
            {usage.pending}
          </div>
        )}
        {hasBilled && !hasUsage && (
          <p>{t('Consumption quantities not recorded')}</p>
        )}
        {!upstream && chargedImages != null && (
          <div>
            {t('Billed images')} {number.format(chargedImages)}
          </div>
        )}
        {Object.entries(labels).map(([key, label]) => {
          const value = usage.values[key]
          if (value == null) return null
          return (
            <div key={key}>
              {label}{' '}
              {number.format(key === 'seconds_micros' ? value / 1e6 : value)}
            </div>
          )
        })}
        {hasMedia && (
          <p className='text-muted-foreground text-xs'>
            {t('Only records with this usage metric are included.')}
          </p>
        )}
        {hasCacheDurations && (
          <p className='text-muted-foreground text-xs'>
            {t('Cache writes by duration may be included in total writes.')}
          </p>
        )}
      </section>
      {hasBilled &&
        (receipt ? (
          <section className='bg-muted/50 min-w-0 space-y-2 rounded-lg p-3 break-words tabular-nums'>
            <h3 className='font-semibold'>{t('Billing components')}</h3>
            {components}
          </section>
        ) : (
          <details className='bg-muted/50 mt-3 space-y-2 rounded-lg p-3 tabular-nums'>
            <summary className='cursor-pointer font-semibold'>
              {t('Billing components')}
            </summary>
            {components}
          </details>
        ))}
    </>
  )
}

export function ContractDiscount({ charge }: { charge: ReportRow['charge'] }) {
  const { t, i18n } = useTranslation()
  const label = (n: number | null | undefined) => {
    if (n == null) return t('Not recorded')
    if (n === 1) return t('No discount')
    if (i18n.language.startsWith('zh')) {
      return t('{{value}} tenths of price', {
        value: Number((n * 10).toFixed(7)),
      })
    }
    return t('{{value}}% of price', { value: Number((n * 100).toFixed(6)) })
  }
  const d = charge?.discounts
  if (!d) return <>{label(charge?.contract_ratio)}</>
  let text = label(d.min)
  if (d.count === 2) text += ` / ${label(d.max)}`
  if (d.count > 2) text = t('{{count}} discounts', { count: d.count })
  return (
    <>
      {text}
      {d.missing > 0 && d.count > 0 && (
        <small className='text-muted-foreground block'>
          {t('Partially recorded')}
        </small>
      )}
    </>
  )
}
export function RowIdentity({
  row,
  upstream,
}: {
  row: ReportRow
  upstream?: boolean
}) {
  const { t } = useTranslation()
  const time = upstream ? row.upstream?.finished_at : row.finished_at
  return (
    <div className='space-y-1 text-xs'>
      {row.dispatch === 'storage' && <div>{t('Cache storage')}</div>}
      {row.dispatch && row.dispatch !== 'storage' && (
        <div>
          {row.dispatch === 'batch'
            ? t('Batch requests')
            : t('Regular requests')}
        </div>
      )}
      {row.day && !time && (
        <div>{formatShanghaiTimestamp(row.day).slice(0, 10)}</div>
      )}
      {!!time && (
        <div>
          {row.dispatch === 'storage' && `${t('Billing hour')} `}
          {formatShanghaiTimestamp(time)}
        </div>
      )}
      {row.reference && (upstream || row.model) && (
        <div title={t('Provide this reference when contacting support')}>
          {t('Record reference')} · {row.reference}
        </div>
      )}
      {!upstream && (
        <>
          {row.customer} {row.user_id && `#${row.user_id}`}
          <div>{row.model}</div>
          <div>
            {row.token_name} {row.token_id && `#${row.token_id}`}
          </div>
          <BillingLabels row={row} detail />
          {row.charge?.contract_id != null && (
            <div>
              {t('Contract ID')} {row.charge.contract_id} ·{' '}
              {t('Contract version')} {row.charge.contract_version ?? '—'}
            </div>
          )}
          {row.charge?.group_ratio != null && (
            <div>
              {t('Group ratio')} {row.charge.group_ratio}
            </div>
          )}
        </>
      )}
    </div>
  )
}
