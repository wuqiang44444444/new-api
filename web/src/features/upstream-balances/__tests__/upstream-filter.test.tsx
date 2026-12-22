import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { ReportQuery } from '../../billing-reconciliation/consumption'
import { UpstreamFilter } from '../upstream-actions'

vi.mock('@/lib/api', () => ({ api: { get: vi.fn() } }))

it('allows switching the upstream domain while batch requests are selected', async () => {
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (!url.endsWith('/admin/upstream')) {
      return { data: { success: true, data: {} } }
    }
    const query = config?.params as ReportQuery | undefined
    if (query?.dispatch && !query.host) {
      throw new Error('Dispatch requires an upstream domain')
    }
    return {
      data: {
        success: true,
        data: {
          calendar: [],
          rows: [
            {
              upstream: {
                host: 'second.example',
                usage: { rows: 0, calls: 0, pending: 0, values: {} },
              },
            },
          ],
        },
      },
    }
  })
  const scope = {
    start: 1767110400,
    end: 1767196800,
    host: 'first.example',
    dispatch: 'batch' as const,
  }
  const change = vi.fn()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <UpstreamFilter
        actor={7}
        view='upstream'
        scope={scope}
        change={change}
        details={vi.fn()}
        download={vi.fn()}
      />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('combobox', { name: 'first.example' }))
  fireEvent.click(await screen.findByRole('option', { name: 'second.example' }))
  expect(change).toHaveBeenCalledWith({ ...scope, host: 'second.example' })
})
