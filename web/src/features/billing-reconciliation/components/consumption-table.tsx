import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { Button } from '@/components/ui/button'

import type { ReportView, ReportRow, ReportGroup } from '../consumption'
import { formatShanghaiTimestamp } from '../upstream-reconciliation-utils'
import { ChargeCell, MeterCell, RowIdentity } from './consumption-cells'

export function ConsumptionTable({
  view,
  group,
  open,
  rows,
}: {
  view: ReportView
  group: ReportGroup
  open: (group: ReportGroup, row: ReportRow) => void
  rows: ReportRow[]
}) {
  const { t } = useTranslation()
  const receiptStatus = {
    included: t('Receipt included'),
    pending: t('Receipt pending'),
  }
  function canDrill(row: ReportRow) {
    switch (group) {
      case 'day':
        return !!row.day
      case 'customer':
      case 'rank':
        return !!row.user_id
      case 'key':
        return (
          !!row.user_id && !!row.app_id && !!row.token_id && !!row.token_name
        )
      case 'model':
        return !!row.model
      case 'provider':
        return (
          !!row.upstream?.channel_id &&
          !!row.upstream.address_id &&
          !!row.upstream.provider &&
          !!row.upstream.protocol
        )
      case 'channel':
        return !!row.upstream?.channel_id && !!row.upstream.address_id
      default:
        return false
    }
  }
  const columns: StaticDataTableColumn<ReportRow>[] = [
    {
      id: 'scope',
      header: t('Record'),
      cell: (row) => <RowIdentity row={row} />,
    },
    {
      id: 'charge',
      header: t('Customer charges'),
      cell: (row) => <ChargeCell charge={row.charge} />,
    },
    {
      id: 'usage',
      header: t('Billed usage'),
      cell: (row) => <MeterCell usage={row.usage} />,
    },
  ]
  if (view === 'upstream') {
    columns.push({
      id: 'upstream',
      header: t('Upstream usage'),
      cell: ({ upstream: u }) =>
        u && (
          <>
            <div>
              {u.channel_id} {u.address} {u.provider} {u.protocol}
            </div>
            {u.test && t('Test traffic')}
            {u.receipt_status && <div>{receiptStatus[u.receipt_status]}</div>}
            {u.finished_at && (
              <div>{formatShanghaiTimestamp(u.finished_at)}</div>
            )}
            {u.present && (
              <div>
                {t('Paired calls')} {u.paired}
              </div>
            )}
            <MeterCell upstream usage={u.usage} present={u.present} />
          </>
        ),
    })
  }
  if (group !== 'detail' && group !== 'total') {
    columns.push({
      id: 'details',
      header: t('Details'),
      cell: (row) => (
        <Button
          variant='link'
          disabled={!canDrill(row)}
          onClick={() => open('detail', row)}
        >
          {t('Consumption details')}
        </Button>
      ),
    })
  }
  return (
    <StaticDataTable
      data={rows}
      columns={columns}
      emptyContent={t('No published values')}
    />
  )
}
