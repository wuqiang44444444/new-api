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
import { api, getFreshAuthHeaders, type ApiRequestConfig } from '@/lib/api'
import { createServerError } from '@/lib/server-error-message'

import { usageLogSchema, type UsageLog } from './data/schema'
import {
  fetchBillingStatementLogs,
  fetchBillingStatementStats,
} from './lib/billing-statement-api'
import { buildQueryParams } from './lib/query-params'
import { parseTaskArtifactsResponse } from './lib/task-artifacts'
import type {
  GetLogsParams,
  GetLogsResponse,
  GetLogStatsParams,
  GetLogStatsResponse,
  GetMidjourneyLogsParams,
  GetTaskLogsParams,
  TaskArtifactsResponse,
  UsageLogRate,
  UserInfo,
} from './types'

// ============================================================================
// Generic API Helpers
// ============================================================================

function buildApiPath(endpoint: string, isAdmin: boolean): string {
  return isAdmin ? endpoint : `${endpoint}/self`
}

function usageLogConsoleConfig(
  signal?: AbortSignal
): Pick<ApiRequestConfig, 'signal' | 'disableDuplicate' | 'validateStatus'> {
  return {
    signal,
    disableDuplicate: true,
    validateStatus: (status) =>
      (status >= 200 && status < 300) || status === 404,
  }
}

async function fetchLogs<T>(
  endpoint: string,
  params: T,
  isAdmin: boolean,
  signal?: AbortSignal
): Promise<GetLogsResponse> {
  const paramRecord = params as unknown as Record<string, unknown>
  const queryParams = buildQueryParams({
    p: paramRecord.p || 1,
    page_size: paramRecord.page_size || 20,
    ...params,
  })
  const path = buildApiPath(endpoint, isAdmin)
  const consolePage = !!paramRecord.page_total
  const url = `${path}${consolePage ? '/console/page' : ''}?${queryParams}`
  const config = consolePage ? usageLogConsoleConfig(signal) : { signal }
  const res =
    consolePage || signal ? await api.get(url, config) : await api.get(url)
  if (consolePage && res.status === 404) {
    return { success: false, code: 'log_console_route_unavailable' }
  }
  const response = res.data as GetLogsResponse
  const data = response.data
  const { detail_refs: refs, items } = data ?? {}
  if (data && refs && items && refs.length === items.length) {
    data.items = (items as UsageLog[]).map((row, index) => ({
      ...row,
      detail_ref: refs[index],
    }))
  }
  return response
}

export async function getUsageLogRate(
  params: GetLogsParams,
  isAdmin: boolean,
  signal: AbortSignal
): Promise<UsageLogRate> {
  const {
    p: _page,
    page_size: _size,
    start_timestamp: _start,
    end_timestamp: _end,
    ...filters
  } = params
  const path = buildApiPath('/api/log', isAdmin)
  const query = buildQueryParams({ ...filters, mode: 'rate' })
  const response = await api.get<{ success: boolean; data?: UsageLogRate }>(
    `${path}/console/stat?${query}`,
    usageLogConsoleConfig(signal)
  )
  const rate = response.data?.data
  if (
    response.status === 404 ||
    !response.data?.success ||
    !rate ||
    !Number.isFinite(rate.rpm) ||
    !Number.isFinite(rate.tpm) ||
    rate.end_timestamp - rate.start_timestamp !== 60
  ) {
    throw createServerError(response.data, 'Could not refresh rates.')
  }
  return rate
}

async function fetchLogStats(
  endpoint: string,
  params: GetLogStatsParams,
  isAdmin: boolean,
  signal?: AbortSignal
): Promise<GetLogStatsResponse> {
  const queryParams = buildQueryParams(
    params as unknown as Record<string, unknown>
  )
  const path = buildApiPath(endpoint, isAdmin)
  if (params.resolved_log_range) {
    const res = await api.get(
      `${path}/console/stat?${queryParams}`,
      usageLogConsoleConfig(signal)
    )
    if (res.status === 404) {
      return {
        success: false,
        message: 'Range statistics are temporarily unavailable.',
      }
    }
    return res.data
  }
  const url = `${path}/stat?${queryParams}`
  const res = signal
    ? await api.get(url, {
        signal,
        ...(params.range_count ? { disableDuplicate: true } : {}),
      })
    : await api.get(url)
  return res.data
}

// ============================================================================
// Common Log APIs
// ============================================================================

export const getAllLogs = (params: GetLogsParams = {}, signal?: AbortSignal) =>
  params.billing_statement
    ? fetchBillingStatementLogs(params, true, signal)
    : fetchLogs('/api/log', params, true, signal)

export const getUserLogs = (
  params: Omit<GetLogsParams, 'username' | 'channel'> = {},
  signal?: AbortSignal
) =>
  params.billing_statement
    ? fetchBillingStatementLogs(params, false, signal)
    : fetchLogs('/api/log', params, false, signal)

