import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { api } from '@/lib/api'

import type { ApiResponse } from '../types'

export function RebuildDay({
  actor,
  date,
  close,
}: {
  actor: number
  date: string
  close: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const mutation = useMutation({
    retry: false,
    mutationFn: async () => {
      const { data } = await api.post<ApiResponse<{ rebuild_id: number }>>(
        '/api/billing/admin/reports/rebuild',
        { date }
      )
      if (!data.success || !data.data?.rebuild_id) throw new Error()
    },
    onSuccess: () => {
      close()
      toast.success(t('Daily report rebuild queued.'))
    },
    onError: () =>
      toast.error(
        t('Could not submit the rebuild. Refresh the report and try again.')
      ),
    onSettled: () =>
      client.invalidateQueries({ queryKey: ['consumption-v2', actor] }),
  })
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) close()
      }}
      title={t('Rebuild reports for {{date}} (Beijing time)?', { date })}
      desc={t(
        'This removes the day from all customer bills, usage reports and upstream bills until the rebuild succeeds. It does not charge or refund anyone or resend reports.'
      )}
      confirmText={t('Confirm rebuild')}
      destructive
      isLoading={mutation.isPending}
      handleConfirm={() => mutation.mutate()}
    />
  )
}
