import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { getAllLogs } from '../api'
import { buildApiParams } from '../lib/utils'

vi.mock('@/lib/api', () => ({ api: { get: vi.fn() } }))
afterEach(() => vi.clearAllMocks())

it('keeps ordinary logs on the native endpoint', async () => {
  vi.mocked(api.get).mockResolvedValue({ data: { success: true } })
  await getAllLogs({ token_id: 90 })
  expect(String(vi.mocked(api.get).mock.calls[0][0])).toContain('/api/log?')
  const params = buildApiParams({
    page: 1,
    pageSize: 20,
    isAdmin: true,
    searchParams: { tokenId: 0 },
  })
  expect(params.token_id).toBeUndefined()
})
