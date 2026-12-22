import { expect, it, vi } from 'vitest'

import { resubmitExport, type CustomerExportJobView } from '../export-api'

const get = vi.hoisted(() =>
  vi.fn().mockResolvedValue({ data: { success: true, data: {} } })
)
const post = vi.hoisted(() =>
  vi.fn().mockResolvedValue({ data: { success: true, data: {} } })
)
vi.mock('@/lib/api', () => ({ api: { post, get } }))

it('regenerates the same customer and full scope including explicit key zero', async () => {
  const filters: CustomerExportJobView['filters'] = {
    field_version: 2,
    start_timestamp: 1000,
    end_timestamp: 2001,
    timezone: 'Asia/Shanghai',
    token_id: 0,
    channel_id: 3,
    token_name: 'key',
    group: 'vip',
    request_id: 'req',
    upstream_request_id: 'up',
    username: 'customer',
    model_name: 'm',
    billing_mode: 'token',
    log_types: [2],
  }
  const job: CustomerExportJobView = {
    job_id: 'job',
    user_id: 1,
    target_user_id: 27,
    job_type: 'usage_logs',
    status: 'failed',
    filters,
    progress: { scanned: 0, matched: 0, written: 0, files: 0 },
    cancel_requested: false,
    created_at: 1000,
  }
  await resubmitExport(job, true)
  expect(post).toHaveBeenCalledWith(
    '/api/billing/admin/customer-exports',
    expect.objectContaining({
      job_type: 'usage_logs',
      start_timestamp: 1000,
      end_timestamp: 2001,
      token_id: 0,
      channel_id: 3,
      token_name: 'key',
      group: 'vip',
      request_id: 'req',
      upstream_request_id: 'up',
      username: 'customer',
      model_name: 'm',
      billing_mode: 'token',
      log_types: [2],
    }),
    { params: { user_id: 27 } }
  )

  await resubmitExport({ ...job, user_id: 27 }, true)
  expect(post).toHaveBeenLastCalledWith(
    '/api/billing/admin/customer-exports',
    expect.anything(),
    { params: { user_id: 27 } }
  )
  await resubmitExport({
    ...job,
    target_user_id: 1,
    filters: {
      field_version: 2,
      start_timestamp: 1000,
      end_timestamp: 2001,
      timezone: 'Asia/Shanghai',
    },
  })
  expect(post).toHaveBeenLastCalledWith(
    '/api/billing/exports',
    expect.objectContaining({ job_type: 'usage_logs' }),
    undefined
  )
  const sent = post.mock.calls.length
  await expect(
    resubmitExport({ ...job, job_type: 'consumption_v2' }, true)
  ).rejects.toThrow()
  expect(post).toHaveBeenCalledTimes(sent)
})
