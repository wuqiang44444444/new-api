import type { TFunction } from 'i18next'

import type { BillingStatementRetention } from './types'

export function statementRetentionMessage(
  retention: BillingStatementRetention,
  t: TFunction
): string {
  switch (retention.retention_reason) {
    case 'revision_write_failed':
      return t('Billing source tracking write failed')
    case 'log_write_failed':
      return t('Settlement log write failed')
    case 'logs_cleaned':
      return t('Source logs partially cleaned; correction is blocked.')
    default:
      return t('Statement sources pending verification')
  }
}

export function statementRetentionExplanation(
  retention: BillingStatementRetention,
  t: TFunction
): string {
  switch (retention.retention_reason) {
    case 'revision_write_failed':
      return t(
        'The system failed to save a change to its billing source tracking records. Send the customer, billing month, and recorded time to engineering to investigate the database write failure.'
      )
    case 'log_write_failed':
      return t(
        'The system failed to save a settlement log. Ask engineering to reconcile settlement records against the logs and identify any missing entries.'
      )
    case 'logs_cleaned':
      return t(
        'A log cleanup removed some settlement records. Check backups or archived logs for the affected billing month before verifying completeness.'
      )
    default:
      return t(
        'The stored records do not identify the cause. Ask engineering to check the application logs and billing source records.'
      )
  }
}
