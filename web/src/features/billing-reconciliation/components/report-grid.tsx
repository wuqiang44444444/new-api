import { useTranslation } from 'react-i18next'

import {
  staticDataTableClassNames,
  type StaticDataTableColumn,
  StaticDataTable,
} from '@/components/data-table'
import { useIsMobile } from '@/hooks/use-mobile'
import { cn } from '@/lib/utils'

export type ReportColumn<R> = StaticDataTableColumn<R>
export function ReportGrid<
  R extends {
    key?: string
    reference?: string
    model?: string
    user_id?: number
    day?: number
    token_id?: number
    token_name?: string
    app_id?: number
    upstream?: { channel_id?: number; address_id?: number; provider?: string }
  },
>(props: { overview?: boolean; rows: R[]; columns: ReportColumn<R>[] }) {
  const mobile = useIsMobile()
  const { t } = useTranslation()
  if (!mobile || !props.rows.length) {
    return (
      <StaticDataTable
        className={
          props.overview
            ? staticDataTableClassNames.embeddedContainer
            : 'shrink-0'
        }
        headerRowClassName={props.overview ? 'border-t bg-muted/50' : undefined}
        tableClassName={
          props.overview
            ? '[&_th]:text-xs [&_th]:text-muted-foreground [&_td]:text-[13px] [&_td]:font-normal [&_td_strong]:font-semibold [&_td_small]:text-xs [&_td_small]:text-muted-foreground [&_:is(td,th)]:first:ps-5 [&_:is(td,th)]:last:pe-5 [&_td_button]:px-1 [&_th_button]:px-0'
            : undefined
        }
        data={props.rows}
        columns={props.columns.map((c, i) => ({
          ...c,
          className: i ? 'text-end' : '',
          cellClassName:
            i && c.id !== 'usage'
              ? 'text-end tabular-nums'
              : 'max-w-xs whitespace-normal break-words',
        }))}
        emptyContent={t('No published values')}
      />
    )
  }
  return (
    <div
      className={
        props.overview
          ? 'divide-y border-t'
          : 'shrink-0 divide-y rounded-xl border'
      }
    >
      {props.rows.map((row, i) => (
        <dl
          className={
            props.overview
              ? 'space-y-1.5 p-3 text-sm tabular-nums'
              : 'grid grid-cols-2 gap-3 p-3 text-sm tabular-nums'
          }
          key={
            row.key ??
            row.reference ??
            JSON.stringify([
              row.model,
              row.user_id,
              row.day,
              row.app_id,
              row.token_id,
              row.token_name,
              row.upstream?.channel_id,
              row.upstream?.address_id,
              row.upstream?.provider,
            ])
          }
        >
          {props.columns.map((c, j) => (
            <div
              className={cn(
                'min-w-0 break-words',
                !props.overview &&
                  (j === 0 || c.id === 'usage') &&
                  'col-span-2',
                props.overview &&
                  'flex items-center justify-between gap-3 wrap-anywhere first:block first:pb-1 first:text-base first:font-semibold [&:first-child>dt]:sr-only [&:not(:first-child)>dd]:text-end [&>dd]:min-w-0 [&>dt]:max-w-1/2'
              )}
              key={c.id}
            >
              <dt className='text-muted-foreground text-xs'>{c.header}</dt>
              <dd>{c.cell?.(row, i)}</dd>
            </div>
          ))}
        </dl>
      ))}
    </div>
  )
}
