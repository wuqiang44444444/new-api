import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { CommonLogsStats } from '../common-logs-stats'
import { UsageLogsProvider } from '../usage-logs-provider'

const route = vi.hoisted(() => ({ search: { model: 'first' } }))
vi.mock('@tanstack/react-router', () => ({
  getRouteApi: () => ({ useSearch: () => route.search }),
}))

const client = new QueryClient()
afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  route.search = { model: 'first' }
})

it('requests statistics only on click for each filter and cancels stale work', async () => {
  let firstSignal: AbortSignal | undefined
  let firstStarted!: () => void
  const started = new Promise<void>((resolve) => {
    firstStarted = resolve
  })
  const request = vi
    .spyOn(api, 'get')
    .mockImplementation(async (url, config) => {
      if (url.includes('model_name=first')) {
        firstSignal = config?.signal as AbortSignal
        firstStarted()
        await new Promise<void>((resolve) => {
          firstSignal?.addEventListener('abort', () => resolve(), {
            once: true,
          })
        })
      }
      return {
        data: { success: true, data: { quota: 0, rpm: 0, tpm: 0, total: 3 } },
      }
    })
  const component = () => (
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <CommonLogsStats window={{ start: 100, end: 200 }} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  const { rerender } = render(component())
  expect(request).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'View range statistics' }))
  await started
  route.search = { model: 'second' }
  await act(async () => rerender(component()))
  expect(firstSignal?.aborted).toBe(true)
  expect(request).toHaveBeenCalledTimes(1)
  fireEvent.click(screen.getByRole('button', { name: 'View range statistics' }))
  expect(await screen.findByText('Total Count')).toBeVisible()
  expect(request).toHaveBeenCalledTimes(2)
})

it('waits for a manual retry after a failed statistics request', async () => {
  const request = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: false, message: 'Unavailable' } })
    .mockResolvedValueOnce({
      data: { success: true, data: { quota: 0, rpm: 0, tpm: 0, total: 3 } },
    })
  render(
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <CommonLogsStats window={{ start: 100, end: 200 }} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: 'View range statistics' }))
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(request).toHaveBeenCalledTimes(1)
  fireEvent.click(retry)
  expect(await screen.findByText('Total Count')).toBeVisible()
  expect(request).toHaveBeenCalledTimes(2)
})

it('refreshes the current minute without a list window and keeps the last reading on error', async () => {
  const request = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { rpm: 17, tpm: 321, start_timestamp: 100, end_timestamp: 160 },
      },
    })
    .mockResolvedValueOnce({ data: { success: false } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { rpm: 0, tpm: 0, start_timestamp: 101, end_timestamp: 161 },
      },
    })
  const view = () => (
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <CommonLogsStats windowPending />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  const { rerender } = render(view())
  const refresh = screen.getByRole('button', { name: 'Refresh rates' })
  expect(screen.getAllByText('—')).toHaveLength(2)
  expect(request).not.toHaveBeenCalled()
  fireEvent.click(refresh)
  expect(await screen.findByText('321')).toBeVisible()
  expect(screen.getByText('17')).toBeVisible()
  const time = screen.getByText(/Last 60 seconds/).textContent
  const url = new URL(request.mock.calls[0][0], 'http://localhost')
  expect(url.pathname).toBe('/api/log/self/console/stat')
  expect(url.searchParams.get('model_name')).toBe('first')
  expect(url.searchParams.get('mode')).toBe('rate')
  for (const key of [
    'start_timestamp',
    'end_timestamp',
    'range_count',
    'resolved_log_range',
  ]) {
    expect(url.searchParams.has(key)).toBe(false)
  }
  fireEvent.click(refresh)
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Could not refresh rates.'
  )
  expect(screen.getByText('321')).toBeVisible()
  expect(screen.getByText(/Last 60 seconds/).textContent).toBe(time)
  fireEvent.click(refresh)
  expect(await screen.findAllByText('0')).toHaveLength(2)
  expect(screen.queryByRole('alert')).toBeNull()
  route.search = { model: 'second' }
  rerender(view())
  expect(screen.getAllByText('—')).toHaveLength(2)
  expect(request).toHaveBeenCalledTimes(3)
})

it('cancels an in-flight rate refresh on filter change without starting a new one', async () => {
  let signal: AbortSignal | undefined
  const request = vi.spyOn(api, 'get').mockImplementation(async (_, config) => {
    signal = config?.signal as AbortSignal
    await new Promise<void>((resolve) =>
      signal?.addEventListener('abort', () => resolve(), { once: true })
    )
    return { data: { success: false } }
  })
  const view = () => (
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <CommonLogsStats window={{ start: 100, end: 200 }} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  const { rerender } = render(view())
  fireEvent.click(screen.getByRole('button', { name: 'Refresh rates' }))
  expect(
    await screen.findByRole('button', { name: 'Refresh rates', busy: true })
  ).toBeDisabled()
  route.search = { model: 'second' }
  rerender(view())
  expect(signal?.aborted).toBe(true)
  expect(request).toHaveBeenCalledTimes(1)
})

it('cancels a pending summary without showing zeros and allows another request', async () => {
  let signal: AbortSignal | undefined
  vi.spyOn(api, 'get')
    .mockImplementationOnce(async (_, config) => {
      signal = config?.signal as AbortSignal
      await new Promise<void>((resolve) =>
        signal?.addEventListener('abort', () => resolve(), { once: true })
      )
      return { data: { success: false } }
    })
    .mockResolvedValueOnce({
      data: { success: true, data: { quota: 0, total: 12 } },
    })
  render(
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <CommonLogsStats window={{ start: 100, end: 200 }} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: 'View range statistics' }))
  expect(await screen.findByText(/Calculating/)).toBeVisible()
  expect(screen.queryByText('Usage')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(signal?.aborted).toBe(true)
  expect(screen.queryByText('Total Count')).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'View range statistics' }))
  expect(await screen.findByText('12')).toBeVisible()
})
