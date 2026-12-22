import { api } from '@/lib/api'

import type { StatementColumns } from './statement-columns'
import type { ApiResponse } from './types'

export type ReportView = 'self' | 'admin' | 'upstream'
export type ReportScope = {
  start: number
  end: number
  user_id?: number
  app_id?: number
  token_id?: number
  unnamed_key?: boolean
  token_name?: string
  model?: string
  provider?: string
  protocol?: string
  channel_id?: number
  address_id?: number
  host?: string
  pending_only?: boolean
  dispatch?: 'batch' | 'regular'
}
export type ReportGroup =
  | 'host_model'
  | 'dispatch'
  | 'total'
  | 'day'
  | 'model'
  | 'key'
  | 'customer'
  | 'rank'
  | 'provider'
  | 'channel'
  | 'detail'
export type ReportQuery = ReportScope & {
  group: ReportGroup
  version?: string
  page: number
  page_size: number
  order?: 'amount' | 'delta'
  metric?: string
  asc?: boolean
  compare_from?: number
  snapshot?: string
}
export type Coverage = {
  rebuild_id?: number
  rebuild_status?: 'queued' | 'running' | 'published' | 'failed'
  rebuild_failure?: 'coverage' | 'unavailable'
  day: number
  source_gap?: 'partial'
  source_complete?: boolean
  status: 'not_started' | 'building' | 'published'
  unassigned?: number
  gap?: boolean
  failed?: boolean
  restricted?: boolean
  ranges?: number
}
export type Meters = {
  rows: number
  calls: number
  pending: number
  missing_usage?: number
  values: Record<string, number>
}
export type RecordedCharge = {
  currency: string
  final: string | null
  original: string | null
  storage?: string | null
}

export type ReportRow = {
  previous?: number
  dispatch?: string
  day?: number
  finished_at?: number
  reference?: string
  user_id?: number
  app_id?: number
  token_id?: number
  token_name?: string
  customer?: string
  model?: string
  mode?: string
  unit?: string
  usage?: Meters
  charge?: {
    amounts?: RecordedCharge[]
    missing_amount: number
    missing_original: number
    expression?: string
    contract_id?: number
    contract_version?: number
    discounts?: {
      count: number
      min: number | null
      max: number | null
      missing: number
    }
    contract_ratio?: number
    group_ratio?: number
    charged_images?: number
  }
  upstream?: {
    receipt_status?: 'pending' | 'included'
    channel_id?: number
    channel_name?: string
    address_id?: number
    host?: string
    address?: string
    provider?: string
    protocol?: string
    finished_at?: number
    present: boolean
    usage: Meters
    paired: number
    test?: boolean
  }
}
export type ReportPage = {
  snapshot?: string
  dispatches?: { batch: number; regular: number; batches?: number }
  version?: string
  calendar: Coverage[]
  published: number
  active?: number
  rows: ReportRow[]
  more: boolean
}
export type ReportLoader = (
  view: ReportView,
  params: ReportQuery,
  signal: AbortSignal
) => Promise<ReportPage>

const paths = {
  self: '/api/billing/consumption',
  admin: '/api/billing/admin/consumption',
  upstream: '/api/billing/admin/upstream',
}
export const loadConsumption: ReportLoader = async (view, params, signal) => {
  const { data } = await api.get<ApiResponse<ReportPage>>(paths[view], {
    params,
    signal,
    // React Query owns cancellation. A remount must not reuse an aborted GET.
    disableDuplicate: true,
  })
  if (!data.success || !data.data) throw new Error()
  return data.data
}

export async function submitConsumption(
  view: ReportView,
  params: ReportQuery,
  language: string,
  columns?: StatementColumns | { detail_columns: string[] }
) {
  const format =
    columns && ('summary_columns' in columns ? 'statement' : 'detail')
  const { data } = await api.post<ApiResponse<{ job_id: string }>>(
    `${paths[view]}/exports`,
    columns ?? null,
    {
      params: format ? { ...params, format } : params,
      headers: { 'Accept-Language': language },
    }
  )
  if (!data.success || !data.data?.job_id) throw new Error()
  return data.data.job_id
}

export async function syncConsumptionReceipts(params: ReportQuery) {
  const { data } = await api.post<ApiResponse<{ recorded: number }>>(
    '/api/billing/admin/upstream-cancellations/sync',
    null,
    { params }
  )
  if (!data.success || !data.data) throw new Error()
  return data.data.recorded
}
