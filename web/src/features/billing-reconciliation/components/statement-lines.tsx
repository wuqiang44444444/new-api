import { useTranslation } from 'react-i18next'

import type { ReportRow } from '../consumption'
import { formatCharge } from '../measures'
import { formatShanghaiTimestamp } from '../upstream-reconciliation-utils'
import { ContractDiscount, MeterCell, RowIdentity } from './consumption-cells'
import { PrimaryUsage } from './primary-usage'

const lineGrid =
  'grid grid-cols-2 items-center gap-x-3 gap-y-2 px-3 py-3 md:grid-cols-[1.1fr_1.3fr_1.5fr_1fr_1fr_auto]'

export function StatementLines({ rows }: { rows: ReportRow[] }) {
  const { t } = useTranslation()
  if (!rows.length) return <p>{t('No published values')}</p>
  return (
    <>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Expand a charge to see recorded usage, billing components and fees.'
        )}{' '}
        {t('Provide this reference when contacting support')}
      </p>
      <p className='text-muted-foreground text-xs'>
        {t(
          'If the before-discount amount was not recorded, the recorded consumption amount is shown in its place.'
        )}
      </p>
      <div className='divide-y rounded-xl border text-sm tabular-nums'>
        <div
          aria-hidden
          className={`${lineGrid} bg-muted/50 text-muted-foreground hidden rounded-t-xl text-xs md:grid`}
        >
          <span>{t('Time')}</span>
          <span>{t('Model')} / API Key</span>
          <span>{t('Primary usage')}</span>
          <span className='text-end'>{t('Contract discount')}</span>
          <span className='text-end'>
            {t('Consumption amount (after discount)')}
          </span>
          <span className='w-5' />
        </div>
        {rows.map((row, index) => {
          const charge = row.charge
          const amount = formatCharge(charge?.amounts, 'final')
          const consumption =
            amount === '—' && row.usage?.pending
              ? t('Awaiting billing results')
              : amount
          const time = row.finished_at || row.day
          let date = time ? formatShanghaiTimestamp(time).slice(0, 19) : '—'
          if (!row.finished_at) date = date.slice(0, 10)
          if (row.dispatch === 'storage') date = `${t('Billing hour')} ${date}`
          return (
            <details key={row.reference ?? index} className='group/receipt'>
              <summary
                className={`${lineGrid} hover:bg-muted/40 group-open/receipt:bg-primary/5 focus-visible:ring-ring cursor-pointer list-none break-words focus-visible:ring-2 [&::-webkit-details-marker]:hidden`}
              >
                <span className='text-muted-foreground text-xs'>{date}</span>
                <span className='row-start-1 min-w-0 [overflow-wrap:anywhere] md:row-auto'>
                  <b>{row.model || row.reference || '—'}</b>
                  <small className='text-muted-foreground block'>
                    {row.token_name || 'API Key'}{' '}
                    {row.token_id ? `#${row.token_id}` : '—'}
                  </small>
                </span>
                <PrimaryUsage row={row} />
                <span className='text-start md:text-end'>
                  <small className='text-muted-foreground block md:sr-only'>
                    {t('Contract discount')}
                  </small>
                  <ContractDiscount charge={charge} />
                </span>
                <strong className='col-start-2 row-start-1 text-end md:col-auto md:row-auto'>
                  <span className='sr-only'>
                    {t('Consumption amount (after discount)')}{' '}
                  </span>
                  {consumption}
                </strong>
                <span
                  className='text-primary w-5 justify-self-end text-center group-open/receipt:rotate-180'
                  aria-hidden
                >
                  ⌄
                </span>
              </summary>
              <div className='grid gap-3 p-3 md:grid-cols-[repeat(auto-fit,minmax(220px,1fr))]'>
                <MeterCell
                  receipt
                  usage={row.usage}
                  chargedImages={charge?.charged_images}
                />
                <section className='min-w-0 space-y-2 rounded-lg border p-3 break-words'>
                  <h3 className='font-semibold'>{t('Fee details')}</h3>
                  <div className='flex flex-wrap justify-between gap-1'>
                    {t('Amount before discount')}
                    <span>{formatCharge(charge?.amounts, 'original')}</span>
                  </div>
                  <div className='flex flex-wrap justify-between gap-1'>
                    {t('Contract discount')}
                    <span>
                      <ContractDiscount charge={charge} />
                    </span>
                  </div>
                  <div className='flex flex-wrap justify-between gap-1'>
                    {t('Consumption amount (after discount)')}
                    <b>{consumption}</b>
                  </div>
                  {charge?.expression && (
                    <details className='border-t pt-2 text-xs'>
                      <summary className='text-primary cursor-pointer'>
                        {t('Price expression')}
                      </summary>
                      <code className='mt-2 block break-all whitespace-pre-wrap'>
                        {charge.expression}
                      </code>
                    </details>
                  )}
                </section>
              </div>
              <div className='text-muted-foreground px-3 pb-4 break-all [&>div]:flex [&>div]:flex-wrap [&>div]:gap-x-4'>
                <RowIdentity row={row} />
              </div>
            </details>
          )
        })}
      </div>
    </>
  )
}
