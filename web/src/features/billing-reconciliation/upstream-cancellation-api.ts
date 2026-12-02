import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { ApiResponse, UpstreamCancellationDetail } from './types'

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
  rebuild_failed: number
  published: number
  can_requeue: boolean
  comparison_incomplete: number
  unpublished: number
  receipt_page: number
  receipt_page_size: number
  receipts?: {
    log_id: number
    request_id: string
    created_at: number
    status: 'pending' | 'failed'
    reason?: string
    detail: UpstreamCancellationDetail
  }[]
  capability: 'unverified' | 'candidate' | 'unsupported' | 'verified'
  reasons: Record<string, number>
}

export async function reviewUpstreamCancellations(
  params: UpstreamCancellationScope,
  options: { sync?: boolean; signal?: AbortSignal; receiptPage?: number } = {}
) {
  const path = '/api/billing/admin/upstream-cancellations'
  const query = { ...params, receipt_page: options.receiptPage }
  const response = options.sync
    ? await api.post<ApiResponse<UpstreamCancellationReview>>(
        `${path}/sync`,
        {},
        { params: query, timeout: 55_000, skipErrorHandler: true }
      )
    : await api.get<ApiResponse<UpstreamCancellationReview>>(path, {
        params: query,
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

export type HistoricalUpstreamUsageBinding = {
  evidence: 'supplier_mapping' | 'original_response_header'
  evidence_ref: string
  key_slot: number
  bindings: { log_id: string; request_id: string; call_id: string }[]
}

export async function saveHistoricalUpstreamUsage(
  params: UpstreamCancellationScope,
  input: HistoricalUpstreamUsageBinding
) {
  const { data } = await api.post<ApiResponse<{ bound: number }>>(
    '/api/billing/admin/upstream-cancellations/bindings',
    input,
    { params, skipErrorHandler: true }
  )
  if (!requireServerSuccess(data).data) {
    throw new Error('Unable to bind historical usage.')
  }
  return data.data
}
