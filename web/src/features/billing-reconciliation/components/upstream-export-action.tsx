import { useTranslation } from 'react-i18next'

import {
  createUpstreamExport,
  type CustomerExportSubmitPayload,
} from '../export-api'
import { BillingExportAction } from './billing-export-action'

export function UpstreamExportAction(props: {
  payload: CustomerExportSubmitPayload
  scope: string[]
  paused?: boolean
  available: boolean
  unavailableNotice?: string
  className?: string
}) {
  const { t } = useTranslation()
  return (
    <BillingExportAction
      upstreamBilling
      startTimestamp={props.payload.start_timestamp}
      statement={t('Upstream details')}
      scope={props.scope}
      description={t(
        'The CSV includes all records matching these filters across all pages.'
      )}
      notice={t(
        'A matching export is reused when its file is still available.'
      )}
      available={!props.paused && props.available}
      unavailableNotice={
        props.paused
          ? t(
              'Billing records are under maintenance. Try again when maintenance ends.'
            )
          : props.unavailableNotice
      }
      className={props.className}
      submit={() => createUpstreamExport(props.payload)}
    />
  )
}
