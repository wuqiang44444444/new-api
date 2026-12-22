import { useTranslation } from 'react-i18next'

import type { ReportRow, ReportView } from '../consumption'
import { MeterCell, RowIdentity } from './consumption-cells'
import { ReportGrid, type ReportColumn } from './report-grid'
import { StatementLines } from './statement-lines'

export function ConsumptionTable(props: {
  rows: ReportRow[]
  view: ReportView
}) {
  const { t } = useTranslation()
  if (props.view !== 'upstream') return <StatementLines rows={props.rows} />
  const columns: ReportColumn<ReportRow>[] = [
    {
      id: 'record',
      header: t('Record reference'),
      cell: (r) => <RowIdentity row={r} upstream />,
    },
  ]
  columns.push({
    id: 'source',
    header: t('Request Model'),
    cell: ({ model, upstream: u }) =>
      u && (
        <div className='wrap-anywhere whitespace-normal'>
          <div>{model || '—'}</div>
          {u.provider && u.provider !== model && (
            <small className='text-muted-foreground block'>
              {t('Provider model')} · {u.provider}
            </small>
          )}
          <small className='text-muted-foreground block'>
            {[u.channel_name, u.channel_id && `#${u.channel_id}`, u.host]
              .filter(Boolean)
              .join(' · ')}
          </small>
          {u.address?.startsWith('http') && (
            <small className='text-muted-foreground block'>
              {t('Historical address')} · {u.address}
            </small>
          )}
          {u.test && t('Test traffic')}
          {u.receipt_status === 'pending' &&
            t('Upstream receipts not returned')}
        </div>
      ),
  })
  columns.push({
    id: 'usage',
    header: t('Upstream usage'),
    cell: (r) => (
      <MeterCell
        upstream
        usage={r.upstream?.usage}
        present={r.upstream?.present}
      />
    ),
  })
  return <ReportGrid rows={props.rows} columns={columns} />
}
