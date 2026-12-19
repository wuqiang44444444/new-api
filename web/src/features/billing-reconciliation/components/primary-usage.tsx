import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'

import type { ReportRow } from '../consumption'
import { billingModeLabel } from '../lib'
import { measure, meterLabels, primaryKeys } from '../measures'
import type { BillingMode } from '../types'

export function PrimaryUsage(props: {
  row: ReportRow
  other?: boolean
  exclude?: string[]
}) {
  const { t, i18n } = useTranslation()
  const labels = meterLabels(t, false)
  const keys = primaryKeys(props.row, props.other).filter(
    (k) => !props.exclude?.includes(k)
  )
  if (!keys.length) {
    return (
      <span aria-label={t('Not recorded')} title={t('Not recorded')}>
        —
      </span>
    )
  }
  const fmt = new Intl.NumberFormat(toIntlLocale(i18n.language), {
    maximumFractionDigits: 6,
  })
  return (
    <span className='text-muted-foreground block space-y-1 text-xs tabular-nums'>
      {keys.map((key) => {
        const value = measure(props.row, key)
        if (value == null) return null
        return (
          <span key={key} className='block'>
            {labels[key]}{' '}
            <b className='text-foreground font-medium'>{fmt.format(value)}</b>
          </span>
        )
      })}
    </span>
  )
}

export function BillingLabels({
  row,
  detail = false,
}: {
  row: ReportRow
  detail?: boolean
}) {
  const { t } = useTranslation()
  if (!row.mode && !row.unit) return null
  const mode = row.mode ? t(billingModeLabel(row.mode as BillingMode)) : ''
  const units: Record<string, string> = {
    token: 'Token',
    image: t('Images'),
    second: t('Seconds'),
    request: t('Requests'),
    token_hour: t('Token hours'),
  }
  const redundant =
    row.unit === row.mode ||
    (row.unit === 'image' && row.mode === 'per_image') ||
    (row.unit === 'request' && row.mode === 'per_call')
  const unit =
    row.unit && (detail || !redundant) ? (units[row.unit] ?? row.unit) : ''
  return (
    <small className='text-muted-foreground block text-xs'>
      {[mode, unit && (detail ? `${t('Unit')} · ${unit}` : unit)]
        .filter(Boolean)
        .join(' · ')}
    </small>
  )
}
