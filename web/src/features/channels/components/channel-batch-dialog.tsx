import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { FormProvider, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'

import {
  getTaskPluginOptions,
  saveChannelBatch,
  type ChannelBatchEdit,
} from '../api'
import { CHANNEL_TYPE_TASK_PLUGIN, ERROR_MESSAGES } from '../constants'
import { channelsQueryKeys } from '../lib/channel-actions'
import {
  batchFields,
  requestPatch,
  type BatchDraft,
} from '../lib/channel-batch-settings'
import { channelFormSchema } from '../lib/channel-form'
import { parseChannelSettings } from '../lib/channel-utils'
import { collectDisallowedStatusCodeRedirects } from '../lib/status-code-risk-guard'
import type { Channel } from '../types'
import { BatchProxyFields, BatchRequestField } from './channel-batch-fields'
import {
  PassthroughWarningDialog,
  type PassthroughKind,
} from './dialogs/passthrough-warning-dialog'
import { StatusCodeRiskDialog } from './dialogs/status-code-risk-dialog'

export type BatchSelection = {
  kind: 'proxy' | 'request'
  channels: Pick<Channel, 'id' | 'type' | 'setting'>[]
}
type Confirmation = {
  edit: ChannelBatchEdit
  warnings: (PassthroughKind | 'status')[]
  codes: string[]
}

export function ChannelBatchDialog(
  props: BatchSelection & {
    canBind: boolean
    onClose: () => void
    onSuccess: () => void
  }
) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [error, setError] = useState('')
  const [confirmation, setConfirmation] = useState<Confirmation>()
  const form = useForm<BatchDraft>({
    defaultValues: {
      proxy: '',
      clear: false,
      values: {},
      modes: {},
      plugins: [],
    },
  })
  const proxy = props.kind === 'proxy'
  const ids = props.channels.map((ch) => ch.id)
  const options = useQuery({
    queryKey: ['task-plugin-options'],
    queryFn: getTaskPluginOptions,
    enabled:
      !proxy &&
      props.canBind &&
      props.channels.some((ch) => ch.type === CHANNEL_TYPE_TASK_PLUGIN),
    meta: { errorToast: false },
  })
  const fields = batchFields.filter((field) => {
    if (field.kind === 'plugins') return props.canBind
    if (!field.supports) return true
    return props.channels.every((ch) => {
      if (ch.type !== CHANNEL_TYPE_TASK_PLUGIN) return field.supports?.(ch.type)
      const plugin = options.data?.find(
        (p) => p.key === parseChannelSettings(ch.setting).task_plugin_key
      )
      if (field.key === 'responses_websocket_enabled') {
        return plugin?.responsesWebsocket
      }
      return plugin?.provider && field.supports?.(ch.type)
    })
  })
  const mutation = useMutation({
    mutationFn: (edit: ChannelBatchEdit) => saveChannelBatch(ids, edit),
    onError: (err) => handleServerError(err),
    onSuccess: async (result) => {
      if (!result.success) {
        const field = fields.find((item) => item.key === result.error)
        let message = t(
          'Batch update failed. Check the selection and settings, then retry.'
        )
        if (field) {
          message = t('Check the value for {{field}}.', {
            field: t(field.label),
          })
        }
        if (result.error === 'permission') {
          message = t('No permission to perform this action')
        }
        if (result.error === 'limit') {
          message = t(
            'Select fewer channels or reduce the size of the settings.'
          )
        }
        setError(message)
        return
      }
      toast.success(t('Updated {{count}} channels.', { count: ids.length }))
      props.onSuccess()
      await client.invalidateQueries({ queryKey: channelsQueryKeys.all })
    },
  })
  const submit = form.handleSubmit((draft) => {
    setError('')
    if (proxy) {
      if (draft.clear) return mutation.mutate({ clear: true })
      const address = draft.proxy.trim()
      if (
        !address ||
        !channelFormSchema.shape.proxy.safeParse(address).success
      ) {
        return setError(t(ERROR_MESSAGES.INVALID_PROXY))
      }
      return mutation.mutate({ proxy: address })
    }
    const result = requestPatch(fields, draft)
    if (result.field) {
      return setError(`${t(result.field.label)} · ${t(result.error)}`)
    }
    const patch = result.patch
    if (!patch || !Object.keys(patch).length) return
    const warnings: Confirmation['warnings'] = []
    const codes = collectDisallowedStatusCodeRedirects(
      JSON.stringify(patch.status_code_mapping ?? {})
    )
    if (codes.length) warnings.push('status')
    if (patch.pass_through_body_enabled) warnings.push('body')
    if (
      Object.keys(patch.header_override ?? {}).some((name) =>
        /^(\*|re:|regex:)/i.test(name.trim())
      )
    ) {
      warnings.push('headers')
    }
    if (warnings.length) {
      return setConfirmation({ edit: { fields: patch }, codes, warnings })
    }
    mutation.mutate({ fields: patch })
  })
  const confirm = () => {
    if (!confirmation) return
    const warnings = confirmation.warnings.slice(1)
    if (warnings.length) {
      setConfirmation({ ...confirmation, warnings })
      return
    }
    setConfirmation(undefined)
    mutation.mutate(confirmation.edit)
  }
  const modes = form.watch('modes')
  const clearProxy = proxy && form.watch('clear')
  const hasChanges = proxy
    ? clearProxy || !!form.watch('proxy').trim()
    : fields.some(({ key }) => modes[key] && modes[key] !== 'keep')
  const warning = confirmation?.warnings[0]
  const close = () => {
    if (!mutation.isPending) props.onClose()
  }
  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open) close()
        }}
        title={
          proxy ? t('Proxy settings') : t('Batch edit request and response')
        }
        description={`${t('Selected {{count}} channels', {
          count: ids.length,
        })} · ${ids
          .slice(0, 12)
          .map((id) => `#${id}`)
          .join(', ')}${ids.length > 12 ? ' …' : ''}`}
        contentClassName={proxy ? 'sm:max-w-lg' : 'sm:max-w-3xl'}
        footer={
          <>
            {error && (
              <p
                role='alert'
                className='text-destructive me-auto self-center text-sm'
              >
                {error}
              </p>
            )}
            <Button
              variant='outline'
              disabled={mutation.isPending}
              onClick={close}
            >
              {t('Cancel')}
            </Button>
            <Button
              variant={clearProxy ? 'destructive' : 'default'}
              disabled={!hasChanges || mutation.isPending}
              onClick={() => void submit()}
            >
              {clearProxy ? t('Clear proxy') : t('Save changes')}
            </Button>
          </>
        }
      >
        <FormProvider {...form}>
          <fieldset disabled={mutation.isPending}>
            {proxy ? (
              <BatchProxyFields />
            ) : (
              <>
                <p className='text-muted-foreground mb-2 text-sm'>
                  {t(
                    'Only shared options are shown. Replace overwrites the entire field. Other fields stay unchanged.'
                  )}
                </p>
                <div className='divide-y'>
                  {fields.map((field) => (
                    <BatchRequestField key={field.key} field={field} />
                  ))}
                </div>
              </>
            )}
          </fieldset>
        </FormProvider>
      </Dialog>
      {warning === 'status' && (
        <StatusCodeRiskDialog
          open
          detailItems={confirmation?.codes ?? []}
          onOpenChange={(open) => {
            if (!open) setConfirmation(undefined)
          }}
          onConfirm={confirm}
        />
      )}
      {(warning === 'body' || warning === 'headers') && (
        <PassthroughWarningDialog
          key={warning}
          open
          channelType={props.channels[0].type}
          kind={warning}
          handleConfirm={confirm}
          onOpenChange={(open) => {
            if (!open) setConfirmation(undefined)
          }}
        />
      )}
    </>
  )
}
