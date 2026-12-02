import { api } from '@/lib/api'

import type { ApiResponse } from './types'

export type UpstreamCancellationScope = {
  start_timestamp: number
  end_timestamp: number
  channel_id: number
  report_version?: string
  url_key?: string
}

export type UpstreamCancellationReview = {
  total: number
  reported: number
  synced: number
  pending: number
  eligible: number
  matching: number
  different: number
  newly_synced: number
  rebuild_pending: boolean
  capability: 'unverified' | 'candidate' | 'unsupported' | 'verified'
  reasons: Record<string, number>
}

export async function reviewUpstreamCancellations(
  params: UpstreamCancellationScope,
  options: { sync?: boolean; signal?: AbortSignal } = {}
) {
  const path = '/api/billing/admin/upstream-cancellations'
  const response = options.sync
    ? await api.post<ApiResponse<UpstreamCancellationReview>>(
        `${path}/sync`,
        {},
        { params, timeout: 55_000, skipErrorHandler: true }
      )
    : await api.get<ApiResponse<UpstreamCancellationReview>>(path, {
        params,
        signal: options.signal,
        skipErrorHandler: true,
      })
  if (!response.data.success || !response.data.data) {
    throw new Error(
      response.data.message || 'Unable to check interrupted usage.'
    )
  }
  return response.data.data
}
