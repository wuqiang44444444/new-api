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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ClipboardCheck } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { formatNumber } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { reviewChannels } from '../api'
import { channelsQueryKeys } from '../lib/channel-actions'
import type { Channel } from '../types'
import { useChannels } from './channels-provider'

type ReviewProps = {
  channels: Channel[]
  onSuccess?: () => void
}

export function ChannelReviewAction(props: ReviewProps & { bulk?: boolean }) {
  const { t } = useTranslation()
  const user = useAuthStore((s) => s.auth.user)
  const [selected, setSelected] = useState<Channel[]>([])
  if (
    !props.channels.length ||
    !props.channels.every((channel) => channel.review_status === 'pending')
  ) {
    return null
  }
  if (
    !hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.READ
    ) ||
    !hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
    ) ||
    !hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.OPERATE
    )
  ) {
    return null
  }
  const label = props.bulk ? t('Review selected') : t('Review channels')
  return (
    <>
      <Button
        variant={props.bulk ? 'outline' : 'ghost'}
        size={props.bulk ? 'sm' : 'icon-sm'}
        disabled={props.channels.some((channel) => !channel.review_version)}
        aria-label={label}
        title={label}
        onClick={(event) => {
          event.stopPropagation()
          setSelected(props.channels)
        }}
      >
        {props.bulk ? label : <ClipboardCheck className='size-4' />}
      </Button>
      {selected.length > 0 && (
        <ChannelReviewDialog
          channels={selected}
          onClose={() => setSelected([])}
          onSuccess={props.onSuccess}
        />
      )}
    </>
  )
}

function ChannelReviewDialog(props: ReviewProps & { onClose: () => void }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const { sensitiveVisible } = useChannels()
  const mutation = useMutation({
    mutationFn: () => reviewChannels(props.channels),
    onSuccess: () => {
      toast.success(t('Channel review saved'))
      props.onClose()
      props.onSuccess?.()
    },
    onError: (error) => {
      handleServerError(error)
      props.onClose()
    },
    onSettled: () =>
      queryClient.invalidateQueries({ queryKey: channelsQueryKeys.all }),
  })
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) props.onClose()
      }}
      title={t('Review channels')}
      desc={t(
        'Check the {{count}} selected channels before submitting your decision.',
        { count: props.channels.length }
      )}
      disabled={!sensitiveVisible}
      isLoading={mutation.isPending}
      confirmText={t('Approve and enable')}
      handleConfirm={() => mutation.mutate()}
    >
      {sensitiveVisible ? (
        <ul className='max-h-48 divide-y overflow-y-auto rounded-md border px-3 text-sm wrap-anywhere'>
          {props.channels.map((ch) => (
            <li key={ch.id} className='space-y-1 py-2'>
              <p className='font-medium'>
                #{ch.id} · {ch.name}
              </p>
              <p className='text-muted-foreground'>
                {ch.base_url || t('Default base URL')} · {ch.group}
              </p>
              <p>{ch.models}</p>
              {ch.tpm_limit ? (
                <p>
                  {t('Input TPM limit')} · {formatNumber(ch.tpm_limit, locale)}
                </p>
              ) : null}
            </li>
          ))}
        </ul>
      ) : (
        <p>{t('Show sensitive information to review channels.')}</p>
      )}
    </ConfirmDialog>
  )
}
