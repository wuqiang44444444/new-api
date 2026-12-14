import { Blob } from 'node:buffer'
import { createHash } from 'node:crypto'

import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  saveStatementRanges,
  StatementIntegrityError,
} from '../statement-range-download'

vi.mock('@/lib/api', () => ({ api: { get: vi.fn() } }))

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
  vi.resetAllMocks()
})

function downloadFixture(data: Uint8Array, local = new Uint8Array()) {
  const file = {
    file_name: 'statement.zip',
    sha256: createHash('sha256').update(data).digest('hex'),
    size_bytes: data.length,
    line_count: 1,
    object_key: '',
  }
  const checkpoint = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (k: string) => checkpoint.get(k),
    setItem: (k: string, v: string) => checkpoint.set(k, v),
    removeItem: (k: string) => checkpoint.delete(k),
  })
  const handle = {
    getFile: async () => new Blob([local]),
    createWritable: async ({
      keepExistingData,
    }: {
      keepExistingData: boolean
    }) => {
      let pending = keepExistingData ? local : new Uint8Array()
      return {
        seek: async (pos: number) => {
          expect(pos).toBe(pending.length)
        },
        write: async (chunk: Uint8Array) => {
          pending = new Uint8Array(Buffer.concat([pending, chunk]))
        },
        close: async () => {
          local = pending
        },
        abort: async () => {},
      }
    },
  } as unknown as FileSystemFileHandle
  const sign = (url: string) => ({
    data: {
      success: true,
      data: { files: [{ ...file, url, expires_at: Date.now() / 1000 + 300 }] },
    },
  })
  vi.mocked(api.get).mockResolvedValue(sign('https://files.example/new'))
  const fetchRange = vi.fn(async (_url: string, options: RequestInit) => {
    expect(options.credentials).toBe('omit')
    const range = new Headers(options.headers).get('Range') ?? ''
    const [from, to] = range.slice(6).split('-').map(Number)
    return new Response(new Uint8Array(data.subarray(from, to + 1)), {
      status: 206,
      headers: { 'Content-Range': `bytes ${from}-${to}/${data.length}` },
    })
  })
  vi.stubGlobal('fetch', fetchRange)
  return {
    fetchRange,
    sign,
    saved: () => local,
    run: (resume: boolean, stopAt = Infinity) => {
      const controller = new AbortController()
      return saveStatementRanges(
        'job',
        0,
        file,
        handle,
        resume,
        controller.signal,
        (offset) => {
          if (offset >= stopAt) controller.abort()
        }
      )
    },
  }
}

it('continues two saved pauses from the exact next byte without redownloading the prefix', async () => {
  const block = 8 * 1024 * 1024
  const data = new Uint8Array(2 * block + 3)
  data[block] = 8
  data[2 * block] = 9
  const f = downloadFixture(data)
  await expect(f.run(false, block)).rejects.toMatchObject({
    name: 'AbortError',
  })
  expect(f.saved().length).toBe(block)
  await expect(f.run(true, 2 * block)).rejects.toMatchObject({
    name: 'AbortError',
  })
  expect(f.saved().length).toBe(2 * block)
  await f.run(true)
  expect(
    f.fetchRange.mock.calls.map(([, opt]) =>
      new Headers(opt.headers).get('Range')
    )
  ).toEqual([
    'bytes=0-8388607',
    'bytes=8388608-16777215',
    'bytes=16777216-16777218',
  ])
  expect(Buffer.compare(f.saved(), data)).toBe(0)
})

it('renews a rejected signature and retries the same range', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout'] })
  const f = downloadFixture(Uint8Array.of(1, 2, 3, 4), Uint8Array.of(1, 2))
  vi.mocked(api.get).mockResolvedValueOnce(f.sign('https://files.example/old'))
  f.fetchRange.mockResolvedValueOnce(new Response(null, { status: 403 }))
  const transfer = f.run(true)
  await vi.waitFor(() => expect(f.fetchRange).toHaveBeenCalledTimes(1))
  await vi.advanceTimersByTimeAsync(500)
  await transfer
  expect(f.fetchRange.mock.calls.map(([url]) => url)).toEqual([
    'https://files.example/old',
    'https://files.example/new',
  ])
  expect(f.saved()).toEqual(Uint8Array.of(1, 2, 3, 4))
})

it.each([
  [200, ''],
  [206, ''],
  [206, 'bytes 0-1/4'],
] as const)(
  'rejects status %i and invalid Content-Range %s without altering the file',
  async (status, range) => {
    const f = downloadFixture(Uint8Array.of(1, 2, 3, 4), Uint8Array.of(1, 2))
    f.fetchRange.mockResolvedValueOnce(
      new Response(Uint8Array.of(3, 4), {
        status,
        headers: { 'Content-Range': range },
      })
    )
    await expect(f.run(true)).rejects.toBeInstanceOf(StatementIntegrityError)
    expect(f.saved()).toEqual(Uint8Array.of(1, 2))
  }
)

it('preserves an unrelated partial file when full SHA-256 does not match', async () => {
  const f = downloadFixture(Uint8Array.of(1, 2, 3, 4), Uint8Array.of(9, 9))
  await expect(f.run(true)).rejects.toBeInstanceOf(StatementIntegrityError)
  expect(f.saved()).toEqual(Uint8Array.of(9, 9))
})

it('recovers a temporary outage while refreshing the download address', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout'] })
  const f = downloadFixture(Uint8Array.of(1, 2, 3), Uint8Array.of(1))
  vi.mocked(api.get).mockRejectedValueOnce({
    isAxiosError: true,
    response: { status: 503 },
  })
  const transfer = f.run(true)
  await vi.waitFor(() => expect(api.get).toHaveBeenCalledTimes(1))
  await vi.advanceTimersByTimeAsync(500)
  await transfer
  expect(api.get).toHaveBeenCalledTimes(2)
  expect(f.saved()).toEqual(Uint8Array.of(1, 2, 3))
})

it('stops immediately when the user no longer has download access', async () => {
  const f = downloadFixture(Uint8Array.of(1, 2, 3), Uint8Array.of(1))
  const forbidden = { isAxiosError: true, response: { status: 403 } }
  vi.mocked(api.get).mockRejectedValueOnce(forbidden)
  await expect(f.run(true)).rejects.toBe(forbidden)
  expect(api.get).toHaveBeenCalledTimes(1)
  expect(f.fetchRange).not.toHaveBeenCalled()
  expect(f.saved()).toEqual(Uint8Array.of(1))
})
