import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { UsagePeriodPicker } from '@/features/usage-analytics/period-picker'
import type { UsagePeriodKind } from '@/features/usage-analytics/types'
import {
  shanghaiToday,
  shiftDate,
  shiftMonth,
} from '@/features/usage-analytics/utils'
import { useAuthStore } from '@/stores/auth-store'

import { ConsumptionReport } from './components/consumption-report'
import { UpstreamDiscountDialog } from './components/upstream-discount-dialog'
import {
  loadConsumption,
  submitConsumption,
  type ReportQuery,
  type ReportView,
} from './consumption'
import { ExportJobsDrawer } from './export-jobs-drawer'

export function ConsumptionPage(props: {
  view: ReportView
  period: UsagePeriodKind
  date?: string
  customer?: number
  token?: number
  onChange: (period: UsagePeriodKind, date: string, view: ReportView) => void
}) {
  const { t, i18n } = useTranslation()
  const actor = useAuthStore((state) => state.auth.user?.id)
  const [open, setOpen] = useState(false)
  const [job, setJob] = useState<string>()
  const [discount, setDiscount] = useState(false)
  const client = useQueryClient()
  const { period, view } = props
  const yesterday = shiftDate(shanghaiToday(), -1)
  const day = props.date ?? yesterday
  const date =
    Number.isFinite(Date.parse(day)) && shiftDate(day, 0) === day
      ? day
      : yesterday
  const offset = (new Date(date + 'T00:00:00Z').getUTCDay() + 6) % 7
  let start = date
  if (period === 'month') start = shiftMonth(date, 0)
  if (period === 'week') start = shiftDate(date, -offset)
  const titles = {
    self: t('My billing'),
    admin: t('Customer statements'),
    upstream: t('Admin upstream usage'),
  }
  const month = shiftMonth(date, 0).slice(0, 7)
  const end =
    period === 'month'
      ? shiftMonth(start, 1)
      : shiftDate(start, period === 'week' ? 7 : 1)
  const submit = useMutation({
    mutationFn: (params: ReportQuery) =>
      submitConsumption(view, params, i18n.language),
    onSuccess: (id) => {
      setJob(id)
      setOpen(true)
      void client.invalidateQueries({ queryKey: ['customer-export-jobs'] })
    },
    onError: () => toast.error(t('Unable to submit export.')),
  })
  if (!actor) return null
  return (
    <div className='flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h1 className='text-lg font-semibold'>{titles[view]}</h1>
        {view !== 'self' && (
          <div className='flex gap-2'>
            {(['admin', 'upstream'] as const).map((target) => (
              <Button
                key={target}
                size='sm'
                aria-pressed={view === target}
                variant={view === target ? 'default' : 'outline'}
                onClick={() => props.onChange(period, date, target)}
              >
                {target === 'admin' ? t('Customers') : t('Upstream')}
              </Button>
            ))}
          </div>
        )}
      </div>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <UsagePeriodPicker
          period={period}
          date={date}
          onPeriodChange={(next) => props.onChange(next, date, view)}
          onDateChange={(next) => props.onChange(period, next, view)}
        />
        <div className='flex gap-2'>
          {view === 'upstream' && (
            <Button variant='outline' onClick={() => setDiscount(true)}>
              {t('Set discount')}
            </Button>
          )}
          <Button
            variant='outline'
            onClick={() => {
              setJob(undefined)
              setOpen(true)
            }}
          >
            {t('Export jobs')}
          </Button>
        </div>
      </div>
      <ConsumptionReport
        actor={actor}
        view={view}
        scope={{
          start: Date.parse(`${start}T00:00:00+08:00`) / 1000,
          end: Date.parse(`${end}T00:00:00+08:00`) / 1000,
          user_id: props.customer,
          token_id: props.token || undefined,
        }}
        load={loadConsumption}
        onExport={submit.mutate}
        exporting={submit.isPending}
      />
      {discount && (
        <UpstreamDiscountDialog
          channelId={0}
          month={month}
          periodStart={Date.parse(`${month}-01T00:00:00+08:00`) / 1000}
          onClose={() => setDiscount(false)}
          onSaved={async () => {}}
        />
      )}
      <ExportJobsDrawer
        key={actor}
        adminExports={view !== 'self'}
        open={open}
        onOpenChange={setOpen}
        focusedJobId={job}
      />
    </div>
  )
}
