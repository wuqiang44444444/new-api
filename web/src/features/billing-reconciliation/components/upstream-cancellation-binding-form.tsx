import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'

import {
  saveHistoricalUpstreamUsage,
  type HistoricalUpstreamUsageBinding,
  type UpstreamCancellationScope,
} from '../upstream-cancellation-api'

function parseBindings(
  value: string
): HistoricalUpstreamUsageBinding['bindings'] | null {
  const lines = value
    .trim()
    .split(/\r?\n/)
    .filter((line) => line.trim() !== '')
  if (lines.length === 0 || lines.length > 1000) return null
  const rows: HistoricalUpstreamUsageBinding['bindings'] = []
  for (const line of lines) {
    const fields = line.split(',').map((field) => field.trim())
    const [logId, requestId, callId] = fields
    if (
      fields.length !== 3 ||
      !/^[1-9]\d{0,18}$/.test(logId) ||
      !requestId ||
      requestId.length > 64 ||
      !/^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/.test(callId)
    ) {
      return null
    }
    rows.push({ log_id: logId, request_id: requestId, call_id: callId })
  }
  return rows
}

export function UpstreamCancellationBindingForm(props: {
  scope: UpstreamCancellationScope
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const [evidence, setEvidence] =
    useState<HistoricalUpstreamUsageBinding['evidence']>('supplier_mapping')
  const [reference, setReference] = useState('')
  const [slot, setSlot] = useState('')
  const [mapping, setMapping] = useState('')
  const [invalid, setInvalid] = useState(false)
  const save = useMutation({
    mutationFn: (input: HistoricalUpstreamUsageBinding) =>
      saveHistoricalUpstreamUsage(props.scope, input),
    onSuccess: () => {
      setMapping('')
      props.onSaved()
    },
  })

  return (
    <details className='space-y-2 text-sm'>
      <summary className='cursor-pointer font-medium'>
        {t('Bind historical upstream calls')}
      </summary>
      <form
        className='space-y-2'
        onSubmit={(event) => {
          event.preventDefault()
          const bindings = parseBindings(mapping)
          const keySlot = Number(slot)
          save.reset()
          if (!bindings || !Number.isSafeInteger(keySlot) || keySlot < 0) {
            setInvalid(true)
            return
          }
          setInvalid(false)
          save.mutate({
            bindings,
            evidence,
            evidence_ref: reference.trim(),
            key_slot: keySlot,
          })
        }}
      >
        <p className='text-muted-foreground'>
          {t(
            'Use original response headers or a supplier-verified mapping. Each line must contain the log ID, local request ID, and upstream call ID, separated by commas.'
          )}
        </p>
        <label className='block space-y-1'>
          <span>{t('Mapping evidence')}</span>
          <NativeSelect
            value={evidence}
            onChange={(event) =>
              setEvidence(
                event.target.value as HistoricalUpstreamUsageBinding['evidence']
              )
            }
          >
            <NativeSelectOption value='supplier_mapping'>
              {t('Supplier-verified mapping')}
            </NativeSelectOption>
            <NativeSelectOption value='original_response_header'>
              {t('Original response header')}
            </NativeSelectOption>
          </NativeSelect>
        </label>
        <label className='block space-y-1'>
          <span>{t('Evidence reference')}</span>
          <Input
            value={reference}
            onChange={(event) => setReference(event.target.value)}
            maxLength={128}
            required
          />
        </label>
        <label className='block space-y-1'>
          <span>{t('Original upstream key slot')}</span>
          <Input
            type='number'
            min={1}
            step={1}
            value={slot}
            onChange={(event) => setSlot(event.target.value)}
            placeholder={t('Leave blank for a single-key channel')}
          />
        </label>
        <label className='block space-y-1'>
          <span>{t('Verified call mappings')}</span>
          <Textarea
            value={mapping}
            onChange={(event) => setMapping(event.target.value)}
            maxLength={236000}
            required
          />
        </label>
        <Button type='submit' variant='outline' disabled={save.isPending}>
          {t('Save verified mappings')}
        </Button>
        {invalid && (
          <p role='alert' className='text-destructive'>
            {t('Invalid historical upstream usage mapping')}
          </p>
        )}
        {save.isError && (
          <p role='alert' className='text-destructive'>
            {save.error.message}
          </p>
        )}
        {save.data && (
          <p role='status'>
            {t('Saved {{count}} upstream call mappings.', {
              count: save.data.bound,
            })}
          </p>
        )}
      </form>
    </details>
  )
}
