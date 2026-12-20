import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'

import {
  defaultStatementColumns,
  statementColumnGroups,
  type StatementColumns,
} from '../statement-columns'

const summaryRequired = [
  'Level',
  'Customer ID',
  'Customer',
  'Start date',
  'End date',
  'Billing date',
  'Currency',
  'Consumption amount (after discount)',
  'Statement line items',
  'Calls',
  'Missing charge rows',
]
const detailRequired = [
  'Billing date',
  'Event time',
  'Reference',
  'Model',
  'Key',
  'Billing mode',
  'Unit',
  'Currency',
  'Consumption amount (after discount)',
]
const upstreamRequired = [
  'Record',
  'Date',
  'Status',
  'Reference',
  'Channel',
  'Domain / IP',
  'Historical address',
  'Test traffic',
  'Provider model',
  'Protocol',
  'Usage status',
  'Upstream completion (Unix)',
  'Paired',
  'Reported upstream usage',
]

export function StatementColumnPicker(props: {
  value: StatementColumns
  onChange: (value: StatementColumns) => void
  variant: 'statement' | 'all-customers' | 'upstream'
}) {
  const { t } = useTranslation()
  const { value, onChange, variant } = props
  const statement = variant === 'statement'
  const upstream = variant === 'upstream'
  const detailFields =
    variant === 'all-customers'
      ? [...detailRequired, 'Customer ID', 'Customer']
      : detailRequired
  const defaultDetails = upstream
    ? ['request_type']
    : defaultStatementColumns.detail_columns
  let title = t('Detail columns')
  if (statement) {
    const summary = summaryRequired.length + value.summary_columns.length
    title = value.summary_only
      ? t('Summary {{summary}} columns', { summary })
      : t('Summary {{summary}} columns · Details {{detail}} columns', {
          summary,
          detail: detailRequired.length + value.detail_columns.length,
        })
  }
  const change = (
    group: 'summary_columns' | 'detail_columns',
    key: string,
    checked: boolean
  ) => {
    onChange({
      ...value,
      [group]: checked
        ? [...value[group], key]
        : value[group].filter((item) => item !== key),
    })
  }
  return (
    <details className='max-h-64 overflow-y-auto rounded-md border px-3 py-2 text-sm'>
      <summary className='cursor-pointer'>
        {t('Choose columns')} · {title}
      </summary>
      <div className='flex flex-wrap gap-2 py-2'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() =>
            onChange({ ...value, summary_columns: [], detail_columns: [] })
          }
        >
          {t('Essential columns only')}
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          onClick={() =>
            onChange({
              ...value,
              summary_columns: defaultStatementColumns.summary_columns,
              detail_columns: value.summary_only ? [] : defaultDetails,
            })
          }
        >
          {t('Restore default columns')}
        </Button>
      </div>
      {(['summary', 'detail'] as const).map((category) => {
        if (
          (category === 'summary' && !statement) ||
          (category === 'detail' && value.summary_only)
        ) {
          return null
        }
        const name =
          category === 'summary' ? 'summary_columns' : 'detail_columns'
        let required = category === 'summary' ? summaryRequired : detailFields
        if (upstream) required = upstreamRequired
        const groups = upstream
          ? { Request: [['request_type', 'Request type']] }
          : statementColumnGroups[category]
        return (
          <fieldset key={category} className='space-y-1 py-1'>
            <legend className='font-medium'>
              {category === 'summary'
                ? t('Summary columns')
                : t('Detail columns')}
            </legend>
            <p>{t('Required columns')}</p>
            <ul className='grid gap-x-3 ps-2 sm:grid-cols-2'>
              {required.map((key) => (
                <li key={key}>{t(key)}</li>
              ))}
            </ul>
            {Object.entries(groups).map(([group, options]) => {
              const selectable = options.filter(
                ([key]) =>
                  variant !== 'all-customers' ||
                  (key !== 'customer_id' && key !== 'customer_name')
              )
              return (
                <details
                  key={group}
                  open={group === 'Pricing' ? true : undefined}
                >
                  <summary className='text-muted-foreground cursor-pointer'>
                    {t(group)}
                  </summary>
                  <div className='grid gap-x-3 gap-y-2 py-2 ps-2 sm:grid-cols-2'>
                    {selectable.map(([key, label]) => (
                      <label
                        key={key}
                        className='flex cursor-pointer items-center gap-2'
                      >
                        <Checkbox
                          checked={value[name].includes(key)}
                          onCheckedChange={(checked) =>
                            change(name, key, checked)
                          }
                        />
                        {t(label)}
                      </label>
                    ))}
                  </div>
                </details>
              )
            })}
          </fieldset>
        )
      })}
    </details>
  )
}
