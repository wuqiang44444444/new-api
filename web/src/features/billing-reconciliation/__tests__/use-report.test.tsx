import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { expect, it, vi } from 'vitest'

import type { ReportPage, ReportQuery } from '../consumption'
import { useReport } from '../use-report'

it('refreshes an open report in a separate session after withdrawal and republication', async () => {
  vi.useFakeTimers()
  const firstClient = new QueryClient()
  const secondClient = new QueryClient()
  const day = 1767110400
  const params: ReportQuery = {
    start: day,
    end: day + 86400,
    group: 'total',
    page: 1,
    page_size: 25,
  }
  const published: ReportPage = {
    calendar: [{ day, status: 'published' }],
    published: 1,
    rows: [{ day, usage: { rows: 1, calls: 1, pending: 0, values: {} } }],
    more: false,
  }
  let response = published
  const load = async () => response
  const renderSession = (actor: number, client: QueryClient) =>
    renderHook(() => useReport(actor, 'self', params, load), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    })
  const root = renderSession(1, firstClient)
  const customer = renderSession(7, secondClient)
  try {
    await act(async () => vi.advanceTimersByTimeAsync(10))
    expect(customer.result.current.data?.rows).toEqual(published.rows)
    response = {
      ...published,
      calendar: [{ day, status: 'building' }],
      published: 0,
      rows: [],
    }
    await act(async () =>
      firstClient.invalidateQueries({ queryKey: ['consumption-v2', 1] })
    )
    await act(async () => vi.advanceTimersByTimeAsync(60_001))
    expect(customer.result.current.data?.rows).toEqual([])
    response = published
    await act(async () => vi.advanceTimersByTimeAsync(60_001))
    expect(customer.result.current.data?.rows).toEqual(published.rows)
  } finally {
    root.unmount()
    customer.unmount()
    firstClient.clear()
    secondClient.clear()
    vi.useRealTimers()
  }
})