export async function getUsageLogDetail(
  ref: string,
  isAdmin: boolean,
  signal: AbortSignal,
  createdAt: number
) {
  const config = usageLogConsoleConfig(signal)
  const res = await api.get<{ success: boolean; data: UsageLog }>(
    `${buildApiPath('/api/log', isAdmin)}/console/page`,
    {
      ...config,
      params: { log_ref: ref },
    }
  )
  if (
    res.status === 404 &&
    !signal.aborted &&
    Number.isSafeInteger(createdAt) &&
    createdAt > 0
  ) {
    // A backend without log_ref may run its normal list handler. Bound that
    // lookup to the displayed row's second and accept only a single detail.
    const legacy = await api.get(isAdmin ? '/api/log/' : '/api/log/self', {
      ...config,
      params: {
        log_ref: ref,
        start_timestamp: createdAt,
        end_timestamp: createdAt,
        page_size: 1,
      },
    })
    const detail = usageLogSchema.safeParse(legacy.data?.data)
    if (
      legacy.data?.success &&
      detail.success &&
      detail.data.created_at === createdAt
    ) {
      return legacy.data.data as UsageLog
    }
    throw createServerError(legacy.data, 'Failed to load logs')
  }
  if (!res.data.success || !res.data.data) {
    throw createServerError(res.data, 'Failed to load logs')
  }
  return res.data.data
}

export const getLogStats = (
  params: GetLogStatsParams = {},
  signal?: AbortSignal
) =>
  params.billing_statement
    ? fetchBillingStatementStats(params, true)
    : fetchLogStats('/api/log', params, true, signal)

export const getUserLogStats = (
  params: Omit<GetLogStatsParams, 'username' | 'channel'> = {},
  signal?: AbortSignal
) =>
  params.billing_statement
    ? fetchBillingStatementStats(params, false)
    : fetchLogStats('/api/log', params, false, signal)

/**
 * Stream the logs matching params, newest first. The server sends one JSON
 * log per line and ends with an API response object; a stream that ends
 * without a successful one is a failed export. Resolves with the log count.
 */
export async function exportLogs(
  params: GetLogsParams,
  isAdmin: boolean,
  options: { signal: AbortSignal; onLog: (log: UsageLog) => void }
): Promise<number> {
  const queryParams = buildQueryParams(
    params as unknown as Record<string, unknown>
  )
  const response = await fetch(
    `${buildApiPath('/api/log', isAdmin)}/export?${queryParams}`,
    {
      credentials: 'include',
      headers: await getFreshAuthHeaders(),
      signal: options.signal,
    }
  )
  if (!response.ok || !response.body) {
    const body: unknown = await response.json().catch(() => null)
    throw createServerError(body ?? { status: response.status })
  }

  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let result: { success?: unknown; data?: { count?: number } } | null = null
  for (;;) {
    const { done, value } = await reader.read()
    buffer += done ? decoder.decode() : decoder.decode(value, { stream: true })
    const lines = buffer.split('\n')
    buffer = done ? '' : (lines.pop() ?? '')
    for (const line of lines) {
      if (!line.trim()) continue
      let parsed
      try {
        parsed = JSON.parse(line)
      } catch {
        throw createServerError(null)
      }
      if (typeof parsed.success === 'boolean') result = parsed
      else options.onLog(parsed as UsageLog)
    }
    if (done) break
  }
  if (result?.success !== true) {
    throw createServerError(result)
  }
  return result.data?.count ?? 0
}

export async function getUserInfo(
  userId: number
): Promise<{ success: boolean; message?: string; data?: UserInfo }> {
  const res = await api.get(`/api/user/${userId}`)
  return res.data
}

// ============================================================================
// MjProxy (Drawing) Logs API
// ============================================================================

export const getAllMidjourneyLogs = (params: GetMidjourneyLogsParams) =>
  fetchLogs('/api/mj', params, true)

export const getUserMidjourneyLogs = (params: GetMidjourneyLogsParams) =>
  fetchLogs('/api/mj', params, false)

// ============================================================================
// Task Logs API
// ============================================================================

export const getAllTaskLogs = (params: GetTaskLogsParams) =>
  fetchLogs('/api/task/', params, true)

export const getUserTaskLogs = (params: GetTaskLogsParams) =>
  fetchLogs('/api/task', params, false)

const taskArtifactRequestConfig = {
  skipBusinessError: true,
  skipErrorHandler: true,
} satisfies ApiRequestConfig

export async function getTaskArtifacts(taskId: string) {
  const response = await api.get<TaskArtifactsResponse>(
    `/api/task/${encodeURIComponent(taskId)}/artifacts`,
    taskArtifactRequestConfig
  )
  return parseTaskArtifactsResponse(response.data)
}
