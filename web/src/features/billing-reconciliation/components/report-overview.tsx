import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ReportCard } from '@/components/report-card'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

export function OverviewPanel(props: {
  title: string
  caption?: ReactNode
  controls?: ReactNode
  children: ReactNode
  footer?: ReactNode
  metrics?: ReactNode
}) {
  return (
    <ReportCard
      role='region'
      aria-label={props.title}
      className='gap-0 rounded-[11px] p-0'
    >
      {props.metrics}
      <div className='flex min-h-16 flex-wrap items-center justify-between gap-2 px-3 py-3 md:px-5'>
        <div className='flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1'>
          <h2 className='text-[17px] font-semibold tracking-tight'>
            {props.title}
          </h2>
          {props.caption && (
            <div className='text-muted-foreground max-w-full text-[13px]'>
              {props.caption}
            </div>
          )}
        </div>
        {props.controls}
      </div>
      {props.children}
      {props.footer && (
        <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-2 border-t px-3 py-3 text-xs md:px-5'>
          {props.footer}
        </div>
      )}
    </ReportCard>
  )
}

export function OverviewMetrics(props: {
  items: {
    label: string
    value: string
    caption?: ReactNode
    unavailable?: boolean
    selected?: boolean
    select?: () => void
  }[]
}) {
  return (
    <div className='grid grid-cols-2 md:auto-cols-fr md:grid-flow-col md:grid-cols-none'>
      {props.items.map(
        ({ label, value, caption, unavailable, selected, select }) => {
          const style = cn(
            'relative flex h-auto min-w-0 flex-col items-start justify-center gap-1.5 px-3 py-4 text-start whitespace-normal tabular-nums md:py-5 lg:px-5',
            'before:bg-border even:before:absolute even:before:start-0 even:before:h-1/2 even:before:w-px md:not-first:before:absolute md:not-first:before:start-0 md:not-first:before:h-1/2 md:not-first:before:w-px',
            'max-md:odd:last:col-span-full'
          )
          const content = (
            <>
              <span className='text-muted-foreground text-[13px] font-medium'>
                {label}
              </span>
              <strong
                className={cn(
                  'max-w-full leading-tight font-semibold tracking-tight wrap-anywhere',
                  value.length > 15 || props.items.length > 4
                    ? 'text-lg'
                    : 'text-xl md:text-[clamp(20px,1.85vw,29px)]',
                  unavailable &&
                    'text-muted-foreground text-base font-medium md:text-base'
                )}
              >
                {value}
              </strong>
              {caption && (
                <span className='text-muted-foreground text-xs'>{caption}</span>
              )}
            </>
          )
          if (!select) {
            return (
              <div className={style} key={label}>
                {content}
              </div>
            )
          }
          return (
            <Button
              key={label}
              variant='ghost'
              aria-label={`${label} ${value}`}
              aria-pressed={selected}
              onClick={select}
              className={cn(
                style,
                'rounded-none border-0 border-b-[3px] focus-visible:ring-inset aria-pressed:border-primary aria-pressed:bg-primary/5 aria-pressed:[&>span]:text-primary'
              )}
            >
              {content}
            </Button>
          )
        }
      )}
    </div>
  )
}

export function ReportShare(props: {
  value?: number | null
  total?: number | null
  overview?: boolean
}) {
  const { i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  if (!props.total || props.value == null) return '—'
  const percent = (100 * props.value) / props.total
  const label = `${formatNumber(percent, locale)}%`
  if (!props.overview) return label
  return (
    <div className='inline-flex items-center justify-end gap-2'>
      <Progress
        aria-hidden='true'
        value={Math.max(0, Math.min(100, percent))}
        className='w-14 md:max-lg:hidden lg:w-[75px] [&_[data-slot=progress-track]]:h-1.5'
      />
      <span className='min-w-12'>{label}</span>
    </div>
  )
}
