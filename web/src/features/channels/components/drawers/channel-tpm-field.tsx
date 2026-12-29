import type { Control } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

import {
  CHANNEL_TYPE_ASYNC_IMAGE,
  CHANNEL_TYPE_AZURE_BATCH,
  CHANNEL_TYPE_MINIMAX_LINK,
  CHANNEL_TYPE_SEEDANCE_LINK,
  CHANNEL_TYPE_TASK_PLUGIN,
} from '../../constants'
import type { ChannelFormValues } from '../../lib/channel-form'

export function ChannelTPMField(props: {
  control: Control<ChannelFormValues>
  type: number
  provider?: boolean
}) {
  const { t } = useTranslation()
  if (
    props.type === CHANNEL_TYPE_ASYNC_IMAGE ||
    props.type === CHANNEL_TYPE_AZURE_BATCH ||
    props.type === CHANNEL_TYPE_SEEDANCE_LINK ||
    props.type === CHANNEL_TYPE_MINIMAX_LINK ||
    (props.type === CHANNEL_TYPE_TASK_PLUGIN && !props.provider)
  ) {
    return null
  }

  return (
    <FormField
      control={props.control}
      name='tpm_limit'
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t('Input TPM limit')}</FormLabel>
          <FormControl>
            <Input
              {...field}
              type='number'
              min={0}
              step={1}
              max={Number.MAX_SAFE_INTEGER}
              placeholder='0'
              value={field.value ?? ''}
              onChange={(e) => field.onChange(Number(e.target.value))}
            />
          </FormControl>
          <FormDescription>
            {t(
              'Estimated input tokens per 60 seconds for synchronous text requests, shared across all models and keys on this channel. Set to 0 for unlimited. Requires Redis when enabled.'
            )}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
