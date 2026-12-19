import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'
import {
  formatBillingCurrencyFromUSD,
  getCurrencyDisplay,
} from '@/lib/currency'

import type { Meters, ReportRow } from '../consumption'
import { formatShanghaiTimestamp } from '../upstream-reconciliation-utils'

export function MeterCell({
  usage,
  upstream = false,
  present = true,
}: {
  usage?: Meters
  upstream?: boolean
  present?: boolean
}) {
  const { t, i18n } = useTranslation()
  if (!usage) return <>—</>
  const number = new Intl.NumberFormat(toIntlLocale(i18n.language), {
    maximumFractionDigits: 20,
  })
  const labels: Record<string, string> = {
    input: t('Input tokens'),
    output: t('Output tokens'),
    read: t('Cache read'),
    write: t('Cache write'),
    audio_read: t('Cached audio tokens'),
    write_5m: t('Write · 5m'),
    write_30m: t('Write · 30m'),
    write_1h: t('Write · 1h'),
    write_12h: t('Write · 12h'),
    image_input: t('Image input tokens'),
    image_output: t('Image output tokens'),
    audio_input: t('Audio input tokens'),
    audio_output: t('Audio output tokens'),
    reasoning: t('Reasoning tokens'),
    image_read: t('Cached image tokens'),
    images: t('Images'),
    token_hours: t('Token hours'),
    seconds_micros: t('Duration (µs)'),
    task_tokens: t('Task tokens'),
  }
  return (
    <div className='space-y-1 tabular-nums'>
      <strong>
        {t('Calls')} {present ? number.format(usage.calls) : '—'}
      </strong>
      {usage.pending > 0 && (
        <div>
          {upstream ? t('Pending receipts') : t('Pending settlement')}{' '}
          {usage.pending}
        </div>
      )}
      {Object.entries(labels).map(([key, label]) => {
        const value = usage.values[key]
        if (value == null) return null
        return (
          <div key={key}>
            {label} {number.format(value)}
          </div>
        )
      })}
    </div>
  )
}

function formatCharge(value: number, locale?: string) {
  const { config } = getCurrencyDisplay()
  return formatBillingCurrencyFromUSD(value / config.quotaPerUnit, {
    locale,
    digitsLarge: 8,
    digitsSmall: 8,
    minimumFractionDigits: 2,
    abbreviate: false,
  })
}

export function ChargeCell({ charge }: { charge: ReportRow['charge'] }) {
  const { t, i18n } = useTranslation()
  if (!charge) return <>—</>
  const amount = (value: number | null, missing: number) => (
    <>
      {value === null ? '—' : formatCharge(value, toIntlLocale(i18n.language))}{' '}
      {missing > 0 && (
        <span>
          ({t('Amount unavailable')} {missing})
        </span>
      )}
    </>
  )
  return (
    <div className='space-y-1 tabular-nums'>
      <strong>
        {t('Amount paid')} {amount(charge.final, charge.missing_amount)}
      </strong>
      <div>
        {t('Amount before discount')}{' '}
        {amount(charge.original, charge.missing_original)}
      </div>
      {charge.contract_id != null && (
        <div>
          {t('Contract ID')} {charge.contract_id}
        </div>
      )}
      {charge.contract_version != null && (
        <div>
          {t('Contract version')} {charge.contract_version}
        </div>
      )}
      {charge.expression && (
        <div className='max-w-md break-words whitespace-pre-wrap'>
          {t('Price expression')} <code>{charge.expression}</code>
        </div>
      )}
      {charge.contract_ratio != null && (
        <div>
          {t('Contract ratio')} {charge.contract_ratio}
        </div>
      )}
      {charge.group_ratio != null && (
        <div>
          {t('Group ratio')} {charge.group_ratio}
        </div>
      )}
      {charge.charged_images != null && (
        <div>
          {t('Charged images')} {charge.charged_images}
        </div>
      )}
    </div>
  )
}

export function RowIdentity({ row }: { row: ReportRow }) {
  const { t } = useTranslation()
  return (
    <div className='space-y-1'>
      {row.day && <div>{formatShanghaiTimestamp(row.day).slice(0, 10)}</div>}
      {row.finished_at && <div>{formatShanghaiTimestamp(row.finished_at)}</div>}
      <div>
        {row.customer} {row.user_id && `#${row.user_id}`}
      </div>
      <div>
        {row.model} {row.mode} {row.unit}
      </div>
      <div>
        {row.app_id && (
          <div>
            {t('Application ID')} {row.app_id}
          </div>
        )}{' '}
        {row.token_name} {row.token_id && `#${row.token_id}`}
      </div>
      <div className='text-muted-foreground'>{row.reference}</div>
    </div>
  )
}
