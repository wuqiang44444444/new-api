import type { TFunction } from 'i18next'

import type {
  Meters,
  RecordedCharge,
  ReportPage,
  ReportRow,
} from './consumption'

export function formatCharge(
  amounts: RecordedCharge[] | undefined,
  field: 'final' | 'original' | 'storage'
) {
  const values = (amounts ?? []).flatMap((amount) =>
    amount[field] == null ? [] : [`${amount[field]} ${amount.currency}`]
  )
  return values.join(' · ') || '—'
}

// Overview amounts keep every recorded digit. Formatting the decimal string
// avoids float rounding; a non-ISO site symbol keeps its recorded form.
export function formatMoney(
  amounts: RecordedCharge[] | undefined,
  field: 'final' | 'original' | 'storage',
  locale?: string
) {
  const values = (amounts ?? []).flatMap((amount) => {
    const value = amount[field]
    if (value == null) return []
    try {
      const format = new Intl.NumberFormat(locale, {
        style: 'currency',
        currency: amount.currency,
        currencyDisplay: 'code',
        maximumFractionDigits: 8,
      }).format as unknown as (value: string) => string
      return [format(value)]
    } catch {
      return [`${value} ${amount.currency}`]
    }
  })
  return values.join(' · ') || '—'
}

export function billedLabels(t: TFunction): Record<string, string> {
  return {
    input: t('Billed input tokens'),
    output: t('Billed output tokens'),
    read: t('Billed cache read'),
    write: t('Billed cache write'),
    write_1h: t('Billed cache write · 1h'),
    write_12h: t('Billed cache write · 12h'),
    image_input: t('Billed image input'),
    image_output: t('Billed image output'),
    image_read: t('Billed image cache read'),
    audio_input: t('Billed audio input'),
    audio_output: t('Billed audio output'),
    audio_read: t('Billed audio cache read'),
  }
}
export function meterLabels(t: TFunction, upstream = true) {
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
    images: t('Generated images'),
    token_hours: t('Token hours'),
    seconds_micros: t('Duration (seconds)'),
    task_tokens: t('Video generation tokens'),
  }

  if (upstream) {
    return {
      calls: t('Calls'),
      ...labels,
    } as Record<string, string>
  }
  return {
    calls: t('Calls'),
    charged_images: t('Billed images'),
    prompt_tokens: labels.input,
    completion_tokens: labels.output,
    cache_read_tokens: labels.read,
    cache_write_tokens: labels.write,
    write_5m: labels.write_5m,
    write_30m: labels.write_30m,
    cache_write_1h_tokens: labels.write_1h,
    cache_write_12h_tokens: labels.write_12h,
    image_input_tokens: labels.image_input,
    image_output_tokens: labels.image_output,
    audio_input_tokens: labels.audio_input,
    audio_output_tokens: labels.audio_output,
    images: t('Delivered images'),
    token_hours: labels.token_hours,
    seconds_micros: labels.seconds_micros,
    task_tokens: labels.task_tokens,
  } as Record<string, string>
}

export function hasRecordedMeter(
  usage: Meters | undefined,
  labels: Record<string, string>
) {
  return Object.keys(labels).some((key) => usage?.values[key] != null)
}

export function isMediaDirection(key: string) {
  return [
    'image_input_tokens',
    'image_output_tokens',
    'audio_input_tokens',
    'audio_output_tokens',
  ].includes(key)
}

export function measure(row: ReportRow | undefined, k: string, up = false) {
  if (up && !row?.upstream?.present) return undefined
  const usage = up ? row?.upstream?.usage : row?.usage
  if (k === 'calls') return usage?.calls
  if (k === 'charged_images') return row?.charge?.charged_images ?? undefined
  const n = usage?.values[k]
  return k === 'seconds_micros' && n != null ? n / 1e6 : n
}
export function daily(data: ReportPage, metric: string, up = false) {
  const rows = new Map(data.rows.map((row) => [row.day, row]))
  return data.calendar.map((d) => ({
    day: d.day,
    partial: Boolean(
      d.gap ||
      d.source_gap ||
      (up
        ? rows.get(d.day)?.upstream?.usage.pending
        : d.unassigned ||
          (metric !== 'calls' && rows.get(d.day)?.usage?.pending))
    ),
    value:
      d.restricted || d.status !== 'published'
        ? undefined
        : measure(rows.get(d.day), metric, up),
  }))
}
export function growth(value?: number, before?: number) {
  if (value == null || before == null || !before) return '—'
  const p = (100 * (value - before)) / before
  return `${(p > 0 ? '+' : '') + p.toFixed(1)}%`
}

export function incomplete(data: ReportPage, metric?: string) {
  return (
    !data.calendar.length ||
    (metric !== 'calls' && data.rows.some((r) => !!r.usage?.pending)) ||
    data.calendar.some(
      (d) =>
        d.status !== 'published' ||
        d.gap ||
        d.source_gap ||
        d.restricted ||
        d.unassigned
    )
  )
}

export function arrow(active: boolean, desc: boolean) {
  if (!active) return '↕'
  return desc ? '↓' : '↑'
}

const primaryOrder = [
  'image_output_tokens',
  'charged_images',
  'task_tokens',
  'seconds_micros',
  'audio_output_tokens',
  'audio_input_tokens',
  'prompt_tokens',
  'completion_tokens',
  'image_input_tokens',
  'token_hours',
  'cache_read_tokens',
  'cache_write_tokens',
  'images',
  'write_5m',
  'write_30m',
  'cache_write_1h_tokens',
  'cache_write_12h_tokens',
]

export function primaryKeys(row: ReportRow, other = false) {
  const keys = primaryOrder.filter((k) => {
    if (other && (k === 'prompt_tokens' || k === 'completion_tokens')) {
      return false
    }
    return measure(row, k) != null
  })
  if (!other && !keys.length && row.mode === 'per_call') return ['calls']
  return keys
    .sort(
      (a, b) => Number(measure(row, a) === 0) - Number(measure(row, b) === 0)
    )
    .slice(0, 2)
}

export function pendingSettlements(data: ReportPage) {
  return (
    data.calendar.reduce((a, d) => a + (d.unassigned ?? 0), 0) +
    (data.rows[0]?.usage?.pending ?? 0)
  )
}
