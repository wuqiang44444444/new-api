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
    header: t('Provider model'),
    cell: ({ upstream: u }) =>
      u && (
        <>
          <div>
            {u.provider} {u.protocol}
          </div>
          <div>
            #{u.channel_id} {u.host}
          </div>
          {u.address?.startsWith('http') && (
            <small className='text-muted-foreground block'>
              {t('Historical address')} · {u.address}
            </small>
          )}
          {u.test && t('Test traffic')}
          {u.receipt_status === 'pending' && t('Usage pending confirmation')}
        </>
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
