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
import { api } from '@/lib/api'

import type { Coverage } from './consumption'
import type { StatementColumns } from './statement-columns'
import type { ApiResponse, BillingMode } from './types'

export type ExportJobType = 'consumption_v2' | 'usage_logs'
export type ExportJobStatus =
  | 'queued'
  | 'running'
  | 'succeeded'
  | 'failed'
  | 'cancelled'
  | 'expired'
  | 'cancelling'

export type CustomerExportFiltersDto = {
  statement?: StatementColumns
  detail_columns?: string[]
  currency?: string
  field_version: number
  start_timestamp: number
  end_timestamp: number
  log_types?: number[]
  token_id?: number
  channel_id?: number
  token_name?: string
  group?: string
  request_id?: string
  upstream_request_id?: string
  username?: string
  model_name?: string
  billing_mode?: BillingMode
  timezone: string
  language?: string
}

export type CustomerExportArtifactFileDto = {
  object_key: string
  file_name: string
  size_bytes: number
  line_count: number
  sha256: string
}

export type CustomerExportArtifactDto = {
  files: CustomerExportArtifactFileDto[]
  request_net_amount?: string
  line_count: number
  size_bytes: number
  generated_at: number
  expires_at: number
}

export type CustomerExportJobView = {
  report?: {
    view: 'self' | 'admin' | 'upstream'
    model?: string
    token_id?: number
    token_name?: string
    host?: string
    dispatch?: 'regular' | 'batch'
    pending_only?: boolean
    channel_id?: number
    address_id?: number
    provider?: string
    protocol?: string
    statement_scope?: {
      app_id?: number
      unnamed_key?: boolean
      calendar: Coverage[]
    }
  }
  job_id: string
  user_id: number
  target_user_id: number
  job_type: ExportJobType
  status: ExportJobStatus
  filters: CustomerExportFiltersDto
  progress: {
    scanned: number
    matched: number
    written: number
    files: number
    last_committed_at?: number
    waiting_for_resources?: boolean
  }
  cancel_requested: boolean
  error_code?: string
  error?: string
  artifact?: CustomerExportArtifactDto
  created_at: number
  started_at?: number
  finished_at?: number
  expires_at?: number
}

export type CustomerExportDownloadFile = {
  file_name: string
  url: string
  expires_at: number
  size_bytes: number
  line_count: number
  sha256: string
}

type ExportEnvelope = ApiResponse<{
  items?: CustomerExportJobView[]
  total?: number
  page?: number
  page_size?: number
  job?: CustomerExportJobView
  files?: CustomerExportDownloadFile[]
  empty_result?: boolean
  generated_at?: number
}>

const billingExportLanguage = 'zh'

function assertOk<T>(data: ApiResponse<T>) {
  if (!data.success || !data.data) {
    throw new Error(data.message || 'Export request failed.')
  }
  return data.data
}

export async function resubmitExport(
  job: CustomerExportJobView,
  admin = false
) {
  if (job.job_type !== 'usage_logs') throw new Error('Invalid export type')
  return submitUsageLogs(
    job.filters,
    admin ? { user_id: job.target_user_id } : undefined
  )
}

export async function submitUsageLogs(
  f: Omit<CustomerExportFiltersDto, 'field_version' | 'timezone'>,
  target?: { username: string } | { user_id: number }
) {
  const response = await api.post<ApiResponse<CustomerExportJobView>>(
    exportPath(!!target),
    {
      job_type: 'usage_logs',
      start_timestamp: f.start_timestamp,
      end_timestamp: f.end_timestamp,
      log_types: f.log_types,
      token_id: f.token_id,
      channel_id: f.channel_id,
      token_name: f.token_name,
      group: f.group,
      request_id: f.request_id,
      upstream_request_id: f.upstream_request_id,
      username: f.username,
      model_name: f.model_name,
      billing_mode: f.billing_mode,
      language: billingExportLanguage,
    },
    target ? { params: target } : undefined
  )
  return assertOk(response.data)
}

function exportPath(admin: boolean) {
  return admin ? '/api/billing/admin/customer-exports' : '/api/billing/exports'
}

export async function listSelfExports(page = 1, pageSize = 20, admin = false) {
  const response = await api.get<ExportEnvelope>(exportPath(admin), {
    params: { p: page, page_size: pageSize },
  })
  const data = assertOk(response.data)
  return {
    items: data.items ?? [],
    total: data.total ?? 0,
    page: data.page ?? page,
    page_size: data.page_size ?? pageSize,
  }
}

export async function getExport(jobId: string, admin = false) {
  const response = await api.get<ApiResponse<CustomerExportJobView>>(
    `${exportPath(admin)}/${encodeURIComponent(jobId)}`
  )
  return assertOk(response.data)
}

export async function cancelExport(jobId: string, admin = false) {
  const response = await api.post<ApiResponse<CustomerExportJobView>>(
    `${exportPath(admin)}/${encodeURIComponent(jobId)}/cancel`
  )
  return assertOk(response.data)
}

export async function requestExportDownload(
  jobId: string,
  admin = false,
  part?: number
) {
  const url = `${exportPath(admin)}/${encodeURIComponent(jobId)}/download`
  const response =
    part === undefined
      ? await api.get<ExportEnvelope>(url)
      : await api.get<ExportEnvelope>(url, { params: { part } })
  const data = assertOk(response.data)
  return {
    files: data.files ?? [],
    emptyResult: data.empty_result === true,
    generatedAt: data.generated_at ?? 0,
  }
}

export function startExportDownload(
  file: CustomerExportDownloadFile | undefined
) {
  if (!file || file.expires_at * 1000 <= Date.now()) throw new Error()
  const link = document.createElement('a')
  link.href = file.url
  link.download = file.file_name
  link.rel = 'noreferrer'
  document.body.appendChild(link)
  link.click()
  link.remove()
}

export function isExportJobActive(job: CustomerExportJobView) {
  return (
    job.status === 'queued' ||
    job.status === 'running' ||
    job.status === 'cancelling'
  )
}
