import { useId, useState } from 'react'
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { JsonEditor } from '@/components/json-editor'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'

import type { BatchDraft, BatchField } from '../lib/channel-batch-settings'
import { ParamOverrideEditorDialog } from './dialogs/param-override-editor-dialog'
import { ChannelRequestPluginsField } from './drawers/channel-request-plugins-field'

const parameterTemplate = {
  operations: [
    {
      mode: 'move',
      from: 'max_tokens',
      to: 'max_completion_tokens',
      conditions: [{ path: 'max_tokens', mode: 'gt', value: 0 }],
    },
  ],
}

export function BatchProxyFields() {
  const { t } = useTranslation()
  const id = useId()
  const { watch, register, setValue } = useFormContext<BatchDraft>()
  const clear = watch('clear')
  return (
    <div className='grid gap-3'>
      <Label htmlFor={id}>{t('Proxy Address')}</Label>
      <Input
        {...register('proxy')}
        id={id}
        disabled={clear}
        autoComplete='off'
        placeholder='http://127.0.0.1:7890'
      />
      <p className='text-muted-foreground text-sm'>
        {t(
          'Network proxy for this channel (supports HTTP, HTTPS, SOCKS5, and SOCKS5H)'
        )}
      </p>
      <Label className='border-t pt-4'>
        <Checkbox
          checked={clear}
          onCheckedChange={(value) => setValue('clear', value === true)}
        />
        {t('Clear proxy for all selected channels')}
      </Label>
    </div>
  )
}

export function BatchRequestField({ field }: { field: BatchField }) {
  const { t } = useTranslation()
  const { watch, setValue, register } = useFormContext<BatchDraft>()
  const id = useId()
  const [visual, setVisual] = useState(false)
  const key = field.key
  const label = t(field.label)
  const mode = watch(`modes.${key}`) ?? 'keep'
  const value = watch(`values.${key}`) ?? ''
  const onChange = (text: string) => setValue(`values.${key}`, text)
  const options = [
    { value: 'keep', label: t('Keep unchanged') },
    ...(field.kind === 'flag'
      ? [
          { value: 'enable', label: t('Enable') },
          { value: 'disable', label: t('Disable') },
        ]
      : [
          { value: 'replace', label: t('Replace') },
          { value: 'clear', label: t('Clear') },
        ]),
  ]
  const placeholder =
    key === 'response_usage_filters'
      ? 'usage.cost\nusage.cost_nano_usd'
      : 'X-Gm-*\nRequest-Id'
  return (
    <div className='space-y-3 py-3'>
      <div className='flex items-center justify-between gap-3'>
        <Label htmlFor={id}>{label}</Label>
        <Select
          items={options}
          value={mode}
          onValueChange={(next) => {
            if (next) setValue(`modes.${key}`, next)
          }}
        >
          <SelectTrigger id={id} aria-label={label} className='w-36 shrink-0'>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {options.map((item) => (
              <SelectItem key={item.value} value={item.value}>
                {item.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      {mode === 'replace' && (
        <>
          {key === 'status_code_mapping' && (
            <JsonEditor
              value={value}
              onChange={onChange}
              keyLabel='Original Code'
              valueLabel='Mapped Code'
              keyPlaceholder='400'
              valuePlaceholder='500'
              template={{ '400': '500', '429': '503' }}
              valueType='string'
            />
          )}
          {key === 'param_override' && (
            <div className='flex flex-wrap gap-2'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => setVisual(true)}
              >
                {t('Visual edit')}
              </Button>
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={!!value.trim()}
                onClick={() =>
                  onChange(JSON.stringify(parameterTemplate, null, 2))
                }
              >
                {t('New Format Template')}
              </Button>
              {visual && (
                <ParamOverrideEditorDialog
                  open
                  value={value}
                  onOpenChange={setVisual}
                  onSave={onChange}
                />
              )}
            </div>
          )}
          {key === 'header_override' && (
            <div className='space-y-2'>
              <div className='flex flex-wrap gap-2'>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={!!value.trim()}
                  onClick={() =>
                    onChange(
                      JSON.stringify(
                        { 'X-Trace-Id': '{client_header:X-Trace-Id}' },
                        null,
                        2
                      )
                    )
                  }
                >
                  {t('Fill Template')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={!!value.trim()}
                  onClick={() =>
                    onChange(JSON.stringify({ '*': true }, null, 2))
                  }
                >
                  {t('Passthrough Template')}
                </Button>
              </div>
              <p className='text-muted-foreground text-sm'>
                {t(
                  'Use {api_key} for the channel key. Wildcard and regex rules may forward sensitive client headers such as api-key.'
                )}
              </p>
            </div>
          )}
          {(key === 'param_override' || key === 'header_override') && (
            <JsonCodeEditor
              ariaLabel={label}
              name={key}
              value={value}
              onChange={onChange}
              placeholder={
                key === 'param_override'
                  ? t(
                      'Override request parameters. Cannot override stream parameter.'
                    )
                  : t('Enter JSON to override request headers')
              }
            />
          )}
          {field.kind === 'plugins' && (
            <ChannelRequestPluginsField
              value={watch('plugins')}
              onChange={(next) => setValue('plugins', next)}
            />
          )}
          {(field.kind === 'lines' || field.kind === 'prompt') && (
            <Textarea
              {...register(`values.${key}`)}
              aria-label={label}
              className='font-mono'
              rows={4}
              placeholder={field.kind === 'lines' ? placeholder : undefined}
            />
          )}
        </>
      )}
    </div>
  )
}
