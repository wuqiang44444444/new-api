/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useMutation } from '@tanstack/react-query'
import { useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { createChannel, updateChannel } from '../api'
import {
  CHANNEL_TYPE_SEEDANCE_LINK,
  ERROR_MESSAGES,
  SUCCESS_MESSAGES,
} from '../constants'
import {
  ASSET_TENANT_BOUNDARY_FIELD_LABELS,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
  type AssetTenantBoundaryField,
  type ChannelFormValues,
} from '../lib'
import { createChannelOperationKey } from '../lib/channel-operation-key'
import type { Channel, UpdateChannelRequest } from '../types'

type UseChannelMutateFormParams = {
  currentRow?: Channel | null
  isEditing: boolean
  isMultiKeyChannel: boolean
  editorSnapshot?: Channel
  onSuccess: () => void
}

const SENSITIVE_UPDATE_FIELDS = [
  'type',
  'key',
  'base_url',
  'openai_organization',
  'param_override',
  'header_override',
  'setting',
  'settings',
  'other',
] satisfies (keyof Channel)[]

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

function getErrorMessage(error: unknown): string | undefined {
  if (error instanceof Error && typeof error.message === 'string') {
    return error.message
  }

  if (!isRecord(error)) return undefined

  const response = error.response
  if (isRecord(response)) {
    const data = response.data
    if (isRecord(data)) {
      const message = data.message
      if (typeof message === 'string') return message
    }
  }

  const message = error.message
  if (typeof message === 'string') return message
  return undefined
}

function getErrorCode(error: unknown): string | undefined {
  if (!isRecord(error)) return undefined
  const response = error.response
  if (!isRecord(response) || !isRecord(response.data)) return undefined
  const errorCode = response.data.error_code
  return typeof errorCode === 'string' ? errorCode : undefined
}

function getChangedFields(error: unknown): AssetTenantBoundaryField[] {
  if (!isRecord(error)) return []
  const response = error.response
  if (!isRecord(response) || !isRecord(response.data)) return []
  const changedFields = response.data.changed_fields
  if (!Array.isArray(changedFields)) return []
  return changedFields.filter(
    (field): field is AssetTenantBoundaryField =>
      typeof field === 'string' && field in ASSET_TENANT_BOUNDARY_FIELD_LABELS
  )
}

// Compare normalized API fields so controls that share a JSON setting
// cannot submit an untouched snapshot along with an unrelated edit.
export function seedanceChannelPatch(
  data: ChannelFormValues,
  baseline: Channel,
  id: number
): UpdateChannelRequest {
  const current = transformFormDataToUpdatePayload(data, id)
  const previous = transformFormDataToUpdatePayload(
    transformChannelToFormDefaults(baseline),
    id
  )
  for (const field of Object.keys(current) as (keyof UpdateChannelRequest)[]) {
    if (
      field === 'id' ||
      field === 'seedance_plugin_version' ||
      field === 'key' ||
      field === 'asset_credential'
    ) {
      continue
    }
    if (JSON.stringify(current[field]) === JSON.stringify(previous[field])) {
      delete current[field]
    }
  }
  for (const field of [
    'model_mapping',
    'remark',
    'tag',
    'status_code_mapping',
    'test_model',
    'param_override',
    'header_override',
  ] as const) {
    if (field in current && (current[field] == null || current[field] === '')) {
      current[field] = ''
    }
  }
  return current
}

export function useChannelMutateForm(props: UseChannelMutateFormParams) {
  const { t } = useTranslation()
  const saveId = useRef<{ key: string; intent: string } | undefined>(undefined)
  const currentUser = useAuthStore((s) => s.auth.user)
  const canEditSensitive = hasPermission(
    currentUser,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
  )

  const operationKey = (payload: unknown) => {
    const intent = JSON.stringify(payload)
    if (saveId.current && saveId.current.intent !== intent) {
      throw createServerError(
        {
          message: t('Save result pending confirmation'),
          error_code: 'save_unconfirmed',
        },
        t('Save result pending confirmation')
      )
    }
    saveId.current ??= { key: createChannelOperationKey(), intent }
    return saveId.current.key
  }

  return useMutation({
    mutationFn: async (
      data: ChannelFormValues
    ): Promise<{ messageKey: string; channelId?: number }> => {
      const seedance = data.type === CHANNEL_TYPE_SEEDANCE_LINK
      if (props.isEditing && props.currentRow) {
        const baseline = props.editorSnapshot
        const payload =
          seedance && baseline
            ? seedanceChannelPatch(data, baseline, props.currentRow.id)
            : transformFormDataToUpdatePayload(data, props.currentRow.id)
        if (!data.key?.trim()) {
          delete payload.key
        }
        if (!canEditSensitive) {
          for (const field of SENSITIVE_UPDATE_FIELDS) {
            delete payload[field]
          }
          delete payload.asset_credential
        }
        const payloadWithKeyMode =
          canEditSensitive &&
          props.isMultiKeyChannel &&
          data.key?.trim() &&
          data.key_mode
            ? {
                ...payload,
                key_mode: data.key_mode,
              }
            : payload

        const request = {
          ...payloadWithKeyMode,
          ...(canEditSensitive && props.isMultiKeyChannel
            ? { multi_key_mode: data.multi_key_type }
            : {}),
        }
        const revision = seedance
          ? props.editorSnapshot?.seedance_revision
          : undefined
        const response = await updateChannel(
          props.currentRow.id,
          request,
          seedance ? operationKey({ request, revision }) : undefined,
          revision
        )
        if (!response.success) {
          throw createServerError(response, t(ERROR_MESSAGES.UPDATE_FAILED))
        }
        return {
          messageKey: data.confirm_asset_tenant_replacement
            ? 'Channel updated and asset tenant replaced successfully'
            : SUCCESS_MESSAGES.UPDATED,
        }
      }

      const payload = transformFormDataToCreatePayload(data)
      const response = await createChannel(
        payload,
        seedance ? operationKey(payload) : undefined
      )
      if (!response.success) {
        throw createServerError(response, t(ERROR_MESSAGES.CREATE_FAILED))
      }
      // A login plugin opens its login dialog on the new channel.
      return {
        messageKey: SUCCESS_MESSAGES.CREATED,
        channelId: response.data?.ids?.[0],
      }
    },
    onSuccess: (result) => {
      saveId.current = undefined
      toast.success(t(result.messageKey))
      props.onSuccess()
    },
    onError: (error: unknown) => {
      const errorCode = getErrorCode(error)
      const response =
        isRecord(error) && isRecord(error.response)
          ? error.response.data
          : undefined
      const requestId =
        isRecord(response) && typeof response.request_id === 'string'
          ? response.request_id
          : undefined
      // A definite server response permits a corrected request. With no
      // response, retain the original intent for the idempotent retry.
      if (response && errorCode !== 'save_unconfirmed') {
        saveId.current = undefined
      }
      if (errorCode === 'save_unconfirmed') {
        toast.error(t('Save result pending confirmation'), {
          description: requestId,
        })
        return
      }
      if (errorCode === 'default_asset_group_unconfirmed') {
        toast.error(
          t('Default group preparation failed. Configuration was not saved.'),
          { description: requestId }
        )
        return
      }
      if (errorCode === 'asset_tenant_boundary_immutable') {
        toast.error(
          t(
            'The channel type cannot be changed after an asset tenant is established.'
          )
        )
        return
      }
      if (errorCode === 'asset_tenant_replacement_unconfirmed') {
        const fieldLabels = getChangedFields(error).map((field) =>
          t(ASSET_TENANT_BOUNDARY_FIELD_LABELS[field])
        )
        toast.error(
          fieldLabels.length > 0
            ? t(
                'Confirm the asset tenant replacement before saving changes to: {{fields}}.',
                { fields: fieldLabels.join(', ') }
              )
            : t(
                'Confirm the asset tenant replacement before saving boundary changes.'
              )
        )
        return
      }
      if (errorCode === 'asset_tenant_rotation_unconfirmed') {
        toast.error(
          t(
            'Credential rotation requires confirmation that the upstream asset tenant is unchanged.'
          )
        )
        return
      }
      toast.error(getErrorMessage(error) || t(ERROR_MESSAGES.CREATE_FAILED))
    },
  })
}
