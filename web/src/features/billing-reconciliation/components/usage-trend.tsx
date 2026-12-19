import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useIsMobile } from '@/hooks/use-mobile'
import { toIntlLocale } from '@/i18n/languages'
import { formatCompactNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { daily } from '../measures'
import { reportDay } from '../report-scope'

// The same point must support pointer, touch and keyboard date selection.
// Missing days split the line, including in the previous-period series.
export function UsageTrend(props: {
  series: ReturnType<typeof daily>
  bars?: boolean
  peak?: number
  before?: ReturnType<typeof daily>
  selected?: number
  onDay?: (day?: number) => void
}) {
  const { t, i18n } = useTranslation()
  const mobile = useIsMobile()
  const locale = toIntlLocale(i18n.language)
  const fmt = new Intl.NumberFormat(locale, { maximumFractionDigits: 20 })
  const [hover, setHover] = useState<number>()
  const { series, before = [] } = props
  const points = [...series, ...before].filter((p) => p.value != null)
  if (!points.length) {
    return (
      <p className='text-muted-foreground text-sm'>
        {t('No published values')}
      </p>
    )
  }
  const max = Math.max(...points.map((p) => p.value ?? 0))
  const integer = points.every((p) => Number.isInteger(p.value))
  const step = Math.max(integer ? 1 : 0, max / 4)
  const unit = 10 ** Math.floor(Math.log10(step))
  const high = 4 * Math.ceil(step / unit) * unit
  const intervals = Math.min(mobile ? 3 : 5, series.length - 1)
  const partial = points.some((p) => p.partial)
  const x = (i: number) => ((i + 0.5) * 1000) / series.length
  const y = (value: number) => 145 - (135 * value) / high
  function path(values: typeof series) {
    return values
      .map((p, i) =>
        p.value == null
          ? ''
          : `${(values[i - 1]?.value == null ? 'M' : 'L') + x(i)} ${y(p.value)}`
      )
      .join(' ')
  }
  function tip(i: number) {
    const p = series[i]
    if (!p) return ''
    let line = `${reportDay(p.day)} · ${p.value == null ? '—' : fmt.format(p.value)}`
    if (p.partial && p.value != null) line += ` · ${t('Known subtotal')}`
    if (before.length) {
      line += ` · ${t('Previous period')} ${before[i]?.value == null ? '—' : fmt.format(before[i].value ?? 0)}`
    }
    return line
  }
  return (
    <div className={props.bars ? 'text-xs' : 'mt-4 text-xs'}>
      {partial && (
        <span className='text-muted-foreground flex items-center gap-1.5'>
          <span className='size-2 bg-amber-600' />
          {t('Squares show known subtotals where coverage may be incomplete.')}
        </span>
      )}
      <div
        className={cn(
          'min-h-6 text-end tabular-nums',
          props.bars && !partial && 'md:-mt-3'
        )}
        aria-live='polite'
      >
        {hover != null && tip(hover)}
      </div>
      <div className='flex gap-2'>
        <div className='text-muted-foreground flex h-40 flex-col justify-between text-end'>
          {[1, 0.75, 0.5, 0.25, 0].map((v) => (
            <span key={v}>
              {high < 1
                ? fmt.format(Number((v * high).toPrecision(3)))
                : formatCompactNumber(v * high, locale)}
            </span>
          ))}
        </div>
        <div className='relative min-w-0 flex-1'>
          <svg
            viewBox='0 0 1000 155'
            preserveAspectRatio='none'
            aria-hidden='true'
            className={cn(
              'pointer-events-none absolute h-40 w-full',
              props.bars && before.length && 'z-10'
            )}
          >
            {[10, 44, 78, 111, 145].map((level) => (
              <path
                key={level}
                d={`M0 ${level} H1000`}
                stroke='var(--border)'
                strokeDasharray='4 4'
              />
            ))}
            <path
              d={path(before)}
              fill='none'
              stroke='var(--chart-3)'
              strokeDasharray='6 4'
              strokeWidth='2'
              vectorEffect='non-scaling-stroke'
            />
            {!props.bars && (
              <path
                d={path(series)}
                strokeDasharray={partial ? '3 3' : undefined}
                fill='none'
                stroke='var(--primary)'
                strokeWidth='2'
                vectorEffect='non-scaling-stroke'
              />
            )}
          </svg>
          <div className='relative flex h-40'>
            {series.map((p, i) => (
              <Button
                key={p.day}
                variant='ghost'
                className='hover:bg-primary/10 aria-pressed:bg-primary/15 relative h-full min-w-0 flex-1 rounded-none p-0'
                aria-label={tip(i)}
                aria-pressed={
                  props.onDay ? props.selected === p.day : undefined
                }
                disabled={props.bars && p.value == null}
                aria-disabled={p.value == null}
                onMouseEnter={() => setHover(i)}
                onMouseLeave={() => setHover(undefined)}
                onFocus={() => setHover(i)}
                onBlur={() => setHover(undefined)}
                onClick={() => {
                  setHover(i)
                  if (p.value != null) {
                    props.onDay?.(p.day === props.selected ? undefined : p.day)
                  }
                }}
              >
                {props.bars && p.value != null && (
                  <span
                    aria-hidden
                    className={cn(
                      'bg-muted-foreground/80 group-hover/button:bg-primary group-focus-visible/button:bg-primary group-aria-pressed/button:bg-primary absolute bottom-[6.45%] w-4/5 max-w-14 rounded-t-[4px]',
                      p.day === props.peak && p.value > 0 && 'bg-primary',
                      p.value === 0 && 'h-px'
                    )}
                    style={
                      p.value > 0
                        ? {
                            height: `${((145 - y(p.value)) * 100) / 155}%`,
                            minHeight: 2,
                          }
                        : undefined
                    }
                  />
                )}
                {props.bars && p.value == null && (
                  <span
                    aria-hidden
                    className='bg-muted absolute inset-x-[10%] inset-y-[6.45%]'
                  />
                )}
                {p.value != null && (!props.bars || p.partial) && (
                  <span
                    className={
                      p.partial
                        ? 'absolute size-2 -translate-y-1/2 bg-amber-600'
                        : 'bg-primary absolute size-1.5 -translate-y-1/2 rounded-full'
                    }
                    style={{ top: `${(y(p.value) * 100) / 155}%` }}
                  />
                )}
              </Button>
            ))}
          </div>
          <div className='text-muted-foreground relative h-4'>
            {Array.from({ length: intervals + 1 }, (_, tick) => {
              const i = intervals
                ? Math.round((tick * (series.length - 1)) / intervals)
                : 0
              const p = series[i]
              return (
                <span
                  key={p.day}
                  className='absolute -translate-x-1/2 whitespace-nowrap'
                  style={{
                    left: `clamp(1.1rem, ${x(i) / 10}%, calc(100% - 1.1rem))`,
                  }}
                >
                  {reportDay(p.day).slice(5)}
                </span>
              )
            })}
          </div>
        </div>
      </div>
    </div>
  )
}
