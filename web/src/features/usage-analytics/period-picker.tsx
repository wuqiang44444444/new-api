import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import type { UsagePeriodKind } from './types'
import { shiftMonth, shiftDate } from './utils'

export function UsagePeriodPicker(props: {
  period: UsagePeriodKind
  date: string
  rolling?: boolean
  onPeriodChange: (period: UsagePeriodKind) => void
  onDateChange: (date: string) => void
}) {
  const { t } = useTranslation()
  const monthly = props.period === 'month'
  const rolling = props.period === 'last7' || props.period === 'last30'
  const move = (step: number) =>
    props.onDateChange(
      monthly
        ? shiftMonth(props.date, step)
        : shiftDate(props.date, step * (props.period === 'week' ? 7 : 1))
    )
  return (
    <div className='flex flex-wrap items-center gap-1.5'>
      <NativeSelect
        aria-label={t('Reporting period')}
        value={props.period}
        onChange={(e) =>
          props.onPeriodChange(e.target.value as UsagePeriodKind)
        }
      >
        {props.rolling && (
          <NativeSelectOption value='last30'>
            {t('Last 30 days')}
          </NativeSelectOption>
        )}
        {props.rolling && (
          <NativeSelectOption value='last7'>
            {t('Last 7 days')}
          </NativeSelectOption>
        )}
        <NativeSelectOption value='month'>{t('Monthly')}</NativeSelectOption>
        <NativeSelectOption value='week'>{t('Weekly')}</NativeSelectOption>
        <NativeSelectOption value='day'>{t('Daily')}</NativeSelectOption>
      </NativeSelect>
      {!rolling && (
        <>
          <Button
            size='icon'
            variant='ghost'
            aria-label={t('Previous period')}
            onClick={() => move(-1)}
          >
            ‹
          </Button>
          <Input
            aria-label={monthly ? t('Monthly') : t('Day')}
            type={monthly ? 'month' : 'date'}
            className='w-40'
            value={monthly ? props.date.slice(0, 7) : props.date}
            onChange={(e) => {
              if (e.target.value) {
                props.onDateChange(e.target.value + (monthly ? '-01' : ''))
              }
            }}
          />
          <Button
            size='icon'
            variant='ghost'
            aria-label={t('Next period')}
            onClick={() => move(1)}
          >
            ›
          </Button>
        </>
      )}
    </div>
  )
}
