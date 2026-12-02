import { useTranslation } from 'react-i18next'

import type { UpstreamCancellationDetail, UpstreamUsageTokens } from '../types'
import { formatStatementUsage } from '../upstream-statement-utils'

export function UpstreamConfirmedUsage(props: {
  final?: UpstreamUsageTokens
  delta?: UpstreamUsageTokens
  count?: number
  total?: number
  local?: UpstreamUsageTokens
  receipt?: UpstreamCancellationDetail['receipt']
}) {
  const { t, i18n } = useTranslation()
  const final = props.final
  const format = (n: number) => formatStatementUsage(n, i18n?.language || 'en')
  const metrics = [
    ['input_tokens', t('Input tokens')],
    ['output_tokens', t('Output tokens')],
    ['cache_read_tokens', t('Cache read tokens')],
    ['cache_write_tokens', t('Cache write tokens')],
  ] as const
  const extra = [
    [t('5m cache write tokens'), props.receipt?.cache_creation_5m_tokens],
    [t('30m cache write tokens'), props.receipt?.cache_creation_30m_tokens],
    [t('1h cache write tokens'), props.receipt?.cache_creation_1h_tokens],
    [t('12h cache write tokens'), props.receipt?.cache_creation_12h_tokens],
    [t('Image input tokens'), props.receipt?.image_input_tokens],
    [t('Image output tokens'), props.receipt?.image_output_tokens],
  ] as const
  return (
    <details className='text-xs tabular-nums'>
      <summary className='text-muted-foreground focus-visible:ring-ring w-fit cursor-pointer rounded-sm focus-visible:ring-2'>
        {t('Confirmed upstream usage')}
        {props.count != null && props.total != null && (
          <>
            {' '}
            · {format(props.count)}/{format(props.total)}
          </>
        )}
      </summary>
      {final ? (
        <div>
          {metrics.map(([key, label]) => {
            const delta = props.delta?.[key]
            return (
              <div key={key}>
                {label}{' '}
                {props.local && (
                  <>
                    {t('Recorded locally')}{' '}
                    {props.local[key] == null
                      ? t('Not recorded')
                      : format(props.local[key])}{' '}
                    · {t('Upstream')}{' '}
                  </>
                )}
                {final[key] == null ? t('Not recorded') : format(final[key])}
                {delta != null && (
                  <>
                    {' '}
                    · {t('Difference')} {delta > 0 ? '+' : ''}
                    {format(delta)}
                  </>
                )}
              </div>
            )
          })}
          {extra.map(([label, count]) =>
            count == null ? null : (
              <div key={label}>
                {label} {format(count)}
              </div>
            )
          )}
        </div>
      ) : (
        <div>{t('Awaiting final upstream usage')}</div>
      )}
    </details>
  )
}
